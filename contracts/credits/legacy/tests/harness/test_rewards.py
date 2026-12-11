"""Hourly buyback slots, epochs, participation and relayer rewards (§8.4, §5.8 payees, D1; Task 15).

The contract is in Normal with three founders (normal(3)); the link set the conservative price
0.02. Fees go to the buyback fund; an epoch is 7 days from the hour of the first call in Normal;
the fund at the epoch roll is spent in 1/168 slices, one per hour slot, at the lowest asks inside
the day's band, no fee, at most 25 fills. closeEpoch splits the CS bought in an epoch equally among
the relayers Active for the whole epoch with at least 80 % participation (Decision 17)."""
from decimal import Decimal, ROUND_DOWN

import pytest

import bridge as bm
from bridge import D, I, L, S, attest, attest_vault, b58, key, normal, participate

HOUR = bm.HOUR_MS
DAY = 24 * HOUR
EPOCH = 7 * DAY
U6 = Decimal("0.000001")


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
def dave():
    return key("dave")


def epoch(b) -> dict:
    return b.getj("getEpoch")


def claimable(b, who) -> Decimal:
    return Decimal(b.get("getCsClaimable", S(b58(who))))


def emitted_cs(r) -> Decimal:
    integral, fraction = r["emitted"][0][2], r["emitted"][0][3]           # Amount: fraction in 10^-18
    return Decimal(integral) + Decimal(fraction) / Decimal(10) ** 18


def floor6(v: Decimal) -> Decimal:
    return v.quantize(U6, rounding=ROUND_DOWN)


def approve(b, rel, dep_id, to, amount):
    tx = "0x" + f"{dep_id:064x}"
    return b.ok(rel.node, "approveMint", L(dep_id), S(b58(to)), D(amount), D("0"), S(tx), S("v1"))


def mint_all(b, dep_id, to, amount):
    """The three relayers approve: the second mints, the third approves late (counts within 10 minutes)."""
    assert approve(b, b.rels[0], dep_id, to, amount) == "pending 1"
    assert approve(b, b.rels[1], dep_id, to, amount) == "minted"
    assert approve(b, b.rels[2], dep_id, to, amount) == "done"


def fund_scenario_161(b, alice, bob, carol):
    """§16.1 steps 1-8: the fund reaches 0.361988 csUSDC; Bob's ask at 0.020 keeps 39,400.6994 CS."""
    assert b.pay(bob, "50000", "ask|0.020")["ret"] == "ask 1"
    mint_all(b, 0, alice, "100")
    mint_all(b, 1, carol, "500")
    assert b.ok(carol, "buy", D("200.2"), D("0.02")) == "bought 10000.000000 for 200.200000"
    assert int(b.ok(bob, "burnForEvm", D("200"), S("0x" + "b0" * 20))) == 0
    assert b.accounts()["fund"] == "0.361988"


def low_ask(b):
    """An ask of 1,000 CS at 0.017 (placed in epoch 1: inside the band for the next days while the
    idle reference decays; Bob's 0.020 leaves the band after midnight): later slots buy
    0.002154 / 0.017 = 0.126705 CS from it."""
    m = b.getj("getMarket")
    assert Decimal(m["floor"]) <= Decimal("0.017") <= Decimal(m["ceil"]), m
    assert b.pay(key("low"), "1000", "ask|0.017")["ok"]


def to_epoch(b, clock, n):
    """The clock at the start of epoch n (+1 ms)."""
    clock.set(epoch(b)["epochStart"] + (n - epoch(b)["epochIndex"]) * EPOCH + 1)


