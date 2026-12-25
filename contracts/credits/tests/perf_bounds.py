#!/usr/bin/env python3
"""Performance at the bounds and the parity gate, per contract (plan Task 8, Decision 17; spec §5.11,
§12.1; generalized from contracts/credits/legacy/tests/perf_bounds.py).

    perf_bounds.py --contract NAME --node NODE --jar official=OFFICIAL.jar --jar community=COMMUNITY.jar \
        --jdk JDK [--reps 20] [--xint] [--small] --json OUT [--trace-dir DIR] [--work DIR] [--sequential]

Deploys NAME (CsUsdcToken, ..., CsUsdcProbe) from the bytes tools/build.py makes, through
harness/contract.deploy_contract (the official 1518 constants race is retried there), on every jar
given, and drives it in lockstep: every step goes to every executor and its trace steps
(executor_harness.comparable: answer, error, state hash, emitted transfers) must be identical, or the
run stops (the deploy-time token standard is the one field left out, F16). The builder
tests/bounds/<contract>.py (CsUsdcToken -> token.py; see tests/bounds/__init__.py) fills every
bounded structure to its bound (build_max) and names the calls to time with their exact outcomes
(calls). Each call runs --reps times per jar after two warm-up calls, every repetition from the same
state bytes. --xint also runs the 5 heaviest calls once on the last jar under -Xint: information
only, a failure there is a note, never a gate.

Exit 1 when a call takes more than 1,000 ms on any jar, the serialized state exceeds 1,638,400 B, the
state at the bounds exceeds the builder's state_target (missing or zero is an error too), the builder
names no call, any trace step differs between the jars, or a call does not take its path (its answer or
refusal message is not exactly the expected one, or a build step fails). The measured state is printed against the
builder's synthetic size (state_target, from the contract's StateBudgetTest). Writes OUT, OUT's .md
beside it and, with --trace-dir, DIR/<jar name>/perf_bounds.jsonl per jar for compare_traces.py.

--all (instead of --contract; Task 36) deploys every non-test contract of manifest.json that has a builder
(ten) on ONE executor per jar started with -Xmx768m (--xmx), builds all their maximum states (the sum is
about 3.5-4 MB serialized, spec §13.2 item 20), then times the calls interleaved across the contracts (call
i of every contract, then call i+1, ...), so the executor keeps all ten in its heap. The same exit conditions
apply per contract, plus an out-of-memory error in the executor log. The report adds the heap (the GC log of
each executor and the peak resident set) and the slowest call at 43 and at 64 signatures.

--small scales the builder's sizes down: a local smoke run on one jar (minutes); the gate is meaningful
only at full scale, on CI (the bounds job).
"""
import argparse
import importlib
import json
import os
import re
import statistics
import sys
import time
import traceback
from concurrent.futures import ThreadPoolExecutor

HERE = os.path.dirname(os.path.abspath(__file__))
LIMIT_MS = 1000.0                   # every call < 1 s at the bounds on both executors (§5.11, §12.1)
STATE_LIMIT = 1_638_400             # D24/D25: 2 MB less 20 % (BudgetSupport.GATE)
WARMUP = 2
XINT_CALLS = 5


class ParityError(Exception):
    pass


class PathError(Exception):
    """A build step that did not take its path (a failed call the builder needed)."""


def builder_name(contract):
    """CsUsdcToken -> token: the module tests/bounds/<name>.py."""
    return (contract[len("CsUsdc"):] if contract.startswith("CsUsdc") else contract).lower()


class Side:
    """One executor jar: its process, recorder and contract."""

    def __init__(self, h, name, jar, jdk, work, java_opts=()):
        self.h = h
        self.name = name
        self.jar = jar
        self.ex = h.Executor(jar, jdk, os.path.join(work, name, "executor"), java_opts=java_opts)
        self.rec = h.Recorder()
        self.rec.scenario = "perf_bounds"
        self.c = None               # executor_harness.Contract
        self.mark = 0               # trace steps already compared

    def view(self):
        """The same executor with its own recorder, mark and contract: one contract of an --all run."""
        v = Side.__new__(Side)
        v.h, v.name, v.jar, v.ex = self.h, self.name, self.jar, self.ex
        v.rec = self.h.Recorder()
        v.rec.scenario = "perf_bounds"
        v.c, v.mark = None, 0
        return v

    @property
    def kind(self):
        """The executor kind for deploy_contract's race retry (official 1518 only)."""
        return self.name if self.name in ("official", "community") else None


