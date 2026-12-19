"""Bounds builder of CsUsdcGov (plan Task 33; spec §5.9.3, §5.11, §12.1): the proposals, the slash records and the reserve lists at
their bounds, and the methods and getters timed at that state on both executors.

The state at the bounds ("max"), through public calls only:
- a copy of 64 members (genesis of 3 founders, SignerSet nonce 1 of the 64): the majority is 33, two thirds 43;
- 64 slash records (a Slashed at 33 signatures each; "s63" is saved before the last one);
- 16 executed proposals (33 votes each, executed after the 14 days) plus one more passed and not yet executed ("exec");
- 30 open proposals (23 general, 3 in the reserved slots, 4 lists) and one passed (the bound is 32 open, the 32nd is the timed `propose`), four of them reimburse proposals holding a 16-entry list,
  each with `VOTES` yes votes; the channel ends and two snapshots.
Not reachable through public calls at a reasonable cost (the synthetic StateBudgetTest holds them, 163,946 B): 64 votes on each
of the 32 open proposals, 256 subjects, 16 versions.

Timed: `propose`, `vote`, `execute`, `attachReserveList`, `relay Slashed` with 33 and with 64 signatures (applied at "s63", refused
`limit` at "max"), `relay SignerSet` with 64, every getter.
"""
import os
import sys

import certs
import contract as cm
from bounds import Answer, Call, Refused

_here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(_here, "..", "harness", "gov"))
sys.path.insert(0, os.path.join(_here, "..", "harness", "token"))
import govenv  # noqa: E402

SMALL = "--small" in sys.argv
N = 64
VOTES = 6 if SMALL else 20
EXECUTED = 3 if SMALL else 16
SLASHES = 16 if SMALL else 64
# the synthetic worst case of unit/gov/StateBudgetTest (163,946 B) with a little room
state_target = 170_000
RELAYER = cm.key("gb-relayer")
DAY = govenv.DAY
_s = {}


def make(i):
    keys = certs.make_keys(1, f"gb-key-{i}")
    return keys[0], certs.Member(keys[0].address.lower(), cm.key(f"gb-node-{i}"),
                                 "0x" + certs.keccak(text=f"gb-evm-{i}")[:20].hex())


def group(first, n):
    ks, ms = zip(*(make(i) for i in range(first, first + n)))
    return list(ks), list(ms)


def signer(keys):
    return certs.TestSigner(keys, chain_id=137, bridge=govenv.REG, vault=govenv.VAULT)


K0, M0 = group(0, 3)
SET0 = "0x" + certs.struct_hash("SignerSet", certs.signer_set_values(0, M0, False)).hex()
consts = govenv.consts_for(SET0)


def args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def relay(env, cert):
    return env.ok(RELAYER, "relay", *args(cert))


def slashed_cert(sg, ms, clock, i, signers):
    return sg.cert("Slashed", [i, cm.key(f"gb-slashed-{i}"), ms[0].signer, clock.now, cm.key(f"gb-prover-{i}"), 10_000_000 + i],
                   signers=signers)


def listing(i):
    keyed = sorted(cm.key(f"gb-payee-{i}-{k}") for k in range(16))
    text = ",".join(f"{cm.b58(k)}:1.000000" for k in keyed)
    return text, "0x" + certs.payload_hash(text).hex()


