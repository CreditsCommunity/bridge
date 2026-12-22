"""Token's ExchangeDebits (plan Task 18; spec §5.4, §5.5.2, H2, P3, N7, review M-4 and M-5, §7.6, §7.11): a strict range
of at most 64 ids from Token's next debit id, each debit paid only within its credit's residual and by the payment rules
(kind 0 only against a credit of kind 0 or 1 and only to its wallet, kind 1 to the maker, kind 2 only against a kind-2
credit and only to buybackFund), any other void and counted, the range applied all the same; each debit paid only from
its own credit's backing, so a shortfall (only after a bug: an injected one here) refuses the range, counts it and stops
the strict channel until a voidShortfall writes the named debits off; the `debits` target end, void debits included,
equal to Exchange's source end for the ranges as archived; the snapshot values in the order of §7.6."""
from decimal import Decimal

import certs
import contract as cm
import tenv

ALICE = cm.key("t-alice")
BOB = cm.key("t-bob")
CAROL = cm.key("t-carol")
MALLORY = cm.key("t-mallory")
ZERO = bytes(32)


def to_exchange(t, who, amount, price="0"):
    return int(t.c.ok(who, "toExchange", cm.D(amount), cm.D(price)))


def residual(t, cid):
    text = t.c.get("getCredit", cm.L(cid))
    return int(text.split("|")[6]) if text else None


def i5_i23(t, *holders):
    """I5 (supply = Σ balances + dust + fund) and I23 (EXCHANGE = Σ residuals of the open credits)."""
    a = t.accounts()
    assert a["supply"] == a["exchange"] + a["dust"] + a["fund"] + sum(t.balance(h) for h in holders)
    assert a["exchange"] == a["residuals"]


def shortfalls(t):
    """getShortfalls: count|fromId|debitId|voided|writtenOff."""
    return t.c.get("getShortfalls")


def leaves(rows):
    return [(str(d), certs.debit_leaf(d, c, k, w, u)) for d, c, k, w, u in rows]


def test_strict_from_id(deploy, clock):
    """fromId = Token's next debit id: a later range `state`, an earlier one `done`; getCertDone by fromId."""
    t = tenv.setup(deploy, clock)
    assert t.counters() == (0, 0, 0)
    t.refused(t.debits_cert([(1, 5, 0, ALICE, 1)]), "state")
    assert t.debits([(0, 5, 0, ALICE, 1)]) == "applied"
    assert t.counters() == (1, 1, 0)
    t.refused(t.debits_cert([(0, 5, 0, ALICE, 1)]), "done")
    t.refused(t.debits_cert([(2, 5, 0, ALICE, 1)]), "state")
    assert t.c.get("getCertDone", cm.S("ExchangeDebits"), cm.S("0")) == "applied"
    assert t.c.get("getCertDone", cm.S("ExchangeDebits"), cm.S("1")) == "none"
    assert t.debits([(1, 5, 0, ALICE, 1), (2, 5, 0, ALICE, 1)]) == "applied"
    assert t.counters() == (3, 3, 0)


def test_debits_range_64_and_65(deploy, clock):
    """At most 64 ids (`limit` beyond); the payload carries exactly the ids fromId..toId in order, amounts with 6
    decimals (N7), canonical base58 wallets (`mismatch` otherwise)."""
    t = tenv.setup(deploy, clock)
    rows = [(i, 900, 0, ZERO, 1) for i in range(65)]
    t.refused(t.debits_cert(rows), "limit")
    assert t.debits(rows[:64]) == "applied"
    assert t.counters() == (64, 64, 0)
    nxt = [(64, 900, 0, ZERO, 1), (65, 900, 0, ZERO, 1)]
    t.refused(t.debits_cert(nxt, to_id=64), "mismatch")                 # more entries than ids
    t.refused(t.debits_cert(nxt, to_id=66), "mismatch")                 # fewer
    t.refused(t.debits_cert([nxt[1], nxt[0]]), "state")                  # fromId 65
    t.refused(t.debits_cert([nxt[0], (66, 900, 0, ZERO, 1)]), "mismatch")   # not consecutive
    t.refused(t.debits_cert(nxt, to_id=63), "mismatch")                 # toId below fromId
    s = t.signer
    for payload in ("64:900:0:" + cm.b58(ZERO) + ":1.00000",            # 5 decimals
                    "64:900:0:" + cm.b58(ZERO) + ":1",
                    "64:900:0:" + cm.b58(ZERO) + ":01.000000",
                    "64:900:3:" + cm.b58(ZERO) + ":1.000000",            # kind 3
                    "64:900:0:0x" + "00" * 32 + ":1.000000",              # wallet not base58
                    "064:900:0:" + cm.b58(ZERO) + ":1.000000",
                    "64:900:0:" + cm.b58(ZERO) + ":1.000000:",
                    ""):
        t.refused(s.cert("ExchangeDebits", [64, 64, None], payload), "mismatch")
    assert t.counters() == (64, 64, 0)