class Pair:
    """The contract on every side, driven in lockstep: each step's new trace lines compared at once."""

    def __init__(self, h, sides, parallel=True):
        self.h = h
        self.sides = sides
        self.pool = ThreadPoolExecutor(len(sides)) if parallel and len(sides) > 1 else None
        self.steps = 0
        self.max_state = 0

    def run(self, fn):
        if self.pool:
            return list(self.pool.map(fn, self.sides))
        return [fn(s) for s in self.sides]

    def check(self, label):
        """Every side's trace lines since the last check must be identical (a deploy retried for the
        race has had its failed step removed by deploy_contract)."""
        lines = []
        for s in self.sides:
            new = [x for x in map(self.h.comparable, s.rec.steps[s.mark:]) if x is not None]
            s.mark = len(s.rec.steps)
            lines.append(new)
        self.steps += len(lines[0])
        for s, x in zip(self.sides[1:], lines[1:]):
            if x != lines[0]:
                raise ParityError(f"{label}: {self.sides[0].name}: {str(lines[0])[:600]} | {s.name}: {str(x)[:600]}")

    def states(self):
        return [s.c.state for s in self.sides]

    def set_state(self, states):
        for s, st in zip(self.sides, states):
            s.c.state = st

    def call(self, who, method, *args):
        rs = self.run(lambda s: s.c.call(who, method, *args))
        self.check(method)
        if rs[0]["ok"]:
            self.max_state = max(self.max_state, len(self.sides[0].c.state))
        return rs[0]

    def get(self, method, *args):
        rs = self.run(lambda s: s.c.get(method, *args))
        self.check("get " + method)
        return rs[0]


class Env:
    """What a builder sees (tests/bounds/__init__.py): the scale, the clock, keys and Variants, and
    lockstep calls on every jar."""

    def __init__(self, run):
        self._run = run
        cm = run.cm
        self.small = run.a.small
        self.contract = run.a.contract
        self.clock = run.clock
        self.h = run.h
        self.cm = cm
        self.key = cm.key
        self.L, self.I, self.S, self.D, self.B = cm.L, cm.I, cm.S, cm.D, cm.B

    @property
    def address(self):
        return self._run.cm.b58(self._run.sides[0].c.address)

    def call(self, who, method, *args) -> dict:
        return self._run.pair.call(who, method, *args)

    def ok(self, who, method, *args):
        r = self.call(who, method, *args)
        if not r["ok"]:
            raise PathError(f"build: {method} failed: {self._run.cm.error_message(r['error'])[:300]}")
        return r["ret"]

    def get(self, method, *args):
        r = self._run.pair.get(method, *args)
        if not r["ok"]:
            raise PathError(f"build: getter {method} failed: {r['error'][:300]}")
        return r["ret"]

    def save(self, label):
        self._run.save(label)


def state_target(builder) -> int:
    """The builder's synthetic size; a missing or non-positive one is an error (nothing to compare)."""
    t = getattr(builder, "state_target", None)
    if not isinstance(t, int) or isinstance(t, bool) or t <= 0:
        raise PathError(f"builder {builder.__name__}: state_target must be a positive int, not {t!r}")
    return t


def outcome_text(cm, r):
    return ("ok: " + str(r.get("ret"))) if r.get("ok") else ("error: " + cm.error_message(r.get("error")))


def expected_text(expect):
    from bounds import Answer, Refused
    if isinstance(expect, Answer):
        return "ok: " + str(expect.value)
    if isinstance(expect, Refused):
        return "error: " + expect.message
    raise ValueError(f"expect must be Answer or Refused, not {expect!r}")


