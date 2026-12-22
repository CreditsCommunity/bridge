"""Bonds' appeal and slash reserve (plan Task 14; spec 9.8 §5.6.4, Decision 24, review H-1, M-6, L-b, §3.3 item 32
M-8): appeal within 30 days by the slashed node wallet, returnSlash from appealAt + 60 days unless a two-thirds
`uphold` (at once, keyed by slashId) arrived first, `reserve` decisions (two thirds, 7 days) with payouts capped at the
free reserve at payment time, and the `bond` decision."""
from decimal import Decimal

import certs
import contract as cm
from benv import Relayer, emitted, linked, DAY, K_BOND, K_PARAM, K_RESERVE, PROVER

EVIDENCE = "0x" + "ab" * 32


def slashed(deploy, clock, n=7, count=2):
    """n founders; f[0..count-1] slashed by FalseClaims 0..count-1 (prover PROVER: a 10 % share each)."""
    b, f = linked(deploy, clock, n)
    for i in range(count):
        assert b.slash(f[i], i) == "applied"
    return b, f


def reserve(b, pid, key, value, **k):
    return b.decide(pid, K_RESERVE, key, value, **k)


def reimburse(entries):
    """reimburse|0x<keccak of the list>|<list>: wallet:CS sorted by raw key."""
    items = sorted(entries, key=lambda e: e[0])
    text = ",".join(f"{cm.b58(w)}:{amt}" for w, amt in items)
    return f"reimburse|0x{certs.payload_hash(text).hex()}|{text}"


def pay(b, pid, index, who=None):
    return b.c.call(who or b.relayer, "payReserve", cm.L(pid), cm.I(index))


def amount(res):
    return Decimal(str(res["ret"]))


def test_reserve_two_thirds_7_days_any_order(deploy, clock):
    b, f = slashed(deploy, clock)
    later = b.decision_cert(2, K_RESERVE, "1:p", "prover")
    first = b.decision_cert(1, K_RESERVE, "0:p", "prover")
    assert b.refused(b.signer.resign(later, [1, 2, 3, 4]), "signature") == "signature: below the threshold"  # f1 excluded
    assert b.c.relay(b.relayer, later) == f"pending {clock.now + 7 * DAY}"
    clock.advance(hours=1)
    assert b.c.relay(b.relayer, first) == f"pending {clock.now + 7 * DAY}"
    assert b.c.get("getCertDone", cm.S("Decision"), cm.S("1")) == f"pending {clock.now + 7 * DAY}"
    assert pay(b, 2, 0)["ok"] is False
    clock.advance(days=7)
    res = pay(b, 2, 0)                                             # the lazy run made both lists
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]
    assert b.c.get("getReserve") == "190000.000000|10000.000000|1:0/1"
    res = pay(b, 1, 0)
    assert res["ok"] and amount(res) == Decimal(10000)
    assert b.c.get("getReserve") == "180000.000000|0.000000|"
    assert b.slash_rec(0)["proverPaid"] == "1"


def test_appeal_within_30_days_by_slashed_node_only(deploy, clock):
    b, f = slashed(deploy, clock)
    assert b.c.fails(f[1].node, "appeal", cm.L(0), cm.S(EVIDENCE), prefix="state") == "state: appeal"
    assert b.c.fails(f[0].node, "appeal", cm.L(9), cm.S(EVIDENCE), prefix="state") == "state: appeal"
    b.c.fails(f[0].node, "appeal", cm.L(0), cm.S("0x" + "00" * 32), prefix="mismatch")
    b.c.fails(f[0].node, "appeal", cm.L(0), cm.S("0x" + "AB" * 32), prefix="mismatch")
    clock.advance(days=30, ms=-1)
    b.c.ok(f[0].node, "appeal", cm.L(0), cm.S(EVIDENCE))
    s = b.slash_rec(0)
    assert (s["appealAt"], s["evidenceHash"], s["upheld"]) == (str(clock.now), EVIDENCE, "0")
    assert b.c.fails(f[0].node, "appeal", cm.L(0), cm.S(EVIDENCE), prefix="done") == "done: appeal"
    clock.advance(ms=1)
    assert b.c.fails(f[1].node, "appeal", cm.L(1), cm.S(EVIDENCE), prefix="time") == "time: appeal"