def test_slot_buys_from_lowest_ask(bridge, clock, alice, bob, carol, dave):
    """§8.4 steps 2-3: the epoch roll fixes the slice (0.361988 / 168 = 0.002154); the first call of
    each later hour buys at most the slice from the lowest ask inside the band, no fee, ≤ 25 fills."""
    e = epoch(bridge)
    assert e["epochIndex"] == 0 and e["sliceBudget"] == "0.000000"
    assert e["epochStart"] == clock.now - clock.now % HOUR
    fund_scenario_161(bridge, alice, bob, carol)
    assert epoch(bridge)["csBought"] == "0.000000"              # epoch 0 has no slice: fees wait
    to_epoch(bridge, clock, 1)
    m = bridge.getj("getMarket")
    assert Decimal(m["floor"]) <= Decimal("0.02") <= Decimal(m["ceil"])
    e = epoch(bridge)                                           # a getter: the roll has not run yet
    assert e["rollDue"] is True and e["epochIndex"] == 0
    assert bridge.getj("getState")["epochCloseDue"] is True
    fund = Decimal(bridge.accounts()["fund"])
    r = bridge.pay(dave, "20", "ask|0.020")                     # the first call of the hour: roll, then slot
    assert r["ok"], r
    e = epoch(bridge)
    assert e["epochIndex"] == 1 and e["epochFund"] == "0.361988" and e["sliceBudget"] == "0.002154"
    assert e["lastSlot"] == clock.now // HOUR
    # Bob's ask (id 1, at 0.020, the oldest) sold the slice: 0.002154 / 0.02 = 0.1077 CS
    assert e["slotCs"] == "0.107700" and e["slotSpent"] == "0.002154" and e["csBought"] == "0.107700"
    assert bridge.getj("getOrder", L(1))["remaining"] == "39400.591700"
    a = bridge.accounts()
    assert Decimal(a["fund"]) == fund - Decimal("0.002154")
    assert a["rewards"] == "0.107700"
    assert Decimal(bridge.get("balanceOf", S(b58(bob)))) == Decimal("11.986012") + Decimal("0.002154")
    # the same hour: no second slot
    bridge.ok(carol, "transfer", S(b58(alice)), D("1"))
    assert epoch(bridge)["csBought"] == "0.107700"
    # 30 asks of 0.1 CS at 0.019: the next hour's slot takes 25 of them (≤ 25 fills), cheapest first
    for i in range(30):
        w = key(f"seller{i}")
        assert bridge.pay(w, "10", "ask|0.019")["ok"]
    clock.advance(hours=1)
    bridge.ok(carol, "transfer", S(b58(alice)), D("1"))
    e = epoch(bridge)
    assert e["slotSpent"] == "0.002154"                         # 0.002154 / 0.019 = 0.113368 CS from one ask
    assert e["slotCs"] == "0.113368"
    assert Decimal(e["csBought"]) == Decimal("0.107700") + Decimal("0.113368")
    bridge.accounts()


def test_buyback_tick_explicit(bridge, clock, alice, bob, carol):
    """buybackTick only triggers the slot: the first call of the hour runs it, a second one buys nothing."""
    fund_scenario_161(bridge, alice, bob, carol)
    to_epoch(bridge, clock, 1)
    hour = clock.now // HOUR
    assert bridge.ok(alice, "buybackTick") == f"slot {hour} bought 0.107700 for 0.002154"
    fund = bridge.accounts()["fund"]
    assert bridge.ok(bob, "buybackTick") == f"slot {hour} bought 0.107700 for 0.002154"
    assert bridge.accounts()["fund"] == fund
    assert epoch(bridge)["csBought"] == "0.107700"
    low_ask(bridge)
    clock.advance(hours=3)                                      # skipped slots are not caught up
    assert bridge.ok(bob, "buybackTick") == f"slot {hour + 3} bought 0.126705 for 0.002154"
    assert epoch(bridge)["csBought"] == "0.234405"
    clock.advance(ms=-HOUR)                                     # a block time going back: the same hour, no throw
    assert bridge.ok(bob, "buybackTick") == f"slot {hour + 3} bought 0.126705 for 0.002154"
    assert epoch(bridge)["csBought"] == "0.234405"
    bridge.accounts()


def test_buyback_stops_while_paused(bridge, clock, alice, bob, carol):
    """§5.12: buybackTick is refused while paused; the lazy slot of a paused hour is consumed, nothing bought."""
    fund_scenario_161(bridge, alice, bob, carol)
    participate(bridge, clock)
    to_epoch(bridge, clock, 1)
    participate(bridge, clock)                                  # roll + the first slot of epoch 1
    assert epoch(bridge)["csBought"] == "0.107700"
    low_ask(bridge)
    clock.advance(hours=1)
    assert bridge.ok(bridge.rels[0].node, "pause", S("watchdog")) == "paused"
    assert epoch(bridge)["csBought"] == "0.234405"              # the slot ran before the pause began
    clock.advance(hours=1)
    bridge.fails(alice, "buybackTick", prefix="paused")
    bridge.ok(alice, "transfer", S(b58(bob)), D("1"))           # open while paused: its slot buys nothing
    e = epoch(bridge)
    assert e["lastSlot"] == clock.now // HOUR and e["slotCs"] == "0.000000"
    assert e["csBought"] == "0.234405"
    nonce = bridge.getj("getPause")["nonce"]
    for rel in bridge.rels[:2]:
        bridge.ok(rel.node, "approveUnpause", L(nonce), bm.v_bool(False))
    assert bridge.getj("getPause")["on"] is False
    clock.advance(hours=1)
    assert bridge.ok(alice, "buybackTick").endswith("bought 0.126705 for 0.002154")
    assert epoch(bridge)["csBought"] == "0.361110"
    bridge.accounts()