class Run:
    def __init__(self, h, cm, builder, sides, result, args):
        self.h, self.cm, self.b, self.sides, self.r, self.a = h, cm, builder, sides, result, args
        self.clock = cm.Clock()
        self.clock.set(cm.DEFAULT_TIME_MS)
        self.pair = Pair(h, sides, parallel=not args.sequential)
        self.snap = {}              # state label -> (states per side, clock)
        self.timed = []             # (call, entry)
        self.env = Env(self)

    def log(self, msg):
        print(f"[{time.strftime('%H:%M:%S')}] {msg}", flush=True)

    def save(self, label):
        self.snap[label] = (self.pair.states(), self.clock.now)
        self.r["state"][label] = len(self.sides[0].c.state)

    def build(self):
        consts = getattr(self.b, "consts", None)
        for s in self.sides:
            c = self.cm.deploy_contract(s.ex, s.rec, self.a.contract, consts, s.kind)
            s.c = c.contract
        self.pair.check("deploy")
        self.save("deployed")
        t0 = time.time()
        self.b.build_max(self.env)
        self.save("max")
        self.r["buildSeconds"] = round(time.time() - t0, 1)
        self.log(f"built: state {self.r['state']['max']:,} B in {self.r['buildSeconds']} s, "
                 f"{self.pair.steps:,} trace steps")

    def measure(self):
        calls = list(self.b.calls(self.env))
        if not calls:
            self.r["failures"].append("no call to time: the builder's calls() is empty")
        for call in calls:
            self.time_call(call)
        st = self.r["state"]
        st["largest"] = max([v for v in st.values()] + [self.pair.max_state])
        st["target"] = state_target(self.b)
        if st["largest"] > STATE_LIMIT:
            self.r["failures"].append(f"state {st['largest']:,} B > {STATE_LIMIT:,} B")
        if st.get("max", 0) > st["target"]:
            self.r["failures"].append(f"state at the bounds {st['max']:,} B > the synthetic {st['target']:,} B "
                                      f"(state_target: the StateBudgetTest misses a structure)")
        self.r["steps"] = self.pair.steps

    def time_call(self, call):
        cm = self.cm
        want = expected_text(call.expect)
        if call.state not in self.snap:
            self.r["failures"].append(f"{call.label}: no saved state {call.state!r}")
            return
        states, now = self.snap[call.state]
        ms = {s.name: [] for s in self.sides}
        outcome = None
        for rep in range(WARMUP + self.a.reps):
            def one(s):
                s.c.state = states[self.sides.index(s)]
                t0 = time.perf_counter()
                r = s.c.get(call.method, *call.args) if call.who is None else s.c.call(call.who, call.method, *call.args)
                return r, (time.perf_counter() - t0) * 1000
            self.clock.set(now)
            rs = [one(s) for s in self.sides]         # sequential: the timings do not share the CPU
            for s, (r, t) in zip(self.sides, rs):
                if rep >= WARMUP:
                    ms[s.name].append(t)
                if call.who is not None and r.get("ok"):
                    self.pair.max_state = max(self.pair.max_state, len(s.c.state))
            outcome = rs[0][0]
            self.pair.check(call.label)
        self.pair.set_state(states)
        self.clock.set(now)
        got = outcome_text(cm, outcome)
        entry = {"name": call.label, "method": call.method, "state": call.state, "result": got[:120],
                 "ms": {n: {"median": round(statistics.median(v), 2), "max": round(max(v), 2),
                            "min": round(min(v), 2)} for n, v in ms.items()}}
        if got != want:
            self.r["failures"].append(f"{call.label} ({call.state}): got {got[:200]!r}, expected {want[:200]!r}")
        for n, v in ms.items():
            if max(v) > LIMIT_MS:
                self.r["failures"].append(f"{call.label} ({call.state}) on {n}: max {max(v):.0f} ms > {LIMIT_MS:.0f} ms")
        self.r["calls"].append(entry)
        self.timed.append((call, entry))
        self.log(f"timed {call.label} [{call.state}]: " + ", ".join(
            f"{n} median {entry['ms'][n]['median']} max {entry['ms'][n]['max']}" for n in ms) + f" -> {got[:60]}")

    def xint(self, jdk, work):
        """The heaviest calls (median on the last jar) once each under -Xint: notes only."""
        h = self.h
        last = self.sides[-1]
        ranked = sorted(self.timed, key=lambda ce: -ce[1]["ms"][last.name]["median"])[:XINT_CALLS]
        side = Side(h, last.name + "-xint", last.jar, jdk, work, java_opts=("-Xint",))
        try:
            side.ex.start()
            for call, entry in ranked:
                try:
                    c = h.Contract(side.ex, self.a.contract, "", self.cm.key("deployer"), side.rec)
                    c.bco = last.c.bco
                    states, now = self.snap[call.state]
                    c.state = states[-1]
                    self.clock.set(now)
                    t0 = time.perf_counter()
                    r = c.get(call.method, *call.args) if call.who is None else c.call(call.who, call.method, *call.args)
                    t = (time.perf_counter() - t0) * 1000
                    got = outcome_text(self.cm, r)
                    note = "" if got == expected_text(call.expect) else f"got {got[:120]}"
                    self.r["xint"].append({"name": call.label, "state": call.state, "ms": round(t, 1),
                                           "ok": not note, "jar": last.name, "note": note})
                    self.log(f"-Xint {call.label}: {t:.0f} ms {note}")
                except Exception as e:                      # noqa: BLE001 - a note, never a gate
                    self.r["xint"].append({"name": call.label, "state": call.state, "ms": None, "ok": False,
                                           "jar": last.name, "note": f"{type(e).__name__}: {e}"[:200]})
        except Exception as e:                              # noqa: BLE001 - the -Xint executor itself
            self.r["xint"].append({"name": "-Xint executor", "state": "", "ms": None, "ok": False,
                                   "jar": last.name, "note": f"{type(e).__name__}: {e}"[:200]})
        finally:
            side.ex.stop()


