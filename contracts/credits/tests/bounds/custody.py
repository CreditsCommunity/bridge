"""Bounds builder of CsUsdcCustody (plan Task 23; spec §5.6.1, §5.6.2, §5.6.4, §5.11): every bounded structure a public
call can reach, at its bound, and the methods and getters timed at that state on both executors.

The state at the bounds ("max"), built with the bucket variant WITHDRAWAL_BUCKET = 4 (the roots of 4,096 records are
one full fold of 1,024 bucket roots; the proof path of a folded id has 12 siblings instead of the deployed 18):
- 4,100 withdrawals (ids 0..4,099) by Burn certificates of the first three-member set: one fold root, 4 bucket roots
  after it, 4..7 kept records in full (the deployed 256-511 are in the synthetic StateBudgetTest worst case);
- the signer history at its 2,048 keys: 32 sets of 64 new keys (the 32nd fills it, 3 of its 64 keys do not fit and are
  counted), the copy of the last set (N = 64);
- 256 false claims by keys of the early sets (kept records, age beyond 200 s): the ring is full, the next falseId is 256;
- a pending decision (`creditsConfirmations` raised to 12, then lowered to 11: pending 7 days), the channels and two snapshots.
Not reachable through public calls: 16 pending decisions and 256 subjects (Custody holds one key); 1,023 bucket roots
with 256 folds together; they are in the synthetic worst case (unit/custody/StateBudgetTest, 313,652 B).

Timed: `relay Burn` with 33 and with 64 signatures; `proveFalseSignature` with a fold path, with a kept record;
`relay SignerSet` with 43 and 64 signatures at N = 64; `relay Decision`; every getter. `relayMany` with one entry of 64
signatures, and with 16 entries of 4 signatures, all applied: that one needs a copy of at most 7, so it runs at "seven",
the state at the bounds after a SignerSet of seven members.
"""
import os
import sys

import certs
import contract as cm
from bounds import Answer, Call

_here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(_here, "..", "harness", "custody"))
import cenv  # noqa: E402

SMALL = "--small" in sys.argv
BURNS = 40 if SMALL else 4_100
SETS = 3 if SMALL else 32
CLAIMS = 12 if SMALL else 256
# the synthetic worst case of unit/custody/StateBudgetTest (313,652 B, Task 23) with a little room
state_target = 320_000
RELAYER = cm.key("cb-relayer")
ALICE = cenv.ALICE
PROVER = cm.key("cb-prover")
_s = {}


def make_set0():
    keys = certs.make_keys(3, "cb-key-0")
    return keys, cenv.members(keys)


K0, M0 = make_set0()
SET0 = "0x" + certs.struct_hash("SignerSet", certs.signer_set_values(0, M0, False)).hex()
consts = cenv.consts_for(SET0, WITHDRAWAL_BUCKET="4")


def args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def relay(env, cert):
    return env.ok(RELAYER, "relay", *args(cert))


def signer(keys):
    return certs.TestSigner(keys, chain_id=137, bridge=cenv.REG, vault=cenv.VAULT)


def build_max(env):
    clock = env.clock
    clock.set(max(clock.now, cenv.T0))
    sg = signer(K0)
    assert relay(env, cenv.genesis_cert(sg, M0, SET0)) == "applied"
    # 1. the withdrawals, at N = 3 (a majority is 2)
    for w in range(BURNS):
        assert relay(env, sg.cert("Burn", cenv.burn_values(w, ALICE, 1_000_000 + w), signers=[0, 1])) == "applied"
    # 2. the history: SETS sets of 64 new keys (the first by 2 of 3, the others by a majority, 33 of 64)
    keysets = [list(K0)]
    nonce = 0
    for s in range(SETS):
        ks = certs.make_keys(64, f"cb-set-{s}")
        cert = sg.signer_set(nonce + 1, cenv.members(ks), signers=[0, 1] if nonce == 0 else list(range(33)))
        assert relay(env, cert) == "applied"
        nonce += 1
        sg = signer(ks)
        keysets.append(ks)
    # 3. 256 false claims over kept records, by keys of the early sets, after the proof depth
    clock.advance(minutes=10)
    last = BURNS - 1
    n = 0
    for ks in keysets:
        for k in ks:
            if n >= CLAIMS:
                break
            sig = cenv.claim_sig(k, last, 0, cenv.EVM, 9_000_000 + n)
            r = env.call(PROVER, "proveFalseSignature", *cenv.prove_args(last, 0, cenv.EVM, 9_000_000 + n, sig))
            if r["ok"]:
                n += 1                      # a key that did not fit in the history is `proof`: skipped
    assert n == CLAIMS, n
    # 4. a pending decision (a lowering of the depth waits 7 days)
    assert relay(env, decision(env, sg, 1, "creditsConfirmations", "12")).startswith("applied")
    assert relay(env, decision(env, sg, 2, "creditsConfirmations", "11", seq=2)).startswith("pending ")
    _s.update(sg=sg, nonce=nonce, keysets=keysets, last=last, nclaims=n)


def decision(env, sg, pid, key, value, seq=1):
    return sg.cert("Decision", [pid, 1, seq, certs.payload_hash(key), certs.payload_hash(value), env.clock.now], f"{key}|{value}",
                   signers=list(range(33)))


