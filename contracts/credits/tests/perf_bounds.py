#!/usr/bin/env python3
"""Performance at the bounds and the parity gate (Task 19; §5.1, §5.11, §12.1).

    perf_bounds.py --node NODE --jar official=OFFICIAL.jar --jar community=COMMUNITY.jar --jdk JDK \
        --json bounds.json [--trace-dir DIR] [--reps 20] [--xint] [--small]

Builds the maximum state of CsUsdcBridge through public calls, on every jar given, in lockstep: each
call goes to every executor and its trace step (executor_harness.comparable: answer, error, state
hash, emitted transfers) must be identical, or the run stops (the deploy-time token standard is the
one field left out, F16). It then times every state-changing method and every getter at that state
(and at a few states derived from it, for methods that need another lifecycle state), --reps times
per jar after two warm-up calls, every repetition starting from the same state bytes. --xint also
runs the 5 heaviest calls once on the last jar under -Xint (information only, not a gate).

Exit 1 when a call takes more than LIMIT_MS on any jar, the serialized state exceeds STATE_LIMIT
bytes, any trace step differs between the jars, or a call that must succeed fails (the measurement
would not be the intended path). Writes bounds.json, bounds.md and one trace file per jar.

--small scales the filled sizes down (a local smoke run of the script, minutes on one jar); the
gate is meaningful only at full scale, on CI. See README "Performance at the bounds".
"""
import argparse
import json
import math
import os
import statistics
import sys
import time
import traceback
from concurrent.futures import ThreadPoolExecutor
from decimal import Decimal

HERE = os.path.dirname(os.path.abspath(__file__))
LIMIT_MS = 1000.0                   # every call < 1 s at the bounds on both executors (§12.1)
STATE_LIMIT = 1_638_400             # D24: 2 MB budget, design budget 1,600 KB (StateBudgetTest)
WARMUP = 2
WB = 2                              # WITHDRAWAL_BUCKET of the variant (see bucket plan below)
ROOT_FOLD = 1024                    # CsUsdcBridge.ROOT_FOLD

# Filled sizes. None = the contract's bound (getBounds). See README for the derivation.
SCALES = {
    "full": dict(founders=8, admitted=47, doomed=2, final_applied=7, holders=None, side_orders=1000,
                 closed_bids=100, claims=None, allowances=None, returns=None, deposits=None, voters=None,
                 trusted=None, rotations=14, recent_mints=256, pending_mints=256, folds=3, roots=1023,
                 payees=16, early_proposals=17, open_proposals=31, negative_voters=16, freed_claims=120),
    "small": dict(founders=8, admitted=8, doomed=2, final_applied=7, holders=700, side_orders=60,
                  closed_bids=10, claims=150, allowances=40, returns=40, deposits=12, voters=130, trusted=300,
                  rotations=2, recent_mints=16, pending_mints=16, folds=0, roots=63, payees=16,
                  early_proposals=17, open_proposals=31, negative_voters=8, freed_claims=30),
}

DAY = 86_400_000
HOUR = 3_600_000
DIGEST = "0x" + "ab" * 32
EVM_TO = "0x" + "b0" * 20
ASK_PRICE = "0.000002"              # the band at the link price 0.000001 is [0.000001, 0.000002]
BID_PRICE = "0.000001"
ASK_CS = "10000"                    # 0.02 csUSDC each: 50 fills inside a 20-csUSDC conversion budget
BID_USDC = "0.100000"               # buys 100,000 CS at 0.000001


class ParityError(Exception):
    pass


class Side:
    """One executor jar: its process, recorder and contract."""

    def __init__(self, h, name, jar, jdk, work, java_opts=()):
        self.h = h
        self.name = name
        self.jar = jar
        self.ex = h.Executor(jar, jdk, os.path.join(work, name, "executor"), java_opts=java_opts)
        self.rec = h.Recorder()
        self.rec.scenario = "perf_bounds"
        self.c = None


class Pair:
    """A contract on every side, driven in lockstep: what bridge.Bridge expects of a contract
    (call, get, state, address), every step compared between the sides at once."""

    def __init__(self, h, sides, parallel=True):
        self.h = h
        self.sides = sides
        self.pool = ThreadPoolExecutor(len(sides)) if parallel and len(sides) > 1 else None
        self.steps = 0
        self.max_state = 0

    @property
    def address(self):
        return self.sides[0].c.address

    @property
    def state(self):
        return self.sides[0].c.state

    def set_state(self, states):
        for s, st in zip(self.sides, states):
            s.c.state = st

    def states(self):
        return [s.c.state for s in self.sides]

    def _run(self, fn):
        if self.pool:
            return list(self.pool.map(fn, self.sides))
        return [fn(s) for s in self.sides]

    def check(self, label):
        self.steps += 1
        if len(self.sides) < 2:
            return
        lines = [self.h.comparable(s.rec.steps[-1]) for s in self.sides]
        if any(x != lines[0] for x in lines[1:]):
            raise ParityError(f"{label}: " + " | ".join(f"{s.name}: {x[:600]}" for s, x in zip(self.sides, lines)))

    def call(self, who, method, *params):
        rs = self._run(lambda s: s.c.call(who, method, *params))
        self.check(method)
        self.max_state = max(self.max_state, len(self.state))
        return rs[0]

    def get(self, method, *params, state=None):
        rs = self._run(lambda s: s.c.get(method, *params, state=state))
        self.check("get " + method)
        return rs[0]


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--node", required=True, help="CreditsCommunity/node checkout (ci/contracts, thrift IDL)")
    ap.add_argument("--jar", action="append", required=True,
                    help="[name=]contract-executor.jar; give it twice (official first, community second)")
    ap.add_argument("--jdk", required=True, help="JDK 11 directory the executors run on")
    ap.add_argument("--json", default="bounds.json", help="results file (bounds.md is written beside it)")
    ap.add_argument("--trace-dir", default=None, help="one trace file per jar (<dir>/<name>/perf_bounds.jsonl)")
    ap.add_argument("--work", default=None, help="executor work directory (default: beside --json)")
    ap.add_argument("--reps", type=int, default=20)
    ap.add_argument("--xint", action="store_true", help="also run the 5 heaviest calls once with -Xint on the last jar")
    ap.add_argument("--small", action="store_true", help="scaled-down smoke run (local)")
    ap.add_argument("--sequential", action="store_true", help="build on the jars one after the other, not in parallel")
    a = ap.parse_args(argv)

    node = os.path.abspath(a.node)
    sys.path.insert(0, os.path.join(node, "ci", "contracts"))
    sys.path.insert(0, os.path.join(HERE, "harness"))
    sys.path.insert(0, HERE)
    import executor_harness as h
    import bridge as bm

    # The node-API stub (executor_harness.NodeStub) is served by thriftpy2's make_server, which closes a
    # client connection idle for 3 s (client_timeout=3000). The executor keeps pooled connections to the
    # node API; after the long, uneven pauses of this run the official 1518 reused one the stub had closed
    # and answered a call with TTransportException (run 48539409159), an artefact of the stub, not of the
    # contract. The node does not cut executor connections that way: the stub keeps them open here.
    make_server = h.make_server
    h.make_server = lambda *args, **kw: make_server(*args, **{**kw, "client_timeout": None})

    jars = []
    for i, j in enumerate(a.jar):
        name, sep, path = j.partition("=")
        if not sep:
            name, path = (["official", "community"][i] if len(a.jar) == 2 else f"jar{i}"), j
        jars.append((name, os.path.abspath(path)))
    out_json = os.path.abspath(a.json)
    work = os.path.abspath(a.work or os.path.join(os.path.dirname(out_json), "perf-run"))
    scale = SCALES["small" if a.small else "full"]
    result = {"scale": "small" if a.small else "full", "jars": {n: p for n, p in jars}, "reps": a.reps,
              "limitMs": LIMIT_MS, "stateLimit": STATE_LIMIT, "failures": [], "calls": [], "xint": [],
              "constants": {"WITHDRAWAL_BUCKET": WB}, "phases": []}
    sides = [Side(h, n, p, a.jdk, work) for n, p in jars]
    for s in sides:
        s.ex.start()
    t_start = time.time()
    status = 1
    try:
        run = Run(h, bm, sides, scale, result, a)
        run.build()
        run.measure()
        if a.xint:
            run.xint(a.jdk, work)
        status = 0 if not result["failures"] else 1
    except ParityError as e:
        result["failures"].append("parity: " + str(e))
        print("PARITY FAILURE: " + str(e), flush=True)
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
    if result["failures"]:
        print("FAIL:\n  " + "\n  ".join(result["failures"]), flush=True)
        status = 1
    return status


