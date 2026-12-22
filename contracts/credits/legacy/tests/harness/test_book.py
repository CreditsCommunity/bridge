"""The CS/csUSDC order book (Task 12; §5.4 order book, §5.5 ask/sell, §5.9, §8.3, §10 I4/I5).

The contract is in Normal with three founders (normal(3)); csUSDC reach the users through the mint
(two approvals of three), as in test_bridge_flow.py. The swap fee is 0.1 %.

These tests exercise the book itself, at prices far from the conservative price 0.02, so they run
on a variant whose daily band (Task 13) admits every price from 0.000001 to about 20
(BAND_DOWN 0.99999, BAND_UP 1000; the real band is tested in test_band_conversion.py). The mints
happen before any ask, so the conversion at mint buys nothing and the whole net is minted."""
from decimal import Decimal

import pytest

import bridge as bm
from bridge import D, I, L, S, attest_vault, b58, key, normal


WIDE = {"BAND_DOWN": "0.99999", "BAND_UP": "1000"}


@pytest.fixture
def bridge(deploy_variant, clock):
    return variant_normal(deploy_variant, clock, {})


@pytest.fixture
def carol():
    return key("carol")


@pytest.fixture
def dave():
    return key("dave")


def mint(b, dep_id, to, amount):
    """amount − 0.05 bridge fee to `to` (deposit dep_id approved by two of the three founders)."""
    tx = "0x" + f"{dep_id:064x}"
    for i, want in ((0, "pending 1"), (1, "minted")):
        assert b.ok(b.rels[i].node, "approveMint", L(dep_id), S(b58(to)), D(amount), D("0"), S(tx), S("v1")) == want


def bal(b, who) -> Decimal:
    return Decimal(b.get("balanceOf", S(b58(who))))


def claimable(b, who) -> Decimal:
    return Decimal(b.get("getCsClaimable", S(b58(who))))


def test_ask_buy_claim_flow(bridge, clock, alice, carol):
    """§8.3: Carol asks 10,000 CS at 0.01; Alice buy(101, 0) pays 100 to Carol and 0.1 to the fund,
    gets 10,000 CS claimable, 0.9 unspent; claimCs delivers them."""
    mint(bridge, 0, alice, "101.05")
    assert bal(bridge, alice) == Decimal("101")
    before = bridge.accounts()
    r = bridge.pay(carol, "10000", "ask|0.01")
    assert r["ok"] and r["ret"] == "ask 1", r
    assert bridge.getj("getOrder", L(1)) == {"id": 1, "side": "ask", "owner": b58(carol), "price": "0.010000",
                                             "remaining": "10000.000000", "filledCs": "0.000000", "at": clock.now}
    assert [o["id"] for o in bridge.getj("getAsks", I(10))] == [1]
    a = bridge.accounts()
    assert Decimal(a["asksEscrow"]) == 10000
    assert Decimal(a["csLiabilities"]) == Decimal(before["csLiabilities"]) + 10000
    assert bridge.ok(alice, "buy", D("101"), D("0")) == "bought 10000.000000 for 100.100000"
    assert bal(bridge, alice) == Decimal("0.9")
    assert bal(bridge, carol) == Decimal("100")
    assert claimable(bridge, alice) == 10000
    assert bridge.get("getOrder", L(1)) == ""
    a = bridge.accounts()
    assert Decimal(a["fund"]) == Decimal(before["fund"]) + Decimal("0.1")
    assert Decimal(a["asksEscrow"]) == 0 and Decimal(a["csClaimable"]) == 10000
    r = bridge.call(alice, "claimCs")
    assert r["ok"] and r["emitted"] == [(bridge.address, b58(alice), 10000, 0)]
    assert Decimal(bridge.accounts()["csLiabilities"]) == Decimal(before["csLiabilities"])


def test_buy_with_max_price_and_unspent(bridge, alice, carol, dave):
    """Asks by price then id; maxPrice stops the matching; the rest stays with the buyer."""
    mint(bridge, 0, alice, "50.05")
    assert bridge.pay(carol, "1000", "ask|0.02")["ret"] == "ask 1"
    assert bridge.pay(dave, "1000", "ask|0.01")["ret"] == "ask 2"
    assert bridge.pay(carol, "1000", "ask|0.03")["ret"] == "ask 3"
    assert [o["id"] for o in bridge.getj("getAsks", I(10))] == [2, 1, 3]
    assert bridge.ok(alice, "buy", D("50"), D("0.02")) == "bought 2000.000000 for 30.030000"
    assert bal(bridge, alice) == Decimal("19.97")
    assert bal(bridge, dave) == Decimal("10") and bal(bridge, carol) == Decimal("20")
    assert [o["id"] for o in bridge.getj("getAsks", I(10))] == [3]
    bridge.accounts()


