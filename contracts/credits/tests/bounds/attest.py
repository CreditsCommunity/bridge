"""Bounds builder of CsUsdcAttest (plan Task 28; spec §5.9.1, §5.11, §12.1): every bounded structure a public call can reach,
at its bound, and the methods and getters timed at that state on both executors.

The state at the bounds ("max"), through public calls only:
- a copy of 64 members (genesis of 3 founders, their majority relaying the 64 RelayerStatus of the future members, then
  SignerSet nonce 1 of the 64), so the mirror holds 64 records (all Active) and T = 7, the majority 33;
- the report window: 22 days of the 30 before today, each a list of 128 wallets in 2 chunks of 64 accepted at T = 7 and, per
  chunk 0, three more hashes from three other members (4 hashes at that key), the 22 lists drawn from 1,024 wallets (the
  `recentTrusted` bound); 7 further days with chunk 0 accepted and waiting for chunk 1; the first of the 22 days has chunk 1
  at 6 of 7 submissions (the timed call completes it) and so also waits: the 8 waiting bodies. Thirty complete days and 8
  waiting bodies do not fit the 30-day window together: the synthetic StateBudgetTest holds the 30;
- the conditions of yesterday and today for 64 subjects, every member's entry (63 definite values, its own `uuuu`) from all
  64 members but one (relayer 63 has not yet submitted today), every element decided true, one dissenter (relayer 62, all
  `0` on both days: 63 divergences), so the cells of 2 x 64 x 4 elements are set; the participation of the open epoch for 64
  wallets; the ConditionsDay of the first of the days, emitted;
- 16 versions (15 admitted, one retiring), the three parameters changed (a stricter value applied, a looser one pending),
  the channel ends, two snapshots.
Not reachable through public calls at a reasonable cost: 128 flags (30 decided days per wallet; unit-tested, with the
synthetic worst case), 256 decision subjects (the keys Attest holds make at most 36), 2 open epochs (the epoch closes at the
first call after it), 256 tombstones; they are in the synthetic StateBudgetTest.

Timed: `attest` completing a 128-wallet report (chunk 1 at T), `attest` conditions for 63 subjects, `relay RelayerStatus` with
64 signatures, `relay SignerSet` with 64, `relay Decision` (block, param pending, admitVersion, retireVersion; 33 signatures);
every getter.
"""
import os
import sys

import certs
import contract as cm
from bounds import Answer, Call

_here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(_here, "..", "harness", "attest"))
sys.path.insert(0, os.path.join(_here, "..", "harness", "token"))
import aenv  # noqa: E402

SMALL = "--small" in sys.argv
N = 64
DAY = aenv.DAY
DAYS = 3 if SMALL else 22              # complete report days
WAITING = 2 if SMALL else 8            # days with chunk 0 accepted and chunk 1 missing, the first of the complete ones included
SUBMITTERS = 9 if SMALL else 64        # members that submit the conditions of each day
# the synthetic worst case of unit/attest/StateBudgetTest (209,030 B, Task 28) with a little room
state_target = 215_000
RELAYER = cm.key("ab-relayer")
_s = {}


def make(i):
    keys = certs.make_keys(1, f"ab-key-{i}")
    return keys[0], certs.Member(keys[0].address.lower(), cm.key(f"ab-node-{i}"),
                                 "0x" + certs.keccak(text=f"ab-evm-{i}")[:20].hex())


def group(first, n):
    ks, ms = zip(*(make(i) for i in range(first, first + n)))
    return list(ks), list(ms)


def signer(keys):
    return certs.TestSigner(keys, chain_id=137, bridge=aenv.REG, vault=aenv.VAULT)


K0, M0 = group(0, 3)
SET0 = "0x" + certs.struct_hash("SignerSet", certs.signer_set_values(0, M0, False)).hex()
consts = aenv.consts_for(SET0)


def args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def relay(env, cert):
    return env.ok(RELAYER, "relay", *args(cert))


def wallets(day_index):
    """The 128 wallets of a report day: 8 groups of 128 over 1,024 wallets, so the window holds at most 1,024."""
    g = day_index % 8
    return list(range(128 * g, 128 * g + 128))


def chunk(day, idx, ws, other=0):
    """chunk idx (0 or 1) of the report of day: the 128 wallets sorted by key, 64 each; other > 0 a different list (same size)."""
    keys = sorted(aenv.wallet(w + 10_000 * other) for w in ws)
    lh = certs.keccak(b"".join(keys))
    part = keys[64 * idx:64 * idx + 64]
    return f"{day}|{idx}|2|0x{lh.hex()}|" + ",".join(cm.b58(k) for k in part)


def conditions_payload(me, subjects):
    return ",".join(f"{100 + s}:" + ("uuuu" if s == me else "1111" if me != 62 else "0000") for s in subjects)


