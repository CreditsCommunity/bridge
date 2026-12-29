"""Bonds: deposits, binding in any order, keys, the lock, statuses and the applicant releases (plan Task 12; spec
§5.6.3 items 1-3 and 6, §5.4 RelayerStatus, §7.11 channels)."""
from decimal import Decimal

import certs
import contract as cm
import eip712
from benv import (Env, Relayer, consts, emitted, sig, REG, CHAIN, AMOUNT, RS_APPLIED, RS_ACTIVE, RS_INACTIVE, RS_EXITING, RS_SLASHED, RS_REJECTED,
                  RS_CANCELLED)

CS = Decimal(AMOUNT)


def linked(deploy, clock, n=3):
    b = Env(deploy, clock)
    f = b.founders(n)
    b.genesis(f)
    return b, f


def locked_applicant(b, label="a0"):
    a = b.bonded(Relayer(label))
    b.c.ok(a.node, "lockBond")
    return a


def withdraws(b, r, amount=CS):
    res = b.c.call(r.node, "withdrawBond")
    assert res["ok"], res["error"]
    assert emitted(res) == [(cm.b58(r.ret), amount)]
    assert b.bond(r) == {}


def test_bond_refused_above_amount(deploy, clock):
    b = Env(deploy, clock)
    a = Relayer("a0")
    b.c.fails(a.node, "payable", cm.D("100000.000001"), cm.h.v_bytes(b"bond"), prefix="bond")
    b.c.fails(a.node, "payable", cm.D("9999.999999"), cm.h.v_bytes(b"bond"), prefix="bond")   # below the minimum
    b.c.fails(a.node, "payable", cm.D("10000"), cm.h.v_bytes(b"ask|1"), prefix="state")
    assert b.pay(a, "90000") == "bond 90000.000000"
    b.c.fails(a.node, "payable", cm.D("10000.000001"), cm.h.v_bytes(b"bond"), prefix="bond")
    assert b.pay(a, "10000") == "bond 100000.000000"
    assert b.c.get("getBondDeposit", cm.S(a.b58)) == f"100000.000000|{clock.now}"
    assert b.c.get("getAccounts") == "0.000000|100000.000000|0.000000"


def test_deposit_table_64_stale_eviction_emits(deploy, clock):
    b = Env(deploy, clock)
    rs = [Relayer(f"d{i}") for i in range(65)]
    for i, r in enumerate(rs[:64]):
        b.pay(r, "10000")
        clock.advance(ms=1)
    b.c.fails(rs[64].node, "payable", cm.D("10000"), cm.h.v_bytes(b"bond"), prefix="limit")
    # a wallet that pays the whole bond at once takes the place of the smallest young deposit (review F2 M-4)
    whole = Relayer("d-whole")
    res = b.c.call(whole.node, "payable", cm.D("100000"), cm.h.v_bytes(b"bond"))
    assert res["ok"] and len(emitted(res)) == 1 and emitted(res)[0][1] == Decimal(10000)
    gone = next(r for r in rs[:64] if r.b58 == emitted(res)[0][0])
    assert b.c.get("getBondDeposit", cm.S(gone.b58)) == "" and b.state()["deposits"] == 64
    stalest = rs[1] if gone is rs[0] else rs[0]
    clock.advance(days=7)
    res = b.c.call(rs[64].node, "payable", cm.D("10000"), cm.h.v_bytes(b"bond"))
    assert res["ok"] and emitted(res) == [(stalest.b58, Decimal(10000))]
    assert b.c.get("getBondDeposit", cm.S(stalest.b58)) == ""
    assert b.state()["deposits"] == 64


def test_withdraw_bond_deposit_any_time(deploy, clock):
    b = Env(deploy, clock)
    a = Relayer("a0")
    b.pay(a, "50000")
    res = b.c.call(a.node, "withdrawBondDeposit")                # at once: no 7-day lock (spec 9.7)
    assert res["ok"] and emitted(res) == [(a.b58, Decimal(50000))]
    b.c.fails(a.node, "withdrawBondDeposit", prefix="bond")
    f = b.founders(3)
    b.genesis(f)
    b.pay(a, "20000")
    res = b.c.call(a.node, "withdrawBondDeposit")
    assert res["ok"] and emitted(res) == [(a.b58, Decimal(20000))]


