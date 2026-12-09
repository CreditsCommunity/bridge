"""The daily price band (D11, D17) and the conversion at mint (§5.7.1, §5.9; Task 13).

The contract is in Normal with three founders (normal(3)); the link set the conservative price
0.02, so on the link day the band is [0.019, 0.024]. The swap fee is 0.1 %, the bridge fee 0.05,
the conversion 2 % of the net (between 1 and 20 csUSDC)."""
from decimal import Decimal

import pytest

import bridge as bm
from bridge import D, I, L, S, attest_vault, b58, key, normal

BOB_EVM = "0x" + "b0" * 20


@pytest.fixture
def bridge(ex, bytecode, recorder, clock, executor):
    b = bm.deploy(ex, recorder, bytecode, executor=executor)
    b.rels = normal(b, clock, 3)
    attest_vault(b, b.rels, user_usdc="10000", next_deposit=20)
    return b


@pytest.fixture
def carol():
    return key("carol")


@pytest.fixture
def grace():
    return key("grace")


def approve(b, rel, dep_id, to, amount, max_price="0"):
    tx = "0x" + f"{dep_id:064x}"
    return b.ok(rel.node, "approveMint", L(dep_id), S(b58(to)), D(amount), D(max_price), S(tx), S("v1"))


def mint(b, dep_id, to, amount, max_price="0", by=(0, 1)):
    assert approve(b, b.rels[by[0]], dep_id, to, amount, max_price) == "pending 1"
    assert approve(b, b.rels[by[1]], dep_id, to, amount, max_price) == "minted"


def bal(b, who) -> Decimal:
    return Decimal(b.get("balanceOf", S(b58(who))))


def claimable(b, who) -> Decimal:
    return Decimal(b.get("getCsClaimable", S(b58(who))))


def market(b) -> dict:
    return b.getj("getMarket")


def emitted_cs(r) -> Decimal:
    integral, fraction = r["emitted"][0][2], r["emitted"][0][3]           # Amount: fraction in 10^-18
    return Decimal(integral) + Decimal(fraction) / Decimal(10) ** 18


def test_scenario_161_full(bridge, clock, alice, bob, carol):
    """§16.1 steps 1-8 with the conversion, and the "after step 11" table (6-decimal values, D23)."""
    m = market(bridge)
    assert (m["refPrice"], m["floor"], m["ceil"], m["idleDays"]) == ("0.020000", "0.019000", "0.024000", 0)
    assert m["refDay"] == bm.day_of(clock.now)
    # 1: Bob asks 50,000 CS at 0.020
    assert bridge.pay(bob, "50000", "ask|0.020")["ret"] == "ask 1"
    # 2-3: Alice deposits 100 (id 0); R1 and R2 approve: 0.05 to the fund, 1.999 converted
    mint(bridge, 0, alice, "100")
    assert bal(bridge, alice) == Decimal("97.951000")
    assert claimable(bridge, alice) == Decimal("99.850100")
    assert bal(bridge, bob) == Decimal("1.997002")
    a = bridge.accounts()
    assert a["fund"] == "0.051998" and a["supply"] == "100.000000"
    assert bridge.getj("getOrder", L(1))["remaining"] == "49900.149900"
    # 4: R3 approves late: done, nothing happens
    assert approve(bridge, bridge.rels[2], 0, alice, "100") == "done"
    assert bal(bridge, alice) == Decimal("97.951000")
    # 5: Alice claims her CS
    r = bridge.call(alice, "claimCs")
    assert r["ok"] and len(r["emitted"]) == 1 and r["emitted"][0][1] == b58(alice)
    assert abs(emitted_cs(r) - Decimal("99.850100")) < Decimal("0.000001")
    assert claimable(bridge, alice) == 0
    # 6: Carol deposits 500 (id 1); R2 and R3 approve
    mint(bridge, 1, carol, "500", by=(1, 2))
    assert bal(bridge, carol) == Decimal("489.951000")
    assert claimable(bridge, carol) == Decimal("499.450500")
    assert bal(bridge, bob) == Decimal("11.986012")
    # 7: Carol buys 10,000 CS at up to 0.020
    assert bridge.ok(carol, "buy", D("200.2"), D("0.02")) == "bought 10000.000000 for 200.200000"
    # 8: Bob burns 200 for USDC on Polygon: withdrawal 0
    assert int(bridge.ok(bob, "burnForEvm", D("200"), S(BOB_EVM))) == 0
    # after step 11
    assert bal(bridge, alice) == Decimal("97.951000")
    assert bal(bridge, carol) == Decimal("289.751000")
    assert claimable(bridge, carol) == Decimal("10499.450500")
    assert bal(bridge, bob) == Decimal("11.986012")
    assert bridge.getj("getOrder", L(1))["remaining"] == "39400.699400"
    a = bridge.accounts()
    assert a["fund"] == "0.361988"
    assert a["supply"] == "400.050000"
    assert a["asksEscrow"] == "39400.699400"
    m = market(bridge)
    assert (m["lastPrice"], m["refPrice"], m["vwap7"]) == ("0.020000", "0.020000", "0.000000")
    # the next day: Carol's 200 csUSDC buy qualified (the conversions are below 100): ref 0.02, not idle
    clock.advance(days=1)
    m = market(bridge)
    assert (m["refPrice"], m["idleDays"], m["vwap7"]) == ("0.020000", 0, "0.020000")
    assert m["refDay"] == bm.day_of(clock.now)


