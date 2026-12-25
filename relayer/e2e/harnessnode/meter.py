"""What the harness node and its executor take, for `server.py --meter SECONDS`: one line `METER {json}` for each window.

It tells apart three reasons for a getter to take longer as a suite goes on: a contract's state that has grown, an
executor that slows with what it has run, and the harness itself. For that it runs, in each window, one getter of each
contract twice on the same executor: on the contract's state of now, and on the state kept from FREEZE_S after the start.
"""
import collections
import json
import os
import subprocess
import threading
import time

import base58

import snapshot

FREEZE_S = 900          # by then the suite `epoch` is past its genesis
TICKS = os.sysconf("SC_CLK_TCK")
API = ("TransactionsGet", "PoolInfoGet", "PoolListGetStable", "SyncStateGet", "WalletBalanceGet", "WalletDataGet",
       "WalletTransactionsCountGet", "SmartContractGet")


def short(address):
    return base58.b58encode(bytes(address)).decode()[:6]


def process(pid):
    """(CPU seconds, resident MB) of a process."""
    try:
        with open(f"/proc/{pid}/stat") as f:
            fields = f.read().rsplit(")", 1)[1].split()
        return (int(fields[11]) + int(fields[12])) / TICKS, int(fields[21]) * os.sysconf("SC_PAGE_SIZE") >> 20
    except (OSError, IndexError):
        return 0.0, 0


