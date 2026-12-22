"""Bounds builder of CsUsdcRegistry (plan Task 26; spec §5.8, §5.11, §12.1): every bounded structure a public call can reach,
at its bound, and the methods and getters timed at that state on both executors.

The state at the bounds ("max"), through public calls only:
- 64 records, all Active and all members of the latest signer set: 8 founders (Genesis; BootstrapConditions allows at most 8
  applications at once) and 56 applicants activated 8 at a time (apply, VoteOutcome at a majority, ConditionsDay at T,
  `activate`); 63 of them with 16 keys (the Binds of 190 B each), one (A) with 15;
- the signer history near its 2,048 keys: 64 earlier lives of 16 keys each (activated, rotated 15 times, left, Exited after 30
  days and compacted) and the 1,023 keys of the records, so 2,047 (A's 16th key is the 2,048th; beyond it `limit`, in the harness);
- the nonce floors at their 1,024 rows (the 64 lives and 960 or more rejected applications that left the table);
- the signer sets (64 recorded and 256 older hashes, one per membership change or rotation), 16 versions (15 admitted),
  the channel ends and windows, two snapshots, one record Inactive for divergence, one flagged, one Slashed
  (the latter is gone from the set; the table then holds 63 members and the Slashed record: see below).
Derived states: "evict" (a full table of 64 records whose one Rejected record, kept 8 days, is the victim of the next
application), "refresh" (waiting participation flags at their reachable bound, see the note), "decisions" (256 decision
subjects: the 257th is `limit`).

Note on `updateStatus` with 16 refreshes: a refresh changes a status only for a waiting participation reason, and a flag waits
only while fewer than max(3, T) relayers would stay Active, so at most T = 7 records can wait. The cap of 16 per call is
unit-tested (RegistryTest.testRefreshAllStopsAt16); the timed call refreshes the 4 records that can wait at that state.

Timed: `applyRelayer` with an eviction; `rotateSigner`; `leave`; `relay RelayerFlag` with 33 and 64 signatures; `relay Slashed`;
`relay Decision` (retireVersion, the 17th version `limit`, the 257th subject `limit`); `updateStatus`; `activate`; every getter.
"""
import os
import sys

import certs
import contract as cm
from bounds import Answer, Call, Refused

_here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(_here, "..", "harness", "registry"))
sys.path.insert(0, os.path.join(_here, "..", "harness", "token"))
import renv  # noqa: E402

DAY = renv.DAY
TALLY, ATTEST, MINT, TOKEN, REWARDS = 6, 5, 9, 1, 10
# the synthetic worst case of unit/registry/StateBudgetTest (583,844 B, Task 26) with a little room
state_target = 590_000
consts = {}
CALLER = cm.key("rb-caller")
_s = {}


class Shim:
    """The contract as renv.Env sees it, over the builder's lockstep Env."""

    def __init__(self, env):
        self.env = env
        self.address = env.address

    def ok(self, who, method, *args):
        return self.env.ok(who, method, *args)

    def get(self, method, *args):
        return self.env.get(method, *args)

    def relay(self, who, cert):
        return self.env.ok(who, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs))


def args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def sizes(env):
    if env.small:
        return {"founders": 3, "lives": 2, "rejects": 12, "finals": 5, "keys": 3, "slots": 8}
    return {"founders": 8, "lives": 64, "rejects": 1_000, "finals": 56, "keys": 16, "slots": 8}