def test_bond_inert_until_lock_bond(deploy, clock):
    """Review C-1: a bond bound before or after the genesis, not a set-0 bond, is not locked by membership; a
    FalseClaim and slashUnbound naming it throw `state`; a RelayerStatus updates only statusSeq; withdrawable at any
    time; lockBond() makes it reachable."""
    b = Env(deploy, clock)
    f = b.founders(3)
    before = b.bonded(Relayer("a0"))
    b.genesis(f)
    after = b.bonded(Relayer("a1"))
    ms = [r.member() for r in f + [before, after]]
    assert b.signer_set(1, ms, [r.keys[0] for r in f + [before, after]])[0] == "applied"
    for a in (before, after):
        assert b.bond(a)["locked"] == "0"                         # membership locks nothing
        assert b.refused(b.false_claim(a.signer(0)), "state") == "state: inert"
        assert b.c.fails(b.relayer, "slashUnbound", cm.S(a.b58), prefix="state") == "state: inert"
        assert b.status(a, 10 + len(a.label), RS_ACTIVE) == "applied"
        assert b.bond(a)["status"] == "-1" and b.bond(a)["statusSeq"] == str(10 + len(a.label))
    withdraws(b, before)                                          # inert: at any time, even a member
    b.c.ok(after.node, "lockBond")
    assert b.c.fails(b.relayer, "slashUnbound", cm.S(after.b58), prefix="state") == "state: bound"   # reachable
    assert b.c.relay(b.relayer, b.false_claim(after.signer(0))) == "applied"     # reachable: slashed (Task 13)
    assert b.status(after, 20, RS_ACTIVE) == "applied"
    assert b.bond(after)["status"] == str(RS_ACTIVE)
    b.c.fails(after.node, "withdrawBond", prefix="state")         # a locked member keeps its bond


def test_member_with_inert_bond_listed_unbonded(deploy, clock):
    b = Env(deploy, clock)
    f = b.founders(3)
    b.genesis(f, signers=[0, 1])                                  # spec 9.8: the third did not sign
    assert b.state()["unbonded"] == [f[2].b58]
    a = b.bonded(Relayer("a0"))
    b.signer_set(1, [r.member() for r in f + [a]], [r.keys[0] for r in f + [a]])
    assert sorted(b.state()["unbonded"]) == sorted([f[2].b58, a.b58])
    b.c.ok(a.node, "lockBond")
    assert b.state()["unbonded"] == [f[2].b58]
    assert b.state()["unboundKeys"] == []


def test_bind_bond_both_signatures_exact_deposit(deploy, clock):
    b = Env(deploy, clock)
    a = Relayer("a0")
    b.pay(a, "90000")
    b.c.fails(a.node, "bindBond", *b.bind_args(a), prefix="bond")                       # not the exact amount
    b.pay(a, "10000")
    ws, ss = a.bind_sigs(0, 0)
    b.c.fails(a.node, "bindBond", *b.bind_args(a, signer_sig=""), prefix="signature")    # both mandatory
    b.c.fails(a.node, "bindBond", *b.bind_args(a, wallet_sig=ss, signer_sig=ws), prefix="signature")
    b.c.fails(a.node, "bindBond", *b.bind_args(a, nonce=1, wallet_sig=ws, signer_sig=ss), prefix="signature")
    assert b.bind(a) == "bound"                                   # by the node wallet itself
    bond = b.bond(a)
    assert (bond["evmWallet"], bond["csReturn"], bond["bondCs"], bond["locked"]) == (a.evm, cm.b58(a.ret),
                                                                                       "100000.000000", "0")
    assert b.c.get("getBondDeposit", cm.S(a.b58)) == ""
    assert b.c.get("getKey", cm.S(a.signer(0))) == f"{a.b58}|{clock.now}|0|0"
    assert b.c.get("getAccounts") == "100000.000000|0.000000|0.000000"