def test_day_boundary_buyback_uses_new_band(bridge, clock, alice, bob, carol, dave):
    """F13, Decision 30: the first call of a new UTC day rolls the band before the slot buys, so the
    slot never buys an ask the new band parks below its floor."""
    fund_scenario_161(bridge, alice, bob, carol)
    to_epoch(bridge, clock, 1)
    bridge.ok(alice, "buybackTick")                             # roll + this hour's slot (Bob's ask)
    ref = Decimal(bridge.getj("getMarket")["refPrice"])
    ceil = Decimal(bridge.getj("getMarket")["ceil"])
    floor = Decimal(bridge.getj("getMarket")["floor"])
    # Bob's ask at 0.020 goes; a cheap ask at today's floor and one at today's ceiling stay
    bridge.ok(bob, "cancelAsk", L(1))
    cheap = int(bridge.pay(key("cheap"), "1000", f"ask|{floor:.6f}")["ret"].split()[1])
    high = int(bridge.pay(key("high"), "1000", f"ask|{ceil:.6f}")["ret"].split()[1])
    # a qualifying fill at the ceiling (≥ 100 csUSDC, two wallets): Carol bids, Dave sells into it
    cs = (Decimal(110) / ceil).quantize(U6, rounding=ROUND_DOWN)
    bridge.ok(carol, "placeBid", D("120"), D(f"{ceil:.6f}"))
    r = bridge.pay(dave, f"{cs:.6f}", f"sell|{ceil:.6f}")
    assert r["ok"], r
    # the next UTC day: ref = the ceiling, the new floor is above the cheap ask
    clock.set((bm.day_of(clock.now) + 1) * DAY + 5 * 60_000)
    m = bridge.getj("getMarket")                                # the roll as the next call makes it
    assert Decimal(m["refPrice"]) == ceil
    assert Decimal(m["floor"]) > floor
    before = bridge.getj("getOrder", L(cheap))["remaining"]
    bridge.ok(alice, "buybackTick")
    assert bridge.getj("getOrder", L(cheap))["remaining"] == before          # parked below the new floor
    e = epoch(bridge)
    assert e["slotSpent"] == "0.002154"
    assert bridge.getj("getOrder", L(high))["remaining"] == f"{Decimal(1000) - Decimal(e['slotCs']):.6f}"
    assert ref < ceil
    bridge.accounts()


def test_close_epoch_rewards_161(bridge, clock, alice, bob, carol):
    """§8.4 steps 5-7 (§16.1 "rewards at the end of the epoch"): the three relayers took part in
    everything expected of them, so they share the CS bought in epoch 1 equally; 20 % of R1's share
    and the payees' rounding to its csReturn, the rest to its payees 3:1; R2 and R3 attested no list:
    their whole share to csReturn."""
    fund_scenario_161(bridge, alice, bob, carol)
    participate(bridge, clock)
    to_epoch(bridge, clock, 1)
    participate(bridge, clock)                                  # roll (nothing bought in epoch 0) + slot 1
    assert bridge.ok(alice, "closeEpoch") == "done"            # nothing to allocate
    e = epoch(bridge)
    assert e["pending"] == [] and e["epochIndex"] == 1
    for r in bridge.getj("getRelayers"):
        assert r["status"] == "Active" and r["inactiveReasons"] == 0
        assert r["participation"]["done"] == r["participation"]["expected"] > 0
    # R1's payees for epoch 1 (whole CS, amount descending), accepted at T = 2
    p1, p2 = key("payee1"), key("payee2")
    payload = f"{bridge.rels[0].id}|{b58(p1)}:3,{b58(p2)}:1"
    assert attest(bridge, bridge.rels[0], 1, "payees", payload) == "pending 1"
    assert attest(bridge, bridge.rels[1], 1, "payees", payload) == "accepted"
    assert epoch(bridge)["payees"] == [{"relayerId": bridge.rels[0].id, "epoch": 1, "count": 2}]
    low_ask(bridge)
    clock.advance(hours=1)
    participate(bridge, clock)                                  # slot 2 of epoch 1
    bought = Decimal(epoch(bridge)["csBought"])
    assert bought == Decimal("0.234405")
    to_epoch(bridge, clock, 2)
    assert bridge.ok(alice, "closeEpoch") == "done"
    share = floor6(bought / 3)
    owner = floor6(share * Decimal("0.2"))
    rest = share - owner
    q1, q2 = floor6(rest * 3 / 4), floor6(rest * 1 / 4)
    assert claimable(bridge, bridge.rels[0].csreturn) == share - q1 - q2
    assert claimable(bridge, p1) == q1 and claimable(bridge, p2) == q2
    assert claimable(bridge, bridge.rels[1].csreturn) == share
    assert claimable(bridge, bridge.rels[2].csreturn) == share
    e = epoch(bridge)
    assert Decimal(e["carry"]) == bought - 3 * share            # the rounding, kept for the next pot
    assert e["payees"] == []
    a = bridge.accounts()
    assert Decimal(a["rewards"]) == Decimal(e["carry"]) + Decimal(e["csBought"])
    # a payee list for the closed epoch is refused (time), and while a close is open (state)
    bridge.fails(bridge.rels[0].node, "attest", L(1), S("payees"), S(payload), S("v1"), prefix="time")