def burns_text(sg, nid, n, sigs):
    """The entries of relayMany: n Burn certificates from nid on, each signed by the first `sigs` keys."""
    cs = [sg.cert("Burn", cenv.burn_values(nid + i, ALICE, 1_000_000 + nid + i), signers=list(range(sigs)))
          for i in range(n)]
    return "\n".join(f"{c.fields}#{c.sigs}" for c in cs)


def calls(env):
    sg, nonce, keysets, last = _s["sg"], _s["nonce"], _s["keysets"], _s["last"]
    n = len(sg.keys)
    # unused keys of the early sets (the claims went to the first CLAIMS keys in order): from the last set that is
    # recorded and untouched
    unused = keysets[-2]
    folded = 5
    if BURNS >= 4_096:
        leaves = [cenv.claim_leaf(w, 0, cenv.EVM, 1_000_000 + w) for w in range(4_096)]
        sib = cenv.merkle_path(leaves, folded)
        path = cenv.path_hex(leaves[folded], sib)
    else:
        leaves = [cenv.claim_leaf(w, 0, cenv.EVM, 1_000_000 + w) for w in range(4)]
        folded = 1
        path = cenv.path_hex(leaves[1], cenv.merkle_path(leaves, 1))
    nid = BURNS
    nxt = [m for m in cenv.members(certs.make_keys(64, "cb-next"))]

    def burn(i, who):
        return sg.cert("Burn", cenv.burn_values(nid, ALICE, 1_000_000 + nid), signers=list(range(i)) if who else None)

    def prove_call(label, k, wid, units, p):
        sig = cenv.claim_sig(k, wid, 0, cenv.EVM, units)
        return Call(label, PROVER, "proveFalseSignature", cenv.prove_args(wid, 0, cenv.EVM, units, sig, p),
                    Answer(_s["nclaims"]))

    out = [
        Call("relay Burn, 33 signatures", RELAYER, "relay", args(burn(33, True)), Answer("applied")),
        Call("relay Burn, 64 signatures", RELAYER, "relay", args(burn(64, False)), Answer("applied")),
        prove_call("proveFalseSignature, fold path" if BURNS >= 4_096 else "proveFalseSignature, bucket path",
                   unused[0], folded, 9_500_000, path),
        prove_call("proveFalseSignature, kept record", unused[1], last, 9_500_001, ""),
        Call("relay SignerSet, 43 signatures", RELAYER, "relay",
             args(sg.signer_set(nonce + 1, nxt, signers=list(range(43)))), Answer("applied")),
        Call("relay SignerSet, 64 signatures", RELAYER, "relay", args(sg.signer_set(nonce + 1, nxt)),
             Answer("applied")),
        Call("relay Decision param, 33 signatures", RELAYER, "relay", args(decision(env, sg, 3, "creditsConfirmations", "13", 3)),
             Answer("applied")),
    ]
    assert n == 64
    getters = [("getState", ()), ("getParams", ()), ("getWithdrawal", (env.L(nid - 1),)),
               ("getWithdrawalsFrom", (env.L(nid - 8), env.I(100))), ("getWithdrawalRoot", (env.L(BURNS // 4 - 1),)),
               ("getWithdrawalFoldRoot", (env.L(0),)), ("getNextWithdrawalId", ()),
               ("claimHash", (env.L(0), env.I(0), env.S(cenv.EVM), env.D("1.000000"), env.S(""), env.S(""))),
               ("getFalseClaim", (env.L(_s["nclaims"] - 1),)),
               ("getFalseClaimOf", (env.S("0x" + "00" * 20),)),
               ("getSignerHistory", (env.I(1950), env.I(100))), ("getHistoryInfo", ()),
               ("getSignerSet", (env.L(-1),)), ("getGenesis", ()), ("getSnapshot", ()), ("getChannels", ()),
               ("getTime", ()), ("getCertDone", (env.S("Burn"), env.S(str(last)))),
               ("getCertDone", (env.S("Decision"), env.S("2")))]
    for g, a in getters:
        out.append(Call(g, None, g, a, Answer(env.get(g, *a))))
    hundred = env.S(",".join(str(last - i) for i in range(100 if last >= 100 else last)))
    out.append(Call("getCertsDone, 100 keys", None, "getCertsDone", (env.S("Burn"), hundred),
                    Answer(env.get("getCertsDone", env.S("Burn"), hundred))))
    out.append(Call("relayMany Burn, 1 entry of 64 signatures", RELAYER, "relayMany",
                    (env.S("Burn"), env.S(burns_text(sg, nid, 1, 64))), Answer("applied")))
    ks = certs.make_keys(7, "cb-seven")
    assert relay(env, sg.signer_set(nonce + 1, cenv.members(ks), signers=list(range(33)))) == "applied"
    env.save("seven")
    out.append(Call("relayMany Burn, 16 entries of 4 signatures", RELAYER, "relayMany",
                    (env.S("Burn"), env.S(burns_text(signer(ks), nid, 16, 4))),
                    Answer("\n".join(["applied"] * 16)), state="seven"))
    return out