def test_bind_any_order(deploy, clock):
    """H1, N5: Registry's Binds reach Bonds in any order; a key is bound once; csReturn only from a newer nonce."""
    b = Env(deploy, clock)
    a = b.bonded(Relayer("a0"))                                   # nonce 0, key 0
    ret2, ret3 = cm.key("b-ret-2"), cm.key("b-ret-3")
    assert b.update(a, 2, 2, ret2) == "applied"                   # the later rotation first
    assert b.update(a, 1, 1) == "applied"                         # the earlier one after
    assert b.bond(a)["csReturn"] == cm.b58(ret2) and b.bond(a)["bindNonce"] == "2"
    k1 = b.c.get("getKey", cm.S(a.signer(1))).split("|")
    assert k1[0] == a.b58 and k1[1] == k1[2]                      # bound, already replaced when it arrived
    assert b.c.get("getKey", cm.S(a.signer(2))).split("|")[2] == "0"   # current
    b.c.fails(a.node, "bindUpdate", *b.update_args(a, 1, 1), prefix="done")
    b.c.fails(a.node, "bindUpdate", *b.update_args(a, 1, 3, ret3, wallet_only=True), prefix="signature")
    assert b.update(a, 2, 3, ret3, wallet_only=True) == "applied"  # setRelayerReturn: walletSig alone, current key
    assert b.bond(a)["csReturn"] == cm.b58(ret3)
    other = b.bonded(Relayer("a1"))
    ws, ss = a.bind_sigs(1, 9)
    b.c.fails(other.node, "bindUpdate", cm.S(other.b58), cm.S(a.signer(1)), cm.S(cm.b58(other.ret)), cm.L(9),
              cm.S(ws), cm.S(ss), prefix="signature")             # signed by another evmWallet


def test_keys_per_bond_record_16_new_life_resets(deploy, clock):
    b = Env(deploy, clock)
    a = b.bonded(Relayer("a0"))
    for k in range(1, 16):
        b.update(a, k, k)
    b.c.fails(a.node, "bindUpdate", *b.update_args(a, 16, 16), prefix="limit")
    withdraws(b, a)                                               # before the genesis: at any time
    b.pay(a)
    # table stuffing 1a (Task 14): the inert life's keys went and its wallet record with them, nonce floor included;
    # a new life starts at the node wallet's own bindBond, at life 0
    assert b.c.get("getBounds").split("|")[3] == "0/2048"
    b.bind(a, 16, 15)
    assert b.c.get("getKey", cm.S(a.signer(16))).endswith("|0")
    b.update(a, 17, 17)
    assert b.c.get("getKey", cm.S(a.signer(3))) == ""              # life 0 was inert: its keys were freed


def test_certificate_never_binds(deploy, clock):
    b, f = linked(deploy, clock)
    stranger = Relayer("x0")
    assert b.status(f[0], 1, RS_ACTIVE, ret=cm.key("b-evil")) == "applied"
    assert b.bond(f[0])["csReturn"] == cm.b58(f[0].ret)
    # a set naming a key Bonds never bound: applied (the vault's rule) but the key stays unbound
    ms = [f[0].member(5)] + [r.member() for r in f[1:]] + [stranger.member()]
    b.signer_set(1, ms, [f[0].keys[5]] + [r.keys[0] for r in f[1:]] + [stranger.keys[0]])
    assert b.c.get("getKey", cm.S(f[0].signer(5))) == ""
    assert sorted(b.state()["unboundKeys"]) == sorted([f[0].b58, stranger.b58])


def test_csreturn_bridge_address_refused(deploy, clock):
    b = Env(deploy, clock)
    a = Relayer("a0")
    b.pay(a)
    own = b.c.address
    for bad in (own, cm.b58(bytes(32))):
        b.c.fails(a.node, "bindBond", *b.bind_args(a, ret=certs.b58decode(bad)), prefix="address")
    b.bind(a)
    f = b.founders(3)
    b.genesis(f)
    token = cm.key("b-token")
    b.c.fails(a.node, "bindUpdate", *b.update_args(a, 0, 1, token, wallet_only=True), prefix="address")
    b.c.fails(a.node, "bindUpdate", *b.update_args(a, 0, 1, cm.key("bonds-registry"), wallet_only=True),
              prefix="address")