def test_paid_up_to_residual_credit_settles(deploy, clock):
    """Each debit is paid within its credit's residual, which it lowers; at 0 the credit settles (open count, residuals);
    a debit above the residual or of a settled credit is void."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    t.fund(BOB, "10")
    assert to_exchange(t, ALICE, "10") == 0                              # residual 9.95
    assert to_exchange(t, BOB, "2") == 1                                 # residual 1.95
    assert t.debits([(0, 0, 1, CAROL, 4_950_000), (1, 0, 0, ALICE, 5_000_000), (2, 0, 0, ALICE, 10_000),
                     (3, 1, 0, BOB, 1_950_001)]) == "applied"
    assert t.balance(CAROL) == Decimal("4.95") and t.balance(ALICE) == Decimal("95")
    assert residual(t, 0) == 0 and residual(t, 1) == 1_950_000
    assert t.c.get("getOpenCredits").split("|")[0] == "1"
    assert t.counters() == (4, 2, 2)
    assert t.debits([(4, 0, 0, ALICE, 1), (5, 1, 0, BOB, 1_950_000)]) == "applied"
    assert t.balance(BOB) == Decimal("9.95") and residual(t, 1) == 0
    assert t.counters() == (6, 3, 3)
    a = t.accounts()
    assert a["exchange"] == 0 and a["residuals"] == 0
    i5_i23(t, ALICE, BOB, CAROL)


def test_void_debits_counted_no_shortfall(deploy, clock):
    """P3: a credit Token never recorded, the wrong kind against a credit, a kind-0 debit to another wallet: void,
    counted, never a shortfall; the range applies and nothing moves."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    to_exchange(t, ALICE, "10")                                          # 0: kind 0, ALICE
    assert t.order(t.next_id, BOB, 1_000_000, 0, 2_000_000, 0) == "applied"   # 1: kind 1, BOB
    t.next_id += 1
    before = (t.accounts(), t.balance(ALICE), t.balance(BOB))
    rows = [(0, 77, 0, ALICE, 1_000_000),          # never recorded
            (1, 0, 2, ZERO, 1_000_000),            # kind 2 against a kind-0 credit
            (2, 0, 0, MALLORY, 1_000_000),         # kind 0 to another wallet
            (3, 1, 0, ALICE, 1_000_000),           # kind 0 to another wallet than the kind-1 credit's
            (4, 0, 1, ZERO, 1_000_000),            # a maker of the zero key
            (5, 1, 0, BOB, 0)]                     # a zero amount
    assert t.debits(rows) == "applied"
    assert (t.accounts(), t.balance(ALICE), t.balance(BOB)) == before
    assert t.counters() == (6, 6, 0)
    assert shortfalls(t) == "0|-1|-1||0.000000"
    assert t.balance(MALLORY) == 0