GC_LINE = re.compile(r"Pause .*?(\d+)M->(\d+)M\((\d+)M\)")


def gc_summary(path):
    """Peak heap from a -Xlog:gc file: the largest occupancy before a pause, the largest after one (the
    live set), the committed heap, and the number of pauses."""
    before = after = committed = n = 0
    try:
        for line in open(path, errors="replace"):
            m = GC_LINE.search(line)
            if m:
                n += 1
                before, after, committed = max(before, int(m[1])), max(after, int(m[2])), max(committed, int(m[3]))
    except OSError:
        pass
    return {"peakBeforeGcMB": before, "peakLiveMB": after, "committedMB": committed, "pauses": n}


def rss_hwm_mb(side):
    """The executor process's peak resident set (VmHWM) in MB, 0 when unknown."""
    try:
        for line in open(f"/proc/{side.ex.proc.pid}/status"):
            if line.startswith("VmHWM:"):
                return round(int(line.split()[1]) / 1024)
    except (OSError, AttributeError, ValueError):
        pass
    return 0


def slowest(r, sigs):
    """The slowest call whose label names `sigs signatures`: (max ms over the jars, label, contract)."""
    best = (0.0, "", "")
    for c in r["calls"]:
        if re.search(rf"\b{sigs} signatures\b", c["name"]):
            ms = max(v["max"] for v in c["ms"].values())
            if ms > best[0]:
                best = (ms, c["name"], c.get("contract", ""))
    return best