def test_withdraw_before_genesis_any_time(deploy, clock):
    b = Env(deploy, clock)
    a = b.bonded(Relayer("a0"))
    withdraws(b, a)
    b.c.fails(a.node, "withdrawBond", prefix="state")
    assert b.c.get("getAccounts") == "0.000000|0.000000|0.000000"


def test_status_seq_survives_compaction(deploy, clock):
    """N7: the wallet's statusSeq outlives its bond record, so an old status never replays against a later bond."""
    b, f = linked(deploy, clock)
    a = locked_applicant(b)
    assert b.status(a, 5, RS_CANCELLED) == "applied"
    clock.advance(days=7)
    withdraws(b, a)
    b.bonded(a, 1, 1)
    b.c.ok(a.node, "lockBond")
    assert b.bond(a)["statusSeq"] == "5"
    assert b.status(a, 3, RS_ACTIVE) == "received"                # counted once, never applied
    b.refused(b.status_cert(a, 3, RS_ACTIVE), "done")
    b.refused(b.status_cert(a, 5, RS_CANCELLED), "done")
    assert b.bond(a)["status"] == "-1"


def test_released_7_days_after_cancelled_or_rejected(deploy, clock):
    for st in (RS_CANCELLED, RS_REJECTED):
        b, f = linked(deploy, clock)
        a = locked_applicant(b)
        b.c.fails(a.node, "withdrawBond", prefix="time")
        assert b.status(a, 1, st) == "applied"
        clock.advance(days=7, ms=-1)
        b.c.fails(a.node, "withdrawBond", prefix="time")
        clock.advance(ms=1)
        withdraws(b, a)


def test_rejected_bond_never_emitted_lazily_contract_csreturn(deploy, clock):
    """Coordinator ruling (Task 12): a lazy emission must never fail a user's call. An emitted transfer to a contract
    fails the whole call at the node, after the contract ran, so Bonds never emits lazily: 30 days after a Rejected
    status other users' calls succeed and emit nothing, and the bond stays for its owner's withdrawBond."""
    b, f = linked(deploy, clock)
    probe = deploy("CsUsdcProbe")                                  # a contract address as the csReturn
    a = Relayer("a0")
    a.ret = certs.b58decode(probe.address)
    b.bonded(a)
    b.c.ok(a.node, "lockBond")
    other = b.bonded(Relayer("a1"))
    b.status(a, 1, RS_REJECTED)
    clock.advance(days=30)
    for who, method, args in ((other.node, "lockBond", ()),
                              (b.relayer, "leaveBond", (cm.S(other.b58), cm.L(1), cm.S(other.leave_sig(1))))):
        res = b.c.call(who, method, *args)
        assert res["ok"] and not res["emitted"], res["error"]
    late = Relayer("a2")
    b.pay(late)
    res = b.c.call(late.node, "bindBond", *b.bind_args(late))
    assert res["ok"] and not res["emitted"]
    assert b.bond(a)["bondCs"] == "100000.000000"
    res = b.c.call(a.node, "withdrawBond")                         # the explicit path (the executor harness does not
    assert res["ok"] and emitted(res) == [(probe.address, CS)]     # refuse a transfer to a contract; the node does)


def test_valve_180_days_never_member(deploy, clock):
    b, f = linked(deploy, clock)
    a = locked_applicant(b)
    clock.advance(days=180, ms=-1)
    b.c.fails(a.node, "withdrawBond", prefix="time")
    clock.advance(ms=1)
    withdraws(b, a)


