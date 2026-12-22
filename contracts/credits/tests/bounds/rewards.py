"""Bounds builder of CsUsdcRewards (plan Task 31a; spec §5.9.2, §5.11, §12.1): the accounting of one epoch at its bounds, and
the methods and getters timed at that state on both executors.

The state at the bounds ("max"), through public calls only:
- a copy of 64 members (genesis of 3 founders, their majority relaying the 64 RelayerStatus of the future members, then
  SignerSet nonce 1 of the 64): the mirror holds 64 records (all Active), T = 7, the majority 33;
- the epoch 0 ended: the Participation of Attest (5), Tally (6) and Mint (9) for the 64 wallets, at the majority (33
  signatures); the Payees of every member, 16 payees each (T signatures), the lists all different;
- `closeAccounting(0)` driven to its end: the plan of 64 csReturns and the payee parts as the money allows (the 10^6 ppb floor
  keeps it at most 1,024 wallets), the Payout parts on the `payouts` end, the closed epoch; the states "pre-close" (before the
  first call) and "last" (before the call that completes the close) are saved for timing;
- 16 versions (15 admitted, one retiring), the ownerShare changed (a cut applied, a raise pending), the channel ends, two
  snapshots.
Not reachable through public calls at a reasonable cost (the synthetic StateBudgetTest holds them): 128 flags (a flag per
wallet with 2 epochs low), 256 decision subjects, 256 tombstones.

Timed: `closeAccounting` (first call, the call that completes it), `relay Participation` with 33 signatures, `relay Payees` with
7, `relay RelayerStatus` with 64 signatures, `relay SignerSet` with 64, `relay Decision` (block, param, admitVersion); every getter.
"""
import os
import sys

import certs
import contract as cm
from bounds import Answer, Call

_here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(_here, "..", "harness", "rewards"))
sys.path.insert(0, os.path.join(_here, "..", "harness", "token"))
import rwenv  # noqa: E402

SMALL = "--small" in sys.argv
N = 64
PAYEES = 4 if SMALL else 16
# the synthetic worst case of unit/rewards/StateBudgetTest (184,156 B, plan of 1,024 entries) with a little room
state_target = 190_000
RELAYER = cm.key("rb-relayer")
EPOCH = rwenv.EPOCH
_s = {}


def make(i):
    keys = certs.make_keys(1, f"rb-key-{i}")
    return keys[0], certs.Member(keys[0].address.lower(), cm.key(f"rb-node-{i}"),
                                 "0x" + certs.keccak(text=f"rb-evm-{i}")[:20].hex())


def group(first, n):
    ks, ms = zip(*(make(i) for i in range(first, first + n)))
    return list(ks), list(ms)


def signer(keys):
    return certs.TestSigner(keys, chain_id=137, bridge=rwenv.REG, vault=rwenv.VAULT)


K0, M0 = group(0, 3)
SET0 = "0x" + certs.struct_hash("SignerSet", certs.signer_set_values(0, M0, False)).hex()
consts = rwenv.consts_for(SET0)


def args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def relay(env, cert):
    return env.ok(RELAYER, "relay", *args(cert))


def wallet(i):
    return cm.key(f"rb-wallet-{i}")