class B:
    """Builds the state: the live members (their current keys sign), the nonces and the ids."""

    def __init__(self, env, n):
        self.env = env
        self.n = n
        self.r = renv.Env(None, env.clock, c=Shim(env))
        self.live = []                     # Relayer objects that are members of the latest set
        self.nonce = {}                    # node wallet -> next Bind nonce for rotations
        self.ids = {}
        self.maxid = -1
        self.count = 0

    # ---- primitives ----
    def new(self, label, nkeys):
        self.count += 1
        return renv.Relayer(f"{label}{self.count}", nkeys=nkeys)

    def apply(self, x):
        rid = self.r.apply(x)
        self.ids[x.label] = rid
        self.maxid = max(self.maxid, rid)
        return rid

    def sign_with(self, need):
        return self.r.signer_of(self.live[:need])

    def maj(self):
        return len(self.live) // 2 + 1

    def thr(self):
        return max(2, min(len(self.live) // 2 + 1, 7))

    def outcome(self, rid, vs, passed):
        sg = self.sign_with(self.maj())
        c = sg.cert("VoteOutcome", [rid, vs, passed, self.env.clock.now])
        return self.r.relay(c)

    def admit(self, batch):
        """Apply, pass the vote, list on today's ConditionsDay and activate every relayer of batch (at most 8)."""
        vs = {}
        for x in batch:
            vs[x.label] = self.env.clock.now
            self.apply(x)
        for x in batch:
            assert self.outcome(self.ids[x.label], vs[x.label], True) == "applied"
        sg = self.sign_with(self.thr())
        payload = ",".join(str(i) for i in sorted(self.ids[x.label] for x in batch))
        self.r.relay(sg.cert("ConditionsDay", [self.r.day(), None], payload))
        for x in batch:
            assert self.env.ok(CALLER, "activate", cm.L(self.ids[x.label])) == "Active"
            self.live.append(x)
            self.nonce[x.label] = 1

    def reject(self, batch):
        vs = {}
        for x in batch:
            vs[x.label] = self.env.clock.now
            self.apply(x)
        for x in batch:
            assert self.outcome(self.ids[x.label], vs[x.label], False) == "applied"

    def rotate(self, x, i):
        n = self.nonce[x.label]
        ws, ss = self.r.bind_sigs(x, i, n)
        self.env.ok(x.node, "rotateSigner", cm.S(x.signer(i)), cm.S(ws), cm.S(ss))
        x.cur = i
        self.nonce[x.label] = n + 1

    def leave(self, x):
        self.env.ok(x.node, "leave", cm.S(self.r.leave_sig(x, self.nonce[x.label])))
        self.live.remove(x)


def restore(env, label):
    states, now = env._run.snap[label]
    env._run.pair.set_state(states)
    env.clock.set(now)


def back(env, b):
    restore(env, "base")
    b.live = list(_s["live"])
    b.nonce = dict(_s["nonce"])


def build_max(env):
    n = sizes(env)
    b = B(env, n)
    clock = env.clock
    nk = n["keys"]
    # 1. the bootstrap and the genesis (founders only: BootstrapConditions allows 8 applications at once)
    founders = [b.new("f", nk) for _ in range(n["founders"])]
    for x in founders:
        b.apply(x)
    b.r.conditions(founders)
    env.ok(founders[0].node, "activateBootstrap")
    b.r.relay(b.r.genesis_cert(founders))
    b.live = list(founders)
    for x in founders:
        b.nonce[x.label] = 1
    clock.advance(days=1)
    # 2. the nonce floors: applications that fail their vote, until the table is full of Rejected records and each next
    # application evicts one (the floor row of the evicted record is kept: 1,024 rows)
    done = 0
    while done < n["rejects"]:
        batch = [b.new("x", 1) for _ in range(min(n["slots"], n["rejects"] - done))]
        b.reject(batch)
        done += len(batch)
        clock.advance(minutes=1)
    clock.advance(days=8)
    # 3. earlier lives: 16 keys each, then left and Exited (their keys stay in the history, one floor row each)
    left = 0
    while left < n["lives"]:
        batch = [b.new("l", nk) for _ in range(min(n["slots"], n["lives"] - left))]
        b.admit(batch)
        for x in batch:
            for i in range(1, nk):
                b.rotate(x, i)
        for x in batch:
            b.leave(x)
        left += len(batch)
        clock.advance(days=31)
    # 4. the final members, 64 records in all
    finals = n["finals"]
    made = 0
    members = []
    while made < finals:
        batch = [b.new("m", nk) for _ in range(min(n["slots"], finals - made))]
        b.admit(batch)
        members += batch
        made += len(batch)
        clock.advance(days=1)
    for x in b.live:
        for i in range(1, nk):
            if x is b.live[-1] and i == nk - 1:
                break                                   # A keeps one key short: its rotation is timed
            b.rotate(x, i)
    a = b.live[-1]
    assert len(b.live) == n["founders"] + finals
    # 5. versions (16), flags, a divergent record, decisions
    sg = b.sign_with(b.maj())
    for v in range(15):
        c = sg.cert("Decision", [100 + v, 2, 1, certs.payload_hash(f"2.{v}.0"), certs.payload_hash(""), env.clock.now], f"2.{v}.0|")
        assert b.r.relay(c) == "applied"
    clock.advance(days=1)
    _s.update(b=b, a=a, sizes=n, nk=nk, founders=founders, members=members, live=list(b.live), nonce=dict(b.nonce))
    env.save("base")
    # derived states, then back to the base ("max")
    for derive in (derive_evict, derive_refresh, derive_decisions):
        derive(env, b)
        back(env, b)


def derive_evict(env, b):
    """A full table with one Rejected record kept 8 days: a member left 31 days ago (Exited, compacted), a newcomer
    applied and failed its vote, 8 days passed."""
    clock = env.clock
    x = b.live[-2]
    b.leave(x)
    clock.advance(days=31)
    z = b.new("z", 1)
    vs = clock.now
    b.apply(z)
    assert b.outcome(b.ids[z.label], vs, False) == "applied"
    clock.advance(days=8)
    _s["newcomer"] = b.new("w", 1)
    _s["nextid"] = b.maxid + 1
    env.save("evict")


def flag(b, who, source, reason, seq, on=True, k=None):
    sg = b.sign_with(b.maj() if k is None else k)
    return sg.cert("RelayerFlag", [source, seq, who.node, reason, on, b.env.clock.now])


def derive_refresh(env, b):
    """Participation flags on every member: they go Inactive (and leave the set) while at least max(3, T) stay Active; the
    flags after that wait. A recovery then makes room for one of them."""
    inactive = []
    for x in list(b.live):
        sg = b.sign_with(b.maj())
        assert b.r.relay(sg.cert("RelayerFlag", [REWARDS, 1, x.node, 1, True, env.clock.now])) == "applied"
        if b.r.status(x)["status"] == renv.INACTIVE:
            b.live.remove(x)
            inactive.append(x)
    assert inactive and b.live
    _s["waiting"] = list(b.live)
    sg = b.sign_with(b.maj())
    assert b.r.relay(sg.cert("RelayerFlag", [REWARDS, 2, inactive[0].node, 1, False, env.clock.now])) == "applied"
    env.save("refresh")


def derive_decisions(env, b):
    sg = b.sign_with(b.maj())
    have = 15                                          # the 15 admitVersion decisions are 15 subjects
    for j in range(256 - have):
        c = sg.cert("Decision", [1000 + j, 9, 1, certs.payload_hash(f"k{j}"), certs.payload_hash(""), env.clock.now], f"k{j}|")
        assert b.r.relay(c) == "applied"
    env.save("decisions")


def calls(env):
    b = _s["b"]
    a = _s["a"]
    n = _s["sizes"]
    nk = _s["nk"]
    clock = env.clock
    sg = b.sign_with(len(b.live))                       # every member of the latest set
    sg33 = b.sign_with(b.maj())
    t = b.live[3]
    mover = b.live[5]
    ws, ss = b.r.bind_sigs(a, nk - 1, b.nonce[a.label])
    leaver = b.live[7]
    w = _s["newcomer"]
    out = []
    out.append(Call("applyRelayer, evicting a Rejected record", w.node, "applyRelayer", _apply_args_at(env, w),
                    Answer(_s["nextid"]), state="evict"))
    out.append(Call("rotateSigner (the 16th key)", a.node, "rotateSigner", (cm.S(a.signer(nk - 1)), cm.S(ws), cm.S(ss)),
                    Answer(0)))
    out.append(Call("leave", leaver.node, "leave", (cm.S(b.r.leave_sig(leaver, b.nonce[leaver.label])),), Answer(0)))
    f33 = sg33.cert("RelayerFlag", [ATTEST, 1, t.node, 2, True, clock.now])
    f64 = sg.cert("RelayerFlag", [ATTEST, 2, t.node, 2, True, clock.now])
    out.append(Call("relay RelayerFlag, 33 signatures", CALLER, "relay", args(f33), Answer("applied")))
    out.append(Call("relay RelayerFlag, 64 signatures", CALLER, "relay", args(f64), Answer("applied")))
    sl = sg.cert("Slashed", [1, mover.node, mover.signer(mover.cur), clock.now, cm.key("rb-prover"), 0])
    out.append(Call("relay Slashed, 64 signatures", CALLER, "relay", args(sl), Answer("applied")))
    retire = sg33.cert("Decision", [300, 3, 2, certs.payload_hash("2.0.0"), certs.payload_hash(""), clock.now], "2.0.0|")
    out.append(Call("relay Decision retireVersion, 33 signatures", CALLER, "relay", args(retire), Answer("applied")))
    admit17 = sg33.cert("Decision", [301, 2, 1, certs.payload_hash("9.9.9"), certs.payload_hash(""), clock.now], "9.9.9|")
    out.append(Call("relay Decision admitVersion, the 17th version", CALLER, "relay", args(admit17), Refused("limit: versions")))
    d257 = sg33.cert("Decision", [302, 9, 1, certs.payload_hash("k999"), certs.payload_hash(""), clock.now], "k999|")
    out.append(Call("relay Decision, the 257th subject", CALLER, "relay", args(d257), Refused("limit: decision subjects"),
                    state="decisions"))
    d_known = sg33.cert("Decision", [2000, 9, 2, certs.payload_hash("k7"), certs.payload_hash(""), clock.now], "k7|")
    out.append(Call("relay Decision, a known subject at 256", CALLER, "relay", args(d_known), Answer("applied"),
                    state="decisions"))
    out.append(Call("updateStatus (waiting participation flags)", CALLER, "updateStatus", (cm.L(b.ids[_s["waiting"][0].label]),),
                    Answer("Inactive"), state="refresh"))
    getters = [("getState", ()), ("getRelayers", ()), ("getRelayer", (cm.L(b.ids[t.label]),)),
               ("getBind", (cm.L(b.ids[t.label]), cm.I(nk - 1))), ("getRelayerStatus", (cm.S(t.b58),)),
               ("getSignerSet", (cm.L(-1),)), ("getApplyNonce", (cm.S(t.b58),)), ("getVersions", ()),
               ("getBootstrap", (cm.L(clock.now // DAY),)), ("getGenesis", ()), ("getSnapshot", ()), ("getChannels", ()),
               ("getTime", ()), ("getCertDone", (cm.S("Decision"), cm.S("100"))),
               ("getCertDone", (cm.S("VoteOutcome"), cm.S(f"{b.ids[t.label]}:0"))),
               ("getCertDone", (cm.S("RelayerFlag"), cm.S(f"{ATTEST}:{t.b58}:2:1")))]
    for g, a_ in getters:
        out.append(Call(g, None, g, a_, Answer(env.get(g, *a_))))
    return out


def _apply_args_at(env, w):
    b = _s["b"]
    nonce = int(env.get("getApplyNonce", cm.S(w.b58)))
    ws, ss = b.r.bind_sigs(w, 0, nonce)
    return (cm.S(w.evm), cm.S(w.signer(0)), cm.S(cm.b58(w.ret)), cm.S(renv.URL), cm.S(renv.API), cm.S(renv.VERSION),
            cm.S(ws), cm.S(ss))