def test_appeal_returns_after_60_days_unless_upheld(deploy, clock):
    """Review H-1: returnSlash refused before 60 days, pays at 60 days; refused after an `uphold` applied at once."""
    b, f = slashed(deploy, clock)
    b.c.ok(f[0].node, "appeal", cm.L(0), cm.S(EVIDENCE))
    b.c.ok(f[1].node, "appeal", cm.L(1), cm.S(EVIDENCE))
    assert reserve(b, 1, "1", "uphold") == "applied"
    assert b.slash_rec(1)["upheld"] == "1"
    clock.advance(days=60, ms=-1)
    assert b.c.fails(b.relayer, "returnSlash", cm.L(0), prefix="time") == "time: return"
    clock.advance(ms=1)
    res = b.c.call(b.relayer, "returnSlash", cm.L(0))
    assert res["ok"] and emitted(res) == [(cm.b58(f[0].ret), Decimal(100000))] and amount(res) == Decimal(100000)
    assert b.c.fails(b.relayer, "returnSlash", cm.L(0), prefix="state") == "state: return"
    assert b.c.fails(b.relayer, "returnSlash", cm.L(1), prefix="state") == "state: return"
    assert b.slash_rec(0)["reserveLeft"] == "0.000000"
    assert b.bond(f[0]) == {} and b.bond(f[1])["slashId"] == "1"    # settled: f[0]'s record compacted
    assert b.c.get("getReserve") == "100000.000000|10000.000000|"


def test_uphold_keyed_by_slash_id(deploy, clock):
    """Spec 9.8, review L-b: a node wallet slashed in two bond lives; an `uphold` of the second slashId leaves the
    first slash's appeal untouched; an `uphold` for a slash not under appeal throws `state`."""
    b, f = slashed(deploy, clock, 7, 1)
    b.c.ok(f[0].node, "appeal", cm.L(0), cm.S(EVIDENCE))
    clock.advance(days=60)
    b.c.ok(b.relayer, "returnSlash", cm.L(0))                      # life 0 settled: f[0] may bond again
    b.pay(f[0])
    b.bind(f[0], 3, 3)
    b.c.ok(f[0].node, "lockBond")
    assert b.slash(f[0], 1, key=3) == "applied"                    # life 1 slashed: slashId 1
    assert b.slash_rec(1)["nodeWallet"] == f[0].b58
    assert b.refused(b.decision_cert(2, K_RESERVE, "1", "uphold"), "state") == "state: reserve"   # not appealed
    b.c.ok(f[0].node, "appeal", cm.L(1), cm.S(EVIDENCE))
    assert reserve(b, 2, "1", "uphold") == "applied"
    assert b.slash_rec(1)["upheld"] == "1"
    s0 = b.slash_rec(0)
    assert (s0["upheld"], s0["appealAt"] != "0") == ("0", True)
    for key in ("0", "7", "x"):
        assert b.refused(b.decision_cert(3, K_RESERVE, key, "uphold"), "state") == "state: reserve"


def test_self_slash_and_appeal_returns_whole_bond(deploy, clock):
    """Spec 9.8 §3.3 item 32 (the M-8 valve): a held leaver's old key is proven by a friend; Bonds slashes with a 10 %
    prover share earmarked; the leaver appeals, no `uphold`; at 60 days returnSlash pays the whole bond, the share
    included, to csReturn, and the bond needs no BondClear."""
    b, f = linked(deploy, clock, 4)
    b.update(f[0], 1, 1)                                           # rotation: key 1 current, key 0 old
    rest = b.exit(f, [f[0]])
    friend = cm.key("b-friend")
    assert b.slash(f[0], 0, key=0, prover=friend) == "applied"
    assert b.slash_rec(0)["proverShare"] == "10000.000000"
    b.c.ok(f[0].node, "appeal", cm.L(0), cm.S(EVIDENCE))
    clock.advance(days=60)
    res = b.c.call(b.relayer, "returnSlash", cm.L(0))
    assert res["ok"] and emitted(res) == [(cm.b58(f[0].ret), Decimal(100000))]
    assert b.c.get("getReserve") == "0.000000|0.000000|"
    assert b.bond(f[0]) == {}


