"""Pause, full pause and unpause (Task 14; §8.9, §5.4 pause/approveUnpause, §5.12, §16.2D; D2, D9,
D16, H2, C1). Seven relayers (rels7: N = 7, T = 4, U = 5), vault view daily cap 2,000."""
from decimal import Decimal

import pytest

import bridge as bm
from bridge import B, D, DAY_MS, HOUR_MS, L, S, attest_vault, b58, key, leave_sig, make_relayers, normal

FRANK_EVM = "0x" + "f0" * 20
TX = "0x" + "a0" * 32


@pytest.fixture
def frank():
    return key("frank")


def approve(b, rel, dep_id, to, amount, tx=TX):
    return b.call(rel.node, "approveMint", L(dep_id), S(b58(to)), D(amount), D("0"), S(tx), S("v1"))


def mint(b, rels, dep_id, to, amount):
    t = b.getj("getThresholds")["t"]
    for i, rel in enumerate(rels[:t]):
        r = approve(b, rel, dep_id, to, amount)
        assert r["ok"] and r["ret"] == ("minted" if i == t - 1 else f"pending {i + 1}"), r


def state(b) -> dict:
    return b.getj("getState")["pause"]


def burn(b, who, amount):
    return b.call(who, "burnForEvm", D(amount), S(FRANK_EVM))


def unpause(b, rels, nonce, unfounded=False):
    out = [b.ok(r.node, "approveUnpause", L(nonce), B(unfounded)) for r in rels]
    return out


def relayer(b, rel) -> dict:
    return b.getj("getRelayer", L(rel.id))


def test_single_pause_small_burns_continue(bridge, rels7, frank):
    """§16.2D steps 1-2 (D2): R1 pauses; Frank burns 300 (net below 1,000); 1,200 → paused; a mint
    approval → paused."""
    mint(bridge, rels7, 0, frank, "2000")
    assert bridge.ok(rels7[0].node, "pause", S("csUSDC above vault USDC")) == "paused"
    p = state(bridge)
    assert p["on"] and not p["full"] and not p["mismatch"] and p["nonce"] == 1
    assert p["by"] == rels7[0].id and p["second"] == -1 and p["fullUntil"] == 0
    assert burn(bridge, frank, "300")["ok"]
    r = burn(bridge, frank, "1200")
    assert not r["ok"] and bm.error_message(r["error"]).startswith("paused"), r
    r = approve(bridge, rels7[0], 1, frank, "50", tx="0x" + "a1" * 32)
    assert not r["ok"] and bm.error_message(r["error"]).startswith("paused"), r
    g = bridge.getj("getPause")
    assert g["reason"] == "csUSDC above vault USDC" and g["pausers"] == [rels7[0].id]
    assert g["approvals"] == 0 and g["n"] == 7 and g["u"] == 5


def test_second_pauser_full_pause(bridge, clock, rels7, frank):
    """§16.2D step 3 (D9, D16): R3 also pauses → full: burn 300 refused; after 72 h + 1 ms the
    full level expires and the burn passes again (still paused, single level)."""
    mint(bridge, rels7, 0, frank, "2000")
    bridge.ok(rels7[0].node, "pause", S("watchdog"))
    bridge.fails(rels7[0].node, "pause", S("again"), prefix="state")         # once per episode
    assert bridge.ok(rels7[2].node, "pause", S("confirmed")) == "full"
    p = state(bridge)
    assert p["full"] and p["second"] == rels7[2].id and p["fullUntil"] == clock.now + 72 * HOUR_MS
    r = burn(bridge, frank, "300")
    assert not r["ok"] and bm.error_message(r["error"]).startswith("paused"), r
    clock.advance(hours=72, ms=1)
    assert burn(bridge, frank, "300")["ok"]
    p = state(bridge)
    assert p["on"] and not p["full"]
    # a third distinct relayer renews the full level (D16)
    assert bridge.ok(rels7[4].node, "pause", S("renew")) == "full"
    r = burn(bridge, frank, "300")
    assert not r["ok"] and bm.error_message(r["error"]).startswith("paused"), r


def test_unpause_needs_U(bridge, rels7):
    """U = 5 of 7: four approvals are not enough, the fifth lifts it; a late approval is "done";
    a wrong nonce is mismatch."""
    bridge.ok(rels7[0].node, "pause", S("x"))
    nonce = state(bridge)["nonce"]
    bridge.fails(rels7[1].node, "approveUnpause", L(nonce + 1), B(False), prefix="mismatch")
    bridge.fails(key("alice"), "approveUnpause", L(nonce), B(False), prefix="not relayer")
    assert unpause(bridge, rels7[:4], nonce) == ["pending 1", "pending 2", "pending 3", "pending 4"]
    assert bridge.ok(rels7[3].node, "approveUnpause", L(nonce), B(False)) == "pending 4"   # once each
    assert state(bridge)["on"]
    assert bridge.ok(rels7[4].node, "approveUnpause", L(nonce), B(False)) == "unpaused"
    p = state(bridge)
    assert not p["on"] and not p["full"] and p["nonce"] == nonce and p["by"] == -1
    assert bridge.ok(rels7[5].node, "approveUnpause", L(nonce), B(False)) == "done"
    bridge.fails(rels7[5].node, "approveUnpause", L(nonce + 1), B(False), prefix="mismatch")
    assert relayer(bridge, rels7[0])["status"] == "Active"