def test_leave_bond_highest_nonce_seen(deploy, clock):
    """M5: a Leave above every nonce Bonds saw for the wallet; a never-member leaves on the time rule (30 days)."""
    b, f = linked(deploy, clock)
    a = locked_applicant(b)
    b.update(a, 1, 2)
    for n in (0, 2):
        b.c.fails(b.relayer, "leaveBond", cm.S(a.b58), cm.L(n), cm.S(a.leave_sig(n)), prefix="state")
    b.c.fails(b.relayer, "leaveBond", cm.S(a.b58), cm.L(3), cm.S(a.leave_sig(4)), prefix="signature")
    assert b.c.ok(b.relayer, "leaveBond", cm.S(a.b58), cm.L(3), cm.S(a.leave_sig(3))) == "leaving"
    b.c.fails(b.relayer, "leaveBond", cm.S(a.b58), cm.L(4), cm.S(a.leave_sig(4)), prefix="done")
    clock.advance(days=30, ms=-1)
    b.c.fails(a.node, "withdrawBond", prefix="time")
    clock.advance(ms=1)
    withdraws(b, a)
    b.pay(a)
    b.c.fails(a.node, "bindBond", *b.bind_args(a, 6, 3), prefix="state")   # the Leave's nonce was seen
    b.bind(a, 6, 4)


def test_slashed_status_without_slash_releases_as_exiting(deploy, clock):
    """H5: Registry's Slashed for a wallet Bonds never slashed starts it leaving as Exiting; the release of a former
    member then waits for its exit, the vault and its BondClear (Task 14)."""
    b, f = linked(deploy, clock)
    b.c.fails(f[0].node, "withdrawBond", prefix="state")
    assert b.status(f[0], 1, RS_SLASHED) == "applied"
    b.c.fails(f[0].node, "withdrawBond", prefix="state")          # still a member of the copy
    b.signer_set(1, [r.member() for r in f[1:]], [r.keys[0] for r in f[1:]])
    assert b.bond(f[0])["exitNonce"] == "1"
    clock.advance(days=30)
    b.c.fails(f[0].node, "withdrawBond", prefix="time")           # no vault view yet (Task 14)


def test_inactive_keeps_bond(deploy, clock):
    b, f = linked(deploy, clock)
    assert b.status(f[0], 1, RS_INACTIVE) == "applied"
    b.signer_set(1, [r.member() for r in f[1:]], [r.keys[0] for r in f[1:]])
    clock.advance(days=60)
    assert b.c.fails(f[0].node, "withdrawBond", prefix="state") == "state: member"
    assert b.bond(f[0])["status"] == str(RS_INACTIVE)
    b.status(f[1], 2, RS_EXITING)
    b.signer_set(2, [f[2].member(), f[0].member()], [f[2].keys[0], f[0].keys[0]])
    assert b.c.fails(f[1].node, "withdrawBond", prefix="time") == "time: bond"


def test_old_newest_status_applied_below_seqwin(deploy, clock):
    """Decision 18: the SeqWin governs counting only. A status still newest for its wallet is applied below the
    window, not counted (`late`); a superseded one below the window `stale`; an unreceived newer one `none`."""
    b, f = linked(deploy, clock)
    x, y = f[0], f[1]
    assert b.status(y, 1000, RS_ACTIVE) == "applied"              # the window is now [745, 1000]
    assert b.status(x, 5, RS_INACTIVE) == "applied"
    assert b.bond(x)["status"] == str(RS_INACTIVE)
    assert b.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{x.b58}:5")) == "late"
    b.refused(b.status_cert(x, 3, RS_ACTIVE), "done")
    assert b.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{x.b58}:3")) == "stale"
    assert b.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{x.b58}:7")) == "none"
    assert b.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{y.b58}:1000")) == "applied"
    assert b.status(y, 999, RS_INACTIVE) == "received"
    assert b.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{y.b58}:999")) == "received"
    n, _ = b.c.channels()["statuses:target"]
    assert n == 2                                                  # 1000 and 999; seq 5 was below the window