def test_payees_during_open_close_and_inactivity(ex, bytecode, recorder, clock, executor, alice, bob, carol):
    """Four founders (the floor max(3, T) lets one be flagged): R4 stops taking part and is
    Inactive for participation at the next roll (§8.6) and gets no share; a payee list for the new
    epoch is accepted while the previous close is still open (fix round 1)."""
    bridge = bm.deploy(ex, recorder, bytecode, executor=executor)
    bridge.rels = normal(bridge, clock, 4)
    attest_vault(bridge, bridge.rels, user_usdc="10000", next_deposit=20)
    assert bridge.pay(bob, "50000", "ask|0.020")["ret"] == "ask 1"
    for dep, who in ((0, alice), (1, carol)):
        tx = "0x" + f"{dep:064x}"
        for rel in bridge.rels:
            bridge.ok(rel.node, "approveMint", L(dep), S(b58(who)), D("100"), D("0"), S(tx), S("v1"))
    participate(bridge, clock)
    to_epoch(bridge, clock, 1)
    active = bridge.rels[:3]
    participate(bridge, clock, active)                          # R4 stops taking part
    low_ask(bridge)                                             # the idle band left Bob's 0.020 above it
    for _ in range(4):                                          # R4: 0 of at least 7 in epoch 1
        clock.advance(hours=1)
        participate(bridge, clock, active)
    to_epoch(bridge, clock, 2)
    r4 = bridge.rels[3]
    bridge.ok(alice, "updateStatus", L(r4.id))
    rec = bridge.getj("getRelayer", L(r4.id))
    assert rec["status"] == "Inactive" and rec["inactiveReasons"] == 1   # participation (IR 1)
    assert rec["inactiveSince"] == clock.now
    e = epoch(bridge)
    assert [p["relayerId"] for p in e["pending"]] == [r.id for r in active]
    assert {p["ownerShare"] for p in e["pending"]} == {"0.200000"}
    assert bridge.getj("getState")["epochCloseDue"] is True
    payload = f"{bridge.rels[0].id}|{b58(key('payee1'))}:3"
    assert attest(bridge, bridge.rels[0], 2, "payees", payload) == "pending 1"   # while the close is open
    assert attest(bridge, bridge.rels[1], 2, "payees", payload) == "accepted"
    assert bridge.ok(alice, "closeEpoch") == "done"
    share = Decimal(e["pending"][0]["share"])
    for rel in active:
        assert claimable(bridge, rel.csreturn) == share
    assert claimable(bridge, r4.csreturn) == 0
    # R4 is measured: its digests count toward recovery (never toward rewards)
    clock.advance(hours=1)
    bridge.ok(r4.node, "submitDigest", L(clock.now // HOUR), S(bm.PARTICIPATION_DIGEST), S("v1"))
    # expected: the hour of the roll (already Inactive then) and this one
    assert bridge.getj("getRelayer", L(r4.id))["participation"] == {"done": 1, "expected": 2}
    bridge.accounts()


def test_trade_claims_need_one_cs(bridge, clock, alice, bob, carol):
    """Fix round 1: a NEW CS claim created by a trade (buy, sell remainder) needs ≥ 1 CS (`amount`; a
    payable sell is refunded); adding to an existing claim is not limited; a cancelAsk remainder
    below 1 CS of a maker without a claim is emitted directly (below 0.001 CS: to the CS dust)."""
    mint_all(bridge, 0, alice, "100")                           # empty book: no conversion
    dave = key("dave2")
    bridge.ok(alice, "transfer", S(b58(dave)), D("20"))
    assert bridge.pay(carol, "10", "ask|0.019")["ret"] == "ask 1"
    bridge.fails(dave, "buy", D("0.009510"), D("0"), prefix="amount")   # 0.5 CS, Dave has no claim
    assert bridge.ok(dave, "buy", D("0.180681"), D("0")) == "bought 9.500000 for 0.180681"
    left = Decimal(bridge.getj("getOrder", L(1))["remaining"])
    assert left == Decimal("0.5")
    # cancelAsk of 0.5 CS by Carol (no claim): no claim opened, the 0.5 CS are emitted to her at once
    r = bridge.call(carol, "cancelAsk", L(1))
    assert r["ok"] and len(r["emitted"]) == 1 and r["emitted"][0][1] == b58(carol), r
    assert abs(emitted_cs(r) - Decimal("0.5")) < Decimal("0.000001")
    assert claimable(bridge, carol) == 0
    assert bridge.pay(carol, "10", "ask|0.019")["ret"] == "ask 2"
    assert bridge.ok(dave, "buy", D("0.009510"), D("0")) == "bought 0.500000 for 0.009510"   # existing claim
    r = bridge.call(carol, "cancelAsk", L(2))                  # 9.5 CS ≥ 1: the normal path, a claim
    assert r["ok"] and r["emitted"] == [], r
    assert claimable(bridge, carol) == Decimal("9.5")
    # a remainder below 0.001 CS of a maker without a claim goes to the CS dust
    frank = key("frank2")
    assert bridge.pay(frank, "10", "ask|0.019")["ret"] == "ask 3"
    dust = Decimal(bridge.accounts()["dust"])
    assert bridge.ok(dave, "buy", D("0.190180"), D("0")).startswith("bought 9.99")
    rest = Decimal(bridge.getj("getOrder", L(3))["remaining"])
    assert 0 < rest < Decimal("0.001"), rest
    r = bridge.call(frank, "cancelAsk", L(3))
    assert r["ok"] and r["emitted"] == [], r
    assert Decimal(bridge.accounts()["dust"]) == dust + rest
    assert claimable(bridge, frank) == 0
    erin = key("erin")
    bridge.ok(alice, "transfer", S(b58(erin)), D("5"))
    # a sell whose unsold remainder (< 1 CS) would open a claim: refused, the CS go back
    bridge.ok(alice, "placeBid", D("0.10"), D("0.02"))         # buys 5 CS
    r = bridge.pay(erin, "5.5", "sell|0")                       # Erin (a balance, no claim): 0.5 unsold
    assert not r["ok"] and bm.error_message(r["error"]).startswith("amount: a new CS claim"), r
    assert bridge.pay(erin, "6", "sell|0")["ok"]                 # 1 CS unsold: allowed
    assert claimable(bridge, erin) == 1
    bridge.accounts()


def test_bid_fills_below_one_cs_delivered(bridge, clock, alice, bob, carol):
    """Fix round 2: claimOrder and cancelBid never open a claim below 1 CS for a wallet without one:
    the CS are emitted to it in the same call (one transfer); 1 CS or more opens a claim."""
    mint_all(bridge, 0, alice, "100")                           # empty book: no conversion
    erin, dave = key("erin3"), key("dave3")
    for w in (erin, carol, dave):
        bridge.ok(alice, "transfer", S(b58(w)), D("1"))
    bid = int(bridge.ok(alice, "placeBid", D("0.10"), D("0.02")))     # 5 CS
    assert bridge.pay(erin, "2", "sell|0")["ok"]
    assert bridge.pay(erin, "0.5", "sell|0")["ok"]
    r = bridge.call(alice, "claimOrder", L(bid))                # 2.5 CS ≥ 1: a claim
    assert r["ok"] and r["emitted"] == [] and claimable(bridge, alice) == Decimal("2.5"), r
    bid2 = int(bridge.ok(carol, "placeBid", D("0.10"), D("0.02")))
    assert bridge.pay(erin, "3.5", "sell|0")["ok"]            # Alice's 2.5 left, then 1 CS of Carol's
    r = bridge.call(carol, "claimOrder", L(bid2))               # 1 CS: a claim
    assert r["ok"] and r["emitted"] == [] and claimable(bridge, carol) == 1, r
    bid3 = int(bridge.ok(dave, "placeBid", D("0.10"), D("0.02")))
    assert bridge.pay(erin, "4.5", "sell|0")["ok"]            # Carol's 4 left, then 0.5 into Dave's
    r = bridge.call(dave, "cancelBid", L(bid3))                 # 0.5 CS, no claim: emitted, csUSDC refunded
    assert r["ok"] and len(r["emitted"]) == 1 and r["emitted"][0][1] == b58(dave), r
    assert abs(emitted_cs(r) - Decimal("0.5")) < Decimal("0.000001")
    assert claimable(bridge, dave) == 0
    bridge.accounts()