def build_max(env):
    clock = env.clock
    clock.set(max(clock.now, govenv.T0))
    sg0 = signer(K0)
    assert relay(env, govenv.genesis_cert(sg0, M0, SET0)) == "applied"
    ks, ms = group(1000, N)
    assert relay(env, sg0.signer_set(1, ms, signers=[0, 1])) == "applied"
    sg = signer(ks)
    maj = list(range(N // 2 + 1))
    node = [m.node for m in ms]
    nid = [0]

    def propose(i, kind, key, value):
        r = env.ok(node[i], "propose", cm.S(kind), cm.S(key), cm.S(value))
        assert r == nid[0], (r, nid[0])
        nid[0] += 1
        return r

    def vote(i, pid, yes=True):
        return env.ok(node[i], "vote", cm.L(pid), cm.B(yes))
    # 16 proposals that pass (33 yes) and wait for the end of the vote; the last stays unexecuted ("exec")
    done = []
    for k in range(EXECUTED + 1):
        pid = propose(k % N, "param", "swapFee", f"0.00{k % 9 + 1}")
        done.append(pid)
        for i in range(N // 2 + 1):
            vote(i, pid)
    # the slashes arrive while they wait
    for i in range(1, SLASHES):
        assert relay(env, slashed_cert(sg, ms, clock, i, maj)) == "applied"
    env.save("s63")
    assert relay(env, slashed_cert(sg, ms, clock, SLASHES, maj)) == "applied"
    clock.set(clock.now + 14 * DAY)
    for pid in done[:-1]:
        assert env.ok(RELAYER, "execute", cm.L(pid)) == "executed"
    # 31 open proposals, 3 per creator at most, four reimburse proposals with their lists
    lists = []
    for k in range(4):
        text, h = listing(k)
        pid = propose(k, "reserve", cm.b58(cm.key(f"gb-owner-{k}")), "reimburse|" + h)
        env.ok(RELAYER, "attachReserveList", cm.L(pid), cm.S(text))
        lists.append(pid)
    opens = list(lists)
    for k in range(23):             # the general slots: 28 open at most with the passed one and the lists
        opens.append(propose(4 + k // 3, "param", "bridgeFee", f"0.0{k % 9 + 1}"))
    for k in range(3):              # the reserved slots: risk-lowering kinds, the block and the conflict
        opens.append(propose(12 + k, "price", "", "0.010000"))
    for pid in opens:
        for i in range(40, 40 + VOTES):
            vote(i, pid, yes=(i % 2 == 0))
    _s.update(sg=sg, ms=ms, ks=ks, done=done, opens=opens, lists=lists, next=nid[0])


def calls(env):
    sg, ms, opens, done = _s["sg"], _s["ms"], _s["opens"], _s["done"]
    node = [m.node for m in ms]
    target = opens[5]
    yes_now = len([i for i in range(40, 40 + VOTES) if i % 2 == 0])
    text, _ = listing(9)
    out = [
        Call("propose block (31 open, 48 records)", node[60], "propose", (cm.S("block"), cm.S(""), cm.S("")), Answer(_s["next"])),
        Call("vote yes", node[2], "vote", (cm.L(target), cm.B(True)), Answer(f"pending {yes_now + 1}")),
        Call("execute (33 yes, 64 members)", RELAYER, "execute", (cm.L(done[-1]),), Answer("executed")),
        Call("attachReserveList refused (the list is attached)", RELAYER, "attachReserveList", (cm.L(opens[0]), cm.S(text)),
             Refused("state: no list to attach")),
        Call("relay Slashed, 33 signatures (applied)", RELAYER, "relay",
             args(slashed_cert(sg, ms, env.clock, 500, list(range(N // 2 + 1)))), Answer("applied"), state="s63"),
        Call("relay Slashed, 64 signatures (applied)", RELAYER, "relay",
             args(slashed_cert(sg, ms, env.clock, 501, list(range(N)))), Answer("applied"), state="s63"),
        Call("relay Slashed, 33 signatures (64 records, none pooled: limit)", RELAYER, "relay",
             args(slashed_cert(sg, ms, env.clock, 502, list(range(N // 2 + 1)))),
             Answer("applied") if SMALL else Refused("limit: slashes")),
        Call("relay SignerSet, 64 signatures", RELAYER, "relay", args(sg.signer_set(2, ms)), Answer("applied")),
    ]
    getters = [("getState", ()), ("getProposal", (env.L(target),)), ("getDecision", (env.L(done[0]),)), ("getBandParams", ()),
               ("getSlash", (env.L(5),)), ("getApproved", ()), ("getSignerSet", (env.L(-1),)), ("getGenesis", ()),
               ("getSnapshot", ()), ("getChannels", ()), ("getTime", ()),
               ("getCertDone", (env.S("Slashed"), env.S("5"))), ("getCertDone", (env.S("SignerSet"), env.S("1")))]
    for g, a in getters:
        out.append(Call(g, None, g, a, Answer(env.get(g, *a))))
    return out