def test_bid_sell_mirror(bridge, alice, carol):
    """The mirror of §8.3: Alice bids 10 csUSDC at 0.02; Carol sells 500 CS: 9.99 to Carol, 0.01 to
    the fund; the 500 CS stay on Alice's bid until she collects them (ruling b)."""
    mint(bridge, 0, alice, "20.05")
    before = bridge.accounts()
    assert int(bridge.ok(alice, "placeBid", D("10"), D("0.02"))) == 1
    assert bal(bridge, alice) == Decimal("10")
    a = bridge.accounts()
    assert Decimal(a["bidEscrow"]) == 10 and Decimal(a["balances"]) == Decimal(before["balances"]) - 10
    r = bridge.pay(carol, "500", "sell|0")
    assert r["ok"] and r["ret"] == "sold 500.000000 for 9.990000", r
    assert bal(bridge, carol) == Decimal("9.99")
    assert claimable(bridge, alice) == 0 and claimable(bridge, carol) == 0
    o = bridge.getj("getOrder", L(1))
    assert (o["side"], o["remaining"], o["filledCs"]) == ("bid", "0.000000", "500.000000")
    assert bridge.getj("getBids", I(10)) == []                     # closed: not listed
    a = bridge.accounts()
    assert Decimal(a["bidEscrow"]) == 0 and Decimal(a["bidFilledCs"]) == 500
    assert Decimal(a["fund"]) == Decimal(before["fund"]) + Decimal("0.01")
    bridge.fails(carol, "claimOrder", L(1), prefix="state")         # not hers
    assert Decimal(bridge.ok(alice, "claimOrder", L(1))) == 500
    assert claimable(bridge, alice) == 500
    assert bridge.get("getOrder", L(1)) == ""
    bridge.fails(alice, "claimOrder", L(1), prefix="state")
    a = bridge.accounts()
    assert Decimal(a["bidFilledCs"]) == 0 and Decimal(a["csClaimable"]) == 500


def test_sell_partly_unsold_to_claimable(bridge, alice, carol):
    """sell|minPrice: bids below minPrice are not filled; the unsold CS go to the seller's claim."""
    mint(bridge, 0, alice, "20.05")
    bridge.ok(alice, "placeBid", D("2"), D("0.02"))                 # buys 100 CS
    bridge.ok(alice, "placeBid", D("2"), D("0.01"))
    r = bridge.pay(carol, "300", "sell|0.015")
    assert r["ok"] and r["ret"] == "sold 100.000000 for 1.998000", r
    assert claimable(bridge, carol) == 200
    assert [b["price"] for b in bridge.getj("getBids", I(10))] == ["0.010000"]
    bridge.ok(alice, "cancelBid", L(1))                             # closed, 100 CS filled
    assert claimable(bridge, alice) == 100
    bridge.ok(alice, "cancelBid", L(2))
    assert bal(bridge, alice) == Decimal("18")
    a = bridge.accounts()
    assert Decimal(a["bidEscrow"]) == 0 and Decimal(a["bidFilledCs"]) == 0


def test_cancel_ask_credits_claimable(bridge, alice, carol):
    assert bridge.pay(carol, "10000", "ask|0.01")["ret"] == "ask 1"
    bridge.fails(alice, "cancelAsk", L(1), prefix="state")         # not the owner
    bridge.fails(carol, "cancelBid", L(1), prefix="state")         # not a bid
    bridge.fails(carol, "cancelAsk", L(7), prefix="state")         # unknown
    bridge.ok(carol, "cancelAsk", L(1))
    assert claimable(bridge, carol) == 10000
    a = bridge.accounts()
    assert Decimal(a["asksEscrow"]) == 0 and Decimal(a["csClaimable"]) == 10000
    bridge.fails(carol, "cancelAsk", L(1), prefix="state")