class Meter:
    """The engine of a chain, measured. It passes on all that the engine has."""

    def __init__(self, engine, jdk="", freeze_s=FREEZE_S):
        self._engine, self._jdk, self._freeze_s = engine, jdk, freeze_s
        self._lock = threading.Lock()
        self._sums = collections.defaultdict(lambda: [0, 0.0, 0.0])      # kind -> calls, seconds, longest
        self._last = {}                                                  # contract -> its latest getter
        self._frozen = None
        self._began = time.monotonic()
        self._cpu = None
        self._threads = snapshot.Threads()
        self._counts = collections.Counter()

    def _count(self, what):
        with self._lock:
            self._counts[what] += 1

    def __getattr__(self, name):
        return getattr(self._engine, name)

    def _timed(self, kind, f, *args):
        began = time.monotonic()
        try:
            return f(*args)
        finally:
            took = time.monotonic() - began
            with self._lock:
                s = self._sums[kind]
                s[0], s[1], s[2] = s[0] + 1, s[1] + took, max(s[2], took)

    def get(self, initiator, address, bco, state, method, params):
        with self._lock:
            self._last.setdefault(address, (initiator, address, bco, state, method, params))
        r = self._timed(f"get {short(address)} {method}", self._engine.get, initiator, address, bco, state, method, params)
        self._count("getter" if r[0] == 0 else "getter failed")
        return r

    def call(self, initiator, address, bco, state, method, params, time_ms):
        r = self._timed(f"call {short(address)} {method}", self._engine.call, initiator, address, bco, state, method,
                        params, time_ms)
        self._count("signed" if r.ok else "signed failed")
        return r

    def deploy(self, *args):
        self._count("deploy")
        return self._engine.deploy(*args)

    def methods(self, bco):
        self._count("getContractMethods")
        return self._engine.methods(bco)

    def _probe(self, chain):
        """The kept getter of each contract, on the state of then and of now: {contract: [ms then, ms now]}."""
        if self._frozen is None:
            if time.monotonic() - self._began < self._freeze_s:
                return {}
            with self._lock:
                last = dict(self._last)
            self._frozen = {a: (*g[:3], chain.contract(a).state, *g[4:]) for a, g in last.items() if chain.contract(a)}
        out = {}
        for address, (who, _, bco, then, method, params) in self._frozen.items():
            took = []
            for state in (then, chain.contract(address).state):
                began = time.monotonic()
                self._engine.get(who, address, bco, state, method, params)
                took.append(round((time.monotonic() - began) * 1000, 1))
            out[f"{short(address)} {method}"] = took
        return out

    def _heap(self, pid):
        """The JVM's own figures (jstat -gcutil): old generation and metaspace in %, collections and their seconds."""
        try:
            text = subprocess.run([os.path.join(self._jdk, "bin", "jstat"), "-gcutil", str(pid)], capture_output=True,
                                  text=True, timeout=10).stdout.split("\n")
            v = dict(zip(text[0].split(), text[1].split()))
            return {k: v[k] for k in ("O", "M", "YGC", "FGC", "GCT") if k in v}
        except (OSError, IndexError, subprocess.SubprocessError):
            return {}

    def window(self, chain, seconds):
        """What happened since the last window."""
        probes = self._probe(chain)
        with self._lock:
            counts, self._counts = self._counts, collections.Counter()
            sums, self._sums = self._sums, collections.defaultdict(lambda: [0, 0.0, 0.0])
        gets = [s for k, s in sums.items() if k.startswith("get ")]
        runs = sum(s[0] for k, s in sums.items() if k.startswith(("get ", "call "))) + 2 * len(probes)
        pid = getattr(getattr(getattr(self._engine, "ex", None), "proc", None), "pid", 0)
        java, java_mb = process(pid)
        own, own_mb = process(os.getpid())
        before, self._cpu = self._cpu or (java, own), (java, own)
        with chain.lock:
            lists = {"blocks": len(chain.blocks), "signatures": len(chain._signatures),
                     "stub.calls": len(getattr(getattr(getattr(self._engine, "ex", None), "stub", None), "calls", []))}
            states = {short(a): len(c.state) for a, c in chain.contracts.items()}
        return {
            "counts": counts, "jvm": self._threads.read(pid),
            "gets": sum(s[0] for s in gets), "get_ms": round(sum(s[1] for s in gets) * 1000 / max(1, sum(s[0] for s in gets)), 1),
            # how many getters ran at once, on average: with more, each takes longer
            "at_once": round(sum(s[1] for s in gets) / seconds, 2),
            # the executor's CPU for one run, which the load on the machine does not change
            "java_cpu_ms": round((java - before[0]) * 1000 / max(1, runs), 1), "java_cores": round((java - before[0]) / seconds, 2),
            "java_mb": java_mb, "heap": self._heap(pid), "own_cores": round((own - before[1]) / seconds, 2), "own_mb": own_mb,
            "load": os.getloadavg()[0], "probe_then_now_ms": probes, "states": states, "lists": lists,
            "took": {k: [s[0], round(s[1] * 1000 / s[0], 1), round(s[2] * 1000)] for k, s in sorted(sums.items())}}

    def watch(self, chain, handler, seconds, restart_at=0, snapshots=None):
        """Measures handler's calls too, and prints a window every so many seconds."""
        for name in API:
            f = getattr(handler, name)
            setattr(handler, name, lambda *a, _f=f, _n=name: self._timed(f"api {_n}", _f, *a))

        # before the restart: early, twice between, and just before; after it: warm, and as late as is sure to be reached
        points = {restart_at * k // 4 for k in (1, 2, 3, 4)} | {restart_at + 6, restart_at + 14, restart_at + 20}

        def loop():
            n, last = 0, time.monotonic()
            while True:
                time.sleep(seconds)
                now = time.monotonic()
                try:
                    line = self.window(chain, now - last)
                except Exception as e:      # a measure that fails must not end the suite
                    line = {"error": f"{type(e).__name__}: {e}"}
                last = now
                line["time"] = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
                print("METER " + json.dumps(line) + "\n", end="", flush=True)
                n += 1
                try:
                    if snapshots and n in points:
                        s = snapshot.take(self._engine.ex.proc.pid, self._jdk, snapshots, f"window{n:03d}")
                        print("SNAPSHOT " + json.dumps(s) + "\n", end="", flush=True)
                    if n == restart_at:
                        took = self._engine.restart()
                        with self._lock:
                            self._cpu = (0.0, self._cpu[1]) if self._cpu else None
                        print(f"RESTART after window {n}: the runs waited {took:.1f} s\n", end="", flush=True)
                except Exception as e:
                    print(f"SNAPSHOT or RESTART failed: {type(e).__name__}: {e}\n", end="", flush=True)
        threading.Thread(target=loop, daemon=True).start()