def test_unfounded_pauser_inactive(bridge, clock, rels7):
    """§8.9, H2: U declare it unfounded → R1 Inactive (reason 16) for 30 days; pausing again within
    30 days → time; after them R1 is Active again and may pause."""
    r1 = rels7[0]
    bridge.ok(r1.node, "pause", S("false alarm"))
    nonce = state(bridge)["nonce"]
    clock.advance(hours=2)
    out = unpause(bridge, rels7[1:6], nonce, unfounded=True)
    assert out[-1] == "unfounded", out
    rec = relayer(bridge, r1)
    assert rec["status"] == "Inactive" and rec["inactiveReasons"] == 16
    assert r1.evm_signer.address.lower() not in bridge.getj("getSignerSet", L(-1))["signers"]
    clock.advance(days=29)
    bridge.fails(r1.node, "pause", S("again"), prefix="time")
    clock.advance(days=1)
    bridge.ok(r1.node, "updateStatus", L(r1.id))
    assert relayer(bridge, r1)["status"] == "Active"
    assert bridge.ok(r1.node, "pause", S("again")) == "paused"


def test_bond_lock_extended_by_pauses(bridge, clock, rels7):
    """C1: a pauser that leaves later withdraws its bond 30 days after leave plus the length of the
    pause it started (2 days)."""
    r = rels7[6]
    bridge.ok(r.node, "pause", S("x"))
    clock.advance(days=2)
    unpause(bridge, rels7[:5], state(bridge)["nonce"])
    nonce = relayer(bridge, r)["bindNonce"]
    bridge.ok(r.node, "leave", S(leave_sig(r, nonce)))
    left = clock.now
    exit_nonce = bridge.getj("getSignerSet", L(-1))["nonce"]
    attest_vault(bridge, rels7[:6], user_usdc="0", next_deposit=0, nonce=exit_nonce)
    clock.set(left + 30 * DAY_MS)
    bridge.fails(r.node, "withdrawBond", prefix="time")
    clock.set(left + 32 * DAY_MS - 1)
    bridge.fails(r.node, "withdrawBond", prefix="time")
    clock.set(left + 32 * DAY_MS)
    bridge.ok(r.node, "withdrawBond")
    assert Decimal(bridge.get("getCsClaimable", S(b58(r.csreturn)))) == Decimal("100000")


def test_leave_and_bond_refused_while_paused(bridge, rels7):
    """C1: leave, withdrawBond, the CS bond command and withdrawBondDeposit are refused while paused."""
    r = rels7[6]
    bridge.ok(rels7[0].node, "pause", S("x"))
    nonce = relayer(bridge, r)["bindNonce"]
    bridge.fails(r.node, "leave", S(leave_sig(r, nonce)), prefix="paused")
    bridge.fails(r.node, "withdrawBond", prefix="paused")
    newcomer = key("newcomer")
    bridge.pay_fails(newcomer, "10000", "bond", "paused")
    bridge.fails(newcomer, "withdrawBondDeposit", prefix="paused")


def test_mismatch_pause_not_lifted_by_approvals(bridge, clock, alice):
    """Ruling d: the mint-mismatch full pause refuses approvals (mismatch); a relayer may still
    pause on top of it (first relayer pauser, no 72 h level)."""
    rels = normal(bridge, clock, 3)
    mint(bridge, rels, 0, alice, "100")
    for rel in make_relayers(7)[3:]:
        bm.admit(bridge, clock, rel)
    other = bridge.rels
    answers = [approve(bridge, rel, 0, alice, "101")["ret"] for rel in other[2:6]]
    assert answers[-1] == "mismatch"
    p = state(bridge)
    assert p["on"] and p["full"] and p["mismatch"] and p["by"] == -1
    bridge.fails(other[0].node, "approveUnpause", L(p["nonce"]), B(False), prefix="mismatch")
    assert bridge.ok(other[6].node, "pause", S("also")) == "paused"
    p = state(bridge)
    assert p["by"] == other[6].id and p["fullUntil"] == 0 and p["full"]
    clock.advance(days=30)
    assert state(bridge)["full"]                                           # no expiry
    assert bridge.getj("getPause")["mismatchId"] == 0


def test_band_idle_days_stop_while_paused(bridge, clock, rels7):
    """Task 13 ruling b(ii): fully paused UTC days are neither idle nor a reset: 10 days of pause
    leave the reference where it was; afterwards the idle days count again."""
    idle = bridge.getj("getMarket")["idleDays"]
    bridge.ok(rels7[0].node, "pause", S("x"))
    clock.advance(days=10)
    m = bridge.getj("getMarket")
    assert m["idleDays"] <= idle + 1, m                                   # only the partly paused first day
    unpause(bridge, rels7[1:6], state(bridge)["nonce"])
    after = bridge.getj("getMarket")["idleDays"]
    clock.advance(days=5)
    assert bridge.getj("getMarket")["idleDays"] == after + 5