def measure_all(runs, result):
    """Times the calls interleaved across the contracts: call i of each, then call i+1."""
    # the block time is one global of the harness (Clock): each contract's calls() sees the clock its own
    # build ended at, as in a single-contract run, and every timed call sets its saved state's clock
    lists = {}
    for r in runs:
        r.clock.set(r.snap["max"][1])
        lists[r.a.contract] = list(r.b.calls(r.env))
    for r in runs:
        if not lists[r.a.contract]:
            result["failures"].append(f"{r.a.contract}: no call to time: the builder's calls() is empty")
    n = max((len(v) for v in lists.values()), default=0)
    for i in range(n):
        for r in runs:
            calls = lists[r.a.contract]
            if i < len(calls):
                before = len(r.r["calls"])
                r.time_call(calls[i])
                for e in r.r["calls"][before:]:
                    e["contract"] = r.a.contract
    for r in runs:
        st = r.r["state"]
        st["largest"] = max([v for v in st.values()] + [r.pair.max_state])
        st["target"] = state_target(r.b)
        if st["largest"] > STATE_LIMIT:
            r.r["failures"].append(f"state {st['largest']:,} B > {STATE_LIMIT:,} B")
        if st.get("max", 0) > st["target"]:
            r.r["failures"].append(f"state at the bounds {st['max']:,} B > the synthetic {st['target']:,} B")
        r.r["steps"] = r.pair.steps


def markdown_all(r):
    names = list(r["jars"])
    out = [f"# All {len(r['contracts'])} contracts at their bounds on one executor heap ({r['scale']} scale, "
           f"-Xmx{r['xmx']})\n"]
    out.append(f"Serialized total at the bounds: **{r['stateTotal']:,} B** over {len(r['contracts'])} contracts. "
               f"Build {r.get('buildSeconds', 0)} s, wall {r.get('wallSeconds', 0)} s.\n")
    out.append("| executor | peak heap before GC (MB) | peak live after GC (MB) | committed (MB) | GC pauses | peak RSS (MB) |")
    out.append("|---|---:|---:|---:|---:|---:|")
    for n, g in r["heap"].items():
        out.append(f"| {n} | {g['peakBeforeGcMB']} | {g['peakLiveMB']} | {g['committedMB']} | {g['pauses']} | {g['rssPeakMB']} |")
    out.append("\nSlowest certificate call (max ms over every rep and jar; limit 1,000):\n")
    for sigs in (43, 64):
        ms, label, c = r["slowest"][str(sigs)].values()
        out.append(f"- {sigs} signatures: {ms:.1f} ms ({c}: {label})")
    out.append("\n| contract | state at the bounds (B) | synthetic (B) | slowest call (max ms) |\n|---|---:|---:|---|")
    for c, x in r["contracts"].items():
        cs = [e for e in r["calls"] if e["contract"] == c]
        top = max(cs, key=lambda e: max(v["max"] for v in e["ms"].values()), default=None)
        out.append(f"| {c} | {x['state'].get('max', 0):,} | {x['state'].get('target', 0):,} | "
                   + (f"{max(v['max'] for v in top['ms'].values()):.1f} ({top['name'][:50]})" if top else "") + " |")
    out.append("\n| contract | call | state | result | " + " | ".join(f"{n} median ms | {n} max ms" for n in names) + " |")
    out.append("|---|---|---|---|" + "---:|---:|" * len(names))
    for c in r["calls"]:
        out.append(f"| {c['contract']} | {c['name']} | {c['state']} | {c['result'][:50].replace('|', '/')} | "
                   + " | ".join(f"{fmt(c['ms'].get(n, {}).get('median'))} | {fmt(c['ms'].get(n, {}).get('max'))}"
                                for n in names) + " |")
    if r["failures"]:
        out.append("\nFailures:\n" + "\n".join("- " + f for f in r["failures"]))
    return "\n".join(out) + "\n"


def all_contracts(node_root=None):
    """The non-test contracts of manifest.json with a gen file and a builder, sorted."""
    sys.path.insert(0, os.path.join(HERE, "..", "tools"))
    import bounds_matrix as bmx
    tests = {c for c, e in bmx._contracts(bmx.CREDITS).items() if e.get("test")}
    return [c for c in bmx.measurable() if c not in tests]


