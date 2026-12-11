"""Incoming and outgoing CS (§5.4 payable, deliverCs, claimCs, setReturnAddress, withdrawBondDeposit; §5.5, §5.6)."""
from decimal import Decimal

import pytest

from bridge import S, b58

DAY_MS = 86_400_000


def claimable(bridge, who):
    return Decimal(bridge.get("getCsClaimable", S(b58(who))))


def test_payable_bond_accumulates(bridge, r1):
    assert bridge.pay(r1, "60000", "bond")["ret"] == "bond 60000.000000"
    assert bridge.pay(r1, "40000", "bond")["ret"] == "bond 100000.000000"
    a = bridge.accounts()
    assert Decimal(a["bondDeposits"]) == 100000 and Decimal(a["csLiabilities"]) == 100000


def test_payable_bond_above_amount_refused(bridge, r1):
    assert bridge.pay(r1, "100000", "bond")["ok"]
    bridge.pay_fails(r1, "1", "bond", "bond")
    bridge.pay_fails(r1, "10000", "bond", "bond")


def test_payable_bond_below_minimum_refused(bridge, r1):
    bridge.pay_fails(r1, "9999", "bond", "bond")


MALFORMED = [b"", b"x" * 129, b"\xff\xfe", b"ask", b"ask|", b"ask|0.02|x", b"ask| 0.02", b"ask|1e-2",
             b"ask|-0.02", b"ask|0.0000001", b"ask|0.000000001", b"ASK|0.02", b"buy|1", b"bond|x"]


@pytest.mark.parametrize("data", MALFORMED, ids=lambda d: repr(d)[:24])
def test_payable_malformed_refunds(bridge, alice, data):
    msg = bridge.pay_fails(alice, "20", data, "")      # state unchanged, nothing emitted
    assert msg.split(":")[0] in ("state", "amount")


def test_payable_ask_and_sell_not_yet_open(bridge, alice):
    bridge.pay_fails(alice, "20", "ask|0.02", "state")     # Bootstrap: orders are not open
    bridge.pay_fails(alice, "20", "sell|0", "state")


def test_payable_cs_amount_forms(bridge, r1):
    assert bridge.pay(r1, "1E+4", "bond")["ret"] == "bond 10000.000000"
    bridge.pay_fails(r1, "10000.0000001", "bond", "amount")
    bridge.pay_fails(r1, "100000000.5", "bond", "amount")
    bridge.pay_fails(r1, "0", "bond", "amount")
    bridge.pay_fails(r1, "-1", "bond", "amount")


def test_withdraw_bond_deposit_needs_seven_days(bridge, clock, r1):
    bridge.pay(r1, "100000", "bond")
    bridge.fails(r1, "withdrawBondDeposit", prefix="time")
    clock.advance(days=7, seconds=-1)
    bridge.fails(r1, "withdrawBondDeposit", prefix="time")
    clock.advance(seconds=1)
    bridge.ok(r1, "withdrawBondDeposit")
    assert claimable(bridge, r1) == 100000
    bridge.fails(r1, "withdrawBondDeposit", prefix="bond")
    a = bridge.accounts()
    assert Decimal(a["bondDeposits"]) == 0 and Decimal(a["csClaimable"]) == 100000


def test_withdraw_bond_deposit_without_deposit(bridge, alice):
    bridge.fails(alice, "withdrawBondDeposit", prefix="bond")


def test_deliver_emits_one_transfer(bridge, clock, r1):
    bridge.pay(r1, "100000", "bond")
    clock.advance(days=7)
    bridge.ok(r1, "withdrawBondDeposit")
    r = bridge.call(r1, "deliverCs", S(b58(r1)))
    assert r["ok"], r["error"]
    assert r["emitted"] == [(bridge.address, b58(r1), 100000, 0)]
    assert claimable(bridge, r1) == 0
    bridge.fails(r1, "deliverCs", S(b58(r1)), prefix="amount")


def test_claim_cs_is_deliver_for_the_caller(bridge, clock, r1):
    bridge.pay(r1, "10000", "bond")
    clock.advance(days=8)
    bridge.ok(r1, "withdrawBondDeposit")
    r = bridge.call(r1, "claimCs")
    assert r["ok"] and r["emitted"] == [(bridge.address, b58(r1), 10000, 0)]