def fmt(x):
    return "" if x is None else f"{x:.1f}"


def markdown(r):
    names = list(r["jars"])
    out = [f"# CsUsdcBridge at the bounds ({r['scale']} scale)\n"]
    st = r.get("state", {})
    if st:
        out.append(f"Serialized state: base {st.get('base', 0):,} B, largest seen {st.get('max', 0):,} B "
                   f"(limit {r['stateLimit']:,} B). Wall time {r.get('wallSeconds', 0)} s, "
                   f"{r.get('steps', 0):,} trace steps per jar.\n")
    if r.get("bounds"):
        out.append("| bound | size | bound |\n|---|---:|---:|")
        for k, v in r["bounds"].items():
            out.append(f"| {k} | {v['size']:,} | {v['bound']:,} |")
        out.append("")
    hdr = "| call | state | result | " + " | ".join(f"{n} median ms | {n} max ms" for n in names) + " |"
    out.append(hdr)
    out.append("|---|---|---|" + "---:|---:|" * len(names))
    for c in r["calls"]:
        res = c.get("result", "") + (f"; {c['check']}" if c.get("check") else "")
        out.append(f"| {c['name']} | {c['state']} | {res} | "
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


class Run:
    def __init__(self, h, bm, sides, scale, result, args):
        self.h, self.bm, self.sides, self.sc, self.r, self.a = h, bm, sides, scale, result, args
        self.clock = bm.Clock()
        self.rel = {}                       # relayer id -> bm.Relayer
        self.nonce = {}                     # relayer id -> its bindNonce (python-side)
        self.specs = []                     # timed calls
        self.snap = {}                      # state label -> (states, now)
        self.D0 = (bm.DEFAULT_TIME_MS // DAY + 1) * DAY + 10 * 60_000
        self.next_holder = 0
        self.asks, self.bids, self.closed = [], [], []
        self.fill_wallets = 0

    # ---- helpers -----------------------------------------------------------------------------
    def log(self, msg):
        st = len(self.b.contract.state) if hasattr(self, "b") else 0
        print(f"[{time.strftime('%H:%M:%S')}] day {self.day():.2f} state {st:,} B steps {self.pair.steps if hasattr(self, 'pair') else 0}: {msg}",
              flush=True)

    def phase(self, name):
        now = time.time()
        if self.r["phases"]:
            self.r["phases"][-1]["seconds"] = round(now - self._phase_t, 1)
        self._phase_t = now
        self.r["phases"].append({"phase": name, "stateBytes": len(self.b.contract.state) if hasattr(self, "b") else 0})
        self.log("phase " + name)

    def day(self):
        return (self.clock.now - self.D0) / DAY

    def at(self, d, hour=0):
        self.clock.set(self.D0 + d * DAY + hour * HOUR)

    def key(self, name):
        return self.h.key("perf:" + name)

    def holder(self, i):
        return self.key(f"h{i}")

    def alloc(self, n):
        out = list(range(self.next_holder, self.next_holder + n))
        self.next_holder += n
        return out

    def ok(self, who, method, *args):
        return self.b.ok(who, method, *args)

    def bounds(self):
        return self.b.getj("getBounds")

    def size(self, k):
        return self.bounds()[k]["size"]

    def target(self, name, bound_key):
        v = self.sc[name]
        return self.bounds()[bound_key]["bound"] if v is None else v

    def relayers(self):
        return self.b.getj("getRelayers")

    def actives(self, skip=()):
        return [self.rel[r["id"]] for r in self.relayers() if r["status"] == "Active" and r["id"] not in skip]

    def open_ids(self):
        return [r["id"] for r in self.relayers() if r["status"] in ("Applied", "Active", "Inactive")]

    def thresholds(self):
        return self.b.getj("getThresholds")

    # ---- relayer actions -----------------------------------------------------------------------
    def make_relayer(self, idx, csreturn):
        rel = self.bm.make_relayers(idx + 1)[idx]
        rel.csreturn = csreturn
        return rel

    def apply(self, rel):
        rid = self.bm.apply_relayer(self.b, rel)
        self.rel[rid] = rel
        self.nonce[rid] = 1
        return rid

    def participate(self, report=None, skip=(), conditions=True):
        """Every Active relayer (but skip): this hour's digest, today's conditions (all open relayers
        111), yesterday's participation report (report: wallets, default none)."""
        bm, b = self.bm, self.b
        hour = self.clock.now // HOUR
        today = bm.day_of(self.clock.now)
        ids = self.open_ids()
        chunks = bm.participation_payloads(today - 1, report or [])
        self.last_report = list(report or [])
        for rel in self.actives(skip):
            b.ok(rel.node, "submitDigest", bm.L(hour), bm.S(DIGEST), bm.S("v1"))
            if conditions:
                r = b.call(rel.node, "attest", bm.L(today), bm.S("conditions"),
                           bm.S(bm.conditions_payload(ids, {i: "111" for i in ids}, rel.id)), bm.S("v1"))
                assert r["ok"] or bm.error_message(r["error"]).startswith("limit: one submission per relayer"), r
                for c in chunks:
                    bm.attest(b, rel, today - 1, "participation", c)

    def digests(self):
        hour = self.clock.now // HOUR
        for rel in self.actives():
            self.b.ok(rel.node, "submitDigest", self.bm.L(hour), self.bm.S(DIGEST), self.bm.S("v1"))

    def trusted_report(self):
        """Up to 128 new wallets for yesterday's report while recentTrusted has room."""
        bnd = self.bounds()["recentTrusted"]
        want = self.target("trusted", "recentTrusted")
        n = max(0, min(128, want - bnd["size"], bnd["bound"] - bnd["size"]))
        out = [self.key(f"trust{self.fill_wallets + i}") for i in range(n)]
        self.fill_wallets += n
        return out

    def vote_in(self, rid):
        bm = self.bm
        n = self.thresholds()["n"]
        need = max(1, math.ceil(n / 3))
        for rel in self.actives()[:need]:
            self.ok(rel.node, "voteApplication", bm.L(rid), bm.B(True))

    def payees_payload(self, rid):
        rel = self.rel[rid]
        ws = [self.key(f"payee:{rel.name}:{j}") for j in range(self.sc["payees"])]
        return f"{rid}|" + ",".join(f"{self.bm.b58(w)}:{1000 - j}" for j, w in enumerate(ws))

    def attest_payees(self):
        bm = self.bm
        period = self.b.getj("getEpoch")["epochIndex"]
        t = self.thresholds()["t"]
        acts = self.actives()
        for r in self.relayers():
            if r["slot"] is None or r["slot"] < 0 or r["status"] not in ("Applied", "Active", "Inactive"):
                continue
            payload = self.payees_payload(r["id"])
            for rel in acts[:t]:
                bm.attest(self.b, rel, period, "payees", payload)

    def mint(self, dep_id, to, amount, approvers, maxp="0"):
        bm = self.bm
        tx = "0x" + f"{dep_id + 1:064x}"
        last = None
        for rel in approvers:
            last = self.ok(rel.node, "approveMint", bm.L(dep_id), bm.S(bm.b58(to)), bm.D(amount), bm.D(maxp),
                           bm.S(tx), bm.S("v1"))
        return last

    def transfer(self, frm, to, amount):
        assert self.ok(frm, "transfer", self.bm.S(self.bm.b58(to)), self.bm.D(amount)) is True

    # ---- the build ------------------------------------------------------------------------------
    def build(self):
        h, bm, sc = self.h, self.bm, self.sc
        import variants
        src = variants.with_constants(bm.source(), {"WITHDRAWAL_BUCKET": f"{WB}L"})
        self.src = src
        for s in self.sides:
            c = h.Contract(s.ex, bm.CLASS_NAME, src, bm.key("deployer"), s.rec)
            assert c.compile(), "variant does not compile: " + str(s.rec.steps[-1])
            s.bco = c.bco
        self.pair = Pair(h, self.sides, parallel=not self.a.sequential)
        self.at(-1, 23)
        self.deploy_into(self.pair)
        self.b = bm.Bridge(self.pair)
        b = self.b

        # wallets: makers, claim holders (also the relayers' csReturn), the distributor
        self.dist = self.key("dist")
        side = sc["side_orders"]
        self.ask_makers = self.alloc(math.ceil(side / 20) + 10)
        self.closed_makers = self.alloc(math.ceil(sc["closed_bids"] / 20))
        self.bid_makers = self.alloc(math.ceil(side / 20))
        claims_want = sc["claims"] if sc["claims"] is not None else 1024
        self.claimers = self.alloc(claims_want + 80)
        self.spare = self.alloc(400)
        self.relayer_idx = 0

        # day 0: Bootstrap with the founders, link at 0.000001, the distributor's mint, the burns
        self.phase("bootstrap")
        self.at(0)
        founders = [self.make_relayer(i, self.holder(self.claimers[i])) for i in range(sc["founders"])]
        self.relayer_idx = sc["founders"]
        bm.bootstrap(b, self.clock, founders)
        for rel in founders:
            rid = rel.id
            self.rel[rid] = rel
            self.nonce[rid] = 1
        bm.link(b, self.clock, founders, price="0.000001")
        self.founders = founders
        acts = self.actives()
        self.mint(0, self.dist, "1000000", acts)                   # T approve, the rest late (participation)
        self.deposit_id = 1
        self.participate(report=[r.node for r in founders])

        self.phase("burns")
        burns = (sc["folds"] * ROOT_FOLD + sc["roots"]) * WB + (2 * WB - 1)
        for i in range(burns):
            self.ok(self.dist, "burnForEvm", bm.D("5"), bm.S(EVM_TO))
        bd = self.bounds()
        self.r["withdrawals"] = {"burns": burns, "records": bd["withdrawalRecords"]["size"],
                                 "roots": bd["withdrawalRoots"]["size"], "folds": bd["withdrawalFolds"]["size"]}
        assert bd["withdrawalRoots"]["size"] == sc["roots"] and bd["withdrawalFolds"]["size"] == sc["folds"], \
            self.r["withdrawals"]

        # days 0-6: admissions in batches of 8 (Applied cap), activated the next day
        self.phase("admissions")
        remaining = sc["admitted"]
        batch = []
        for d in range(0, 7):
            if d > 0:
                self.at(d)
                self.participate(report=self.trusted_report())
                for rel in batch:
                    self.vote_in(rel.id)
                    assert self.ok(rel.node, "activate", bm.L(rel.id)) == "Active", rel.name
                batch = []
            n = min(8, remaining)
            for _ in range(n):
                rel = self.make_relayer(self.relayer_idx, self.holder(self.claimers[self.relayer_idx]))
                self.relayer_idx += 1
                self.apply(rel)
                batch.append(rel)
            remaining -= n
            if remaining == 0 and not batch and not hasattr(self, "doomed"):
                self.doomed = []
                for _ in range(sc["doomed"]):
                    rel = self.make_relayer(self.relayer_idx, self.holder(self.claimers[self.relayer_idx]))
                    self.relayer_idx += 1
                    self.apply(rel)
                    self.doomed.append(rel)
                self.doomed_day = d
        assert remaining == 0 and not batch and hasattr(self, "doomed")

        # day 7 (epoch 1): rotations, early proposals, makers and claim holders, the book, payees
        self.phase("day7")
        self.at(7)
        self.participate(report=self.trusted_report())
        self.rotate_all()
        self.proposals(sc["early_proposals"], cap_lowering=0)
        self.fund_holders(self.ask_makers + self.closed_makers + self.bid_makers, "5")
        self.fund_holders(self.claimers, "2")
        self.book()
        self.fill_claims()
        self.attest_payees()
        self.at(7, 1)
        self.digests()                                              # slot of hour 1 buys from the asks

        # day 14 (epoch 2): the close of epochs 0-1 with the claim table full fills owed
        self.phase("day14")
        self.at(14)
        self.participate(report=self.trusted_report())
        self.close_all()
        self.attest_payees()
        self.at(14, 1)
        self.digests()

        # day 20: the doomed applications rejected (voteEnd), the final applicants, bond deposits
        self.phase("day20")
        self.at(self.doomed_day + 14)
        self.participate(report=self.trusted_report())
        for rel in self.doomed:
            assert self.ok(self.founders[0].node, "activate", bm.L(rel.id)) == "Rejected"
        self.final = []
        for _ in range(sc["final_applied"]):
            rel = self.make_relayer(self.relayer_idx, self.holder(self.claimers[self.relayer_idx]))
            self.relayer_idx += 1
            self.apply(rel)
            self.final.append(rel)
        dep_want = self.target("deposits", "bondDeposits") - 1     # the last one: the timed applicant's
        self.depositors = []
        i = 100                             # past the wallets used elsewhere (relayers' csReturn, takers)
        while self.size("bondDeposits") < dep_want:
            w = self.holder(self.claimers[i])
            i += 1
            # a depositor that holds a claim: its withdrawal or eviction can credit it with the table full
            if Decimal(str(b.get("getCsClaimable", bm.S(bm.b58(w))))) <= 0:
                continue
            r = b.pay(w, "10000", "bond")
            assert r["ok"], r["error"]
            self.depositors.append(w)

        # day 21 (epoch 3)
        self.phase("day21")
        self.at(self.doomed_day + 15)
        self.participate(report=self.trusted_report())
        self.attest_payees()
        self.at(self.doomed_day + 15, 1)
        self.digests()

        # day 27: voters, allowances, return addresses, the rest of the holders
        self.phase("day27")
        self.at(self.doomed_day + 21)
        self.participate(report=self.trusted_report())
        self.voters()
        self.allowances()
        self.return_addresses()
        self.fill_holders()

        # day 28 (epoch 4): the timing day
        self.phase("day28")
        self.at(self.doomed_day + 22, 2)
        self.timer_rel = self.actives()[-1]                         # keeps its conditions, report, digest for the timing
        self.participate(report=self.trusted_report(), skip=(self.timer_rel.id,))
        self.attest_payees()
        self.attest_voters(today=True)
        self.mints_final()
        self.proposals(sc["open_proposals"] - 4, cap_lowering=4)
        self.vote_cap()
        self.applications_final()
        self.top_up_asks()
        self.new_applicant = self.make_relayer(self.relayer_idx, self.holder(self.claimers[self.relayer_idx]))
        self.relayer_idx += 1
        r = b.pay(self.new_applicant.node, "100000", "bond")
        assert r["ok"], r["error"]
        self.phase("checks")
        self.r["bounds"] = self.bounds()
        self.base = (self.pair.states(), self.clock.now)
        self.r["state"] = {"base": len(self.b.contract.state)}
        self.r["steps"] = self.pair.steps
        b.accounts()
        self.log("maximum state built: " + json.dumps({k: v["size"] for k, v in self.r["bounds"].items()}))

    def deploy_into(self, pair):
        for s in pair.sides:
            br = self.bm.deploy(s.ex, s.rec, s.bco, src=self.src, executor=s.name if s.name in ("official", "community") else None)
            s.c = br.contract
        pair.check("deploy")

    def rotate_all(self):
        from eth_account import Account
        from eth_utils import keccak
        bm = self.bm
        for rel in self.actives():
            for k in range(self.sc["rotations"]):
                fresh = Account.from_key(keccak(text=f"relayer:{rel.name}:evm-signer:{k}"))
                w, s = bm.bind_sigs(rel, self.nonce[rel.id], evm_signer=fresh)
                self.ok(rel.node, "rotateSigner", bm.S(fresh.address.lower()), bm.S(w), bm.S(s))
                self.nonce[rel.id] += 1
                rel.evm_signer = fresh

    def proposals(self, n_version, cap_lowering):
        bm = self.bm
        creators = self.actives()
        made = 0
        per = {}
        start = getattr(self, "_versions", 0)
        caps = ["5000.000000|1000.000000", "4000.000000|800.000000", "3000.000000|600.000000",
                "2000.000000|400.000000"]
        kinds = [("admitVersion", None)] * n_version + [("cap", c) for c in caps[:cap_lowering]]
        ci = 0
        self.cap_ids = getattr(self, "cap_ids", [])
        for kind, cap in kinds:
            while per.get(ci, 0) >= 3:
                ci += 1
            rel = creators[ci]
            per[ci] = per.get(ci, 0) + 1
            if kind == "admitVersion":
                v = f"perf-version-{start + made:04d}-" + "x" * 80
                pid = self.ok(rel.node, "propose", bm.S("admitVersion"), bm.S(v[:80]), bm.S(""))
            else:
                pid = self.ok(rel.node, "propose", bm.S("cap"), bm.S(""), bm.S(cap))
                self.cap_ids.append(pid)
            made += 1
            self.last_proposal = pid
        self._versions = start + made
        self.proposal_creator_index = ci + 1

    def vote_cap(self):
        bm = self.bm
        pid = self.cap_ids[0]
        need = self.b.getj("getProposal", bm.L(pid))["need"]          # two thirds for a cap (D20)
        for rel in self.actives()[:need]:
            self.ok(rel.node, "vote", bm.L(pid), bm.B(True))
        p = self.b.getj("getProposal", bm.L(pid))
        assert p["status"] == "passed", p

    def fund_holders(self, idx, amount):
        for i in idx:
            self.transfer(self.dist, self.holder(i), amount)

    def book(self):
        """Closed bids first (filled by a sell), then the open bids, then the asks."""
        bm, b, sc = self.bm, self.b, self.sc
        self.ask_count = {}
        for k in range(sc["closed_bids"]):
            w = self.holder(self.closed_makers[k // 20])
            self.closed.append((self.ok(w, "placeBid", bm.D(BID_USDC), bm.D(BID_PRICE)), w))
        seller = self.holder(self.spare[0])
        self.transfer(self.dist, seller, "5")
        left = sc["closed_bids"]
        while left > 0:
            n = min(50, left)
            r = b.pay(seller, str(100_000 * n), f"sell|{BID_PRICE}")
            assert r["ok"], r["error"]
            left -= n
        for k in range(sc["side_orders"]):
            w = self.holder(self.bid_makers[k // 20])
            self.bids.append((self.ok(w, "placeBid", bm.D(BID_USDC), bm.D(BID_PRICE)), w))
        self.place_asks(sc["side_orders"])

    def place_asks(self, n):
        bm, b = self.bm, self.b
        mi = 0
        for _ in range(n):
            while self.ask_count.get(mi, 0) >= 20:
                mi += 1
            w = self.holder(self.ask_makers[mi])
            r = b.pay(w, ASK_CS, f"ask|{ASK_PRICE}")
            assert r["ok"], r["error"]
            self.asks.append((int(r["ret"].split()[1]), w))
            self.ask_count[mi] = self.ask_count.get(mi, 0) + 1

    def top_up_asks(self):
        missing = self.sc["side_orders"] - self.size("asks")
        if missing > 0:
            self.place_asks(missing)
        assert self.size("asks") == self.sc["side_orders"]

    def fill_claims(self):
        """CS claims of at least 1 CS: a sell above every bid sells nothing, the CS go to the claim. The
        makers first: with the table full, a cancel, a closed bid's CS or an evicted ask credit only a
        wallet that holds a claim."""
        want = self.target("claims", "claims")
        makers = self.ask_makers + self.closed_makers
        wallets = [self.holder(i) for i in makers] + [self.holder(i) for i in self.claimers]
        i = 0
        while self.size("claims") < want:
            w = wallets[i]
            i += 1
            if Decimal(str(self.b.get("getCsClaimable", self.bm.S(self.bm.b58(w))))) > 0:
                continue
            r = self.b.pay(w, "10", f"sell|{ASK_PRICE}")
            assert r["ok"], r["error"]
        self.claim_count = i - len(makers)

    def close_all(self):
        for _ in range(60):
            r = self.ok(self.dist, "closeEpoch")
            if r == "done":
                break
        e = self.b.getj("getEpoch")
        self.log(f"close: owed {len(e['owed'])}, pending {len(e['pending'])}")

    def voters(self):
        bm, sc = self.bm, self.sc
        want = self.target("voters", "voters")
        self.voter_keys = [self.key(f"voter{i}") for i in range(want)]
        for w in self.voter_keys:
            self.ok(w, "registerVoter")
        self.attest_voters(today=True)

    def attest_voters(self, today):
        """voters chunks: the first chunk with some accepted false (a majority), the rest true (T)."""
        bm = self.bm
        neg = set(sorted(self.voter_keys, key=bytes)[:self.sc["negative_voters"]])
        entries = {w: ("0" if w in neg else "1") for w in self.voter_keys}
        chunks = bm.voters_payloads(entries)
        self.voter_chunk0 = chunks[0]
        th = self.thresholds()
        acts = self.actives(skip=(getattr(self, "timer_rel", None) and self.timer_rel.id,))
        p = bm.day_of(self.clock.now)
        for ci, c in enumerate(chunks):
            k = th["n"] // 2 + 1 if ci == 0 else th["t"]
            for rel in acts[:k]:
                bm.attest(self.b, rel, p, "voters", c)

    def allowances(self):
        bm = self.bm
        want = self.target("allowances", "allowances")
        owners = self.claimers
        n = 0
        while self.size("allowances") < want:
            o = self.holder(owners[n // 20])
            self.ok(o, "approve", bm.S(bm.b58(self.key(f"spender{n % 20}"))), bm.D("1"))
            n += 1
        self.allow_owner = self.holder(owners[0])

    def return_addresses(self):
        bm = self.bm
        want = self.target("returns", "returnAddresses")
        n = 0
        self.ret_wallets = []
        relayer_nodes = {bytes(r.node) for r in self.rel.values()}
        while self.size("returnAddresses") < want:
            w = self.holder(self.claimers[n])
            n += 1
            if bytes(w) in relayer_nodes:
                continue
            self.ok(w, "setReturnAddress", bm.S(bm.b58(self.key(f"ret{n}"))))
            self.ret_wallets.append(w)

    def fill_holders(self):
        want = self.target("holders", "holders")
        have = self.size("holders")
        self.log(f"holders {have} -> {want}")
        self.plain_holders = []
        while have < want:
            idx = self.alloc(min(500, want - have))
            for i in idx:
                self.transfer(self.dist, self.holder(i), "1")
                self.plain_holders.append(self.holder(i))
            have = self.size("holders")
        assert have == want, (have, want)

    def mints_final(self):
        """A vault view (ids up to M + 512), MINT_WINDOW minted ids in the last 10 minutes and the
        next MINT_WINDOW ids pending; the first pending id waits for one approval (the timed mint)."""
        bm, sc = self.bm, self.sc
        acts = self.actives(skip=(self.timer_rel.id,))
        t = self.thresholds()["t"]
        st = self.b.getj("getState")
        M = self.deposit_id
        nxt = M + sc["recent_mints"]
        bm.attest_vault(self.b, acts, user_usdc="1000000", next_deposit=nxt, nonce=st["signerNonce"])
        wallets = self.plain_holders
        for i in range(sc["recent_mints"]):
            assert self.mint(M + i, wallets[i], "5", acts[:t], maxp=BID_PRICE) == "minted"
        self.x_id = nxt
        self.x_to = self.holder(self.claimers[5])
        self.transfer(self.dist, self.x_to, "1")
        assert self.mint(self.x_id, self.x_to, "1000.05", acts[:t - 1]) == f"pending {t - 1}"
        for i in range(1, sc["pending_mints"]):
            assert self.mint(nxt + i, wallets[i], "5", acts[:1], maxp=BID_PRICE) == "pending 1"
        self.x_last = acts[t - 1]

    def applications_final(self):
        """The first final applicant's vote passes (timed activate), the others stay open."""
        self.vote_in(self.final[0].id)
        assert self.b.getj("getApplication", self.bm.L(self.final[0].id))["passes"] is True

    # ---- measuring --------------------------------------------------------------------------------
    def save(self, label):
        self.snap[label] = (self.pair.states(), self.clock.now)
        self.r.setdefault("state", {})[label] = len(self.b.contract.state)

    def restore(self, label="base"):
        states, now = self.snap[label] if label != "base" else self.base
        self.pair.set_state(states)
        self.clock.set(now)

    def spec(self, name, who, method, *args, state="base", expect="ok", getter=False, ret=None, check=None):
        """expect: "ok", "err:<message prefix>" or "any" (small scale only). At full scale, ret is the
        expected start of the answer and check(get) inspects the state the call left (get runs a getter
        on it, on every jar)."""
        self.specs.append(dict(name=name, who=who, method=method, args=args, state=state, expect=expect,
                               getter=getter, ret=ret, check=check))

    def measure(self):
        self.phase("specs")
        self.snap["base"] = self.base
        self.restore()
        self.base_specs()
        self.getter_specs()
        self.derived_specs()
        self.phase("timing")
        for sp in self.specs:
            self.time_spec(sp)
        self.phase("done")
        # every trace step of a jar (build, specs, timing, checks), as compare_traces.py counts them
        self.r["steps"] = sum(1 for st in self.sides[0].rec.steps if self.h.comparable(st) is not None)
        st = self.r["state"]
        st["max"] = max([v for k, v in st.items() if isinstance(v, int)] + [self.pair.max_state])
        if st["max"] > STATE_LIMIT:
            self.r["failures"].append(f"state {st['max']:,} B > {STATE_LIMIT:,} B")

    def time_spec(self, sp):
        h = self.h
        states, now = self.snap[sp["state"]]
        res = {s.name: [] for s in self.sides}
        outcome = None
        saved = [s.c for s in self.sides]
        if sp.get("contracts"):
            for s, c in zip(self.sides, sp["contracts"]):
                s.c = c
        for rep in range(WARMUP + self.a.reps):
            for s, st in zip(self.sides, states):
                self.clock.set(now)
                s.c.state = st
                t0 = time.perf_counter()
                if sp["getter"]:
                    r = s.c.get(sp["method"], *sp["args"])
                else:
                    r = s.c.call(sp["who"], sp["method"], *sp["args"])
                ms = (time.perf_counter() - t0) * 1000
                if rep >= WARMUP:
                    res[s.name].append(ms)
                if not sp["getter"] and r.get("ok"):
                    self.pair.max_state = max(self.pair.max_state, len(s.c.state))
                outcome = r
            self.pair.check(sp["name"])
        post = [s.c.state for s in self.sides]          # the state the last repetition left
        verdict = None
        if sp.get("check") and outcome.get("ok"):         # recorded at any scale, a gate at full scale
            def get(method, *args):
                rs = [s.c.get(method, *args, state=p_) for s, p_ in zip(self.sides, post)]
                self.pair.check("check " + method)
                assert rs[0]["ok"], rs[0]["error"]
                text = str(rs[0]["ret"])
                return json.loads(text) if text[:1] in ("[", "{") else rs[0]["ret"]     # "" for none
            verdict = sp["check"](get)
        for s, st, c in zip(self.sides, states, saved):
            s.c.state = st
            s.c = c
        self.clock.set(now)
        ok = bool(outcome.get("ok"))
        text = str(outcome.get("ret") if ok else self.bm.error_message(outcome.get("error")))
        entry = {"name": sp["name"], "method": sp["method"], "state": sp["state"],
                 "result": ("ok: " if ok else "error: ") + text[:60].replace("|", "/"),
                 "ms": {n: {"median": round(statistics.median(v), 2), "max": round(max(v), 2),
                            "min": round(min(v), 2)} for n, v in res.items()}}
        if verdict is not None:
            entry["check"] = verdict[1]
            if not verdict[0] and not self.a.small:
                self.r["failures"].append(f"{sp['name']} ({sp['state']}): check failed: {verdict[1]}")
        if not self.a.small and sp.get("ret") is not None and ok and not text.startswith(str(sp["ret"])):
            self.r["failures"].append(f"{sp['name']} ({sp['state']}): answered {text[:120]}, expected {sp['ret']}")
        self.r["calls"].append(entry)
        if sp["expect"] == "ok" and not ok:
            self.r["failures"].append(f"{sp['name']} ({sp['state']}) failed: {text[:200]}")
        elif sp["expect"].startswith("err") and ok:
            self.r["failures"].append(f"{sp['name']} ({sp['state']}) succeeded, expected {sp['expect']}")
        elif sp["expect"].startswith("err:") and not text.startswith(sp["expect"][4:]):
            self.r["failures"].append(f"{sp['name']} ({sp['state']}): expected {sp['expect']}, got {text[:120]}")
        for n, v in res.items():
            if max(v) > LIMIT_MS:
                self.r["failures"].append(f"{sp['name']} ({sp['state']}) on {n}: max {max(v):.0f} ms > {LIMIT_MS:.0f} ms")
        self.log(f"timed {sp['name']} [{sp['state']}]: " + ", ".join(
            f"{n} median {entry['ms'][n]['median']} max {entry['ms'][n]['max']}" for n in res) + f" -> {entry['result']}")
        self.spec_results = getattr(self, "spec_results", [])
        self.spec_results.append((sp, entry))

    @staticmethod
    def chk(cond, text):
        return bool(cond), ("ok: " if cond else "FAILED: ") + text

    def check_conversion(self):
        """The mint's conversion: 50 asks of 10,000 CS filled into the recipient's claim."""
        before = Decimal(str(self.b.get("getCsClaimable", self.bm.S(self.bm.b58(self.x_to)))))

        def check(get):
            after = Decimal(str(get("getCsClaimable", self.bm.S(self.bm.b58(self.x_to)))))
            asks = get("getBounds")["asks"]["size"]
            return self.chk(after - before == Decimal(50 * int(ASK_CS)) and asks == 950,
                            f"claim +{after - before} CS, {asks} asks open (50 fills of {ASK_CS} CS)")
        return check

    def check_cross(self):
        def check(get):
            bd = get("getBounds")
            best = get("getBids", self.bm.I(1))[0]
            ok = bd["asks"]["size"] == 1000 and bd["bids"]["size"] == 1000 and best["price"] == ASK_PRICE
            return self.chk(ok, f"{bd['bids']['size']} bids open with the new best at {best['price']} (the worst "
                                f"evicted), {bd['asks']['size']} asks untouched")
        return check

    def check_eviction(self):
        """applyRelayer on 64 records: the oldest Rejected record (the lower id) compacted, 8 Applied."""
        gone, kept = self.doomed[0].id, self.doomed[1].id

        def check(get):
            rs = get("getRelayers")
            st = [r["status"] for r in rs]
            g, k = get("getRelayer", self.bm.L(gone)) == "", get("getRelayer", self.bm.L(kept)) != ""
            ok = len(rs) == 64 and st.count("Applied") == 8 and st.count("Rejected") == 1 and g and k
            return self.chk(ok, f"{len(rs)} records, {st.count('Applied')} Applied, {st.count('Rejected')} Rejected, "
                                f"record {gone} {'compacted' if g else 'still kept'}, record {kept} {'kept' if k else 'gone'}")
        return check

    def base_specs(self):
        bm = self.bm
        L, S, D, B, I = bm.L, bm.S, bm.D, bm.B, bm.I
        b58 = bm.b58
        acts = self.actives(skip=(self.timer_rel.id,))
        member = acts[0]
        small = self.a.small
        full_ok = "any" if small else "ok"          # eviction paths: the sides and tables are full only at full scale
        claimer = self.holder(self.claimers[1])            # holds a claim and a balance
        self.transfer(self.dist, claimer, "50")
        rich = self.holder(self.claimers[2])
        self.transfer(self.dist, rich, "50")
        spender = self.key("spender0")
        self.base = (self.pair.states(), self.clock.now)    # with the two funded takers
        self.snap["base"] = self.base
        self.r["state"]["base"] = len(self.b.contract.state)
        # token
        self.spec("transfer (existing holder)", rich, "transfer", S(b58(claimer)), D("1"))
        self.spec("transferFrom (allowance)", spender, "transferFrom", S(b58(self.allow_owner)), S(b58(claimer)), D("0.5"))
        self.spec("approve (change an allowance)", self.allow_owner, "approve", S(b58(spender)), D("2"))
        self.spec("burn (always throws)", rich, "burn", D("1"), expect="err:use burnForEvm")
        self.spec("setFrozen (always throws)", rich, "setFrozen", B(True), expect="err:state: no admin")
        self.spec("register (no-op)", rich, "register")
        # CS in and out
        self.spec("payable bond (table full: evicts the stalest)", self.key("new-depositor"), "payable",
                  D("10000"), bm.v_bytes(b"bond"), ret="bond 10000.000000 evicted ",
                  check=lambda get: self.chk(get("getBounds")["bondDeposits"]["size"] == 64, "bondDeposits stays 64"))
        self.spec("payable ask (side full, not better: limit)", rich, "payable",
                  D(ASK_CS), bm.v_bytes(f"ask|{ASK_PRICE}".encode()),
                  expect="any" if small else "err:limit: at most 1000 open asks")
        self.spec("payable ask (better price: evicts the worst ask)", rich, "payable",
                  D(ASK_CS), bm.v_bytes(f"ask|{BID_PRICE}".encode()), expect=full_ok, ret="ask ",
                  check=lambda get: self.chk(get("getBounds")["asks"]["size"] == 1000 and get("getAsks", I(1))[0]["price"] == BID_PRICE,
                                             "asks stay 1,000 (the worst evicted), the new one is best"))
        self.spec("payable sell (fills 50 bids)", rich, "payable", D(str(100_000 * 50)),
                  bm.v_bytes(f"sell|{BID_PRICE}".encode()), ret="sold 5000000.000000 ",
                  check=lambda get: self.chk(get("getBounds")["bids"]["size"] == 950, "50 bids filled: 950 open"))
        self.spec("deliverCs", rich, "deliverCs", S(b58(claimer)))
        self.spec("claimCs", claimer, "claimCs")
        ret_w = self.ret_wallets[0]
        self.spec("setReturnAddress (change)", ret_w, "setReturnAddress", S(b58(self.key("ret-new"))))
        self.spec("withdrawBondDeposit", self.depositors[0], "withdrawBondDeposit")
        # book
        # placeBid only places (makers never match, the asks stay): one tick above every bid, it evicts the
        # worst bid of the full side
        self.spec("placeBid (better price: evicts the worst bid)", rich, "placeBid", D("1"), D(ASK_PRICE),
                  expect=full_ok, check=self.check_cross())
        self.spec("placeBid (side full, not better: limit)", rich, "placeBid", D(BID_USDC), D(BID_PRICE),
                  expect="any" if small else "err:limit: at most 1000 open bids")
        aid, aw = self.asks[-1]
        bid, bw = self.bids[-1]
        cid, cw = self.closed[0]
        self.spec("cancelAsk", aw, "cancelAsk", L(aid))
        self.spec("cancelBid", bw, "cancelBid", L(bid))
        self.spec("claimOrder (closed bid)", cw, "claimOrder", L(cid))
        self.spec("buy (fills 50 asks)", claimer, "buy", D("20"), D("0"), ret="bought 500000.000000 for 1.001000",
                  check=lambda get: self.chk(get("getBounds")["asks"]["size"] == 950, "50 asks filled: 950 open"))
        # mint and burn
        x = self.x_last
        self.spec("approveMint (mint, conversion fills 50 asks)", x.node, "approveMint", L(self.x_id),
                  S(b58(self.x_to)), D("1000.05"), D("0"), S("0x" + f"{self.x_id + 1:064x}"), S("v1"), ret="minted",
                  check=self.check_conversion())
        self.spec("approveMint (pending, new approval)", x.node, "approveMint", L(self.x_id + 1),
                  S(b58(self.plain_holders[1])), D("5"), D(BID_PRICE), S("0x" + f"{self.x_id + 2:064x}"), S("v1"))
        burns = (self.sc["folds"] * ROOT_FOLD + self.sc["roots"]) * WB + (2 * WB - 1)
        self.spec("burnForEvm (bucket root and fold)", rich, "burnForEvm", D("5"), S(EVM_TO), ret=str(burns),
                  check=lambda get: self.chk(
                      (get("getBounds")["withdrawalFolds"]["size"], get("getBounds")["withdrawalRoots"]["size"])
                      == (self.sc["folds"] + 1, 0), "root 1,024 folded: folds +1, open roots 0"))
        # registry
        nr = self.new_applicant
        nonce = self.b.get("getApplyNonce", S(b58(nr.node)))
        w, s = bm.bind_sigs(nr, nonce)
        self.spec("applyRelayer (64 records: evicts the oldest Rejected)", nr.node, "applyRelayer",
                  S(nr.evm_wallet.address.lower()), S(nr.evm_signer.address.lower()), S(b58(nr.csreturn)), S(nr.url),
                  S(nr.api), S("v1"), S(w), S(s), check=self.check_eviction())
        self.spec("cancelApplication", self.final[2].node, "cancelApplication")
        self.spec("setSignatureUrl", member.node, "setSignatureUrl", S("https://perf.relayer.test/sigs"))
        w, _ = bm.bind_sigs(member, self.nonce[member.id], cs_return=self.holder(self.claimers[3]))
        self.spec("setRelayerReturn", member.node, "setRelayerReturn", S(b58(self.holder(self.claimers[3]))), S(w))
        from eth_account import Account
        from eth_utils import keccak
        fresh = Account.from_key(keccak(text="perf:rotate-fresh"))
        w, s = bm.bind_sigs(member, self.nonce[member.id], evm_signer=fresh)
        self.spec("rotateSigner (new signer set)", member.node, "rotateSigner", S(fresh.address.lower()), S(w), S(s))
        tr = self.timer_rel
        hour = self.clock.now // HOUR
        today = bm.day_of(self.clock.now)
        ids = self.open_ids()
        self.spec("submitDigest (new)", tr.node, "submitDigest", L(hour), S(DIGEST), S("v1"))
        self.spec("attest conditions (new, every open relayer)", tr.node, "attest", L(today), S("conditions"),
                  S(bm.conditions_payload(ids, {i: "111" for i in ids}, tr.id)), S("v1"))
        rep = bm.participation_payloads(today - 1, self.last_report)
        self.spec("attest participation (new chunk)", tr.node, "attest", L(today - 1), S("participation"), S(rep[0]),
                  S("v1"))
        vch = bm.voters_payloads({w_: "1" for w_ in self.voter_keys})
        self.spec("attest voters (repeat: re-evaluated)", acts[0].node, "attest", L(today), S("voters"),
                  S(self.voter_chunk0), S("v1"))
        self.spec("attest voters (new, accepted chunk)", tr.node, "attest", L(today), S("voters"),
                  S(self.voter_chunk0), S("v1"))
        period = self.b.getj("getEpoch")["epochIndex"]
        self.spec("attest payees (16 payees)", tr.node, "attest", L(period), S("payees"),
                  S(self.payees_payload(acts[0].id)), S("v1"))
        st = self.b.getj("getState")
        self.spec("attest vault (repeat)", acts[0].node, "attest", L(hour), S("vault"),
                  S(bm.vault_payload(user_usdc="1000000", next_deposit=self.x_id, nonce=st["signerNonce"])), S("v1"))
        self.spec("leave", member.node, "leave", S(bm.leave_sig(member, self.nonce[member.id])))
        self.spec("withdrawBond (Rejected)", self.doomed[0].node, "withdrawBond")
        self.spec("updateStatus", rich, "updateStatus", L(member.id))
        self.spec("registerVoter (table full: evicts one accepted false)", self.key("new-voter"), "registerVoter",
                  check=lambda get: self.chk(get("getBounds")["voters"]["size"] == 1024, "voters stay 1,024"))
        self.spec("voteApplication", acts[-1].node, "voteApplication", L(self.final[1].id), B(True))
        self.spec("activate (passed: Active, new signer set)", rich, "activate", L(self.final[0].id))
        # proofs, pause
        import eip712
        target = acts[1]
        wid = int(self.b.get("getNextWithdrawalId")) + 1000
        msg = eip712.claim_message(wid, 0, EVM_TO, 1_000_000, bytes(32), "0x" + "00" * 20)
        sig = "0x" + eip712.sign(target.evm_signer.key, "Claim", msg, eip712.vault_domain(137, bm.DEFAULT_VAULT)).hex()
        self.prove_args = (L(wid), I(0), S(EVM_TO), D("1"), S(""), S(""), S(sig), S(""))
        self.spec("proveFalseSignature (slash, new signer set)", rich, "proveFalseSignature", *self.prove_args)
        self.prove_target = target
        self.spec("pause", member.node, "pause", S("paused"))
        self.spec("buybackTick (slot already run)", rich, "buybackTick")
        self.spec("closeEpoch (owed retried, full claim table)", rich, "closeEpoch")
        # governance
        self.spec("propose (last reserved slot, evicts a closed record)", acts[self.proposal_creator_index].node,
                  "propose", S("cap"), S(""), S("1000.000000|200.000000"))
        self.spec("vote", acts[-1].node, "vote", L(self.last_proposal), B(True))
        self.spec("execute (cap lowering)", rich, "execute", L(self.cap_ids[0]))
        self.spec("releaseExcessBond (none pending)", rich, "releaseExcessBond", L(member.id),
                  expect="err:state: no excess bond release pending")
        self.spec("migrate (not blocked)", rich, "migrate", D("5"), S(b58(self.key("newc"))), S(EVM_TO),
                  expect="err:state: not open in this state")

    def getter_specs(self):
        bm = self.bm
        L, S, D, I = bm.L, bm.S, bm.D, bm.I
        b58 = bm.b58
        acts = self.actives()
        rel = acts[0]
        w = self.holder(self.claimers[1])
        aid = self.asks[-1][0]
        e = self.b.getj("getEpoch")
        nxt = int(self.b.get("getNextWithdrawalId"))
        bd = self.bounds()
        import eip712
        from eth_account import Account
        from eth_utils import keccak
        msg = eip712.pause_struct(1, 1)
        dom = eip712.vault_domain(137, bm.DEFAULT_VAULT)
        dig = "0x" + eip712.digest("Pause", {"nonce": 1, "deadline": 1}, dom).hex()
        sigs = "".join(eip712.sign(Account.from_key(keccak(text=f"perf:sig{i}")).key, "Pause",
                                   {"nonce": 1, "deadline": 1}, dom).hex() for i in range(16))
        g = [
            ("getName",), ("getSymbol",), ("getDecimal",), ("totalSupply",), ("balanceOf", S(b58(w))),
            ("allowance", S(b58(self.allow_owner)), S(b58(self.key("spender0")))), ("getCsClaimable", S(b58(w))),
            ("getTime",), ("getAccounts",), ("getBounds",), ("getState",), ("getPause",), ("getLink",),
            ("getVaultView",), ("getVersions",), ("getParams",), ("getApproved",), ("getEpoch",),
            ("getThresholds",), ("getMintedBelow",), ("getMint", L(self.x_id)), ("getNextWithdrawalId",),
            ("getWithdrawal", L(nxt - 1)), ("getWithdrawalsFrom", L(0), I(100)),
            ("getWithdrawalRoot", L((nxt - 1) // WB - 1)), ("getWithdrawalFoldRoot", L(0)),
            ("getRelayers",), ("getRelayer", L(rel.id)), ("getApplication", L(self.final[1].id)),
            ("getConditions", L(rel.id)), ("getSignerSet", L(-1)), ("getApplyNonce", S(b58(rel.node))),
            ("getSnapshot",), ("getDigests",), ("getTrust", S(b58(self.key("trust0")))), ("getReportDays",),
            ("getVoter", S(b58(self.voter_keys[0]))), ("getVoters", I(0), I(100)),
            ("getAttestation", S("voters"), L(bm.day_of(self.clock.now)), I(0)), ("getReserve", L(-1)),
            ("getProposal", L(self.last_proposal)), ("getAsks", I(100)), ("getBids", I(100)), ("getMarket",),
            ("getOrder", L(aid)),
            ("bindDigest", S(b58(rel.node)), S(rel.evm_wallet.address.lower()), S(rel.evm_signer.address.lower()),
             S(b58(rel.csreturn)), L(1)),
            ("leaveDigest", S(b58(rel.node)), L(1)),
            ("claimHash", L(1), I(0), S(EVM_TO), D("1"), S(""), S("")), ("pauseHash", L(1), L(1)),
            ("recover", S(dig), S("0x" + sigs[:130])), ("recoverMany", S(dig), S("0x" + sigs)),
        ]
        for m, *args in g:
            self.spec(m, None, m, *args, getter=True)

    def derived(self, label, steps):
        """A state derived from the base one by steps (lockstep calls); saved as label."""
        self.restore()
        steps()
        self.save(label)
        self.restore()

    def derived_specs(self):
        bm = self.bm
        L, S, D, B = bm.L, bm.S, bm.D, bm.B
        b58 = bm.b58
        acts = self.actives(skip=(self.timer_rel.id,))
        rich = self.holder(self.claimers[2])
        member = acts[0]

        # the lazy run at full budget: 31 days later (epoch rolls, band roll of 31 days, snapshot, a slot
        # of 25 fills, 256 expired mint entries, 31 proposals decided at votingEnd)
        def lazy():
            self.clock.set(self.base[1] + 31 * DAY)
        self.derived("base+31d", lazy)
        self.spec("buybackTick (lazy run at full budget)", rich, "buybackTick", state="base+31d")
        self.spec("updateStatus (lazy run at full budget)", rich, "updateStatus", L(member.id), state="base+31d")

        # rewards close with free claim slots: 100 credits of 16-payee shares
        def freed():
            for i in range(self.sc["freed_claims"]):
                w = self.holder(self.claimers[self.claim_count - 1 - i])     # holds a claim
                self.ok(rich, "deliverCs", S(b58(w)))
        self.derived("claims freed", freed)
        self.spec("closeEpoch (100 credits, 16-payee shares)", rich, "closeEpoch", state="claims freed")

        # a slashed relayer appeals
        def slashed():
            self.ok(rich, "proveFalseSignature", *self.prove_args)
        self.derived("slashed", slashed)
        self.spec("appeal", self.prove_target.node, "appeal", S("0x" + "cd" * 32), state="slashed")

        # pause: one approval, and the approval that ends the episode
        def paused():
            self.ok(member.node, "pause", S("paused"))
        self.derived("paused", paused)
        nonce = None

        def paused_u():
            nonlocal nonce
            self.ok(member.node, "pause", S("paused"))
            p = self.b.getj("getPause")
            nonce = p["nonce"]
            for rel in acts[:p["u"] - 1]:
                self.ok(rel.node, "approveUnpause", L(nonce), B(False))
        self.derived("paused, U-1 approvals", paused_u)
        u = self.b.getj("getThresholds")["u"]
        self.spec("approveUnpause (one)", acts[-1].node, "approveUnpause", L(nonce), B(False), state="paused")
        self.spec("approveUnpause (ends the episode)", acts[u - 1].node, "approveUnpause", L(nonce), B(False),
                  state="paused, U-1 approvals")

        # blocked, migration executed, migrate open; the blocked fund distribution
        def blocked():
            th = self.thresholds()
            creator = acts[self.proposal_creator_index]
            pid = self.ok(creator.node, "propose", S("block"), S(""), S(""))
            for rel in self.actives():          # all: execute re-counts among the Active of now
                self.ok(rel.node, "vote", L(pid), B(True))
            self.ok(rich, "execute", L(pid))
            st = self.b.getj("getState")
            assert st["blocked"] is True, st
            self.clock.set(self.clock.now + HOUR)          # a new hour: the base hour's view is attested
            bm.attest_vault(self.b, self.actives(), user_usdc="1000000", next_deposit=self.x_id + 300,
                            nonce=st["signerNonce"], wo=1, blocked=self.x_id + 300)
        self.derived("blocked", blocked)
        self.spec("closeEpoch (blocked: freezes the fund)", rich, "closeEpoch", state="blocked")
        self.spec("burnForEvm (blocked, no fee)", rich, "burnForEvm", D("5"), S(EVM_TO), state="blocked")

        def migration():
            self.restore("blocked")
            # past the two epochs that held the day-28 mints (expected approvals): every relayer's status
            # settles, so the Active set that votes is the one execute counts 21 days later
            self.clock.set(self.clock.now + 22 * DAY)
            for _ in range(10):                     # lazy steps decide the expired proposals
                self.ok(rich, "updateStatus", L(member.id))
            for r in self.relayers():
                if r["status"] in ("Active", "Inactive"):
                    self.ok(rich, "updateStatus", L(r["id"]))
            pid = None
            for rel in self.actives():
                r = self.b.call(rel.node, "propose", S("migration"), S(b58(self.key("newc"))),
                                S("0x" + "c1" * 20))
                if r["ok"]:
                    pid = r["ret"]
                    break
            assert pid is not None, "no migration proposal possible"
            th = self.thresholds()
            for rel in self.actives():          # all: execute re-counts among the Active of now
                self.ok(rel.node, "vote", L(pid), B(True))
            self.clock.set(self.clock.now + 21 * DAY + 1000)
            self.ok(rich, "execute", L(pid))
            self.clock.set(self.clock.now + 7 * DAY + 1000)
        self.derived("blocked+migration", migration)
        self.spec("migrate", rich, "migrate", D("5"), S(b58(self.key("newc2"))), S("0x" + "c2" * 20),
                  state="blocked+migration")

        # Bootstrap and AwaitingVault: activateBootstrap of 8 applicants and the link that completes
        self.small_lifecycle()

    def small_lifecycle(self):
        """activateBootstrap and the link attestation need a contract in Bootstrap/AwaitingVault: a
        second contract (same byte code) with 8 applicants (the Applied bound)."""
        bm = self.bm
        h = self.h
        pair2 = Pair(h, self.sides, parallel=not self.a.sequential)
        saved = [s.c for s in self.sides]
        self.at(-1, 23)
        self.deploy_into(pair2)
        b2 = bm.Bridge(pair2)
        self.at(0)
        rels = bm.make_relayers(8, prefix="B")
        bm.bootstrap(b2, self.clock, rels, activate=False)
        states = pair2.states()
        self.snap["bootstrap (8 applicants)"] = (states, self.clock.now)
        b2.ok(rels[0].node, "activateBootstrap")
        payload = bm.link_payload(b2, price="0.000001")
        need = len(rels) // 2 + 1
        for rel in rels[:need - 1]:
            bm.attest(b2, rel, 0, "link", payload)
        self.snap["awaiting vault, link pending"] = (pair2.states(), self.clock.now)
        self.lifecycle_contracts = [s.c for s in self.sides]
        self.lifecycle_specs = [
            dict(name="activateBootstrap (8 applicants)", who=rels[0].node, method="activateBootstrap", args=(),
                 state="bootstrap (8 applicants)", expect="ok", getter=False),
            dict(name="attest link (completes: Normal)", who=rels[need - 1].node, method="attest",
                 args=(bm.L(0), bm.S("link"), bm.S(payload), bm.S("v1")), state="awaiting vault, link pending",
                 expect="ok", getter=False),
        ]
        for s, c in zip(self.sides, saved):
            s.c = c
        self.restore()
        # the lifecycle specs run on the second contract objects: swap while timing them
        for sp in self.lifecycle_specs:
            sp["contracts"] = self.lifecycle_contracts
            self.specs.append(sp)

    def xint(self, jdk, work):
        """The 5 heaviest calls (community median, else the last jar) once each under -Xint."""
        h = self.h
        last = self.sides[-1]
        key = last.name
        ranked = sorted(self.spec_results, key=lambda se: -se[1]["ms"][key]["median"])[:5]
        side = Side(h, key + "-xint", last.jar, jdk, work, java_opts=("-Xint",))
        try:
            side.ex.start()
            for sp, entry in ranked:
                src = sp["contracts"][-1] if sp.get("contracts") else last.c     # the second contract's specs
                try:
                    c = h.Contract(side.ex, self.bm.CLASS_NAME, src.source, self.bm.key("deployer"), side.rec)
                    c.bco = src.bco
                    states, now = self.snap[sp["state"]]
                    c.state = states[-1]
                    self.clock.set(now)
                    t0 = time.perf_counter()
                    r = c.get(sp["method"], *sp["args"]) if sp["getter"] else c.call(sp["who"], sp["method"], *sp["args"])
                    ms = (time.perf_counter() - t0) * 1000
                    self.r["xint"].append({"name": sp["name"], "state": sp["state"], "ms": round(ms, 1),
                                           "ok": bool(r.get("ok")), "jar": key,
                                           "note": "" if r.get("ok") else self.bm.error_message(r.get("error"))[:120]})
                    self.log(f"-Xint {sp['name']}: {ms:.0f} ms")
                except Exception as e:                      # noqa: BLE001 - information only, never a gate
                    self.r["xint"].append({"name": sp["name"], "state": sp["state"], "ms": None, "ok": False,
                                           "jar": key, "note": f"{type(e).__name__}: {e}"[:200]})
        except Exception as e:                              # noqa: BLE001 - the -Xint executor itself
            self.r["xint"].append({"name": "-Xint executor", "state": "", "ms": None, "ok": False, "jar": key,
                                   "note": f"{type(e).__name__}: {e}"[:200]})
        finally:
            side.ex.stop()


if __name__ == "__main__":
    sys.exit(main())