def run_all(h, cm, a, jars, work, out_json):
    contracts = all_contracts()
    xmx = a.xmx
    result = {"contract": "all", "scale": "small" if a.small else "full", "jars": dict(jars), "xmx": xmx,
              "reps": a.reps, "limitMs": LIMIT_MS, "stateLimit": STATE_LIMIT, "failures": [], "calls": [],
              "contracts": {}, "heap": {}, "state": {}}
    base = [Side(h, n, p, a.jdk, work, java_opts=(f"-Xmx{xmx}", f"-Xlog:gc:file={os.path.join(work, n, 'executor', 'gc.log')}"))
            for n, p in jars]
    for s in base:
        os.makedirs(os.path.join(work, s.name, "executor"), exist_ok=True)
    runs = []
    t_start = time.time()
    try:
        for s in base:
            s.ex.start()
        t0 = time.time()
        for name in contracts:
            builder = importlib.import_module("bounds." + builder_name(name))
            state_target(builder)
            res = {"contract": name, "failures": [], "calls": [], "xint": [], "state": {}}
            ca = argparse.Namespace(**{**vars(a), "contract": name})
            run = Run(h, cm, builder, [s.view() for s in base], res, ca)
            runs.append(run)
            run.log(f"building {name}")
            run.build()
            result["contracts"][name] = res
        result["buildSeconds"] = round(time.time() - t0, 1)
        result["stateTotal"] = sum(r.r["state"]["max"] for r in runs)
        run_log = runs[0].log
        run_log(f"all built: serialized total {result['stateTotal']:,} B; timing interleaved")
        measure_all(runs, result)
        for r in runs:
            result["calls"].extend(r.r["calls"])
            result["failures"].extend(f"{r.a.contract}: {f}" for f in r.r["failures"])
        for s in base:
            result["heap"][s.name] = {**gc_summary(os.path.join(work, s.name, "executor", "gc.log")),
                                      "rssPeakMB": rss_hwm_mb(s)}
    except ParityError as e:
        result["failures"].append("parity: " + str(e))
        print("PARITY FAILURE: " + str(e), flush=True)
    except PathError as e:
        result["failures"].append("path: " + str(e))
        print("PATH FAILURE: " + str(e), flush=True)
    except Exception as e:                                          # noqa: BLE001 - reported, exit 1
        result["failures"].append("error: " + "".join(traceback.format_exception_only(type(e), e)).strip())
        traceback.print_exc()
    finally:
        for s in base:
            s.ex.stop()
        for s in base:
            try:
                log = open(os.path.join(work, s.name, "executor", "executor.log"), errors="replace").read()
            except OSError:
                log = ""
            if "OutOfMemoryError" in log:
                result["failures"].append(f"{s.name}: OutOfMemoryError in the executor log (-Xmx{xmx})")
            if s.name not in result["heap"]:
                result["heap"][s.name] = {**gc_summary(os.path.join(work, s.name, "executor", "gc.log")), "rssPeakMB": 0}
        result["wallSeconds"] = round(time.time() - t_start, 1)
        result.setdefault("stateTotal", 0)
        result["slowest"] = {str(n): dict(zip(("ms", "call", "contract"), slowest(result, n))) for n in (43, 64)}
        if a.trace_dir:
            for i, s in enumerate(base):
                d = os.path.join(os.path.abspath(a.trace_dir), s.name)
                os.makedirs(d, exist_ok=True)
                with open(os.path.join(d, "perf_bounds.jsonl"), "w") as f:
                    for r in runs:
                        for line in map(h.comparable, r.sides[i].rec.steps):
                            if line is not None:
                                f.write(line + "\n")
        with open(out_json, "w") as f:
            json.dump(result, f, indent=1)
        md = markdown_all(result) if result["calls"] else "# all: no call measured\n\nFailures:\n" + "\n".join(
            "- " + x for x in result["failures"]) + "\n"
        with open(os.path.splitext(out_json)[0] + ".md", "w") as f:
            f.write(md)
    print(md)
    if result["failures"]:
        print("FAIL:\n  " + "\n  ".join(result["failures"]), flush=True)
        return 1
    return 0


def fmt(x):
    return "" if x is None else f"{x:.1f}"