def build_max(env):
    clock = env.clock
    clock.set(max(clock.now, aenv.T0))
    sg0 = signer(K0)
    assert relay(env, aenv.genesis_cert(sg0, M0, SET0)) == "applied"
    ks, ms = group(1000, N)
    for i in range(N):                              # the 64 future members' statuses, at the founders' majority
        cert = sg0.cert("RelayerStatus", [i + 1, 100 + i, ms[i].node, aenv.ACTIVE, cm.key(f"ab-cs-{i}"), 0, 0], signers=[0, 1])
        assert relay(env, cert) == "applied"
    assert relay(env, sg0.signer_set(1, ms, signers=[0, 1])) == "applied"
    sg = signer(ks)
    today = clock.now // DAY
    # report days: day today - k
    for k in range(1, DAYS + WAITING):
        day = today - k
        ws = wallets(k)
        c0, c1 = chunk(day, 0, ws), chunk(day, 1, ws)
        for i in range(7):
            assert env.ok(ms[i].node, "attest", cm.L(day), cm.S("participation"), cm.S(c0), cm.S(aenv.VERSION)).startswith(("pending", "accepted"))
        if k <= DAYS:
            for i in range(7 - (1 if k == 1 else 0)):       # day today - 1 stays one short of T on chunk 1
                env.ok(ms[i].node, "attest", cm.L(day), cm.S("participation"), cm.S(c1), cm.S(aenv.VERSION))
            for o in range(1, 4):                            # three more hashes at the key of chunk 0
                env.ok(ms[6 + o].node, "attest", cm.L(day), cm.S("participation"), cm.S(chunk(day, 0, ws, o)),
                       cm.S(aenv.VERSION))
    # conditions: yesterday and today, every member but relayer 63 (today)
    subjects = list(range(N))
    for day in (today - 1, today):
        for me in range(SUBMITTERS):
            if day == today and me == N - 1:
                continue
            p = conditions_payload(me, subjects)
            env.ok(ms[me].node, "attest", cm.L(day), cm.S("conditions"), cm.S(p), cm.S(aenv.VERSION))
    # the dissenter's days and the next day: the ConditionsDay of yesterday is emitted by the first call of tomorrow
    # decisions: 14 more versions admitted (16 with the genesis one), one retired, a stricter and a looser parameter
    pid = [0]

    def decide(kind, key, value, seq=1):
        pid[0] += 1
        cert = sg.cert("Decision", [pid[0], kind, seq, certs.payload_hash(key), certs.payload_hash(value), env.clock.now],
                       f"{key}|{value}", signers=list(range(N // 2 + 1)))
        return relay(env, cert)
    for v in range(15):
        assert decide(aenv.K_ADMIT, f"9.{v}.0", "") == "applied"
    assert decide(aenv.K_RETIRE, "9.0.0", "") == "applied"
    assert decide(aenv.K_PARAM, "minDonors", "3") == "applied"
    assert decide(aenv.K_PARAM, "delegationMin", "600000") == "applied"
    assert decide(aenv.K_PARAM, "delegationMin", "500000", seq=2).startswith("pending ")
    assert decide(aenv.K_PARAM, "maxDonorShare", "0.5") == "applied"
    assert decide(aenv.K_PARAM, "maxDonorShare", "0.9", seq=2).startswith("pending ")
    # the first call of tomorrow emits the ConditionsDay of both days (relayer 0 attests tomorrow's, of a subject it is not)
    clock.advance(days=1)
    env.ok(ms[0].node, "attest", cm.L(today + 1), cm.S("conditions"), cm.S("101:uuuu"), cm.S(aenv.VERSION))
    _s.update(sg=sg, ms=ms, ks=ks, today=today, pid=pid[0])


def calls(env):
    sg, ms, today = _s["sg"], _s["ms"], _s["today"]
    last = _s["pid"]
    day1 = today - 1
    ws1 = wallets(1)
    out = [
        Call("attest participation, the 7th chunk 1 completes a 128-wallet report", ms[6].node, "attest",
             (cm.L(day1), cm.S("participation"), cm.S(chunk(day1, 1, ws1)), cm.S(aenv.VERSION)), Answer("accepted")),
        Call("attest conditions, 63 subjects", ms[N - 1].node, "attest",
             (cm.L(today), cm.S("conditions"), cm.S(conditions_payload(N - 1, range(N))), cm.S(aenv.VERSION)),
             Answer("accepted")),
        Call("relay RelayerStatus, 64 signatures", RELAYER, "relay",
             args(sg.cert("RelayerStatus", [500, 100, ms[0].node, aenv.ACTIVE, cm.key("ab-cs-0"), 0, 0])), Answer("applied")),
        Call("relay SignerSet, 64 signatures", RELAYER, "relay", args(sg.signer_set(2, ms)), Answer("applied")),
    ]
    for label, kind, key, value, seq, want in (
            ("block", aenv.K_BLOCK, "", "", 1, "applied"),
            ("param, a looser value pending", aenv.K_PARAM, "minDonors", "2", 2, None),
            ("retireVersion", aenv.K_RETIRE, "9.1.0", "", 1, "applied")):
        cert = sg.cert("Decision", [last + 1, kind, seq, certs.payload_hash(key), certs.payload_hash(value), env.clock.now],
                       f"{key}|{value}", signers=list(range(N // 2 + 1)))
        if want is None:
            want = "pending " + str(env.clock.now + 7 * DAY)
        out.append(Call(f"relay Decision {label}, 33 signatures", RELAYER, "relay", args(cert), Answer(want)))
        last += 1
    getters = [("getState", ()), ("getConditions", (env.L(163),)), ("getAttestation", (env.S("participation"), env.L(day1), env.I(0))),
               ("getTrust", (env.S(cm.b58(aenv.wallet(5))),)), ("getReportDays", ()), ("getParams", ()), ("getVersions", ()),
               ("getConditionsDay", (env.L(today),)), ("getFlag", (env.S(cm.b58(ms[1].node)), env.I(2))),
               ("getParticipation", (env.L(0),)), ("getSignerSet", (env.L(-1),)), ("getGenesis", ()), ("getSnapshot", ()),
               ("getChannels", ()), ("getTime", ()), ("getCertDone", (env.S("RelayerStatus"), env.S(f"{cm.b58(ms[0].node)}:1"))),
               ("getCertDone", (env.S("Decision"), env.S("2")))]
    for g, a in getters:
        out.append(Call(g, None, g, a, Answer(env.get(g, *a))))
    return out