def test_slash_under_appeal_not_spent_by_reimburse_or_prover(deploy, clock):
    b, f = slashed(deploy, clock)
    b.c.ok(f[0].node, "appeal", cm.L(0), cm.S(EVIDENCE))
    assert b.refused(b.decision_cert(1, K_RESERVE, "0:p", "prover"), "state") == "state: reserve"
    w = cm.key("b-victim")
    assert reserve(b, 2, "pool", reimburse([(w, "150000.000000")])).startswith("pending")
    clock.advance(days=7)
    assert b.c.fails(b.relayer, "payReserve", cm.L(2), cm.I(0), prefix="state") == "state: reserve"   # I-3: 90,000 are free
    assert reserve(b, 3, f[1].b58, reimburse([(w, "90000.000000")])).startswith("pending")
    clock.advance(days=7)
    res = pay(b, 3, 0)
    assert res["ok"] and emitted(res) == [(cm.b58(w), Decimal(90000))]   # only f[1]'s slash, less its share
    assert (b.slash_rec(0)["reserveLeft"], b.slash_rec(1)["reserveLeft"]) == ("100000.000000", "10000.000000")
    clock.advance(days=53)
    res = b.c.call(b.relayer, "returnSlash", cm.L(0))
    assert res["ok"] and amount(res) == Decimal(100000)


def test_payouts_capped_at_free_reserve(deploy, clock):
    """Review M-6: a `pool` reimbursement then a `return` of the same CS pays only what is left; four pending lists
    (distinct keys: a newer decision of the same key replaces a pending one) never exceed the reserve at payment time;
    a fifth list is refused `limit`."""
    b, f = slashed(deploy, clock, 12, 4)                           # 400,000 CS, 40,000 of prover shares
    w = [cm.key(f"b-victim-{i}") for i in range(4)]
    assert reserve(b, 1, "pool", reimburse([(w[0], "360000.000000")])).startswith("pending")
    assert reserve(b, 2, "0:r", "return").startswith("pending")
    for i in (1, 2):
        assert reserve(b, 2 + i, f[i].b58, reimburse([(w[i], "360000.000000")])).startswith("pending")
    assert b.refused(b.decision_cert(9, K_RESERVE, "3:p", "prover"), "limit") == "limit: payouts"
    clock.advance(days=7)
    res = pay(b, 1, 0)
    assert res["ok"] and amount(res) == Decimal(360000)
    assert b.c.get("getReserve") == "40000.000000|40000.000000|2:0/1,3:0/1,4:0/1"
    res = pay(b, 2, 0)                                             # a `return` of a slash with nothing left: void, settled
    assert res["ok"] and amount(res) == 0 and emitted(res) == []
    for pid in (3, 4):                                             # I-3: a reimburse is paid in full or not at all
        assert b.c.fails(b.relayer, "payReserve", cm.L(pid), cm.I(0), prefix="state") == "state: reserve"
    assert b.c.get("getReserve") == "40000.000000|40000.000000|3:0/1,4:0/1"
    for pid in (3, 4):                                             # the two-thirds cancel frees the slots
        assert reserve(b, 10 + pid, str(pid), "cancel") == "applied"
    assert b.c.get("getReserve") == "40000.000000|40000.000000|"
    assert reserve(b, 5, "0:p", "prover", seq=2).startswith("pending")
    clock.advance(days=7)
    res = pay(b, 5, 0)
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]
    assert b.c.get("getReserve") == "30000.000000|30000.000000|"
    assert b.bond(f[0]) == {}                                     # settled: compacted, f[0] may bond again
    b.pay(f[0])
    b.bind(f[0], 2, 2)