def test_grace_sell_below_band_refused(bridge, clock, alice, carol, grace):
    """§16.2E: ask at 0.015 refused (`limit`, the CS go back), 0.019 accepted; fills of the day
    averaging 0.0195 make tomorrow's ref 0.0195 (floor 0.018525); after 3 idle days it falls 5 % a day."""
    mint(bridge, 0, alice, "500.05")                                # empty book: no conversion
    assert bal(bridge, alice) == Decimal("500")
    bridge.pay_fails(grace, "10000", "ask|0.015", "limit")
    bridge.pay_fails(grace, "10000", "ask|0.024001", "limit")
    bridge.fails(alice, "placeBid", D("10"), D("0.018999"), prefix="limit")
    bridge.fails(alice, "placeBid", D("10"), D("0.024001"), prefix="limit")
    assert bridge.pay(grace, "10000", "ask|0.019")["ret"] == "ask 1"
    assert bridge.pay(carol, "10000", "ask|0.02")["ret"] == "ask 2"
    assert bridge.ok(alice, "buy", D("390.39"), D("0")) == "bought 20000.000000 for 390.390000"
    assert market(bridge)["lastPrice"] == "0.020000"
    day = bm.day_of(clock.now)
    clock.advance(days=1)
    m = market(bridge)
    assert (m["refPrice"], m["floor"], m["ceil"], m["idleDays"]) == ("0.019500", "0.018525", "0.023400", 0)
    bridge.pay_fails(grace, "10", "ask|0.018524", "limit")
    assert bridge.pay(grace, "10", "ask|0.018525")["ret"] == "ask 3"
    assert market(bridge)["refDay"] == day + 1
    for k in (1, 2, 3):                                             # idle days 1-3: unchanged
        clock.advance(days=1)
        m = market(bridge)
        assert (m["refPrice"], m["idleDays"]) == ("0.019500", k), m
    clock.advance(days=1)                                           # day 4: -5 %
    assert (market(bridge)["refPrice"], market(bridge)["idleDays"]) == ("0.018525", 4)
    bridge.ok(alice, "placeBid", D("1"), D("0.017599"))             # the new floor ceil6(0.017598750)
    bridge.fails(alice, "placeBid", D("1"), D("0.017598"), prefix="limit")
    clock.advance(days=1)
    assert market(bridge)["refPrice"] == "0.017598"                 # 0.018525 × 0.95 rounded down
    bridge.accounts()


def test_no_orders_while_ref_zero(ex, bytecode, recorder, clock, executor, alice):
    """Before the link there is no reference price: getMarket shows 0 and refDay -1, orders are refused
    (`state`); the link opens the band at the conservative price at once."""
    b = bm.deploy(ex, recorder, bytecode, executor=executor)
    m = market(b)
    assert (m["refPrice"], m["floor"], m["ceil"], m["refDay"], m["lastPrice"], m["vwap7"]) == (
        "0.000000", "0.000000", "0.000000", -1, "0.000000", "0.000000")
    rels = bm.make_relayers(3)
    bm.bootstrap(b, clock, rels)                                    # AwaitingVault
    b.pay_fails(alice, "100", "ask|0.02", "state")
    b.fails(alice, "placeBid", D("1"), D("0.02"), prefix="state")
    b.fails(alice, "buy", D("1"), D("0"), prefix="state")
    assert market(b)["refPrice"] == "0.000000"
    bm.link(b, clock, rels, price="0.031")
    m = market(b)
    assert (m["refPrice"], m["floor"], m["ceil"], m["refDay"]) == ("0.031000", "0.029450", "0.037200",
                                                                     bm.day_of(clock.now))
    assert b.pay(alice, "100", "ask|0.03")["ret"] == "ask 1"