def test_channels_sets_and_statuses_acc(deploy, clock):
    """Decision 18 (a)-(c) on the `sets` and `statuses` target ends."""
    b, f = linked(deploy, clock)
    sets = []
    for nonce, ms in ((1, f[:2]), (2, f), (3, f[1:])):
        _, cert = b.signer_set(nonce, [r.member() for r in ms], [r.keys[0] for r in ms])
        sets.append((str(nonce), certs.struct_hash("SignerSet", certs.signer_set_values(nonce, [r.member() for r in ms],
                                                                                         True))))
    certs.check_channel(b.c, "sets", "target", sets, resend=lambda keys: None)
    sent = {}
    for seq, r, st in ((1, f[1], RS_ACTIVE), (2, f[2], RS_ACTIVE), (4, f[1], RS_INACTIVE)):
        sent[seq] = b.status_cert(r, seq, st)
    held = b.status_cert(f[2], 3, RS_INACTIVE)                     # withheld at first
    old = b.status_cert(f[1], 0 + 1, RS_ACTIVE)
    for seq in (4, 2):
        b.c.relay(b.relayer, sent[seq])
    assert b.c.relay(b.relayer, sent[1]) == "received"             # superseded by seq 4: counted, not applied

    def rec(cert):
        v = certs.parse_fields("RelayerStatus", cert.fields)
        return (f"{cm.b58(v[2])}:{v[0]}", certs.struct_hash("RelayerStatus", [b.signer.bridge] + v))

    by_key = {rec(c)[0]: c for c in (sent[1], sent[2], sent[4], held)}
    certs.check_channel(b.c, "statuses", "target", [rec(sent[2]), rec(sent[4]), rec(held)], superseded=[rec(old)],
                        resend=lambda keys: [b.c.call(b.relayer, "relay", cm.S(by_key[k].type), cm.S(by_key[k].fields),
                                                      cm.S(by_key[k].payload), cm.S(by_key[k].sigs)) for k in keys])
    assert b.bond(f[2])["status"] == str(RS_INACTIVE)               # the re-sent seq 3 applied