def markdown(r):
    names = list(r["jars"])
    out = [f"# {r['contract']} at the bounds ({r['scale']} scale)\n"]
    st = r.get("state", {})
    if "largest" in st:
        out.append(f"Serialized state: at the bounds {st.get('max', 0):,} B against the synthetic {st['target']:,} B "
                   f"(StateBudgetTest; {st.get('max', 0) / max(st['target'], 1):.0%}), largest seen "
                   f"{st['largest']:,} B, limit {r['stateLimit']:,} B. Build {r.get('buildSeconds', 0)} s, wall "
                   f"{r.get('wallSeconds', 0)} s, {r.get('steps', 0):,} trace steps compared per jar.\n")
    out.append("| call | state | result | " + " | ".join(f"{n} median ms | {n} max ms" for n in names) + " |")
    out.append("|---|---|---|" + "---:|---:|" * len(names))
    for c in r["calls"]:
        out.append(f"| {c['name']} | {c['state']} | {c['result'][:60].replace('|', '/')} | "
                   + " | ".join(f"{fmt(c['ms'].get(n, {}).get('median'))} | {fmt(c['ms'].get(n, {}).get('max'))}"
                                for n in names) + " |")
    if r["xint"]:
        out.append("\n-Xint, one call each (information only):\n\n| call | state | ok | ms | note |\n|---|---|---|---:|---|")
        for x in r["xint"]:
            out.append(f"| {x['name']} | {x['state']} | {'yes' if x['ok'] else 'no'} | {fmt(x['ms'])} | "
                       f"{x.get('note', '').replace('|', '/')} |")
    if r["failures"]:
        out.append("\nFailures:\n" + "\n".join("- " + f for f in r["failures"]))
    return "\n".join(out) + "\n"