def test_return_to_slashed_csreturn_only(deploy, clock):
    """A `return` pays the slashed bond's csReturn as it is at payment time (the operator may change it), never a
    recipient of the decision's choosing."""
    b, f = slashed(deploy, clock, 7, 1)
    assert reserve(b, 1, "0:r", "return").startswith("pending")
    new = cm.key("b-new-ret")
    b.update(f[0], 1, 1, ret=new)
    clock.advance(days=7)
    res = pay(b, 1, 0, who=cm.key("b-anyone"))
    assert res["ok"] and emitted(res) == [(cm.b58(new), Decimal(90000))]
    assert b.slash_rec(0)["reserveLeft"] == "10000.000000"         # the prover share stays
    assert b.refused(b.decision_cert(2, K_RESERVE, "2:r", "return"), "state") == "state: reserve"   # no slash


def test_prover_ten_percent_only(deploy, clock):
    b, f = slashed(deploy, clock, 7, 1)
    assert reserve(b, 1, "0:p", "prover").startswith("pending")
    clock.advance(days=7)
    res = pay(b, 1, 0)
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]
    assert b.c.fails(b.relayer, "payReserve", cm.L(1), cm.I(0), prefix="state") == "state: payout"
    assert b.refused(b.decision_cert(2, K_RESERVE, "0:p", "prover", seq=2), "state") == "state: reserve"
    assert b.slash_rec(0)["reserveLeft"] == "90000.000000"


def test_reimburse_sum_within_total_less_unpaid_shares(deploy, clock):
    b, f = slashed(deploy, clock)
    w1, w2 = cm.key("b-victim-1"), cm.key("b-victim-2")
    over = reimburse([(w1, "100000.000000"), (w2, "80000.000001")])
    assert b.refused(b.decision_cert(1, K_RESERVE, "pool", over), "cap") == "cap: reserve"
    ok = reimburse([(w1, "100000.000000"), (w2, "80000.000000")])
    assert reserve(b, 1, f[0].b58, ok).startswith("pending")        # keyed: spends oldest first like the pool
    clock.advance(days=7)
    assert amount(pay(b, 1, 1)) + amount(pay(b, 1, 0)) == Decimal(180000)
    assert b.c.get("getReserve") == "20000.000000|20000.000000|"


def test_reserve_list_16_and_17(deploy, clock):
    b, f = slashed(deploy, clock)
    ws = [cm.key(f"b-victim-{i}") for i in range(17)]
    assert b.refused(b.decision_cert(1, K_RESERVE, "pool", reimburse([(w, "1.000000") for w in ws])),
                     "limit") == "limit: list"
    assert reserve(b, 1, "pool", reimburse([(w, "1.000000") for w in ws[:16]])).startswith("pending")
    clock.advance(days=7)
    assert amount(pay(b, 1, 15)) == 1                              # the call's lazy run made the list
    assert b.c.get("getReserve").endswith("|1:1/16")
    for i in range(15):
        assert amount(pay(b, 1, i)) == 1
    assert b.c.get("getReserve") == "199984.000000|20000.000000|"


def test_payouts_only_list_bound_by_hash(deploy, clock):
    """The list travels in the decision and is bound by its hash: a list that does not hash to it, unsorted, with an
    entry below 0.001 CS, or a non-canonical amount is refused before anything is recorded."""
    b, f = slashed(deploy, clock)
    w1, w2 = sorted([cm.key("b-victim-1"), cm.key("b-victim-2")])
    good = reimburse([(w1, "1.000000"), (w2, "2.000000")])
    bad_hash = good[:12] + ("0" if good[12] != "0" else "1") + good[13:]
    unsorted = f"{cm.b58(w2)}:2.000000,{cm.b58(w1)}:1.000000"
    tiny = f"{cm.b58(w1)}:0.000999"
    raw = f"{cm.b58(w1)}:1.5"
    for value, prefix in ((bad_hash, "mismatch"), (f"reimburse|0x{certs.payload_hash(unsorted).hex()}|{unsorted}",
                                                    "mismatch"),
                          (f"reimburse|0x{certs.payload_hash(tiny).hex()}|{tiny}", "amount"),
                          (f"reimburse|0x{certs.payload_hash(raw).hex()}|{raw}", "mismatch"),
                          ("reimburse", "mismatch"), ("pay", "mismatch")):
        b.refused(b.decision_cert(1, K_RESERVE, "pool", value), prefix)
    assert reserve(b, 1, "pool", good).startswith("pending")
    clock.advance(days=7)
    res = pay(b, 1, 1)
    assert res["ok"] and emitted(res) == [(cm.b58(w2), Decimal(2))]
    assert b.c.fails(b.relayer, "payReserve", cm.L(1), cm.I(2), prefix="state") == "state: payout"