def test_order_limits_and_inputs(bridge, alice, carol):
    """§5.1/§11: 10 CS and 0.10 csUSDC minimum, 20 orders per wallet; bad inputs refunded."""
    mint(bridge, 0, alice, "10.05")
    bridge.pay_fails(carol, "9.999999", "ask|0.01", "amount")
    bridge.fails(alice, "placeBid", D("0.099999"), D("0.01"), prefix="amount")
    bridge.fails(alice, "placeBid", D("11"), D("0.01"), prefix="amount")              # above the balance
    bridge.fails(alice, "placeBid", D("1"), D("0.0000001"), prefix="amount")
    bridge.fails(alice, "placeBid", D("1"), D("0"), prefix="amount")
    bridge.fails(alice, "buy", D("11"), D("0"), prefix="amount")
    bridge.fails(alice, "buy", D("1E+5000000"), D("0"), prefix="amount")
    for i in range(10):
        assert bridge.pay(carol, "10", "ask|0.01")["ok"]
        assert bridge.pay(carol, "10", "ask|0.02")["ok"]
    bridge.pay_fails(carol, "10", "ask|0.01", "limit")
    for i in range(20):
        bridge.ok(alice, "placeBid", D("0.1"), D("0.01"))
    bridge.fails(alice, "placeBid", D("0.1"), D("0.01"), prefix="limit")
    assert len(bridge.getj("getAsks", I(1000))) == 20                # capped at 100, 20 exist
    bridge.accounts()


def test_self_fill_allowed(bridge, alice):
    """Self-fills are allowed (marked inside the book for Task 13, D17)."""
    mint(bridge, 0, alice, "10.05")
    assert bridge.pay(alice, "100", "ask|0.01")["ret"] == "ask 1"
    assert bridge.ok(alice, "buy", D("2"), D("0")) == "bought 100.000000 for 1.001000"
    assert bal(bridge, alice) == Decimal("9.999")
    assert claimable(bridge, alice) == 100
    bridge.accounts()


def test_full_claim_table_never_blocks_a_maker(deploy_variant, clock, alice, carol, dave):
    """Ruling b/c with MAX_CLAIMABLE = 2: a taker needs a claim slot of its own (checked first,
    `limit`, CS refunded); the CS filled into a bid stay on the bid, so a full table never blocks a
    seller with a slot, and the maker collects them once a slot is free."""
    t = variant_normal(deploy_variant, clock, {"MAX_CLAIMABLE": "2L"})
    erin = key("erin")
    mint(t, 0, alice, "20.05")
    mint(t, 1, carol, "20.05")
    assert int(t.ok(alice, "placeBid", D("10"), D("0.02"))) == 1
    for who in (dave, erin):                                      # two claims of 10 CS: the table is full
        n = t.pay(who, "10", "ask|0.01")["ret"].split()[1]
        t.ok(who, "cancelAsk", L(int(n)))
    t.pay_fails(carol, "500", "sell|0", "limit")                   # no slot for her unsold CS: refunded
    t.fails(carol, "buy", D("1"), D("0"), prefix="limit")
    r = t.pay(dave, "500", "sell|0")                               # dave has a slot: sells into Alice's bid
    assert r["ok"] and r["ret"] == "sold 500.000000 for 9.990000", r
    assert claimable(t, dave) == 10                                 # nothing unsold
    t.fails(alice, "claimOrder", L(1), prefix="limit")             # Alice has no slot yet
    t.fails(alice, "cancelBid", L(1), prefix="limit")
    r = t.call(carol, "deliverCs", S(b58(dave)))
    assert r["ok"] and r["emitted"] == [(t.address, b58(dave), 10, 0)]
    assert Decimal(t.ok(alice, "claimOrder", L(1))) == 500
    assert claimable(t, alice) == 500
    t.accounts()


def test_orders_refused_while_paused(bridge, alice, carol):
    """§5.12: while paused ask/sell/placeBid/buy → "paused"; cancelAsk/cancelBid still open."""
    mint(bridge, 0, alice, "20.05")
    assert bridge.pay(carol, "100", "ask|0.01")["ok"]
    assert bridge.ok(bridge.rels[0].node, "pause", S("test")) == "paused"
    bridge.pay_fails(carol, "100", "ask|0.01", "paused")
    bridge.pay_fails(carol, "100", "sell|0", "paused")
    bridge.fails(alice, "placeBid", D("1"), D("0.01"), prefix="paused")
    bridge.fails(alice, "buy", D("1"), D("0"), prefix="paused")
    bridge.ok(carol, "cancelAsk", L(1))


