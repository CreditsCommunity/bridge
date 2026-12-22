"""Token core of CsUsdcBridge (§5.4 Token) and the harness itself (Task 1)."""
from decimal import Decimal

from bridge import B, D, S, b58


def test_clock_reaches_contract(bridge, clock):
    clock.set(1_800_000_000_000)
    assert int(bridge.get("getTime")) == 1_800_000_000_000


def test_token_metadata(bridge):
    assert bridge.get("getName") == "Credits Bridged USDC" and bridge.get("getSymbol") == "csUSDC"
    assert bridge.get("getDecimal") == 6 and Decimal(bridge.get("totalSupply")) == 0


def test_token_standard_detected(bridge, executor):   # §12.1: community 3 or 4; 1518 0, 3 or 4
    allowed = {"community": (3, 4), "official": (0, 3, 4)}.get(executor, (0, 3, 4))
    assert bridge.contract.token_standard in allowed


def test_burn_and_setfrozen_always_throw(bridge, alice):
    bridge.fails(alice, "burn", D("1"), prefix="use burnForEvm")
    bridge.fails(alice, "setFrozen", B(True), prefix="state")


def test_transfer_without_balance_fails_and_keeps_state(bridge, rels3, alice, bob):
    before = bridge.contract.state
    bridge.fails(alice, "transfer", S(b58(bob)), D("1"), prefix="amount")
    assert bridge.contract.state == before


def test_transfer_to_contract_refused(bridge, rels3, alice):
    bridge.fails(alice, "transfer", S(bridge.address), D("1"), prefix="address")


def test_transfer_to_invalid_address_refused(bridge, rels3, alice):
    bridge.fails(alice, "transfer", S("not-base58-0OIl"), D("1"), prefix="address")
    bridge.fails(alice, "transfer", S(b58(b"\x01" * 31)), D("1"), prefix="address")


def test_approve_and_getters(bridge, rels3, alice, bob):
    """D24: a new allowance needs a csUSDC balance (test_bridge_flow.py::test_holder_policy sets one)."""
    bridge.fails(alice, "approve", S(b58(bob)), D("2.5"), prefix="state")
    bridge.ok(alice, "approve", S(b58(bob)), D("0"))                   # a zero stores nothing
    assert Decimal(bridge.get("allowance", S(b58(alice)), S(b58(bob)))) == 0
    bridge.fails(alice, "approve", S(b58(bob)), D("0.0000001"), prefix="amount")
    assert Decimal(bridge.get("balanceOf", S(b58(alice)))) == 0
    bridge.accounts()


def test_token_methods_closed_before_normal(bridge, alice, bob):
    """§5.12 Bootstrap table, "everything else: no" (Task 17 fix round 1): no balance exists before Normal."""
    bridge.fails(alice, "transfer", S(b58(bob)), D("1"), prefix="state")
    bridge.fails(alice, "transferFrom", S(b58(bob)), S(b58(alice)), D("1"), prefix="state")
    bridge.fails(alice, "approve", S(b58(bob)), D("0"), prefix="state")