def test_types_cover_received_and_emitted(deploy, clock):
    """The types Bonds receives parse; every other type is refused `state` (Task 6b carry)."""
    b, f = linked(deploy, clock)
    s = b.signer
    burn = s.cert("Burn", [0, 0, cm.key("x"), "0x" + "11" * 20, 1, bytes(32), "0x" + "22" * 20])
    assert b.refused(burn, "state") == "state: certificate type not accepted"
    view = s.cert("VaultView", [clock.now // 3_600_000, 0, 0, 0, 0, 0, False, 0])
    assert b.c.relay(b.relayer, view) == "applied"
    clear = s.cert("BondClear", [f[0].node, 1, clock.now])
    assert b.refused(clear, "state") == "state: BondClear"
    flag = s.cert("RelayerFlag", [1, 1, f[0].node, 16, True, clock.now])
    assert b.refused(flag, "state") == "state: certificate type not accepted"


# ---- security review of Task 12: only the node wallet binds its deposit; others only record keys ----

def test_third_party_bind_bond_refused(deploy, clock):
    """Nobody but the node wallet may bind its deposit, even with a valid Bind of its own wallet and key; the owner
    binds."""
    b = Env(deploy, clock)
    victim, attacker = Relayer("v0"), Relayer("x0")
    b.pay(victim)
    d = eip712.bind_digest(victim.node, attacker.evm, attacker.signer(0), attacker.ret, CHAIN, REG, 0)
    forged = (cm.S(victim.b58), cm.S(attacker.evm), cm.S(attacker.signer(0)), cm.S(cm.b58(attacker.ret)), cm.L(0),
              cm.S(sig(attacker.wallet, d)), cm.S(sig(attacker.keys[0], d)))
    for who in (attacker.node, b.relayer):
        assert b.c.fails(who, "bindBond", *forged, prefix="state") == "state: not the node wallet"
        b.c.fails(who, "bindBond", *b.bind_args(victim), prefix="state")   # even the owner's own Bind
    assert b.bond(victim) == {} and b.c.get("getBondDeposit", cm.S(victim.b58)).startswith("100000.000000|")
    assert b.bind(victim) == "bound"
    assert b.bond(victim)["evmWallet"] == victim.evm and b.bond(victim)["csReturn"] == cm.b58(victim.ret)


def test_third_party_bind_update_records_keys_only(deploy, clock):
    """A relayed Bind (H1, N5, M-1) records a key under the bound evmWallet and csReturn; it never sets a csReturn.
    The node wallet changes its csReturn itself."""
    b = Env(deploy, clock)
    a = b.bonded(Relayer("a0"))
    x = cm.key("x-relayer")
    new = cm.key("b-ret-new")
    b.c.fails(x, "bindUpdate", *b.update_args(a, 0, 1, new, wallet_only=True), prefix="state")  # setRelayerReturn
    b.c.fails(x, "bindUpdate", *b.update_args(a, 0, 1, wallet_only=True), prefix="state")
    assert b.update(a, 1, 1, new, who=x) == "applied"              # a key whatever csReturn it carries
    assert b.c.get("getKey", cm.S(a.signer(1))).startswith(a.b58 + "|")
    assert b.bond(a)["csReturn"] == cm.b58(a.ret)
    assert b.update(a, 1, 2, new, wallet_only=True) == "applied"   # the owner's own csReturn change
    assert b.bond(a)["csReturn"] == cm.b58(new)
    assert b.update(a, 2, 1, who=x) == "applied"                   # an older Bind (old csReturn): key only
    assert b.bond(a)["csReturn"] == cm.b58(new)
    assert b.update(a, 3, 3, who=x) == "applied"                   # a newer Bind with an old csReturn: key only
    assert b.c.get("getKey", cm.S(a.signer(3))).startswith(a.b58 + "|")
    assert b.bond(a)["csReturn"] == cm.b58(new)


def test_third_party_records_a_rotated_key_whatever_csreturn(deploy, clock):
    """The operator changes csReturn in a new Bind; a third party relays the Bind of the new key: the key is recorded
    (slashUnbound must find it) and the bonded csReturn stays the old one."""
    b = Env(deploy, clock)
    a = b.bonded(Relayer("a0"))
    x = cm.key("x-relayer")
    new = cm.key("b-ret-rotated")
    assert b.update(a, 1, 1, new, who=x) == "applied"
    assert b.c.get("getKey", cm.S(a.signer(1))).startswith(a.b58 + "|")
    assert b.bond(a)["csReturn"] == cm.b58(a.ret)
    b.c.fails(x, "bindUpdate", *b.update_args(a, 2, 2, new, wallet_only=True), prefix="state")   # still no setRelayerReturn


def test_third_party_lock_and_withdraw_touch_only_the_caller(deploy, clock):
    """lockBond and withdrawBond act on the caller's own bond: a third party changes nothing of another's."""
    b, f = linked(deploy, clock)
    a = b.bonded(Relayer("a0"))
    x = Relayer("x0")
    b.c.fails(x.node, "lockBond", prefix="state")
    b.c.fails(x.node, "withdrawBond", prefix="state")
    assert b.bond(a)["locked"] == "0"
    b.c.ok(a.node, "lockBond")
    assert b.bond(a)["locked"] == "1"


def test_inert_withdraw_frees_keys(deploy, clock):
    """Security review of Task 12: bind 16 keys and withdraw while inert, again and again: the key table does not grow;
    since the final review (I-1) the same holds for a bond that was locked (one free `lockBond`) but never listed in an
    applied copy and never slashed; a listed bond keeps its keys (test_listed_inert_bond_keeps_keys)."""
    b, f = linked(deploy, clock)
    a = Relayer("a0", nkeys=40)

    def keys():
        return int(b.c.get("getBounds").split("|")[2].split("/")[0])

    k0 = keys()
    nonce = 0
    for rnd in range(2):
        b.bonded(a, 16 * rnd, nonce)
        for k in range(1, 16):
            b.update(a, 16 * rnd + k, nonce + k)
        nonce += 16
        assert keys() == k0 + 16
        withdraws(b, a)
        assert keys() == k0
    b.bonded(a, 32, nonce)
    b.c.ok(a.node, "lockBond")
    assert b.status(a, 1, RS_CANCELLED) == "applied"
    clock.advance(days=7)
    withdraws(b, a)
    assert keys() == k0                                             # final review I-1: locked, never listed, never slashed: freed
    assert b.c.get("getKey", cm.S(a.signer(32))) == ""
    assert b.bond(a) == {}


def test_listed_inert_bond_keeps_keys(deploy, clock):
    """Coordinator ruling (Task 12): an inert bond whose node wallet or key was in an applied copy keeps its keys after
    its withdrawal (M1): a set-0 founder that did not sign, and a bond added by a SignerSet. A never-listed one frees."""
    b = Env(deploy, clock)
    f = b.founders(3)
    b.genesis(f, signers=[0, 1])
    added = b.bonded(Relayer("a0"))
    never = b.bonded(Relayer("a1"))
    b.signer_set(1, [r.member() for r in f + [added]], [r.keys[0] for r in f + [added]])
    for r in (f[2], added):
        assert b.bond(r)["locked"] == "0"
        withdraws(b, r)
        assert b.c.get("getKey", cm.S(r.signer(0))).startswith(r.b58 + "|")
    withdraws(b, never)
    assert b.c.get("getKey", cm.S(never.signer(0))) == ""


def full_table(deploy, clock):
    """A build with 8 wallet rows, full: 3 founders' and 5 rows with a status alone (seqs 10 to 14)."""
    b = Env(deploy, clock, c=deploy("CsUsdcBonds", consts(), patch=("int MAX_WALLETS = 2048;", "int MAX_WALLETS = 8;")))
    b.genesis(b.founders(3))
    squat = [Relayer(f"q{i}") for i in range(5)]
    for i, q in enumerate(squat):
        assert b.status(q, 10 + i, RS_APPLIED) == "applied"
    assert b.c.get("getBounds").split("|")[3] == "8/8"
    return b, squat


def test_full_table_takes_a_bond_and_a_status_at_or_below_the_floor_is_counted_not_applied(deploy, clock):
    """I-1 of the I-4 review: rows that hold a status alone are evicted, lowest seq first, so a full table still takes a
    new relayer's bindBond. A status at or below the floor of a wallet that had no row is counted, never applied, also
    after its bind; Registry's next status applies."""
    b, squat = full_table(deploy, clock)
    a, late = Relayer("new"), Relayer("late")
    b.bonded(a)                                                          # evicts squat 0 (seq 10)
    assert b.c.get("getBounds").split("|")[3] == "8/8" and b.bond(a)["statusSeq"] == "10"
    counted = b.c.channels()["statuses:target"][0]
    b.refused(b.status_cert(squat[0], 10, RS_APPLIED), "done")           # counted when it was applied
    assert b.status(squat[0], 9, RS_APPLIED) == "received"               # never applied: at or below the floor
    assert b.c.channels()["statuses:target"][0] == counted + 1
    assert b.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{squat[0].b58}:10")) == "received"
    assert b.c.get("getBounds").split("|")[3] == "8/8"
    # the honest one: its Applied status (seq 8) arrives after the floor passed it, before and after its bind
    assert b.status(late, 8, RS_APPLIED) == "received"
    b.bonded(late)                                                       # evicts squat 1 (seq 11)
    assert b.bond(late)["statusSeq"] == "11"
    b.c.ok(late.node, "lockBond")
    assert b.status(late, 7, RS_APPLIED) == "received"
    assert b.bond(late)["status"] == "-1"
    assert b.status(late, 30, RS_CANCELLED) == "applied"                 # Registry's next status
    assert b.bond(late)["status"] == str(RS_CANCELLED)
    clock.advance(days=7)
    withdraws(b, late)


def test_leave_bond_releases_a_bond_whose_leaving_status_was_missed(deploy, clock):
    """A Cancelled below the floor never reaches the bond: the Polygon wallet's Leave signature starts the exit instead,
    and withdrawBond pays 30 days later."""
    b, _ = full_table(deploy, clock)
    late = Relayer("late")
    b.bonded(late)                                                       # evicts squat 0: the floor is 10
    b.c.ok(late.node, "lockBond")
    assert b.status(late, 7, RS_CANCELLED) == "received"
    assert b.bond(late)["status"] == "-1"
    clock.advance(days=8)
    b.c.fails(late.node, "withdrawBond", prefix="time")                  # the missed Cancelled released nothing
    b.leave(late)
    clock.advance(days=30, ms=-1)
    b.c.fails(late.node, "withdrawBond", prefix="time")
    clock.advance(ms=1)
    withdraws(b, late)