def test_orders_closed_before_normal(ex, bytecode, recorder, clock, executor, alice):
    b = bm.deploy(ex, recorder, bytecode, executor=executor)
    b.pay_fails(alice, "100", "ask|0.01", "state")
    b.fails(alice, "placeBid", D("1"), D("0.01"), prefix="state")
    b.fails(alice, "buy", D("1"), D("0"), prefix="state")
    b.fails(alice, "cancelAsk", L(1), prefix="state")              # closed before Normal (§5.12)
    b.fails(alice, "cancelBid", L(1), prefix="state")
    b.fails(alice, "claimOrder", L(1), prefix="state")


def test_invariants_after_trades(bridge, clock, alice, bob, carol, dave):
    """§10 I4/I5 after a mix of trades: accounts() checks I5 exactly and the CS liabilities sum
    (claimable + asks escrow + bid fills + bonds + bond deposits + reserve + dust); the liabilities
    move exactly by the CS paid in minus the CS delivered."""
    mint(bridge, 0, alice, "300.05")
    mint(bridge, 1, bob, "77.777777")
    base = Decimal(bridge.accounts()["csLiabilities"])
    paid = Decimal(0)
    for who, amount, text in ((carol, "1234.567891", "ask|0.013"), (dave, "999.999999", "ask|0.017"),
                              (carol, "50", "ask|0.000001"), (dave, "7777.7", "ask|0.021")):
        assert bridge.pay(who, amount, text)["ok"]
        paid += Decimal(amount)
    assert bridge.ok(alice, "buy", D("12.345678"), D("0")).startswith("bought ")
    assert bridge.ok(bob, "buy", D("33.333333"), D("0.02")).startswith("bought ")
    bridge.ok(alice, "placeBid", D("3.333333"), D("0.019"))
    bridge.ok(bob, "placeBid", D("1.000001"), D("0.03"))
    bridge.ok(alice, "placeBid", D("0.7"), D("0.011"))
    for who, amount, text in ((carol, "123.456789", "sell|0"), (dave, "1000", "sell|0.015")):
        assert bridge.pay(who, amount, text)["ok"]
        paid += Decimal(amount)
    a = bridge.accounts()
    assert Decimal(a["csLiabilities"]) == base + paid
    delivered = Decimal(0)
    for who in (alice, bob, carol, dave):
        owed = claimable(bridge, who)
        if owed >= Decimal("0.001"):
            r = bridge.call(who, "claimCs")
            assert r["ok"] and len(r["emitted"]) == 1
            integral, fraction = r["emitted"][0][2], r["emitted"][0][3]       # Amount: fraction in 10^-18
            sent = Decimal(integral) + Decimal(fraction) / Decimal(10) ** 18
            assert abs(sent - owed) < Decimal("0.000001")                   # the double of the 6-decimal amount
            delivered += owed - claimable(bridge, who)
    a = bridge.accounts()
    assert Decimal(a["csLiabilities"]) == base + paid - delivered
    for oid in (5, 6, 7):                                         # the bids, also closed ones with CS filled
        o = bridge.get("getOrder", L(oid))
        if o:
            owner = alice if bridge.getj("getOrder", L(oid))["owner"] == b58(alice) else bob
            bridge.ok(owner, "cancelBid", L(oid))
    a = bridge.accounts()
    assert Decimal(a["bidEscrow"]) == 0 and Decimal(a["bidFilledCs"]) == 0
    assert Decimal(a["csLiabilities"]) == base + paid - delivered


def variant_normal(deploy_variant, clock, constants):
    t = deploy_variant({**WIDE, **constants})
    t.rels = normal(t, clock, 3)
    attest_vault(t, t.rels, user_usdc="10000", next_deposit=10)
    return t


def test_new_seller_needs_one_csusdc(bridge, alice, bob, carol):
    """Fix round 1: a wallet without a balance entry sells only for a net of at least 1 csUSDC (the
    new-holder rule, checked before any change: the CS go back); a holder sells any amount."""
    mint(bridge, 0, alice, "20.05")
    mint(bridge, 1, bob, "5.05")
    bridge.ok(alice, "placeBid", D("10"), D("0.02"))
    bridge.pay_fails(carol, "10", "sell|0", "amount")               # 0.2 − 0.0002 for a new holder
    assert bridge.pay(bob, "10", "sell|0")["ret"] == "sold 10.000000 for 0.199800"
    assert bridge.pay(carol, "60", "sell|0")["ret"] == "sold 60.000000 for 1.198800"
    bridge.accounts()