def test_conversion_respects_max_cs_price(bridge, alice, bob):
    """maxCsPrice 0.019 with the only ask at 0.02: nothing bought, Alice gets the whole net; at 0.02 it buys."""
    assert bridge.pay(bob, "50000", "ask|0.02")["ret"] == "ask 1"
    mint(bridge, 0, alice, "100", max_price="0.019")
    assert bal(bridge, alice) == Decimal("99.95") and claimable(bridge, alice) == 0
    assert bridge.getj("getOrder", L(1))["remaining"] == "50000.000000"
    mint(bridge, 1, alice, "100", max_price="0.02")
    assert bal(bridge, alice) == Decimal("99.95") + Decimal("97.951")
    assert claimable(bridge, alice) == Decimal("99.8501")
    bridge.accounts()


def test_conversion_inside_band_and_small_deposit(bridge, clock, alice, bob, carol):
    """The conversion buys only inside the band: an ask parked below a new floor is skipped. A deposit
    of 5 (net 4.95) converts 0.099 (the rate alone, M3)."""
    dave, erin = key("dave"), key("erin")
    mint(bridge, 0, alice, "500.05")
    assert bridge.pay(bob, "1000", "ask|0.019")["ret"] == "ask 1"
    assert bridge.pay(carol, "100000", "ask|0.024")["ret"] == "ask 2"
    # 1,000 CS at 0.019 (19 csUSDC: not qualifying) + 9,208.333333 CS at 0.024 (221 csUSDC: qualifying)
    assert bridge.ok(alice, "buy", D("240.24"), D("0")) == "bought 10208.333333 for 240.240000"
    assert bridge.pay(dave, "1000", "ask|0.0195")["ret"] == "ask 3"       # inside today's band
    clock.advance(days=1)
    m = market(bridge)
    assert (m["refPrice"], m["floor"], m["ceil"]) == ("0.024000", "0.022800", "0.028800"), m
    mint(bridge, 1, bob, "100")                                     # Dave's ask is parked: Carol's is taken
    assert bridge.getj("getOrder", L(3))["remaining"] == "1000.000000"
    assert claimable(bridge, bob) == Decimal("83.208416")
    assert bal(bridge, bob) == Decimal("97.951000") + Decimal("19")
    mint(bridge, 2, erin, "5")
    assert bal(bridge, erin) == Decimal("4.851000")
    assert claimable(bridge, erin) == Decimal("4.120875")
    bridge.accounts()


def test_conversion_skipped_without_claim_slot(deploy_variant, clock, alice, bob, carol):
    """Ruling a, MAX_CLAIMABLE = 2: when `to` cannot get a claim slot the conversion is skipped and
    the whole net is minted (a mint never fails); once a slot is free the next mint converts."""
    t = deploy_variant({"MAX_CLAIMABLE": "2L"})
    t.rels = normal(t, clock, 3)
    attest_vault(t, t.rels, user_usdc="10000", next_deposit=10)
    dave, erin = key("dave"), key("erin")
    for who in (dave, erin):                                      # two claims of 10 CS: the table is full
        n = t.pay(who, "10", "ask|0.02")["ret"].split()[1]
        t.ok(who, "cancelAsk", L(int(n)))
    assert t.pay(bob, "50000", "ask|0.02")["ret"] == "ask 3"
    mint(t, 0, alice, "100")
    assert bal(t, alice) == Decimal("99.95") and claimable(t, alice) == 0
    assert t.getj("getOrder", L(3))["remaining"] == "50000.000000"
    assert t.accounts()["fund"] == "0.050000"
    r = t.call(carol, "deliverCs", S(b58(dave)))                  # anyone frees a slot
    assert r["ok"]
    mint(t, 1, alice, "100")
    assert bal(t, alice) == Decimal("99.95") + Decimal("97.951")
    assert claimable(t, alice) == Decimal("99.8501")
    t.accounts()


def test_self_and_small_fills_do_not_move_ref(bridge, clock, alice, bob):
    """D17: a 1,000 csUSDC self-fill and a 99.99 csUSDC fill between two wallets do not count:
    the next day the ref is unchanged and the day is idle."""
    carol = key("carol")
    mint(bridge, 0, alice, "1100.05")
    assert bridge.pay(alice, "41666.666666", "ask|0.024")["ret"] == "ask 1"
    assert bridge.ok(alice, "buy", D("1001"), D("0")) == "bought 41666.666666 for 1001.000000"   # self-fill
    assert bridge.pay(bob, "5000", "ask|0.024")["ret"] == "ask 2"
    mint(bridge, 1, carol, "200.05")                                # converts 4: 166.500125 CS from Bob
    assert claimable(bridge, carol) == Decimal("166.500125")
    assert bridge.ok(carol, "buy", D("100.09"), D("0")) == "bought 4166.250375 for 100.090000"   # 99.990009
    clock.advance(days=1)
    m = market(bridge)
    assert (m["refPrice"], m["idleDays"], m["lastPrice"]) == ("0.020000", 1, "0.024000"), m