def run_all_main(h, cm, a):
    jars = []
    for i, j in enumerate(a.jar):
        name, sep, path = j.partition("=")
        if not sep:
            name, path = (["official", "community"][i] if len(a.jar) == 2 else f"jar{i}"), j
        jars.append((name, os.path.abspath(path)))
    out_json = os.path.abspath(a.json)
    os.makedirs(os.path.dirname(out_json), exist_ok=True)
    work = os.path.abspath(a.work or os.path.join(os.path.dirname(out_json), "perf-run"))
    return run_all(h, cm, a, jars, work, out_json)


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--contract", help="CsUsdcToken, ..., CsUsdcProbe: builder tests/bounds/<name>.py")
    ap.add_argument("--all", action="store_true", help="every non-test contract on one executor heap (Task 36)")
    ap.add_argument("--xmx", default="768m", help="the executor's -Xmx with --all (the executor default is 512m)")
    ap.add_argument("--node", required=True, help="CreditsCommunity/node checkout (ci/contracts, thrift IDL)")
    ap.add_argument("--jar", action="append", required=True,
                    help="name=contract-executor.jar (official, community); give it once per jar")
    ap.add_argument("--jdk", required=True, help="JDK 11 directory the executors run on")
    ap.add_argument("--json", default="bounds.json", help="results file (its .md is written beside it)")
    ap.add_argument("--trace-dir", default=None, help="one trace file per jar (<dir>/<name>/perf_bounds.jsonl)")
    ap.add_argument("--work", default=None, help="executor work directory (default: beside --json)")
    ap.add_argument("--reps", type=int, default=20)
    ap.add_argument("--xint", action="store_true", help="also run the 5 heaviest calls once with -Xint on the last jar")
    ap.add_argument("--small", action="store_true", help="scaled-down smoke run (local)")
    ap.add_argument("--sequential", action="store_true", help="build on the jars one after the other")
    a = ap.parse_args(argv)
    if bool(a.all) == bool(a.contract):
        ap.error("give --contract NAME or --all")

    node = os.path.abspath(a.node)
    os.environ.setdefault("CREDITS_NODE", node)        # tools/deploy_tx.py: the Thrift IDL
    sys.path.insert(0, os.path.join(node, "ci", "contracts"))
    sys.path.insert(0, os.path.join(HERE, "harness"))
    sys.path.insert(0, HERE)
    import executor_harness as h

    # The node-API stub (executor_harness.NodeStub) is served by thriftpy2's make_server, which closes a
    # client connection idle for 3 s (client_timeout=3000). The executor keeps pooled connections to the
    # node API; after the long, uneven pauses of a bounds run the official 1518 reused one the stub had
    # closed and answered a call with TTransportException (legacy run 48539409159), an artefact of the
    # stub, not of the contract. The node does not cut executor connections that way: no idle timeout here.
    make_server = h.make_server
    h.make_server = lambda *args, **kw: make_server(*args, **{**kw, "client_timeout": None})

    import contract as cm
    if a.all:
        return run_all_main(h, cm, a)
    builder = importlib.import_module("bounds." + builder_name(a.contract))
    try:
        state_target(builder)
    except PathError as e:
        print("FAIL: " + str(e), flush=True)
        return 1

    jars = []
    for i, j in enumerate(a.jar):
        name, sep, path = j.partition("=")
        if not sep:
            name, path = (["official", "community"][i] if len(a.jar) == 2 else f"jar{i}"), j
        jars.append((name, os.path.abspath(path)))
    out_json = os.path.abspath(a.json)
    os.makedirs(os.path.dirname(out_json), exist_ok=True)
    work = os.path.abspath(a.work or os.path.join(os.path.dirname(out_json), "perf-run"))
    result = {"contract": a.contract, "scale": "small" if a.small else "full", "jars": dict(jars),
              "reps": a.reps, "limitMs": LIMIT_MS, "stateLimit": STATE_LIMIT, "failures": [], "calls": [],
              "xint": [], "state": {}}
    sides = [Side(h, n, p, a.jdk, work) for n, p in jars]
    t_start = time.time()
    try:
        for s in sides:
            s.ex.start()
        run = Run(h, cm, builder, sides, result, a)
        run.build()
        run.measure()
        if a.xint:
            run.xint(a.jdk, work)
    except ParityError as e:
        result["failures"].append("parity: " + str(e))
        print("PARITY FAILURE: " + str(e), flush=True)
    except PathError as e:
        result["failures"].append("path: " + str(e))
        print("PATH FAILURE: " + str(e), flush=True)
    except Exception as e:                                          # noqa: BLE001 - reported, exit 1
        result["failures"].append("error: " + "".join(traceback.format_exception_only(type(e), e)).strip())
        traceback.print_exc()
    finally:
        for s in sides:
            s.ex.stop()
        result["wallSeconds"] = round(time.time() - t_start, 1)
        if a.trace_dir:
            for s in sides:
                d = os.path.join(os.path.abspath(a.trace_dir), s.name)
                os.makedirs(d, exist_ok=True)
                with open(os.path.join(d, "perf_bounds.jsonl"), "w") as f:
                    for line in map(h.comparable, s.rec.steps):
                        if line is not None:
                            f.write(line + "\n")
        with open(out_json, "w") as f:
            json.dump(result, f, indent=1)
        with open(os.path.splitext(out_json)[0] + ".md", "w") as f:
            f.write(markdown(result))
    print(markdown(result))
    st = result["state"]
    if "max" in st:
        print(f"state at the bounds: measured {st['max']:,} B against the synthetic {builder.state_target:,} B", flush=True)
    if result["failures"]:
        print("FAIL:\n  " + "\n  ".join(result["failures"]), flush=True)
        return 1
    return 0


def leave(code):
    """Ends the process with code. After an executor that exited at its start a thread of the harness still waits, and
    sys.exit would wait for it (run 51763758427 stood 2 hours after its FAIL)."""
    sys.stdout.flush()
    sys.stderr.flush()
    os._exit(code)


if __name__ == "__main__":
    try:
        rc = main()
    except SystemExit:
        raise
    except BaseException:                                           # noqa: BLE001 - printed, exit 1
        traceback.print_exc()
        rc = 1
    leave(rc)
