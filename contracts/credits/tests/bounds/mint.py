"""Bounds builder of CsUsdcMint (plan Task 21; spec §5.5b, §5.10, §5.11, §12.1): every bounded structure a public call
can reach, at its bound, and the methods and getters timed at that state on both executors.

The state at the bounds ("max"):
- a copy of 64 members (genesis of 3 founders; 41 rotations of 3-member sets, then SignerSet nonce N with the 64);
- the orphan table at its 128 entries: 126 wallets of 42 three-member sets, each marked four times in 7 days (twelve
  deposits per set, each with a different hash signed by one member: T = 2 dissenters are never reached), their 126 flags
  raised (the flag table is full: 126 of 128 entries are on), then the 2 first wallets of the 64 take the last two
  entries; every later mark on a full table is not recorded (and never refuses the call);
- the mint window: 1,030 mints in all (ids 0..1,029 by 7 signatures of the 64), so the last 256 records are kept and the
  last 1,024 orders; 128 of the kept records carry a second hash signed by 6 members (below T = 7);
- a mint with all 64 members' report within 10 minutes (the participation of the open epoch: 64 wallets);
- the vault view at the hour of the last batch; the reachable pending decisions (a raise of each of the 5 other
  parameters) left pending, a lowering and minDeposit applied; six channel ends and two snapshots.
Not reachable through public calls: more than 2 open epochs (the epoch closes at the first call after it: at most the current one
is open), 16 pending decisions (the keys Mint holds are 6) and 256 decision subjects; they are in the synthetic
StateBudgetTest worst case. Derived state: "mismatch" (an open conflict, for the `conflict` decision).

Timed: `mint` with 7 and with 64 signatures; `reportMintSigs` with 64 (new signers of the minted data; other data that
opens `mismatch`); `relay SignerSet` with 43 and 64 signatures; `relay Decision` (block, param, minDeposit, conflict);
every getter.
"""
import os
import sys

import certs
import contract as cm
from bounds import Answer, Call

_here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(_here, "..", "harness", "mint"))
import menv  # noqa: E402
import tenv  # noqa: E402

SMALL = "--small" in sys.argv
N = 64
SETS = 6 if SMALL else 42              # three-member sets (M0 included): 3 x SETS wallets with four marks each
MINTS = 70 if SMALL else 1_030         # deposits minted: the last 1,024 orders and 256 records are kept
OTHERS = 16 if SMALL else 128          # kept records with a second hash by 6 members
BATCH = 40 if SMALL else 200           # ids per vault view (the window over the vault's next deposit id is 256)
# the synthetic worst case of unit/mint/StateBudgetTest (245,383 B, Task 21) with a little room
state_target = 250_000
RELAYER = cm.key("mb-relayer")
TO = cm.key("mb-to")
_s = {}


def make(i):
    keys = certs.make_keys(1, f"mb-key-{i}")
    return keys[0], certs.Member(keys[0].address.lower(), cm.key(f"mb-node-{i}"),
                                 "0x" + certs.keccak(text=f"mb-evm-{i}")[:20].hex())


def group(first, n):
    ks, ms = zip(*(make(i) for i in range(first, first + n)))
    return list(ks), list(ms)


def signer(keys):
    return certs.TestSigner(keys, chain_id=137, bridge=menv.REG, vault=menv.VAULT)


K0, M0 = group(0, 3)
SET0 = "0x" + certs.struct_hash("SignerSet", certs.signer_set_values(0, M0, False)).hex()
consts = menv.consts_for(SET0)


def args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def relay(env, cert):
    return env.ok(RELAYER, "relay", *args(cert))


