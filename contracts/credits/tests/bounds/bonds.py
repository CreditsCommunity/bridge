"""Bounds builder of CsUsdcBonds (plan Task 14; spec §5.6.1, §5.11, §12.1): every bounded structure at its bound
through public calls, and the methods and getters timed at that state on both executors.

The state at the bounds ("max"):
- a copy of 64 members: a genesis of 30 founders (a set 0 of 64 does not fit the 4,096 B payload of Genesis), then
  SignerSet 1 of 64 (the 30 founders, 29 bonded applicants, 5 keys with no bond) and SignerSet 2, which drops one
  bonded member X for a sixth unbonded key; X left, the vault view shows it, 31 days passed (its BondClear is due);
- 64 bond records: 30 founders and 28 members with 16 keys each, X, 4 slashed bonds not yet settled, one inert bond
  never listed (idle, 16 keys);
- 2,048 signer keys: 960 of the founders, applicants (X among them) and the inert bond, 256 slashed lives (4 keys each, 5 for the first 64: 1,088, kept). Since
  revision 9.10 (I-1) the 52 locked, never-listed lives withdrawn after leaving free their keys (their wallet records stay,
  M5), so the table is filled by slashed lives, which keep them;
- 2,048 wallet records: the bonded wallets and the rest by RelayerStatus for wallets with no bond (statusSeq, N7);
- 64 deposits; 256 slash records (252 settled by appeal and returnSlash, 4 not); 4 executed payout lists of 16
  entries (a `pool` and three keyed reimbursements); a lowering `bond` decision (excessReleaseAt on every bond);
  five channel ends and two snapshots.
Derived states: "cleared" (X's BondClear applied) for withdrawBond of a former member; "decisions" (the decision
table at its 256 subjects: 251 block keys, so Bonds is blocked) for the decision relays; "lazy16" (16 pending
decisions, the bound, all due: four `reimburse` lists of 16 and 12 `bondRelease`) for one lazy run.

Timed: `relay SignerSet` (nonce 3) with 43 and 64 signatures; `relay FalseClaim` with 33 and 64 (a member slashed,
the oldest settled slash record evicted); `relay BondClear` with 43 and 64; `relay VaultView`, `relay RelayerStatus`,
`relay Decision` (a reserve list, the 257th subject (evicting an idle one), a known subject); `withdrawBond` (a former member after
BondClear; the inert bond freeing its keys and wallet record); `payReserve` (a reimbursement spending the slashes
oldest first); `slashUnbound`; `releaseExcessBond`; `appeal`; `bindBond` (full key table: `limit`); `bindUpdate`;
`lockBond`; `leaveBond`; `payable bond`; `withdrawBondDeposit` (also at "lazy16": its lazy run applies the 16
decisions); every getter.
"""
import os
import sys

import certs
import contract as cm
from bounds import Answer, Call, Refused

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "harness", "bonds"))
import benv  # noqa: E402

N = 64
FOUNDERS = 30
OTHERS = 29                                  # bonded members besides the founders (X among them)
UNBONDED = 6
DAY = benv.DAY
# the synthetic worst case of unit/bonds/StateBudgetTest (397,016 B, Task 14) with a little room
state_target = 400_000
consts = benv.consts()

RELAYER = cm.key("bb-relayer")
PAID = "1000.000000"                         # payReserve's and releaseExcessBond's answers (BigDecimal, scale 6)
EXCESS = "10000.000000"
_s = {}


def args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def sizes(env):
    if env.small:
        return {"keys": 2, "statuses": 20, "slashes": 12, "unsettled": 4, "batch": 6, "lives": 2, "skeys": 1, "sextra": 0}
    return {"keys": 16, "statuses": None, "slashes": 256, "unsettled": 4, "batch": 34, "lives": 52, "skeys": 4, "sextra": 64}