def test_bond_decision_two_thirds_at_once_lowering_releases_excess(deploy, clock):
    b, f = linked(deploy, clock, 7)
    cert = b.decision_cert(1, K_BOND, "", "70000.000000")
    assert b.refused(b.signer.resign(cert, list(range(4))), "signature") == "signature: below the threshold"
    assert b.c.relay(b.relayer, b.signer.resign(cert, list(range(5)))) == "applied"
    assert b.c.get("getParams") == "70000.000000|50000.000000"
    assert b.bond(f[3])["excessReleaseAt"] == str(clock.now + 30 * DAY)
    a = Relayer("a0")
    b.pay(a, "70000")
    b.bind(a)
    assert b.bond(a)["excessReleaseAt"] == "0"
    b.refused(b.decision_cert(2, K_BOND, "", "49999.999999", seq=2), "cap")
    b.refused(b.decision_cert(2, K_BOND, "", "60000", seq=2), "mismatch")
    b.refused(b.decision_cert(2, K_BOND, "x", "60000.000000", seq=2), "mismatch")
    assert b.decide(2, K_BOND, "", "120000.000000", seq=2) == "applied"           # a raise: later binds
    clock.advance(days=30)
    res = b.c.call(b.relayer, "releaseExcessBond", cm.S(f[3].b58))
    assert not res["ok"]                                            # 100,000 is below the new amount: no excess


def test_param_refused_state(deploy, clock):
    b, f = linked(deploy, clock)
    assert b.refused(b.decision_cert(1, K_PARAM, "bondAmount", "60000.000000"), "state") == "state: param"
    assert b.c.get("getCertDone", cm.S("Decision"), cm.S("1")) == "none"


def node_call(b, who, method, *args, contracts=()):
    """The call as the node runs it: an emitted transfer to a contract fails the whole call after the contract ran
    (the executor harness emits it; the node refuses it), so the state is put back and the call fails."""
    before = b.c.contract.state
    res = b.c.call(who, method, *args)
    if res["ok"] and any(t in contracts for t, _ in emitted(res)):
        b.c.contract.state = before
        return {**res, "ok": False, "error": "transfer to a contract"}
    return res


def i4(b, received):
    """§10 I4: CS received − CS emitted = bonds + deposits + reserve (getAccounts)."""
    return sum(Decimal(x) for x in b.accounts().split("|")) == received


def test_reserve_list_to_contract_jams_cancel_frees_slot(deploy, clock):
    """Task 14 review Important 1: a list that pays a contract can never be paid (the node fails the emitting call,
    so the entry stays) and keeps one of the 4 list slots; four such lists freeze the reserve. A two-thirds `reserve`
    `cancel` keyed by the list's proposalId (at once) drops its unpaid entries: their CS stay in the reserve, nothing
    is emitted, the slot is free again."""
    b, f = slashed(deploy, clock, 12, 4)                           # 400,000 CS, 40,000 of prover shares
    probe = certs.b58decode(deploy("CsUsdcProbe").address)
    w = cm.key("b-victim")
    lists = [("pool", reimburse([(w, "1000.000000"), (probe, "2000.000000")]))]
    lists += [(f[i].b58, reimburse([(probe, "3000.000000")])) for i in range(3)]
    for pid, (key, value) in enumerate(lists, 1):
        assert reserve(b, pid, key, value).startswith("pending")
    clock.advance(days=7)
    assert b.view(0) == "applied"                                  # the lazy run makes the four lists
    assert b.c.get("getReserve") == "400000.000000|40000.000000|1:0/2,2:0/1,3:0/1,4:0/1"
    ip = sorted([w, probe]).index(probe)
    res = node_call(b, b.relayer, "payReserve", cm.L(1), cm.I(1 - ip), contracts=(cm.b58(probe),))
    assert res["ok"] and emitted(res) == [(cm.b58(w), Decimal(1000))]
    for pid, index in ((1, ip), (2, 0), (3, 0), (4, 0)):            # jammed: the node refuses the transfer
        assert not node_call(b, b.relayer, "payReserve", cm.L(pid), cm.I(index), contracts=(cm.b58(probe),))["ok"]
    assert b.c.get("getReserve") == "399000.000000|40000.000000|1:1/2,2:0/1,3:0/1,4:0/1"
    assert b.refused(b.decision_cert(5, K_RESERVE, "3:p", "prover"), "limit") == "limit: payouts"   # frozen
    received = Decimal(12 * 100000) - 1000
    assert i4(b, received)
    accounts = b.accounts()
    for pid in (1, 2, 3, 4):
        assert reserve(b, 10 + pid, str(pid), "cancel") == "applied"
        assert b.accounts() == accounts and i4(b, received)      # the CS stay in the reserve
    assert b.c.get("getReserve") == "399000.000000|40000.000000|"
    assert b.c.get("getCertDone", cm.S("Decision"), cm.S("11")) == "applied"
    assert b.c.fails(b.relayer, "payReserve", cm.L(2), cm.I(0), prefix="state") == "state: payout"
    assert reserve(b, 5, "3:p", "prover").startswith("pending")  # the slots are free again
    clock.advance(days=7)
    res = pay(b, 5, 0)
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]
    assert i4(b, received - 10000)


