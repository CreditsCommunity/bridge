"""Credits in, debits out (plan Task 10; spec §5.7.2, H2, P3, P5, N1, L7, R3): the three kinds, the per-credit caps,
the rolling 24-hour window of applied volume, the new-claim rule, the credit window of 256 ids, the last 512 debit
records with no roots, the accumulator fed by credit fills, and the `credits` and `debits` channel ends.

Every scenario ends with the I4 check (xenv.audit): CS received − CS emitted = escrow + claims + dust + pots.

Ruling (Task 10, spec §5.7.2 contradiction): the unspent rest of a buyback slice, and the whole of a slice above
SLICE_MAX, is a debit of **kind 2** (to the fund, which Token pays to `buybackFund`), never a debit of kind 0: the
fund's csUSDC goes back to the fund, never to a wallet. Buys and conversions never record a kind-2 debit (no swap-fee
debit since revision 9.6).
"""
from decimal import Decimal

import base58

import certs
import contract as cm
import xenv
from test_asks import S1, S2, BUYER, fill_claims

U = 10 ** 6
DAY = 86_400_000
HOUR = 3_600_000
ZERO = b"\0" * 32
NONE3 = "|0.000000|0.000000|0|-1" * 3


def setup(deploy, clock, **kw):
    return xenv.audit(xenv.setup(deploy, clock, **kw))


def maker(i):
    return cm.key(f"x-maker-{i}")


def applied(x, cid):
    """getCreditApplied(cid) as (amount, spent, fromDebit, toDebit)."""
    a, s, f, t = x.c.get("getCreditApplied", cm.L(cid)).split("|")
    return Decimal(a), Decimal(s), int(f), int(t)


def debit_rows(x, start=0, n=100):
    """getDebitsFrom lines as (id, creditId, kind, wallet b58, units Decimal, time)."""
    out = []
    for line in x.c.gett("getDebitsFrom", cm.L(start), cm.I(n)):
        i, c, k, w, u, t = line.split("|")
        out.append((int(i), int(c), int(k), w, Decimal(u), int(t)))
    return out


def debits_of(x, cid):
    """The debits credit cid recorded, checked: contiguous ids, each naming cid, summing exactly to its amount (L7),
    one debit of kind 1 per maker and at most one other (the rest)."""
    amount, spent, f, t = applied(x, cid)
    rows = debit_rows(x, f, t - f + 1) if t >= f else []
    assert [r[0] for r in rows] == list(range(f, t + 1))
    assert all(r[1] == cid for r in rows)
    assert sum(r[4] for r in rows) == amount
    makers = [r[3] for r in rows if r[2] == 1]
    assert len(makers) == len(set(makers)), "one debit per maker"
    assert sum(r[4] for r in rows if r[2] == 1) == spent
    assert len([r for r in rows if r[2] != 1]) == (1 if amount > spent else 0)
    return [(r[2], r[3], r[4]) for r in rows]


def window(x):
    return x.c.get("getCreditWindow")


def relay_fails(x, values, prefix):
    cert = x.signer.cert("ExchangeCredit", values)
    return x.c.fails(x.relayer, "relay", cm.v_str(cert.type), cm.v_str(cert.fields), cm.v_str(cert.payload),
                     cm.v_str(cert.sigs), prefix=prefix)