def test_real_rest_paid_after_false_credit(deploy, clock):
    """Debits of a false credit (another wallet, above the residual) are void; the real credit's maker proceeds and rest
    that follow are paid in full."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    to_exchange(t, ALICE, "10")
    assert t.debits([(0, 0, 1, MALLORY, 9_950_001), (1, 0, 0, MALLORY, 9_950_000), (2, 0, 0, ALICE, 9_950_001),
                     (3, 0, 1, CAROL, 5_000_000), (4, 0, 0, ALICE, 4_950_000)]) == "applied"
    assert t.balance(MALLORY) == 0 and t.balance(CAROL) == 5 and t.balance(ALICE) == Decimal("94.95")
    assert residual(t, 0) == 0 and t.counters() == (5, 3, 2)
    i5_i23(t, ALICE, CAROL)


def test_false_kind0_reusing_slice_id_never_pays_attacker(deploy, clock):
    """A false kind-0 ExchangeCredit that reuses a real slice credit's id: its kind-0 rest to the attacker is void
    (a kind-0 debit is paid only against a kind-0 or kind-1 credit), whatever the amount; the slice keeps its residual."""
    t = tenv.setup(deploy, clock)
    assert t.order(t.next_id, ALICE, 5_000_000, 1_680_000) == "applied"
    t.next_id += 1
    clock.set(tenv.T0 + 168 * 3_600_000)
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))              # the slice: credit 0, kind 2, wallet zero
    assert t.c.get("getCredit", cm.L(0)).split("|")[1] == "2"
    assert t.debits([(0, 0, 0, MALLORY, 10_000), (1, 0, 0, MALLORY, 1)]) == "applied"
    assert t.balance(MALLORY) == 0 and residual(t, 0) == 10_000 and t.counters() == (2, 2, 0)
    assert t.debits([(2, 0, 2, ZERO, 10_000)]) == "applied"             # the real rest: back to the fund
    assert residual(t, 0) == 0 and t.accounts()["fund"] == Decimal("1.68")
    i5_i23(t, ALICE)


def test_settle_exempt_from_holder_rule(deploy, clock):
    """An applied debit is exempt from the holder rules (N1): a new holder below 1 csUSDC, and beyond MAX_HOLDERS."""
    t = tenv.setup(deploy, clock, HOLDER_CAP="2")
    t.fund(ALICE, "100")
    t.fund(BOB, "1")
    assert t.c.get("getBounds").startswith("2/2|")
    to_exchange(t, ALICE, "10")
    assert t.debits([(0, 0, 1, CAROL, 500_000)]) == "applied"
    assert t.balance(CAROL) == Decimal("0.5") and t.c.get("getBounds").startswith("3/2|")
    i5_i23(t, ALICE, BOB, CAROL)


def test_small_payout_to_emptied_wallet_swept_to_dust(deploy, clock):
    """Task 15 review note, the holder policy's consequence: a kind-0 rest or a kind-1 payout below 0.01 to a wallet
    with no balance entry (here ALICE, emptied by her toExchange) goes to usdcDust, not to the wallet."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "10")
    to_exchange(t, ALICE, "10")                                          # ALICE emptied: no entry
    assert t.balance(ALICE) == 0
    assert t.debits([(0, 0, 1, CAROL, 9_000), (1, 0, 1, BOB, 9_931_000), (2, 0, 0, ALICE, 9_999)]) == "applied"
    a = t.accounts()
    assert t.balance(ALICE) == 0 and t.balance(CAROL) == 0 and a["dust"] == Decimal("0.018999")
    assert t.counters() == (3, 0, 3) and residual(t, 0) == 1
    i5_i23(t, ALICE, BOB, CAROL)


def test_credit_rest_below_001_across_two_ranges(deploy, clock):
    """Review M-5: a credit left with a few thousandths between two ranges keeps them in EXCHANGE (never swept), and
    the second range pays them."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    to_exchange(t, ALICE, "10")
    assert t.debits([(0, 0, 1, CAROL, 9_945_000)]) == "applied"
    a = t.accounts()
    assert a["exchange"] == Decimal("0.005") and a["dust"] == 0 and residual(t, 0) == 5_000
    assert t.debits([(1, 0, 0, ALICE, 5_000)]) == "applied"
    assert t.balance(ALICE) == Decimal("90.005") and t.accounts()["exchange"] == 0 and residual(t, 0) == 0
    i5_i23(t, ALICE, CAROL)


def test_i23_exchange_equals_open_residuals(deploy, clock):
    """I23 after every step: toExchange, conversions, slices, paid and void debits."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    to_exchange(t, ALICE, "20")
    i5_i23(t, ALICE)
    assert t.order(t.next_id, BOB, 2_000_000, 1_680_000, 3_000_000, 0) == "applied"
    t.next_id += 1
    i5_i23(t, ALICE, BOB)
    clock.set(tenv.T0 + 168 * 3_600_000)
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))              # slice credit 2
    i5_i23(t, ALICE, BOB)
    assert t.debits([(0, 0, 1, CAROL, 10_000_000), (1, 1, 1, CAROL, 1_000_000), (2, 2, 2, ZERO, 4_000),
                     (3, 0, 0, BOB, 1)]) == "applied"
    i5_i23(t, ALICE, BOB, CAROL)
    assert t.debits([(4, 0, 0, ALICE, 9_950_000), (5, 1, 0, BOB, 2_000_000), (6, 2, 2, ZERO, 6_297)]) == "applied"
    i5_i23(t, ALICE, BOB, CAROL)
    assert t.accounts()["exchange"] == 0 and t.c.get("getOpenCredits").split("|")[0] == "0"