def test_reserve_cancel_unknown_list_refused(deploy, clock):
    """A `cancel` of a list that does not exist (never made, pending, paid out, a bad key) is refused `state` at
    arrival with nothing changed, and is not recorded."""
    b, f = slashed(deploy, clock)
    w = cm.key("b-victim")
    assert reserve(b, 1, "pool", reimburse([(w, "1.000000")])).startswith("pending")
    for key in ("1", "9", "x", "-1", ""):                          # list 1 is still pending: not a list yet
        assert b.refused(b.decision_cert(2, K_RESERVE, key, "cancel"), "state") == "state: reserve"
    assert b.c.get("getCertDone", cm.S("Decision"), cm.S("2")) == "none"
    clock.advance(days=7)
    assert amount(pay(b, 1, 0)) == 1                               # paid out: the list is gone
    assert b.refused(b.decision_cert(2, K_RESERVE, "1", "cancel"), "state") == "state: reserve"
    assert b.c.get("getReserve") == "199999.000000|20000.000000|"


def test_reserve_cancel_needs_two_thirds(deploy, clock):
    b, f = slashed(deploy, clock, 7, 1)                            # f[0] slashed: 6 of 7 count, two thirds 5
    assert reserve(b, 1, "0:r", "return").startswith("pending")
    clock.advance(days=7)
    assert b.view(0) == "applied"
    cert = b.decision_cert(2, K_RESERVE, "1", "cancel")
    assert b.refused(b.signer.resign(cert, [1, 2, 3, 4]), "signature") == "signature: below the threshold"
    assert b.c.get("getReserve").endswith("|1:0/1")
    assert b.c.relay(b.relayer, b.signer.resign(cert, [1, 2, 3, 4, 5])) == "applied"
    assert b.c.get("getReserve") == "100000.000000|10000.000000|"