def part_cert(sg, ms, epoch, source, done=10, expected=10):
    p = ",".join(f"{cm.b58(m.node)}:{0 if source == 6 else done}:{0 if source == 6 else expected}" for m in ms)
    return sg.cert("Participation", [epoch, source, certs.payload_hash(p)], p, signers=list(range(N // 2 + 1)))


def payees_cert(sg, ms, epoch, i):
    # the list's order: whole CS descending (a payee a relayer sends the most to first)
    p = ",".join(f"{cm.b58(wallet(100 * i + k))}:{100 - k}" for k in range(PAYEES))
    return sg.cert("Payees", [epoch, ms[i].node, certs.payload_hash(p)], p, signers=list(range(7)))


def build_max(env):
    clock = env.clock
    clock.set(max(clock.now, rwenv.T0))
    sg0 = signer(K0)
    assert relay(env, rwenv.genesis_cert(sg0, M0, SET0)) == "applied"
    ks, ms = group(1000, N)
    for i in range(N):
        cert = sg0.cert("RelayerStatus", [i + 1, 100 + i, ms[i].node, rwenv.ACTIVE, cm.key(f"rb-cs-{i}"), 0, 0], signers=[0, 1])
        assert relay(env, cert) == "applied"
    assert relay(env, sg0.signer_set(1, ms, signers=[0, 1])) == "applied"
    sg = signer(ks)
    clock.set(rwenv.T0 + EPOCH + 1)
    for src in (rwenv.SRC_ATTEST, rwenv.SRC_MINT, rwenv.SRC_TALLY):
        assert relay(env, part_cert(sg, ms, 0, src)) == "applied"
    for i in range(N):
        assert relay(env, payees_cert(sg, ms, 0, i)) == "applied"
    pid = [0]

    def decide(kind, key, value, seq=1):
        pid[0] += 1
        cert = sg.cert("Decision", [pid[0], kind, seq, certs.payload_hash(key), certs.payload_hash(value), env.clock.now],
                       f"{key}|{value}", signers=list(range(N // 2 + 1)))
        return relay(env, cert)
    for v in range(15):
        assert decide(rwenv.K_ADMIT, f"9.{v}.0", "") == "applied"
    assert decide(rwenv.K_RETIRE, "9.0.0", "") == "applied"
    assert decide(rwenv.K_PARAM, "ownerShare", "0.1") == "applied"
    assert decide(rwenv.K_PARAM, "ownerShare", "0.4", seq=2).startswith("pending ")
    env.save("pre-close")
    answers = []
    while True:
        r = env.ok(RELAYER, "closeAccounting", cm.L(0))
        answers.append(r)
        if r == "done":
            break
        assert r == "more" and len(answers) < 40, answers
        env.save("last")
    _s.update(sg=sg, ms=ms, ks=ks, pid=pid[0], rounds=len(answers))


def calls(env):
    sg, ms = _s["sg"], _s["ms"]
    last = _s["pid"]
    out = [
        Call("closeAccounting, the first call (eligibility of 64 members)", RELAYER, "closeAccounting", (cm.L(0),),
             Answer("more"), state="pre-close"),
        Call("closeAccounting, the call that completes the close", RELAYER, "closeAccounting", (cm.L(0),),
             Answer("done"), state="last"),
        Call("relay Participation, 33 signatures (done)", RELAYER, "relay", args(part_cert(sg, ms, 0, rwenv.SRC_MINT)),
             Refused_done()),
        Call("relay RelayerStatus, 64 signatures", RELAYER, "relay",
             args(sg.cert("RelayerStatus", [500, 100, ms[0].node, rwenv.ACTIVE, cm.key("rb-cs-0"), 0, 0])), Answer("applied")),
        Call("relay SignerSet, 64 signatures", RELAYER, "relay", args(sg.signer_set(2, ms)), Answer("applied")),
    ]
    for label, kind, key, value, seq, want in (
            ("block", rwenv.K_BLOCK, "", "", 1, "applied"),
            ("param cut", rwenv.K_PARAM, "ownerShare", "0.05", 3, "applied"),
            ("retireVersion", rwenv.K_RETIRE, "9.1.0", "", 1, "applied")):
        cert = sg.cert("Decision", [last + 1, kind, seq, certs.payload_hash(key), certs.payload_hash(value), env.clock.now],
                       f"{key}|{value}", signers=list(range(N // 2 + 1)))
        out.append(Call(f"relay Decision {label}, 33 signatures", RELAYER, "relay", args(cert), Answer(want)))
        last += 1
    getters = [("getState", ()), ("getAccounting", (env.L(0),)), ("getPayout", (env.L(0), env.I(0))), ("getParams", ()),
               ("getFlag", (env.S(cm.b58(ms[1].node)), env.I(1))), ("getSignerSet", (env.L(-1),)), ("getGenesis", ()),
               ("getSnapshot", ()), ("getChannels", ()), ("getTime", ()),
               ("getCertDone", (env.S("RelayerStatus"), env.S(f"{cm.b58(ms[0].node)}:1"))),
               ("getCertDone", (env.S("Decision"), env.S("2"))), ("getCertDone", (env.S("Participation"), env.S("0:9")))]
    for g, a in getters:
        out.append(Call(g, None, g, a, Answer(env.get(g, *a))))
    return out


def Refused_done():
    from bounds import Refused
    return Refused("done: epoch closed")