def test_deliver_by_anyone_goes_to_the_wallet(bridge, clock, r1, alice):
    bridge.pay(r1, "10000", "bond")
    clock.advance(days=8)
    bridge.ok(r1, "withdrawBondDeposit")
    r = bridge.call(alice, "deliverCs", S(b58(r1)))
    assert r["ok"] and r["emitted"] == [(bridge.address, b58(r1), 10000, 0)]


def test_deliver_to_return_address(bridge, clock, r1, alice):
    bridge.pay(r1, "100000", "bond")
    clock.advance(days=7)
    bridge.ok(r1, "withdrawBondDeposit")
    bridge.ok(r1, "setReturnAddress", S(b58(alice)))
    r = bridge.call(r1, "deliverCs", S(b58(r1)))
    assert r["ok"] and r["emitted"] == [(bridge.address, b58(alice), 100000, 0)]


def test_set_return_address_refuses_contract(bridge, r1):
    bridge.fails(r1, "setReturnAddress", S(bridge.address), prefix="address")
    bridge.fails(r1, "setReturnAddress", S("not-base58-0OIl"), prefix="address")


def test_claimable_getter_of_unknown_wallet_is_zero(bridge, alice):
    assert claimable(bridge, alice) == 0


def test_full_bond_table_evicts_stale_deposit(deploy_variant, clock, alice, bob, r1):
    import bridge as bm
    t = deploy_variant({"MAX_BOND_DEPOSITS": "3L"})
    first = [alice, bob, r1]
    for w in first:
        assert t.pay(w, "10000", "bond")["ok"]
    carol = bm.key("carol")
    t.pay_fails(carol, "10000", "bond", "limit")
    clock.advance(days=7, seconds=-1)
    t.pay_fails(carol, "10000", "bond", "limit")            # still fresh
    clock.advance(seconds=1)
    victim = min(b58(w) for w in first)                      # same time: wallet order breaks the tie
    r = t.pay(carol, "10000", "bond")
    assert r["ok"] and r["ret"] == f"bond 10000.000000 evicted {victim} 10000.000000", r
    assert Decimal(t.get("getCsClaimable", S(victim))) == 10000
    a = t.accounts()
    assert Decimal(a["bondDeposits"]) == 30000 and Decimal(a["csClaimable"]) == 10000
    # the table is full again with a fresh deposit: the next newcomer evicts the next stale one
    r = t.pay(bm.key("dave"), "10000", "bond")
    assert r["ok"] and "evicted" in r["ret"]


def test_full_claim_table_refuses_and_keeps_cs(deploy_variant, clock, alice, bob):
    """D24: with the claim table full (variant MAX_CLAIMABLE = 1) withdrawBondDeposit and
    cancelApplication refuse `limit` and the CS stay where they were; deliverCs (anyone) frees the slot."""
    import bridge as bm
    t = deploy_variant({"MAX_CLAIMABLE": "1L"})
    rel = bm.make_relayers(1)[0]
    assert t.pay(alice, "10000", "bond")["ok"]
    assert t.pay(bob, "20000", "bond")["ok"]
    bm.apply_relayer(t, rel)
    clock.advance(days=7)
    t.ok(alice, "withdrawBondDeposit")                       # the one slot
    before = t.accounts()
    t.fails(bob, "withdrawBondDeposit", prefix="limit")
    t.fails(rel.node, "cancelApplication", prefix="limit")
    after = t.accounts()                                     # I4 checked inside
    assert after == before
    assert Decimal(after["bondDeposits"]) == 20000 and Decimal(after["bonds"]) == 100000
    assert t.getj("getRelayer", bm.L(0))["status"] == "Applied"
    r = t.call(bob, "deliverCs", S(b58(alice)))              # anyone may deliver: frees the slot
    assert r["ok"] and r["emitted"] == [(t.address, b58(alice), 10000, 0)]
    t.ok(rel.node, "cancelApplication")
    assert claimable(t, rel.csreturn) == 100000
    t.fails(bob, "withdrawBondDeposit", prefix="limit")      # full again
    a = t.accounts()
    assert Decimal(a["csClaimable"]) == 100000 and Decimal(a["bondDeposits"]) == 20000