def t_signers(n):
    return list(range(min(n // 2 + 1, 7)))


def mint_cert(sg, did, signers=None):
    return sg.cert("Mint", [did, TO, 5_000_000, 0, menv.tx_hash(did)], signers=signers)


def other_cert(sg, did, n, signers=None):
    return sg.cert("Mint", [did, TO, 5_000_000, 0, certs.keccak(text=f"mb-other-{did}-{n}")], signers=signers)


class Ctx:
    def __init__(self):
        self.keys, self.members, self.sg, self.nonce = K0, M0, signer(K0), 0
        self.next = 0
        self.hour = 0

    def rotate(self, env, keys, members, signers=None):
        cert = self.sg.signer_set(self.nonce + 1, members, signers=signers)
        assert relay(env, cert) == "applied"
        self.keys, self.members, self.sg, self.nonce = keys, members, signer(keys), self.nonce + 1

    def mint(self, env, signers):
        did = self.next
        assert env.ok(RELAYER, "mint", *menv.mint_args(mint_cert(self.sg, did, signers))) == "applied"
        self.next += 1
        return did

    def report(self, env, did, cert):
        return env.ok(RELAYER, "reportMintSigs", *menv.mint_args(cert))

    def view(self, env, next_deposit):
        env.clock.advance(hours=1)
        cert = self.sg.cert("VaultView", [env.clock.now // 3_600_000, 0, next_deposit, menv.CAP, menv.DAILY, 0, False, 0],
                            signers=t_signers(len(self.members)))
        assert relay(env, cert) == "applied"


def decision(env, c, pid, kind, key, value, seq=1):
    """Signed by the majority of the copy (minDeposit: two thirds, spec §5.4)."""
    n = len(c.members)
    need = -(-2 * n // 3) if kind == menv.K_MIN_DEPOSIT else n // 2 + 1
    return c.sg.cert("Decision", [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value), env.clock.now],
                     f"{key}|{value}", signers=list(range(need)))


def build_max(env):
    clock = env.clock
    clock.set(max(clock.now, menv.T0))
    c = Ctx()
    _s["c"] = c
    assert relay(env, menv.genesis_cert(c.sg, M0, SET0)) == "applied"
    # 1. SETS three-member sets, four deposits each, every wallet marked four times (a different other hash by each member)
    first = 3
    for s in range(SETS):
        if s:
            ks, ms = group(first, 3)
            first += 3
            c.rotate(env, ks, ms, signers=[0, 1])
        for k in range(12):                         # four deposits per member, one dissenter each (T = 2 is not reached)
            did = c.mint(env, [0, 1])
            assert c.report(env, did, other_cert(c.sg, did, 1, [k % 3])) == "ok 0 1"
        c.view(env, c.next)
    # 2. the copy of 64 (T = 7)
    ks, ms = group(1000, N)
    c.rotate(env, ks, ms, signers=[0, 1])
    T = t_signers(N)
    # 3. the mint window: `total` deposits in batches below the vault's next deposit id + 256
    total = max(MINTS, c.next + (60 if SMALL else 300))
    c.view(env, c.next)
    while c.next < total:
        stop = min(total, c.next + BATCH)
        while c.next < stop:
            c.mint(env, T)
        c.view(env, c.next)
    # 4. a second hash by 6 members on kept records (the orphan table is full: those marks are not recorded)
    for did in range(total - 256 + 1 if not SMALL else total - 40, total - 256 + 1 + OTHERS if not SMALL
                     else total - 40 + OTHERS):
        assert c.report(env, did, other_cert(c.sg, did, 1, list(range(6)))).startswith("ok 0 ")
    # 5. the last mint reported by all 64 within 10 minutes: the participation of the open epoch, 64 wallets
    last = total - 1
    assert c.report(env, last, mint_cert(c.sg, last, None)) == f"ok {N - len(T)} 0"
    # 6. a conflict on the record before it (64 members sign other data), saved, then ended by `conflict`
    mm = total - 2
    assert c.report(env, mm, other_cert(c.sg, mm, 9, None)) == "mismatch"
    env.save("mismatch")
    h = env.get("getMismatch").split("|")[1]
    assert relay(env, decision(env, c, 1, menv.K_CONFLICT, str(mm), h)) == "applied"
    # 7. the pending raises and the lowering applied at once
    for pid, (k, v) in enumerate((("bridgeFee", "0.06"), ("conversionRate", "0.03"), ("conversionMin", "2"),
                                  ("conversionMax", "25"), ("swapFee", "0.002")), start=2):
        assert relay(env, decision(env, c, pid, menv.K_PARAM, k, v)).startswith("pending ")
    assert relay(env, decision(env, c, 10, menv.K_MIN_DEPOSIT, "", "6")) == "applied"
    c.view(env, c.next)
    assert env.get("getMismatch") == ""
    _s.update(mm=mm, last=last, total=total)


def many_text(cs):
    return "\n".join(f"{c.fields}#{c.sigs}" for c in cs)


def lines(word, n):
    return Answer("\n".join([word] * n))


def batch_calls(env, c, out):
    """mintMany and reportMany (spec §5.4), 64 signatures in one call. 16 entries of 4 signatures apply only on a copy of
    at most 7 (T = 4): the state "seven" is the state at the bounds after a SignerSet of seven."""
    sg, nid, T = c.sg, c.next, t_signers(N)
    last = _s["last"]

    def mints(signer_, n, signers):
        return env.S(many_text([mint_cert(signer_, nid + i, signers) for i in range(n)]))

    def reports(build, n, signers):
        return env.S(many_text([build(last - 2 - i, signers) for i in range(n)]))

    out += [
        Call("mintMany, 1 entry of 64 signatures", RELAYER, "mintMany", (mints(sg, 1, None),), Answer("applied")),
        Call("mintMany, 9 entries of 7 signatures", RELAYER, "mintMany", (mints(sg, 9, T),), lines("applied", 9)),
        Call("mintMany, 16 entries of 4 signatures, below T", RELAYER, "mintMany", (mints(sg, 16, list(range(4))),),
             lines("signature", 16)),
        Call("reportMany, 16 entries of 4 new signers of the minted data", RELAYER, "reportMany",
             (reports(lambda d, s: mint_cert(sg, d, s), 16, list(range(20, 24))),), lines("ok 4 0", 16)),
        Call("reportMany, 1 entry of 64 signatures on other data, opens mismatch", RELAYER, "reportMany",
             (reports(lambda d, s: other_cert(sg, d, 7, s), 1, None),), Answer("mismatch")),
    ]
    ks, ms = group(5000, 7)
    assert relay(env, sg.signer_set(c.nonce + 1, ms, signers=list(range(33)))) == "applied"
    env.save("seven")
    out.append(Call("mintMany, 16 entries of 4 signatures", RELAYER, "mintMany",
                    (mints(signer(ks), 16, list(range(4))),), lines("applied", 16), state="seven"))


def calls(env):
    c = _s["c"]
    sg = c.sg
    T = t_signers(N)
    nid = c.next
    mm, last, total = _s["mm"], _s["last"], _s["total"]
    nxt = c.members
    flag_node = cm.b58(M0[0].node)
    minted_hash = "0x" + certs.struct_hash("Mint", [menv.REG, mm, TO, 5_000_000, 0, menv.tx_hash(mm)]).hex()
    out = [
        Call("mint, 7 signatures", RELAYER, "mint", menv.mint_args(mint_cert(sg, nid, T)), Answer("applied")),
        Call("mint, 64 signatures", RELAYER, "mint", menv.mint_args(mint_cert(sg, nid, None)), Answer("applied")),
        Call("reportMintSigs, 64 signatures, new signers of the minted data", RELAYER, "reportMintSigs",
             menv.mint_args(mint_cert(sg, last - 3, None)), Answer(f"ok {N - len(T)} 0")),
        Call("reportMintSigs, 64 signatures on other data, opens mismatch", RELAYER, "reportMintSigs",
             menv.mint_args(other_cert(sg, last - 5, 7, None)), Answer("mismatch")),
        Call("relay SignerSet, 43 signatures", RELAYER, "relay",
             args(sg.signer_set(c.nonce + 1, nxt, signers=list(range(43)))), Answer("applied")),
        Call("relay SignerSet, 64 signatures", RELAYER, "relay", args(sg.signer_set(c.nonce + 1, nxt)),
             Answer("applied")),
        Call("relay Decision block, 33 signatures", RELAYER, "relay", args(decision(env, c, 50, menv.K_BLOCK, "", "")),
             Answer("applied")),
        Call("relay Decision param, a lowering", RELAYER, "relay",
             args(decision(env, c, 51, menv.K_PARAM, "bridgeFee", "0.04", seq=3)), Answer("applied")),
        Call("relay Decision minDeposit, two thirds", RELAYER, "relay",
             args(decision(env, c, 52, menv.K_MIN_DEPOSIT, "", "7", seq=2)), Answer("applied")),
        Call("relay Decision conflict", RELAYER, "relay",
             args(decision(env, c, 53, menv.K_CONFLICT, str(mm), minted_hash)),
             Answer("applied"), state="mismatch"),
    ]
    getters = [("getState", ()), ("getParams", ()), ("getMint", (env.L(last),)), ("getMintedBelow", ()),
               ("getOrder", (env.L(last),)), ("getOrdersFrom", (env.L(total - 100), env.I(100))), ("getMismatch", ()),
               ("getFlag", (env.S(flag_node), env.I(8))), ("getParticipation", (env.L(0),)), ("getVaultView", ()),
               ("getSignerSet", (env.L(-1),)), ("getGenesis", ()), ("getSnapshot", ()), ("getChannels", ()),
               ("getTime", ()), ("getCertDone", (env.S("Mint"), env.S(str(last)))),
               ("getCertDone", (env.S("Decision"), env.S("2")))]
    for g, a in getters:
        out.append(Call(g, None, g, a, Answer(env.get(g, *a))))
    hundred = env.S(",".join(str(last - i) for i in range(min(100, last))))
    for g, a in (("getMintsFrom", (env.L(total - 100), env.I(100))), ("getCertsDone", (env.S("Mint"), hundred))):
        out.append(Call(g, None, g, a, Answer(env.get(g, *a))))
    batch_calls(env, c, out)
    return out