def test_debits_channel_target_acc_void_too(deploy, clock):
    """Decision 18 at the `debits` target end: each debit of an applied range is added under its debitId with the leaf
    of §5.7.2, void ones included; a refused range adds nothing."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    to_exchange(t, ALICE, "10")
    r1 = [(0, 0, 1, CAROL, 1_000_000), (1, 9, 0, ALICE, 5)]
    r2 = [(2, 0, 0, MALLORY, 3), (3, 0, 0, ALICE, 8_950_000)]
    assert t.debits(r1) == "applied"
    t.refused(t.debits_cert(r1), "done")
    assert t.debits(r2) == "applied"
    assert t.counters() == (4, 2, 2)
    assert t.c.channels()["debits:target"] == (4, "0x" + certs.acc("debits", leaves(r1 + r2))[1].hex())


def test_shortfall_refuses_range_counts_and_stops_channel(deploy, clock):
    """An injected bug leaves EXCHANGE one unit short of a credit: the valid debit its backing does not cover makes
    the range answer `limit: shortfall <debitId>`, counted (fromId, debitId) once, nothing paid and nothing added to
    the channel; the strict channel stops there (the next range is `state`)."""
    t = tenv.setup(deploy, clock, patch=tenv.SHORT_BUG)
    assert t.order(t.next_id, BOB, 1_000_000, 0, 1_000_000, 0) == "applied"   # credit 0: EXCHANGE 0.999999
    t.next_id += 1
    a = t.accounts()
    assert a["exchange"] == Decimal("0.999999") and a["residuals"] == 1
    rows = [(0, 0, 1, CAROL, 400_000), (1, 0, 0, BOB, 600_000)]
    before = (t.accounts(), t.balance(BOB), t.balance(CAROL), t.c.channels())
    assert t.debits(rows) == "limit: shortfall 1"
    assert shortfalls(t) == "1|0|1||0.000000"
    assert t.debits(rows) == "limit: shortfall 1"                       # retried: still one refused range
    assert shortfalls(t) == "1|0|1||0.000000"
    assert (t.accounts(), t.balance(BOB), t.balance(CAROL), t.c.channels()) == before
    assert t.counters() == (0, 0, 0)
    assert t.c.get("getCertDone", cm.S("ExchangeDebits"), cm.S("0")) == "none"
    t.refused(t.debits_cert([(2, 0, 0, BOB, 1)]), "state")
    assert t.debits([(0, 0, 1, CAROL, 400_000)], to_id=0) == "applied"   # a range the backing covers applies
    assert t.counters() == (1, 0, 1)


def test_debit_paid_only_from_own_credit_backing(deploy, clock):
    """Review M-4: a new user's toExchange adds its own residual and csUSDC, which never pay the stuck range."""
    t = tenv.setup(deploy, clock, patch=tenv.SHORT_BUG)
    assert t.order(t.next_id, BOB, 1_000_000, 0, 1_000_000, 0) == "applied"
    t.next_id += 1
    rows = [(0, 0, 0, BOB, 1_000_000)]
    assert t.debits(rows) == "limit: shortfall 0"
    t.fund(ALICE, "100")
    assert to_exchange(t, ALICE, "50") == 1
    assert t.accounts()["exchange"] == Decimal("50.949999")
    assert t.debits(rows) == "limit: shortfall 0"
    assert t.balance(BOB) == 1 and residual(t, 1) == 49_950_000
    assert shortfalls(t) == "1|0|0||0.000000"