# ---- the three kinds ------------------------------------------------------------------------------------------
def test_kind0_buy_up_to_price_50_fills_cs_to_claim(deploy, clock):
    """Lowest price, then oldest; not above price; at most 50 fills; the CS to the buyer's claim; one debit per
    maker; the rest one debit of kind 0 to the buyer."""
    x = setup(deploy, clock)
    for i in range(51):
        x.ask(maker(i // 20), "10", "0.05")
    x.ask(maker(2), "10", "0.055")
    assert x.credit(0, 0, BUYER, 100 * U, 50_000) == "applied"
    assert x.claimable(BUYER) == Decimal("500")
    b = cm.b58
    assert debits_of(x, 0) == [(1, b(maker(0)), Decimal("10")), (1, b(maker(1)), Decimal("10")),
                               (1, b(maker(2)), Decimal("5")), (0, b(BUYER), Decimal("75"))]
    assert [a.split("|")[0] for a in x.c.gett("getAsks", cm.I(10))] == ["51", "52"]
    # price 0.05 again: the 51st ask only, not the one at 0.055
    x.credit(1, 0, BUYER, U, 50_000)
    assert debits_of(x, 1) == [(1, b(maker(2)), Decimal("0.5")), (0, b(BUYER), Decimal("0.5"))]
    # price 0 (any): the ask at 0.055, 10 CS for 0.55
    x.credit(2, 0, BUYER, U, 0)
    assert debits_of(x, 2) == [(1, b(maker(2)), Decimal("0.55")), (0, b(BUYER), Decimal("0.45"))]
    assert x.c.get("getAsks", cm.I(10)) == ""
    assert x.claimable(BUYER) == Decimal("520")
    assert x.c.get("getNextDebitId") == 8
    x.i4()


def test_kind1_conversion_no_swap_fee_in_exchange(deploy, clock):
    """R2 as amended: Mint charged the swap fee, Exchange charges none: 10 csUSDC buy exactly 200 CS at 0.05."""
    x = setup(deploy, clock)
    x.ask(S1, "1000", "0.05")
    x.credit(0, 1, BUYER, 10 * U, 50_000)
    assert x.claimable(BUYER) == Decimal("200")
    assert debits_of(x, 0) == [(1, cm.b58(S1), Decimal("10"))]
    # maxCsPrice below the ask: nothing, the whole amount back
    x.credit(1, 1, BUYER, 10 * U, 49_999)
    assert debits_of(x, 1) == [(0, cm.b58(BUYER), Decimal("10"))]
    # exempt from the 1-CS new-claim rule: 0.01 csUSDC buys 0.2 CS for a wallet with no claim
    x.credit(2, 1, S2, 10_000)
    assert x.claimable(S2) == Decimal("0.2")
    x.i4()


def test_kind2_slice_no_fee_25_fills_to_pot(deploy, clock):
    """No price limit, no fee, at most 25 fills; the CS to the epoch's pot; the taker is the zero wallet."""
    x = setup(deploy, clock)
    for i in range(20):
        x.ask(S1, "10", "0.05")
    for i in range(10):
        x.ask(S2, "10", "0.05")
    assert x.credit(0, 2, ZERO, 1000 * U, 1) == "applied"          # a price on a slice is ignored
    assert x.c.get("getPot", cm.L(0)) == "0|250.000000|0.000000|0|0"
    assert x.claimable(ZERO) == 0 and x.c.get("getClaims", cm.I(0), cm.I(10)) == ""
    assert debits_of(x, 0) == [(1, cm.b58(S1), Decimal("10")), (1, cm.b58(S2), Decimal("2.5")),
                               (2, cm.b58(ZERO), Decimal("987.5"))]
    assert len(x.c.gett("getAsks", cm.I(100))) == 5
    assert window(x) == "0.000000|200000.000000"                  # slices are not in the window
    x.i4()


# ---- debits ---------------------------------------------------------------------------------------------------
def test_debits_name_credit_and_sum_to_amount(deploy, clock):
    """P3, L7: each debit names its credit; a maker with several asks gets one debit; the sum is the amount."""
    x = setup(deploy, clock)
    m0, m1 = maker(0), maker(1)
    x.ask(m0, "10", "0.05")
    x.ask(m1, "10", "0.0505")
    x.ask(m0, "10", "0.051")
    x.credit(0, 0, BUYER, 2 * U)
    assert debits_of(x, 0) == [(1, cm.b58(m0), Decimal("1.01")), (1, cm.b58(m1), Decimal("0.505")),
                               (0, cm.b58(BUYER), Decimal("0.485"))]
    x.ask(m1, "100", "0.06")
    x.credit(1, 0, BUYER, 3 * U)                                    # spent exactly: 50 CS at 0.06, no rest
    assert debits_of(x, 1) == [(1, cm.b58(m1), Decimal("3"))]
    x.credit(2, 1, S2, 1_000_001)                                   # 16.666683 CS for 1.000001 (rounded up)
    rows = debits_of(x, 2)
    assert rows[0][:2] == (1, cm.b58(m1)) and sum(r[2] for r in rows) == Decimal("1.000001")
    assert applied(x, 0)[2:] == (0, 2) and applied(x, 1)[2:] == (3, 3)
    assert x.c.get("getDebit", cm.L(0)).startswith(f"0|0|1|{cm.b58(m0)}|1.010000|")
    x.i4()


def test_no_debit_of_kind_2_recorded(deploy, clock):
    """No swap-fee debit since revision 9.6: buys and conversions, spent, partly spent, refused by a cap or by the
    window, record kinds 0 and 1 only. (A slice's rest is kind 2: test_slice_rest_returns_to_the_fund.)"""
    x = setup(deploy, clock)
    x.ask(S1, "10000000", "0.05")
    x.credit(0, 0, BUYER, 10 * U)
    x.credit(1, 1, BUYER, 100 * U)
    x.credit(2, 1, BUYER, 100 * U + 1)
    x.credit(3, 0, BUYER, 200_000 * U + 1)
    x.credit(4, 0, BUYER, 200_000 * U)
    x.credit(5, 0, S2, 7 * U, 1)
    for cid in range(6):
        debits_of(x, cid)
    assert {r[2] for r in debit_rows(x)} == {0, 1}
    x.i4()


def test_slice_rest_returns_to_the_fund(deploy, clock):
    """The ruling of Task 10: a slice's unspent rest, and the whole of a slice above SLICE_MAX, is one debit of
    kind 2 (Token pays kind 2 to `buybackFund`), whatever wallet the slice names: never kind 0 to a wallet."""
    x = setup(deploy, clock)
    x.credit(0, 2, ZERO, 5 * U)                                     # no asks: all back
    assert debits_of(x, 0) == [(2, cm.b58(ZERO), Decimal("5"))]
    x.credit(1, 2, BUYER, 5 * U)                                    # a (false) slice naming a wallet
    assert debits_of(x, 1) == [(2, cm.b58(BUYER), Decimal("5"))]
    x.ask(S1, "100", "0.05")
    x.credit(2, 2, ZERO, 1000 * U + 1)                              # above SLICE_MAX: buys nothing
    assert debits_of(x, 2) == [(2, cm.b58(ZERO), Decimal("1000.000001"))]
    assert x.c.get("getPot", cm.L(0)) == "0|0.000000|0.000000|0|0"
    assert x.c.get("getBounds").split("|")[4] == "0/4", "a slice that bought nothing adds no pot entry"
    x.i4()


# ---- caps and the window --------------------------------------------------------------------------------------
def test_kind1_cap_is_conversion_max_hard_100(deploy, clock):
    x = setup(deploy, clock)
    x.ask(S1, "10000", "0.05")
    x.credit(0, 1, BUYER, 100 * U)
    assert x.claimable(BUYER) == Decimal("2000")
    x.credit(1, 1, BUYER, 100 * U + 1)
    assert applied(x, 1)[:2] == (Decimal("100.000001"), Decimal("0"))
    assert debits_of(x, 1) == [(0, cm.b58(BUYER), Decimal("100.000001"))]
    assert x.claimable(BUYER) == Decimal("2000")
    assert window(x) == "100.000000|199900.000000"
    x.i4()


def test_per_credit_caps_buy_nothing(deploy, clock):
    """P5, N1: above its cap a credit is applied as one that buys nothing: its whole amount as one debit."""
    x = setup(deploy, clock)
    x.ask(S1, "5000000", "0.05")
    x.credit(0, 0, BUYER, 200_000 * U + 1)
    assert debits_of(x, 0) == [(0, cm.b58(BUYER), Decimal("200000.000001"))]
    x.credit(1, 2, ZERO, 1000 * U + 1)
    assert debits_of(x, 1) == [(2, cm.b58(ZERO), Decimal("1000.000001"))]
    assert x.claimable(BUYER) == 0 and window(x) == "0.000000|200000.000000"
    assert x.c.get("getAccounts").startswith("5000000.000000|")
    # at the caps they spend
    x.credit(2, 0, BUYER, 200_000 * U)                              # a buy spends the buys' share of the window
    assert x.claimable(BUYER) == Decimal("3000000")
    x.credit(3, 2, ZERO, 1000 * U)
    assert x.c.get("getPot", cm.L(0)) == "0|20000.000000|0.000000|0|0"
    assert debits_of(x, 3) == [(1, cm.b58(S1), Decimal("1000"))]
    x.i4()


def test_window_200000_applied_volume_rest_returned(deploy, clock):
    """H2: the kind-0 and kind-1 volume applied in any rolling 24 hours ≤ MAX_CREDIT; a credit beyond the room
    spends the room and returns the rest; the getter answers at the hour of the last call (it reads no time). F1-3: a buy
    (kind 0) spends only while the window holds less than 150,000, a conversion uses all of it."""
    x = setup(deploy, clock)
    x.ask(S1, "10000000", "0.05")
    t = (clock.now // HOUR + 1) * HOUR                              # hour-aligned: buckets are clock hours
    clock.set(t)
    x.credit(0, 0, BUYER, 150_000 * U)
    assert window(x) == "150000.000000|50000.000000"
    clock.set(t + 12 * HOUR)
    x.credit(1, 0, BUYER, 100_000 * U)                              # a buy: the buys' share is used, all goes back
    assert applied(x, 1)[:2] == (Decimal("100000"), Decimal("0"))
    assert debits_of(x, 1) == [(0, cm.b58(BUYER), Decimal("100000"))]
    assert window(x) == "150000.000000|50000.000000"
    x.credit(2, 1, BUYER, 10 * U)                                   # a conversion still spends
    assert applied(x, 2)[1] == Decimal("10")
    x.credit(3, 2, ZERO, 1000 * U)                                  # a slice is not in the window
    assert applied(x, 3)[1] == Decimal("1000")
    clock.set(t + 24 * HOUR - 1)
    assert window(x) == "150010.000000|49990.000000"
    clock.set(t + 24 * HOUR)                                        # the hour of credit 0 rolls out
    assert window(x) == "150010.000000|49990.000000"                # no call since: the room did not grow
    x.c.ok(x.relayer, "register")
    assert window(x) == "10.000000|199990.000000"
    x.credit(4, 0, BUYER, 200_000 * U)                              # partial: up to 150,000 in the window
    assert applied(x, 4)[:2] == (Decimal("200000"), Decimal("149990"))
    assert debits_of(x, 4) == [(1, cm.b58(S1), Decimal("149990")), (0, cm.b58(BUYER), Decimal("50010"))]
    assert window(x) == "150000.000000|50000.000000"
    clock.set(t + 36 * HOUR)
    x.c.ok(x.relayer, "register")
    assert window(x) == "149990.000000|50010.000000"
    clock.set(t + 60 * HOUR)
    x.c.ok(x.relayer, "register")
    assert window(x) == "0.000000|200000.000000"
    x.i4()


def test_false_credit_bounded_by_caps(deploy, clock):
    """§3.3 item 17: false credits signed by a majority buy at most MAX_CREDIT of asks per 24 hours (kinds 0 and 1;
    buys alone at most 150,000 of it, 2,000 conversions of 100 the whole), and a slice at most SLICE_MAX each."""
    x = setup(deploy, clock)
    x.ask(S1, "10000000", "0.05")
    spent = Decimal(0)
    for cid, (kind, units) in enumerate([(0, 200_000 * U), (0, 200_000 * U), (1, 100 * U), (0, 200_000 * U + 1),
                                         (1, 100 * U + 1), (0, 1)]):
        x.credit(cid, kind, BUYER, units)
        spent += applied(x, cid)[1]
    assert spent == Decimal("150100")                               # the rest, to 200,000, only by conversions of 100
    x.credit(6, 2, ZERO, 1000 * U)
    x.credit(7, 2, ZERO, 1000 * U + 1)
    assert applied(x, 6)[1] + applied(x, 7)[1] == Decimal("1000")
    clock.advance(hours=24)
    x.credit(8, 0, BUYER, 200_000 * U)
    x.credit(9, 1, BUYER, 100 * U)
    assert applied(x, 8)[1] + applied(x, 9)[1] == Decimal("150100")
    x.i4()


# ---- claim room and the new-claim rule ------------------------------------------------------------------------
def test_no_claim_slot_buys_nothing(deploy, clock):
    """A claim table full for buys (768 of 1,024; the rest is for rewards and returns): a buy or a conversion for a new wallet buys nothing and returns its
    whole amount; a slice still buys (its CS go to the pot)."""
    x = xenv.audit(xenv.setup(deploy, clock, n=2))
    fill_claims(x)
    before = x.c.get("getClaims", cm.I(0), cm.I(100))
    x.credit(768, 0, BUYER, U)
    assert debits_of(x, 768) == [(0, cm.b58(BUYER), Decimal("1"))]
    x.credit(769, 1, BUYER, U)
    assert debits_of(x, 769) == [(0, cm.b58(BUYER), Decimal("1"))]
    assert x.claimable(BUYER) == 0 and x.c.get("getClaims", cm.I(0), cm.I(100)) == before
    x.credit(770, 2, ZERO, U)
    assert x.c.get("getPot", cm.L(0)) == "0|20.000000|0.000000|0|0"
    # a wallet with a claim still buys
    x.credit(771, 0, cm.key("x-claim-5"), U)
    assert x.claimable(cm.key("x-claim-5")) == Decimal("20.002")
    x.i4()


def test_new_claim_needs_1_cs_for_buys(deploy, clock):
    """Outer.credit's preview (Task 15 rule): a buy that would open a claim below 1 CS is skipped, its amount back;
    1 CS opens it; a wallet with a claim buys any amount; conversions are exempt."""
    x = setup(deploy, clock)
    x.ask(S1, "100", "0.05")
    x.credit(0, 0, BUYER, 49_999)                                   # 0.99998 CS
    assert debits_of(x, 0) == [(0, cm.b58(BUYER), Decimal("0.049999"))]
    assert x.claimable(BUYER) == 0 and x.c.get("getAccounts").startswith("100.000000|")
    assert window(x) == "0.000000|200000.000000", "a skipped buy spends nothing of the window"
    x.credit(1, 0, BUYER, 50_000)                                   # exactly 1 CS
    assert x.claimable(BUYER) == Decimal("1")
    x.credit(2, 0, BUYER, 1)                                        # 0.00002 CS to an existing claim
    assert x.claimable(BUYER) == Decimal("1.00002")
    x.credit(3, 1, S2, 1)                                           # a conversion: exempt
    assert x.claimable(S2) == Decimal("0.00002")
    x.i4()


# ---- the credit window and the debit records ------------------------------------------------------------------
def test_credit_once_window_256(deploy, clock):
    """Credit ids start at 0 (Done's watermark); each applies once (`done`), at most 255 ahead of the lowest
    unapplied id (`limit`); a kind above 2 is not canonical (`mismatch`)."""
    x = setup(deploy, clock)
    assert x.credit(255, 0, BUYER, 1) == "applied"
    relay_fails(x, [256, 0, BUYER, 1, 0], "limit")
    relay_fails(x, [255, 0, BUYER, 1, 0], "done")
    relay_fails(x, [1, 3, BUYER, 1, 0], "mismatch")
    assert x.c.get("getCertDone", cm.S("ExchangeCredit"), cm.S("255")) == "applied"
    assert x.c.get("getCertDone", cm.S("ExchangeCredit"), cm.S("1")) == "none"
    assert x.credit(0, 0, BUYER, 1) == "applied"
    assert x.credit(256, 0, BUYER, 1) == "applied"
    clock.advance(seconds=1)
    relay_fails(x, [0, 0, BUYER, 1, 0], "done")
    assert [r[1] for r in debit_rows(x)] == [255, 0, 256]           # debit ids 0, 1, 2 in application order
    x.i4()


def test_debit_records_512_kept_no_root_getters(deploy, clock):
    """C1, N2: the last 512 debit records in full, ids from 0; no bucket or fold roots and no root getter."""
    x = setup(deploy, clock)
    for cid in range(520):
        x.credit(cid, 0, BUYER, cid + 1)
    assert x.c.get("getNextDebitId") == 520
    assert x.c.get("getDebit", cm.L(7)) == ""
    assert x.c.get("getDebit", cm.L(8)).startswith(f"8|8|0|{cm.b58(BUYER)}|0.000009|")
    assert x.c.get("getDebit", cm.L(519)).startswith(f"519|519|0|{cm.b58(BUYER)}|0.000520|")
    assert x.c.get("getBounds").split("|")[2] == "512/512"
    assert [r[0] for r in debit_rows(x, 0, 100)] == list(range(8, 100))
    assert len(debit_rows(x, 400, 500)) == 100                      # count capped at 100
    assert x.c.get("getDebitsFrom", cm.L(520), cm.I(10)) == ""
    assert x.c.get("getCreditApplied", cm.L(263)) == ""             # the last 256 applied credits kept
    assert applied(x, 264) == (Decimal("0.000265"), Decimal("0"), 264, 264)
    assert x.c.channels()["debits:source"][0] == 520
    for g in ("getDebitRoot", "getDebitRoots", "getRoot", "getFoldRoot", "getBucketRoot"):
        assert not x.c.contract.get(g, cm.L(0))["ok"], f"{g} exists"
    x.i4()


# ---- the accumulator ------------------------------------------------------------------------------------------
def test_fills_feed_the_accumulator(deploy, clock):
    """§5.7.3: credit fills feed today's accumulator when taker ≠ maker (the taker of a slice: the zero wallet)."""
    x = setup(deploy, clock)
    x.ask(S1, "1000", "0.05")
    d = clock.now // DAY
    x.credit(0, 0, BUYER, 10 * U)                                   # 200 CS for 10: counts at 10
    x.credit(1, 0, S1, 20 * U)                                      # the maker buys its own ask: not counted
    x.credit(2, 2, ZERO, 10 * U)                                    # a slice: taker zero, counts
    assert x.c.get("getBandDay", cm.L(d)) == f"{d}|400.000000|20.000000|2|{d}" + NONE3
    assert x.c.get("getMarket").split("|")[4] == "0.050000"         # lastPrice
    x.i4()


# ---- channels -------------------------------------------------------------------------------------------------
def test_credits_channel_target_order_independent(deploy, clock):
    """Decision 18: the `credits` target end counts each applied credit once, whatever the order of arrival."""
    values = [(2, 0, BUYER, 3 * U, 0), (0, 1, S2, U, 0), (1, 2, ZERO, 5 * U, 0)]
    rec = [(str(v[0]), certs.struct_hash("ExchangeCredit", [xenv.REG] + list(v))) for v in values]
    ends = []
    for order in (values, sorted(values)):
        x = setup(deploy, clock)
        x.ask(S1, "1000", "0.05")
        for v in order:
            assert x.credit(*v) == "applied"
        ends.append(x.c.channels()["credits:target"])
        certs.check_channel(x.c, "credits", "target", rec, resend=lambda keys: None)
        x.i4()
    assert ends[0] == ends[1]


def test_debits_channel_source_acc(deploy, clock):
    """Decision 18, R3: the `debits` source end is acc of the leaves of every debit, of kinds 0, 1 and 2."""
    x = setup(deploy, clock)
    x.ask(S1, "100", "0.05")
    x.ask(S2, "100", "0.051")
    x.credit(0, 0, BUYER, 6 * U)                                    # S1 5, S2 1 (19.607843 CS): no rest
    x.credit(1, 2, ZERO, 1000 * U)                                  # S2's rest, then a kind-2 rest
    x.credit(2, 1, BUYER, 101 * U)                                  # above the cap: all back
    rows = debit_rows(x)
    assert {r[2] for r in rows} == {0, 1, 2}
    leaves = [(str(i), certs.debit_leaf(i, c, k, base58.b58decode(w), int(u * U))) for i, c, k, w, u, _ in rows]
    n, a = x.c.channels()["debits:source"]
    assert (n, bytes.fromhex(a[2:])) == certs.acc("debits", leaves)
    certs.check_channel(x.c, "debits", "source", leaves, resend=lambda keys: None)
    x.i4()