def test_holder_bound_through_the_book(deploy_variant, clock, alice, bob, carol, dave):
    """Fix round 1 (critical), HOLDER_CAP = 4: entry-less ask makers reserve holder slots, so
    transfers, new sellers and further entry-less makers stop at the bound and the fills settle
    into the reserved slots."""
    t = variant_normal(deploy_variant, clock, {"HOLDER_CAP": "4L"})
    erin, frank = key("erin"), key("frank")
    mint(t, 0, alice, "50.05")
    mint(t, 1, bob, "50.05")                                       # 2 holders
    assert t.pay(carol, "100", "ask|0.02")["ok"]                   # reserves slot 3
    assert t.pay(carol, "100", "ask|0.03")["ok"]                   # its own slot again
    assert t.pay(dave, "100", "ask|0.02")["ok"]                    # reserves slot 4
    t.pay_fails(erin, "100", "ask|0.02", "limit")
    t.fails(alice, "transfer", S(b58(frank)), D("5"), prefix="limit")
    t.ok(alice, "placeBid", D("2"), D("0.01"))
    t.pay_fails(erin, "200", "sell|0", "limit")                    # net 1.998: a new holder, no slot
    assert t.ok(bob, "buy", D("10"), D("0")) == "bought 300.000000 for 7.007000"
    assert bal(t, carol) == Decimal("5") and bal(t, dave) == Decimal("2")
    t.fails(alice, "transfer", S(b58(frank)), D("5"), prefix="limit")
    t.ok(alice, "transfer", S(b58(carol)), D("5"))                 # between holders
    t.accounts()


def test_full_book_evicts_worst(deploy_variant, clock, alice, bob, carol, dave):
    """Fix round 1, ORDER_CAP = 4 (2 open asks and 2 open bids), BOOK_RECORD_CAP = 5: a full side
    never blocks the other; a strictly better order evicts the worst open order of its side (bid:
    remainder refunded; ask: CS to the owner's claim); closed bids are off the open caps, and at the
    record bound the oldest closed bid's CS go to its owner's claim."""
    t = variant_normal(deploy_variant, clock, {"ORDER_CAP": "4L", "BOOK_RECORD_CAP": "5L"})
    mint(t, 0, alice, "20.05")
    mint(t, 1, bob, "20.05")
    assert int(t.ok(alice, "placeBid", D("1"), D("0.01"))) == 1
    assert int(t.ok(alice, "placeBid", D("1"), D("0.02"))) == 2     # the bid side is full
    assert t.pay(carol, "10", "ask|0.05")["ret"] == "ask 3"          # ... and asks are still open
    assert t.pay(carol, "10", "ask|0.06")["ret"] == "ask 4"          # the ask side is full
    t.fails(alice, "placeBid", D("1"), D("0.01"), prefix="limit")   # not better than the worst bid
    assert int(t.ok(bob, "placeBid", D("1"), D("0.015"))) == 5      # evicts bid 1: 1 csUSDC back to Alice
    assert t.get("getOrder", L(1)) == "" and bal(t, alice) == Decimal("19")
    t.pay_fails(dave, "10", "ask|0.06", "limit")
    assert t.pay(dave, "10", "ask|0.04")["ret"] == "ask 6"          # evicts ask 4: Carol's CS to her claim
    assert claimable(t, carol) == 10 and t.get("getOrder", L(4)) == ""
    assert t.pay(bob, "50", "sell|0")["ret"] == "sold 50.000000 for 0.999000"   # closes bid 2 (off the cap)
    assert t.getj("getOrder", L(2))["remaining"] == "0.000000"
    assert int(t.ok(bob, "placeBid", D("1"), D("0.001"))) == 7      # records 5
    r = t.pay(bob, "2000", "sell|0.001")                           # closes bids 5 (self-fill) and 7
    assert r["ret"] == "sold 1066.666666 for 1.998000", r
    assert t.getj("getOrder", L(5))["remaining"] == "0.000000"
    assert t.getj("getOrder", L(7))["remaining"] == "0.000000"
    assert claimable(t, bob) == Decimal("933.333334")
    assert int(t.ok(alice, "placeBid", D("1"), D("0.01"))) == 8     # records full: the oldest closed bid (2) evicted
    assert t.get("getOrder", L(2)) == "" and claimable(t, alice) == 50
    a = t.accounts()
    assert Decimal(a["bidFilledCs"]) == Decimal("1066.666666")