def test_void_shortfall_writes_off_residual_and_credit_settles(deploy, clock):
    """Q9: a voidShortfall (two thirds, 7 days after arrival) naming the short debit: the range applies, the named debit
    pays what its backing holds and only the rest is written off from its credit's residual (getShortfalls
    writtenOff; controller ruling, fix round 1), the credit settles, the channel runs again; the ids at or below the
    new next debit id leave the voided list."""
    t, rows = tenv.short(deploy, clock)
    assert t.decide(1, tenv.K_VOID_SHORTFALL, "", "1", executed_at=clock.now) == f"pending {clock.now + tenv.WEEK}"
    assert t.debits(rows) == "limit: shortfall 1"
    clock.advance(ms=tenv.WEEK)
    assert t.debits(rows) == "applied"                                    # the decision applies first (lazy)
    assert shortfalls(t) == "1|0|1||0.000001"
    assert t.balance(CAROL) == Decimal("0.4") and t.balance(BOB) == Decimal("1.599999")
    assert residual(t, 0) == 0 and t.c.get("getOpenCredits").split("|")[0] == "0"
    a = t.accounts()
    assert a["exchange"] == 0 and a["residuals"] == 0
    assert a["exchange"] + Decimal("0.000001") == a["residuals"] + Decimal("0.000001")   # I23 after a bug
    assert a["supply"] == a["exchange"] + a["dust"] + a["fund"] + t.balance(BOB) + t.balance(CAROL)   # I5
    assert t.counters() == (2, 0, 2)
    assert t.c.channels()["debits:target"] == (2, "0x" + certs.acc("debits", leaves(rows))[1].hex())


def test_named_debit_its_backing_covers_is_paid(deploy, clock):
    """voidShortfall is for bugs only: a named debit that passes its backing test (debit 0 here) is paid in full,
    nothing of it written off; only the short debit 1 writes off its missing unit."""
    t, rows = tenv.short(deploy, clock)
    assert t.decide(1, tenv.K_VOID_SHORTFALL, "", "0,1").startswith("pending ")
    clock.advance(ms=tenv.WEEK)
    assert t.debits(rows) == "applied"
    assert t.balance(CAROL) == Decimal("0.4") and t.balance(BOB) == Decimal("1.599999")
    assert shortfalls(t) == "1|0|1||0.000001"
    assert t.counters() == (2, 0, 2)


def test_void_shortfall_without_refused_range_refused(deploy, clock):
    """No range refused and pending (none ever, or the refused range applied since): `state` at arrival, nothing
    recorded; a later legitimate debit cannot be pre-named."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    to_exchange(t, ALICE, "10")
    before = (shortfalls(t), t.c.channels()["decisions.token:target"], t.c.get("getBounds"))
    t.refused(t.decision(1, tenv.K_VOID_SHORTFALL, "", "0"), "state")
    assert (shortfalls(t), t.c.channels()["decisions.token:target"], t.c.get("getBounds")) == before
    assert t.c.get("getCertDone", cm.S("Decision"), cm.S("1")) == "none"
    assert t.debits([(0, 0, 0, ALICE, 9_950_000)]) == "applied"
    assert t.balance(ALICE) == Decimal("99.95") and shortfalls(t) == "0|-1|-1||0.000000"
    u, rows = tenv.short(deploy, clock)
    assert u.debits(rows[:1]) == "applied"                               # range 0..0 applies: nothing pending now
    u.refused(u.decision(1, tenv.K_VOID_SHORTFALL, "", "1"), "state")
    assert shortfalls(u) == "1|0|1||0.000000"


def test_void_shortfall_ids_outside_refused_range_refused(deploy, clock):
    """Only ids of the refused range fromId..fromId + 63: an id beyond it (a future debit) or below fromId `state`,
    nothing recorded."""
    t, rows = tenv.short(deploy, clock)
    before = (shortfalls(t), t.c.channels()["decisions.token:target"])
    for pid, value in enumerate(("64", "1,64", "100")):
        t.refused(t.decision(pid + 1, tenv.K_VOID_SHORTFALL, "", value), "state")
    assert (shortfalls(t), t.c.channels()["decisions.token:target"]) == before
    assert t.decide(9, tenv.K_VOID_SHORTFALL, "", "0,63").startswith("pending ")


def test_partial_write_off_pays_available_part(deploy, clock):
    """Controller ruling (fix round 1): a named short debit pays min(amount, backing) to its recipient and writes off
    only the missing rest; I5 exact and EXCHANGE + loss = Σ residuals + written off. Here the 1-unit bug leaves debit
    1 (0.6) with 0.599999 of backing after debit 0, and a second credit's csUSDC never pays it (M-4)."""
    t, rows = tenv.short(deploy, clock)
    t.fund(ALICE, "100")
    assert to_exchange(t, ALICE, "10") == 1
    assert t.debits(rows) == "limit: shortfall 1"
    assert t.decide(1, tenv.K_VOID_SHORTFALL, "", "1").startswith("pending ")
    clock.advance(ms=tenv.WEEK)
    assert t.debits(rows) == "applied"
    assert t.balance(BOB) == Decimal("1.599999") and t.balance(CAROL) == Decimal("0.4")
    a = t.accounts()
    assert a["exchange"] == a["residuals"] and residual(t, 1) == 9_950_000      # ALICE's credit untouched (+ slices)
    assert a["exchange"] + Decimal("0.000001") == a["residuals"] + Decimal(shortfalls(t).split("|")[4])
    assert a["supply"] == a["exchange"] + a["dust"] + a["fund"] + sum(t.balance(h) for h in (ALICE, BOB, CAROL))