class B:
    """The builder's calls on both jars (env), with benv's relayers and certificates."""

    def __init__(self, env):
        self.env = env
        self.signer = None
        self.status_seq = 0

    def ok(self, who, method, *a):
        return self.env.ok(who, method, *a)

    def relay(self, cert):
        return self.ok(RELAYER, "relay", *args(cert))

    def pay(self, r, amount="100000"):
        self.ok(r.node, "payable", cm.D(amount), cm.h.v_bytes(b"bond"))

    def bind(self, r, key=0, nonce=0):
        ws, ss = r.bind_sigs(key, nonce)
        self.ok(r.node, "bindBond", cm.S(r.b58), cm.S(r.evm), cm.S(r.signer(key)), cm.S(cm.b58(r.ret)), cm.L(nonce),
                cm.S(ws), cm.S(ss))

    def update_args(self, r, key, nonce):
        ws, ss = r.bind_sigs(key, nonce)
        return cm.S(r.b58), cm.S(r.signer(key)), cm.S(cm.b58(r.ret)), cm.L(nonce), cm.S(ws), cm.S(ss)

    def bonded(self, r, keys, lock=True):
        self.pay(r)
        self.bind(r)
        for k in range(1, keys):
            self.ok(r.node, "bindUpdate", *self.update_args(r, k, k))
        if lock:
            self.ok(r.node, "lockBond")
        return r

    def leave_args(self, r, nonce):
        return cm.S(r.b58), cm.L(nonce), cm.S(r.leave_sig(nonce))

    def decision(self, pid, kind, key, value, seq=1, signers=None):
        return self.signer.cert("Decision", [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value),
                                             self.env.clock.now], f"{key}|{value}", signers=signers)

    def view(self, nonce):
        h = self.env.clock.now // benv.HOUR
        return self.relay(self.signer.cert("VaultView", [h, 1, 0, 0, 0, nonce, False, 0], signers=list(range(7))))