def test_return_and_prover_judged_by_executed_at_against_the_pooling_date(deploy, clock):
    """Review N-1, M-2: Bonds refuses a `return` or `prover` whose executedAt (Gov's time, not the time Bonds applies it, 7 days
    after delivery) is 90 days past max(slashedAt, appealAt), appealAt being the executedAt of an applied `uphold` once upheld.
    Pooled CS then goes to nobody but a `reimburse`. The arms: slashedAt, appealAt, the uphold."""
    b, f = slashed(deploy, clock, 12, 4)
    t0 = clock.now
    clock.set(t0 + 29 * DAY)
    for i in (1, 2, 3):
        b.c.ok(f[i].node, "appeal", cm.L(i), cm.S(EVIDENCE))
    clock.set(t0 + 80 * DAY)
    assert reserve(b, 1, "3", "uphold") == "applied"
    assert b.slash_rec(3)["appealAt"] == str(t0 + 80 * DAY)         # the pooling date counts from the uphold's executedAt
    # slashedAt arm: executed on day 89 it pays, on day 90 it is dropped when applied (delivered at once, applied 7 days on)
    clock.set(t0 + 100 * DAY)
    assert reserve(b, 2, "0:r", "return", executed_at=t0 + 89 * DAY).startswith("pending")
    assert reserve(b, 3, "0:p", "prover", executed_at=t0 + 90 * DAY).startswith("pending")
    clock.set(t0 + 107 * DAY)
    res = pay(b, 2, 0)
    assert res["ok"] and emitted(res) == [(cm.b58(f[0].ret), Decimal(90000))]
    assert b.c.fails(b.relayer, "payReserve", cm.L(3), cm.I(0), prefix="state") == "state: payout"
    assert b.slash_rec(0)["reserveLeft"] == "10000.000000"          # the share stays: only a reimburse of the pool spends it
    # appealAt arm (appeal on day 29, no uphold): the date is day 119, not day 90
    clock.set(t0 + 125 * DAY)
    assert reserve(b, 4, "2:r", "return", executed_at=t0 + 118 * DAY).startswith("pending")
    assert reserve(b, 5, "1:r", "return", executed_at=t0 + 119 * DAY).startswith("pending")
    clock.set(t0 + 132 * DAY)
    res = pay(b, 4, 0)
    assert res["ok"] and emitted(res) == [(cm.b58(f[2].ret), Decimal(90000))]
    assert b.c.fails(b.relayer, "payReserve", cm.L(5), cm.I(0), prefix="state") == "state: payout"
    # uphold arm (upheld on day 80): the date is day 170
    clock.set(t0 + 175 * DAY)
    assert reserve(b, 6, "3:p", "prover", executed_at=t0 + 169 * DAY).startswith("pending")
    assert reserve(b, 7, "3:r", "return", executed_at=t0 + 170 * DAY).startswith("pending")
    clock.set(t0 + 182 * DAY)
    res = pay(b, 6, 0)
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]
    assert b.c.fails(b.relayer, "payReserve", cm.L(7), cm.I(0), prefix="state") == "state: payout"
    # a decision for a slash Bonds does not hold, a key that is not `<slashId>:r|p`, a key that disagrees with its value
    for key, value in (("9:r", "return"), ("0", "return"), ("0:x", "return"), ("0:p", "return"), ("0:r", "prover"), ("r", "return")):
        assert b.refused(b.decision_cert(20, K_RESERVE, key, value, seq=9), "state") == "state: reserve"
    # the pooled CS is spent only by a reimburse
    assert reserve(b, 8, "pool", reimburse([(cm.key("w-pooled-payee"), "1.000000")])).startswith("pending")


def test_return_and_prover_of_one_slash_are_separate_subjects(deploy, clock):
    """Review N-2, N-3: a `return` and a `prover` of one slash, and the `return` of two slashes of a node, are subjects of their
    own: a newer pending decision of one never replaces a pending decision of another (Bonds keeps the newest per subject)."""
    b, f = slashed(deploy, clock, 7, 2)
    assert reserve(b, 1, "0:r", "return").startswith("pending")
    assert reserve(b, 2, "0:p", "prover").startswith("pending")
    assert reserve(b, 3, "1:p", "prover").startswith("pending")
    clock.advance(days=7)
    assert emitted(pay(b, 1, 0)) == [(cm.b58(f[0].ret), Decimal(90000))]
    assert emitted(pay(b, 2, 0)) == [(cm.b58(PROVER), Decimal(10000))]
    assert emitted(pay(b, 3, 0)) == [(cm.b58(PROVER), Decimal(10000))]