def test_named_id_beyond_refused_range_not_prenamed(deploy, clock):
    """A voidShortfall names id 2, beyond the refused range 0..1. Once that range applies the named ids end: a later
    debit 2 that meets a shortfall is refused `limit` and counted, not partly written off."""
    t, rows = tenv.short(deploy, clock)
    assert t.decide(1, tenv.K_VOID_SHORTFALL, "", "1,2").startswith("pending ")
    clock.advance(ms=tenv.WEEK)
    assert t.debits(rows) == "applied"
    assert shortfalls(t) == "1|0|1||0.000001"                            # the named ids ended with the range
    assert t.order(t.next_id, BOB, 1_000_000, 0, 1_000_000, 0) == "applied"    # a second short credit (id 1)
    t.next_id += 1
    assert t.debits([(2, 1, 0, BOB, 1_000_000)]) == "limit: shortfall 2"
    assert shortfalls(t) == "2|2|2||0.000001"                            # counted, nothing more written off
    assert t.counters() == (2, 0, 2)
    assert residual(t, 1) == 1_000_000


def test_void_shortfall_bound_to_the_range_it_arrived_under(deploy, clock):
    """D2 (key x) names id 2 under refused range 0..1 and arrives a day after D1 (names 1). D1 applies and the range
    applies; a second short credit makes debit 2 a new refused range; D2 then applies as a no-op (voided stays empty)
    and debit 2 is still refused `limit` and counted once (Task 18 review)."""
    t, rows = tenv.short(deploy, clock)
    assert t.decide(1, tenv.K_VOID_SHORTFALL, "", "1").startswith("pending ")
    clock.advance(ms=tenv.DAY)
    assert t.decide(2, tenv.K_VOID_SHORTFALL, "x", "2").startswith("pending ")
    clock.advance(ms=tenv.WEEK - tenv.DAY)
    assert t.debits(rows) == "applied"                                   # D1 applied first; 2 is still not due
    assert t.order(t.next_id, BOB, 1_000_000, 0, 1_000_000, 0) == "applied"    # a second short credit (id 1)
    t.next_id += 1
    assert t.debits([(2, 1, 0, BOB, 1_000_000)]) == "limit: shortfall 2"
    clock.advance(ms=tenv.DAY)                                           # D2 is due: it applies at the next call
    assert t.debits([(2, 1, 0, BOB, 1_000_000)]) == "limit: shortfall 2"
    assert shortfalls(t) == "2|2|2||0.000001"                            # D2 named nothing: nothing voided, nothing written off
    assert residual(t, 1) == 1_000_000