def majority(n):
    return list(range(n // 2 + 1))


def restore(env, label):
    states, now = env._run.snap[label]
    env._run.pair.set_state(states)
    env.clock.set(now)


def reimburse(wallets):
    text = ",".join(f"{cm.b58(w)}:1000.000000" for w in sorted(wallets))
    return f"reimburse|0x{certs.payload_hash(text).hex()}|{text}"


def build_max(env):
    n = sizes(env)
    clock = env.clock
    b = B(env)
    # 1. 30 founders with 16 keys each (before the genesis: bindUpdate is open), the genesis signed by all
    founders = [b.bonded(benv.Relayer(f"bbf{i}"), n["keys"], lock=False) for i in range(FOUNDERS)]
    set0 = [r.member() for r in founders]
    s0, gen = benv.Env(None, clock, c=object()).genesis_cert(founders)
    b.signer = s0
    assert b.relay(gen) == "applied"
    # 2. wallets with a status only (majority of the 30: 16 signatures)
    bonded_wallets = FOUNDERS + OTHERS + 1 + n["slashes"] + n["lives"]
    statuses = n["statuses"] if n["statuses"] is not None else 2048 - bonded_wallets
    for i in range(statuses):
        b.status_seq += 1
        b.relay(s0.cert("RelayerStatus", [b.status_seq, 0, cm.key(f"bb-st-{i}"), benv.RS_APPLIED, cm.key("bb-ret"), 0, 0],
                        signers=majority(FOUNDERS)))
    # 3. slashes in batches: bound, locked, proven (FalseClaim at a majority of 30), appealed, returned 60 days later;
    #    the last 4 stay unsettled (their bond records stay)
    fid = 0
    unsettled = []
    left = n["slashes"]
    while left > 0:
        k = min(n["batch"], left)
        batch = []
        for _ in range(k):
            sk = n["skeys"] + (1 if fid < n["sextra"] else 0)
            r = b.bonded(benv.Relayer(f"bbs{fid}", sk), sk)
            assert b.relay(s0.cert("FalseClaim", [fid, r.signer(), 0, b"\x11" * 32, cm.key("bb-prover"), clock.now],
                                   signers=majority(FOUNDERS))) == "applied"
            batch.append((fid, r))
            fid += 1
        left -= k
        if left == 0:
            unsettled = [r for _, r in batch[-n["unsettled"]:]]
            batch = batch[:-n["unsettled"]]
        for sid, r in batch:
            b.ok(r.node, "appeal", cm.L(sid), cm.S("0x" + "ab" * 32))
        clock.advance(days=60)
        for sid, _ in batch:
            b.ok(RELAYER, "returnSlash", cm.L(sid))
    _s["fid"] = fid
    # 4. locked lives withdrawn after leaving: their keys are freed (I-1), their wallet records stay (M5)
    #    (in batches of 30: the founders and the 4 unsettled slashed bonds hold 34 of the 64 records)
    lives = []
    while len(lives) < n["lives"]:
        batch = [b.bonded(benv.Relayer(f"bbw{len(lives) + i}"), n["keys"])
                 for i in range(min(30, n["lives"] - len(lives)))]
        for r in batch:
            b.ok(RELAYER, "leaveBond", *b.leave_args(r, n["keys"]))
        clock.advance(days=30)
        for r in batch:
            b.ok(r.node, "withdrawBond")
        lives += batch
    # 5. 29 bonded applicants (locked) and one inert bond never listed
    others = [b.bonded(benv.Relayer(f"bbo{i}"), n["keys"]) for i in range(OTHERS)]
    inert = b.bonded(benv.Relayer("bbi"), n["keys"], lock=False)
    # 6. SignerSet 1 of 64: others[0] with a key never bound (slashUnbound), 5 unbonded keys; then SignerSet 2 without
    #    X = others[1] (a sixth unbonded key in its place); X leaves; the vault view shows it
    loose = certs.make_keys(UNBONDED, "bb-loose")
    lm = [certs.Member(k.address.lower(), cm.key(f"bb-loose-{i}"), k.address.lower()) for i, k in enumerate(loose)]
    ms1 = set0 + [others[0].member(17)] + [r.member() for r in others[1:]] + lm[:5]
    ks1 = [r.keys[0] for r in founders] + [others[0].keys[17]] + [r.keys[0] for r in others[1:]] + loose[:5]
    assert b.relay(b.signer.signer_set(1, ms1, signers=list(range(16)))) == "applied"
    b.signer = certs.TestSigner(ks1, chain_id=benv.CHAIN, bridge=benv.REG, vault=benv.VAULT)
    x = others[1]
    i = ms1.index(x.member())
    ms2, ks2 = list(ms1), list(ks1)
    ms2[i], ks2[i] = lm[5], loose[5]
    assert b.relay(b.signer.signer_set(2, ms2, signers=list(range(33)))) == "applied"
    b.signer = certs.TestSigner(ks2, chain_id=benv.CHAIN, bridge=benv.REG, vault=benv.VAULT)
    b.ok(RELAYER, "leaveBond", *b.leave_args(x, n["keys"]))
    clock.advance(hours=1)
    assert b.view(2) == "applied"
    # 7. 64 deposits; a lowering bond decision (two thirds of 64: 43); four reserve lists of 16 (executed 7 days on)
    nr = benv.Relayer("bbnew")
    b.pay(nr, "90000")                                              # bindBond's deposit at the new bondAmount
    for i in range(63):
        b.ok(cm.key(f"bb-dep-{i}"), "payable", cm.D("10000"), cm.h.v_bytes(b"bond"))
    two3 = list(range(43))                                          # plain two thirds of 64 (BondClear)
    bar = list(range(N))                                            # bond/reserve: two thirds of N + atStake (C-2), all of them
    assert b.relay(b.decision(1, benv.K_BOND, "", "90000.000000", signers=bar)) == "applied"
    lists = [("pool", 2)] + [(r.b58, 3 + j) for j, r in enumerate(unsettled[:3])]
    for key, pid in lists:
        payees = [cm.key(f"bb-payee-{pid}-{j}") for j in range(16)]
        assert b.relay(b.decision(pid, benv.K_RESERVE, key, reimburse(payees), signers=bar)).startswith("pending")
    clock.advance(days=31)
    assert b.view(2) == "applied"                                   # the lazy run applies the four lists
    assert env.get("getBounds").split("|")[5] == "4/4"
    clock.advance(hours=1)                                          # the timed VaultView is of the current hour
    _s.update(nr=nr, founders=founders, others=others, x=x, inert=inert, unsettled=unsettled, ms2=ms2, full=not env.small,
              lives=lives)
    # derived states, then back to "max"
    env.save("base")
    assert b.relay(b.signer.cert("BondClear", [x.node, 2, benv.canonical_at(bond(env, x))], signers=two3)) == "applied"
    env.save("cleared")
    restore(env, "base")
    for j in range(251):
        assert b.relay(b.decision(100 + j, benv.K_BLOCK, f"k{j}", "", signers=majority(N))) == "applied"
    assert env.get("getBounds").split("|")[7] == "256/256"
    env.save("decisions")
    restore(env, "base")
    lazy16(env, b, founders, unsettled, ms2)
    restore(env, "base")
    _s["signer"] = b.signer


def lazy16(env, b, founders, unsettled, ms2):
    """The derived state "lazy16": 16 pending decisions (the bound, Decisions.MAX_PENDING) all due, for one lazy run.
    The four executed lists are cancelled (two thirds, at once), Bonds is blocked, SignerSet 3 drops 11 founders (the
    vault view shows it), 365 days pass and a view of an empty vault arrives; then four `reimburse` lists of 16 entries
    and 12 `bondRelease` (the 11 founders, `final`) wait 7 days. Back to "base" after."""
    clock = env.clock
    signer = b.signer
    two3 = list(range(43))
    for j, pid in enumerate((2, 3, 4, 5)):
        assert b.relay(b.decision(500 + j, benv.K_RESERVE, str(pid), "cancel", signers=list(range(N)))) == "applied"
    assert b.relay(b.decision(600, benv.K_BLOCK, "", "", signers=majority(N))) == "applied"
    out = founders[FOUNDERS - 11:]
    fresh = certs.make_keys(11, "bb-lazy")
    ms3 = list(ms2)
    ks3 = list(signer.keys)
    for j, r in enumerate(out):
        i = ms3.index(r.member())
        ms3[i] = certs.Member(fresh[j].address.lower(), cm.key(f"bb-lazy-{j}"), fresh[j].address.lower())
        ks3[i] = fresh[j]
    assert b.relay(signer.signer_set(3, ms3, signers=list(range(33)))) == "applied"
    b.signer = certs.TestSigner(ks3, chain_id=benv.CHAIN, bridge=benv.REG, vault=benv.VAULT)
    clock.advance(hours=1)
    assert b.view(3) == "applied"                                   # removedFromVaultAt of the 11
    clock.advance(days=365)
    h = clock.now // benv.HOUR
    assert b.relay(b.signer.cert("VaultView", [h, 0, 0, 0, 0, 3, False, 0], signers=list(range(7)))) == "applied"
    lists = [("pool", 2)] + [(r.b58, 3 + j) for j, r in enumerate(unsettled[:3])]
    for key, pid in lists:
        payees = [cm.key(f"bb-lazy-payee-{pid}-{j}") for j in range(16)]
        assert b.relay(b.decision(700 + pid, benv.K_RESERVE, key, reimburse(payees), seq=2, signers=list(range(N)))).startswith(
            "pending")
    for j, r in enumerate(out):
        assert b.relay(b.decision(800 + j, benv.K_BOND_RELEASE, r.b58, "", signers=majority(N))).startswith("pending")
    assert b.relay(b.decision(820, benv.K_BOND_RELEASE, "final", "", signers=majority(N))).startswith("pending")
    assert env.get("getBounds").split("|")[6] == "16/16"
    clock.advance(days=7)
    env.save("lazy16")
    # the path: one call's lazy run applies all 16 (checked once here, timed in calls)
    b.ok(cm.key("bb-dep-5"), "withdrawBondDeposit")
    assert env.get("getBounds").split("|")[5:7] == ["4/4", "0/16"]
    assert env.get("getRelease", cm.S("final")).endswith("|1")
    assert env.get("getRelease", cm.S(out[0].b58)).endswith("|1")
    b.signer = signer


def bond(env, r):
    t = env.get("getBond", cm.S(r.b58)).split("|")
    return {"exitAt": t[9], "removedAt": t[10]}


def calls(env):
    n = sizes(env)
    b = B(env)
    b.signer = _s["signer"]
    s = b.signer
    f, o, x, inert, un = _s["founders"], _s["others"], _s["x"], _s["inert"], _s["unsettled"]
    full = _s["full"]
    clock = env.clock
    fid = _s["fid"]
    at = benv.canonical_at(bond(env, x))
    target = o[2]                                                    # a locked member with 16 keys
    fc = [fid, target.signer(), 0, b"\x11" * 32, cm.key("bb-prover"), clock.now]
    clear = [x.node, 2, at]
    nr = _s["nr"]
    getters = [("getState", ()), ("getBounds", ()), ("getAccounts", ()), ("getParams", ()), ("getReserve", ()),
               ("getVaultView", ()), ("getSnapshot", ()), ("getChannels", ()), ("getGenesis", ()), ("getTime", ()),
               ("getSignerSet", (cm.L(-1),)), ("getBond", (cm.S(f[0].b58),)), ("getBondDeposit", (cm.S(cm.b58(cm.key("bb-dep-3"))),)),
               ("getKey", (cm.S(f[5].signer(3)),)), ("getSlash", (cm.L(fid - 1),)), ("getRelease", (cm.S(f[0].b58),)),
               ("getCertDone", (cm.S("RelayerStatus"), cm.S(f"{cm.b58(cm.key('bb-st-3'))}:4"))),
               ("getCertDone", (cm.S("Decision"), cm.S("2"))), ("getCertDone", (cm.S("FalseClaim"), cm.S("5"))),
               ("getCertDone", (cm.S("BondClear"), cm.S(f"{x.b58}:2")))]
    out = [
        Call("relay SignerSet, 43 signatures", RELAYER, "relay", args(s.signer_set(3, _s["ms2"], signers=list(range(43)))),
             Answer("applied")),
        Call("relay SignerSet, 64 signatures", RELAYER, "relay", args(s.signer_set(3, _s["ms2"])), Answer("applied")),
        Call("relay FalseClaim, 33 signatures (slash, evicting a settled record)", RELAYER, "relay",
             args(s.cert("FalseClaim", fc, signers=list(range(33)))), Answer("applied")),
        Call("relay FalseClaim, 64 signatures", RELAYER, "relay", args(s.cert("FalseClaim", fc)), Answer("applied")),
        Call("relay BondClear, 43 signatures", RELAYER, "relay", args(s.cert("BondClear", clear, signers=list(range(43)))),
             Answer("applied")),
        Call("relay BondClear, 64 signatures", RELAYER, "relay", args(s.cert("BondClear", clear)), Answer("applied")),
        Call("relay VaultView, 64 signatures", RELAYER, "relay",
             args(s.cert("VaultView", [clock.now // benv.HOUR, 1, 0, 0, 0, 2, False, 0])), Answer("applied")),
        Call("relay RelayerStatus, 64 signatures", RELAYER, "relay",
             args(s.cert("RelayerStatus", [5000, 0, f[0].node, benv.RS_ACTIVE, f[0].ret, 0, 0])), Answer("applied")),
        Call("relay Decision reserve prover, 64 signatures (limit: 4 lists)", RELAYER, "relay",
             args(b.decision(9, benv.K_RESERVE, f"{fid - 1}:p", "prover")), Refused("limit: payouts")),
        # the table is full; the five subjects of the earlier phases are idle for 14 d + 1 h, so the new one evicts the longest idle
        # (the scan of the 256, the worst case of the room() step; with none idle it would be `limit: too many subjects`)
        Call("relay Decision, the 257th subject (evicting an idle one)", RELAYER, "relay",
             args(b.decision(400, benv.K_BLOCK, "k999", "")), Answer("applied"), state="decisions"),
        Call("relay Decision, a known subject at 256", RELAYER, "relay",
             args(b.decision(401, benv.K_BLOCK, "k7", "", seq=2)), Answer("applied"), state="decisions"),
        Call("withdrawBond, a former member after BondClear", x.node, "withdrawBond", (), Answer(0), state="cleared"),
        Call("withdrawBond, the inert bond (frees 16 keys and its wallet record)", inert.node, "withdrawBond", (),
             Answer(0)),
        Call("payReserve, a reimbursement over 256 slashes", RELAYER, "payReserve", (cm.L(2), cm.I(15)),
             Answer(PAID)),
        Call("slashUnbound (P1: refused while the 2,048 keys are full)" if full else "slashUnbound", RELAYER,
             "slashUnbound", (cm.S(o[0].b58),), Refused("limit: keys") if full else Answer(fid)),
        Call("releaseExcessBond", RELAYER, "releaseExcessBond", (cm.S(f[0].b58),), Answer(EXCESS)),
        Call("appeal (after its 30 days)", un[3].node, "appeal", (cm.L(fid - 1), cm.S("0x" + "cd" * 32)),
             Refused("time: appeal")),
        Call("bindBond, full tables (the idle bond found, the key table full)", nr.node, "bindBond",
             (cm.S(nr.b58), cm.S(nr.evm), cm.S(nr.signer()), cm.S(cm.b58(nr.ret)), cm.L(0), cm.S(nr.bind_sigs(0, 0)[0]),
              cm.S(nr.bind_sigs(0, 0)[1])), Refused("limit: keys") if full else Answer("bound")),
        Call("bindUpdate, full key table", f[0].node, "bindUpdate", b.update_args(f[0], 18, 18),
             Refused("limit: keys") if full else Answer("applied")),
        Call("lockBond", inert.node, "lockBond", (), Answer(0)),
        Call("leaveBond", RELAYER, "leaveBond", b.leave_args(f[3], 30), Answer("leaving")),
        Call("payable bond, a full deposit table: the stalest evicted", cm.key("bb-late"), "payable",
             (cm.D("90000"), cm.h.v_bytes(b"bond")), Answer("bond 90000.000000")),
        Call("withdrawBondDeposit", cm.key("bb-dep-5"), "withdrawBondDeposit", (), Answer(0)),
        Call("withdrawBondDeposit, its lazy run applying 16 due decisions (4 lists of 16, 12 bondRelease)",
             cm.key("bb-dep-5"), "withdrawBondDeposit", (), Answer(0), state="lazy16"),
    ]
    for g, a in getters:
        out.append(Call(g, None, g, a, Answer(env.get(g, *a))))
    return out