def test_reimburse_entry_is_paid_in_full_or_stays_unpaid(deploy, clock):
    """Final review I-3: an entry the free reserve no longer covers is not paid in part and not marked paid (a
    `payReserve` that paid less, even 0, used to consume the entry and void the approved payout): it is refused
    `state` and stays, to be paid when the reserve covers it, or cancelled."""
    b, f = slashed(deploy, clock, 12, 2)                           # 200,000 CS, 20,000 of prover shares: 180,000 free
    w1, w2 = cm.key("b-victim-1"), cm.key("b-victim-2")
    assert reserve(b, 1, "pool", reimburse([(w1, "100000.000000"), (w2, "80000.000000")])).startswith("pending")
    assert reserve(b, 2, f[0].b58, reimburse([(w1, "100000.000000")])).startswith("pending")
    clock.advance(days=7)
    res = pay(b, 2, 0)                                             # the second list is paid first
    assert res["ok"] and amount(res) == Decimal(100000)
    assert b.c.get("getReserve") == "100000.000000|20000.000000|1:0/2"
    order = sorted([w1, w2])
    big = order.index(w1)                                          # the 100,000 entry no longer fits (80,000 free)
    small = 1 - big
    assert b.c.fails(b.relayer, "payReserve", cm.L(1), cm.I(big), prefix="state") == "state: reserve"
    assert b.c.get("getReserve") == "100000.000000|20000.000000|1:0/2"
    res = pay(b, 1, small)                                         # the 80,000 entry fits
    assert res["ok"] and amount(res) == Decimal(80000)
    assert b.c.get("getReserve") == "20000.000000|20000.000000|1:1/2"
    assert b.c.fails(b.relayer, "payReserve", cm.L(1), cm.I(big), prefix="state") == "state: reserve"
    assert reserve(b, 3, "1", "cancel") == "applied"               # nothing can pay it: cancelled, no CS lost
    assert b.c.get("getReserve") == "20000.000000|20000.000000|"


def test_two_thirds_counts_the_slashed_exmember_until_the_slash_is_settled(deploy, clock):
    """Final review C-2: four colluders of seven certify a fabricated FalseClaim (a majority), the slashed node is dropped
    from Bonds' copy (N = 6 now) and appeals; they then sign the `uphold` themselves. Two thirds of 6 is 4, which they
    hold: it used to apply at once. Bonds now counts the ex-member whose bond it still holds: two thirds of 7 is 5, the
    four are refused; five (one honest relayer more) apply. The same bar holds for `bond`."""
    b, f = linked(deploy, clock, 7)
    assert b.slash(f[6], 0) == "applied"
    rest = f[:6]
    b.signer_set(1, [r.member() for r in rest], [r.keys[0] for r in rest])        # Registry dropped the slashed node
    assert b.state()["nonce"] == 1
    b.c.ok(f[6].node, "appeal", cm.L(0), cm.S(EVIDENCE))
    four = b.decision_cert(1, K_RESERVE, "0", "uphold", signers=[0, 1, 2, 3])
    assert b.refused(four, "signature") == "signature: below the threshold"
    assert b.slash_rec(0)["upheld"] == "0"
    assert b.refused(b.decision_cert(2, K_BOND, "", "70000.000000", signers=[0, 1, 2, 3]), "signature") \
        == "signature: below the threshold"
    assert b.c.relay(b.relayer, b.decision_cert(1, K_RESERVE, "0", "uphold", signers=[0, 1, 2, 3, 4])) == "applied"
    assert b.slash_rec(0)["upheld"] == "1"


def test_two_thirds_counts_an_honest_leaver_until_its_bond_is_cleared(deploy, clock):
    """An exited member whose BondClear is not applied yet counts for the reserve bar (7 of 7 at N = 6 + 1), never
    for BondClear itself (plain N, so mass exits cannot deadlock)."""
    b, f = linked(deploy, clock, 7)
    assert b.slash(f[0], 0) == "applied"
    b.c.ok(f[0].node, "appeal", cm.L(0), cm.S(EVIDENCE))
    rest = b.exit(f, [f[6]])                                        # f6 leaves: N = 6, its bond not cleared
    assert len(rest) == 6
    four = b.decision_cert(1, K_RESERVE, "0", "uphold", signers=[1, 2, 3, 4])      # f0 (slashed, in the copy) excluded
    assert b.refused(four, "signature") == "signature: below the threshold"
    clock.advance(days=30, hours=2)
    assert b.clear(f[6]) == "applied"                               # BondClear at two thirds of the plain N = 6: 4 are enough
    assert b.c.relay(b.relayer, b.decision_cert(1, K_RESERVE, "0", "uphold", signers=[1, 2, 3, 4])) == "applied"