def test_partial_write_off_above_dust(deploy, clock):
    """A named short debit u = 5.000000 with backing 2.000000 pays 2 and writes off 3 (0 < p < u, far above dust);
    I5 exact and EXCHANGE + loss = Σ residuals + written off (I23)."""
    t = tenv.setup(deploy, clock, patch=tenv.SHORT_BUG_3)
    assert t.order(t.next_id, BOB, 5_000_000, 0, 5_000_000, 0) == "applied"
    t.next_id += 1
    rows = [(0, 0, 0, BOB, 5_000_000)]
    assert t.debits(rows) == "limit: shortfall 0"
    assert t.decide(1, tenv.K_VOID_SHORTFALL, "", "0").startswith("pending ")
    clock.advance(ms=tenv.WEEK)
    assert t.debits(rows) == "applied"
    assert t.balance(BOB) == Decimal("7")                       # its 5 net + the 2 paid
    assert shortfalls(t) == "1|0|0||3.000000"
    a = t.accounts()
    assert a["exchange"] == 0 and a["residuals"] == 0
    assert a["exchange"] + Decimal("3") == a["residuals"] + Decimal(shortfalls(t).split("|")[4])   # I23 after a bug
    assert a["supply"] == a["exchange"] + a["dust"] + a["fund"] + t.balance(BOB)   # I5
    assert t.counters() == (1, 0, 1)


def test_snapshot_values_in_7_6_order(deploy, clock):
    """§7.6: Token's snapshot is period|totalSupply|nextWithdrawalId|mintedBelow|nextCreditId|next debit|EXCHANGE|copy
    nonce, then count|acc of each channel end in table order (all units 10^-6)."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    t.fund(BOB, "1")
    to_exchange(t, ALICE, "10")
    t.c.ok(ALICE, "burnForEvm", cm.D("10"), cm.S("0x" + "11" * 20))
    assert t.debits([(0, 0, 1, CAROL, 1_000_000)]) == "applied"
    clock.advance(hours=1)
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))
    words = t.c.get("getSnapshot").split("\n")[-1].split("|")
    supply = int(t.accounts()["supply"] * 10 ** 6)
    assert words[:8] == [str(clock.now // 3_600_000), str(supply), "1", "2", "1", "1", "8950000", "0"]
    ch = t.c.get("getChannels").split("\n")
    assert len(words) == 8 + 2 * len(ch) == 22
    assert words[8:] == [w for line in ch for w in line.split("|")[2:]]


def test_debits_ranges_cross_checked_with_exchange(deploy, clock):
    """§7.11: Token's `debits` target end equals Exchange's source end once the ranges, archived as Exchange keeps them
    (the last 512 debits, getDebitsFrom), are relayed as signed; makers and rests are paid, I23 holds."""
    t = tenv.setup(deploy, clock)
    keys, ms, h = tenv.set0()
    x = deploy("CsUsdcExchange", tenv.consts_for(h))
    assert x.relay(t.relayer, tenv.genesis_cert(t.signer, ms, h)) == "applied"
    makers = [cm.key(f"t-maker-{i}") for i in range(3)]
    for i, m in enumerate(makers):
        x.ok(m, "payable", cm.D("60"), cm.h.v_bytes(f"ask|0.0{5 + i // 2}".encode()))   # 3 CS at 0.05, 0.05, 0.06
    for who in (ALICE, BOB, CAROL):
        t.fund(who, "100")
    for k, (who, amount) in enumerate(((ALICE, "4"), (BOB, "2"), (CAROL, "5"), (ALICE, "1"))):
        assert to_exchange(t, who, amount) == k
        fields = t.c.get("getCredit", cm.L(k)).split("|")[:5]
        assert x.relay(t.relayer, t.signer.cert("ExchangeCredit", certs.parse_fields("ExchangeCredit", "|".join(fields)))) \
            == "applied"
    n = int(x.get("getNextDebitId"))
    assert n >= 6
    archive = []
    for line in x.get("getDebitsFrom", cm.L(0), cm.I(100)).split("\n"):
        d, c, k, w, amount, _ = line.split("|")
        archive.append((int(d), int(c), int(k), certs.b58decode(w), int(Decimal(amount) * 10 ** 6)))
    assert [r[0] for r in archive] == list(range(n))
    for lo, hi in ((0, 1), (1, 4), (4, n)):                               # three ranges as archived
        assert t.debits(archive[lo:hi]) == "applied"
        assert t.counters()[0] == hi
    assert t.c.channels()["debits:target"] == x.channels()["debits:source"]
    assert t.counters() == (n, 0, n)
    assert sum(t.balance(m) for m in makers) > 0
    assert t.accounts()["exchange"] == 0 and t.c.get("getOpenCredits").split("|")[0] == "0"
    i5_i23(t, ALICE, BOB, CAROL, *makers)
