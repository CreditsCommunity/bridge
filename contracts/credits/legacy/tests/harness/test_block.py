"""Permanent block, per-user migration and end of life (Task 17; §8.10, §5.4 migrate/withdrawBond,
§5.12; plan Decisions 19, 27, 28). Three founders (normal(3): majority 2, T 2) unless stated; the
vault view says userUsdc 600, nextDepositId 8. Time jumps go through at(): the relayers do what is
expected of them at the new time (participate), so the participation rule never interferes."""
from decimal import Decimal

import pytest

import bridge as bm
import eip712
from bridge import B, D, DAY_MS, HOUR_MS, L, S, attest_vault, b58, key, normal, participate

BOB_EVM = "0x" + "b0" * 20
ALICE_EVM = "0x" + "a1" * 20
NEW_VAULT = "0x" + "22" * 20
USDC_TOKEN = "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359"
ZERO_EVM = "0x" + "00" * 20
NEW_CREDITS = b58(key("alice-on-the-new-contract"))
NEW_CONTRACT = b58(key("new-credits-contract"))


@pytest.fixture
def bridge(ex, bytecode, recorder, clock, executor):
    b = bm.deploy(ex, recorder, bytecode, executor=executor)
    b.rels = normal(b, clock, 3)
    attest_vault(b, b.rels, user_usdc="600", next_deposit=8)
    return b


@pytest.fixture
def rels(bridge):
    return bridge.rels


@pytest.fixture
def plain(ex, bytecode, recorder, clock, executor):
    """A fresh contract in Bootstrap."""
    return bm.deploy(ex, recorder, bytecode, executor=executor)


def at(b, clock, ms, rels=None):
    clock.set(ms)
    participate(b, clock, rels)


def approve(b, rel, dep_id, to, amount):
    tx = "0x" + f"{dep_id + 1:064x}"
    return b.call(rel.node, "approveMint", L(dep_id), S(b58(to)), D(amount), D("0"), S(tx), S("v1"))


def mint(b, dep_id, to, amount):
    r0 = approve(b, b.rels[0], dep_id, to, amount)
    assert r0["ok"] and r0["ret"] == "pending 1", r0
    r1 = approve(b, b.rels[1], dep_id, to, amount)
    assert r1["ok"] and r1["ret"] == "minted", r1


def bal(b, who) -> Decimal:
    return Decimal(b.get("balanceOf", S(b58(who))))


def claimable(b, who) -> Decimal:
    return Decimal(b.get("getCsClaimable", S(b58(who))))


def decide(b, rels, kind, k="", v=""):
    """kind proposed by rels[0], yes by a majority; returns the id."""
    pid = b.ok(rels[0].node, "propose", S(kind), S(k), S(v))
    for rel in rels[:len(rels) // 2 + 1]:
        b.ok(rel.node, "vote", L(pid), B(True))
    return pid


def block(b, rels):
    pid = decide(b, rels, "block")
    assert b.ok(key("anyone"), "execute", L(pid)) == "executed"        # risk-lowering: at once
    return pid


def withdraw_only(b, rels, *, user_usdc="600", next_deposit=8, blocked=8, nonce=0, hours=1):
    """The vault signed Block: T relayers attest withdrawOnly and blockedDepositId (a new hour)."""
    bm.Clock().advance(hours=hours)
    attest_vault(b, rels, user_usdc=user_usdc, next_deposit=next_deposit, wo=1, blocked=blocked, nonce=nonce)


def migration(b, clock, rels):
    """Block, vault withdrawOnly, migration proposal executed at its window start; returns executedAt."""
    block(b, rels)
    withdraw_only(b, rels)
    mid = decide(b, rels, "migration", NEW_CONTRACT, NEW_VAULT)
    start = b.getj("getProposal", L(mid))["windowStart"]
    at(b, clock, start)
    b.ok(key("anyone"), "execute", L(mid))
    return start


def test_block_executes_immediately_and_stops_orders(bridge, clock, rels, alice):
    """§8.10 step 1: blocked at once; no new offers, fills or relayers; cancels refund."""
    mint(bridge, 0, alice, "100")
    bid = int(bridge.ok(alice, "placeBid", D("10"), D("0.02")))
    assert bridge.getj("getState")["blocked"] is False
    block(bridge, rels)
    st = bridge.getj("getState")
    assert st["blocked"] is True and st["blockDepositLimit"] == -1     # not attested yet (ruling b)
    bridge.fails(alice, "placeBid", D("10"), D("0.02"), prefix="blocked")
    bridge.fails(alice, "buy", D("10"), D("0"), prefix="blocked")
    bridge.pay_fails(key("bob"), "100", "ask|0.02", prefix="blocked")
    bridge.pay_fails(key("bob"), "100", "sell|0", prefix="blocked")
    bridge.pay_fails(key("newcomer"), "10000", "bond", prefix="blocked")
    bridge.fails(key("anyone"), "buybackTick", prefix="blocked")
    bridge.fails(rels[0].node, "propose", S("block"), S(""), S(""), prefix="state")    # blocked already
    before = bal(bridge, alice)
    bridge.ok(alice, "cancelBid", L(bid))                               # risk-lowering: open
    assert bal(bridge, alice) == before + Decimal("10")
    bridge.accounts()


def test_mints_until_block_deposit_limit(bridge, clock, rels, alice, bob):
    """I13, H6: before the vault attestation approvals still mint; after blockedDepositId = 7, id 6
    mints and id 7 is refused (blocked). No conversion while blocked (no fills): the whole net is
    minted and the book keeps its ask."""
    assert bridge.pay(key("seller"), "5000", "ask|0.02")["ret"] == "ask 1"
    mint(bridge, 0, alice, "100")
    assert claimable(bridge, alice) > 0                                 # the conversion bought CS
    block(bridge, rels)
    mint(bridge, 1, bob, "100")                                         # not attested yet: mints
    assert bal(bridge, bob) == Decimal("100") and claimable(bridge, bob) == 0     # no fee, no conversion
    asks = bridge.getj("getAsks", bm.I(10))
    withdraw_only(bridge, rels, blocked=7)
    assert bridge.getj("getState")["blockDepositLimit"] == 7
    mint(bridge, 6, bob, "50")
    assert bal(bridge, bob) == Decimal("150")
    bridge.fails(rels[0].node, "approveMint", L(7), S(b58(bob)), D("50"), D("0"), S("0x" + f"{8:064x}"), S("v1"),
                 prefix="blocked")
    assert bridge.getj("getAsks", bm.I(10)) == asks
    bridge.accounts()


def test_burn_open_when_blocked(bridge, clock, rels, alice):
    mint(bridge, 0, alice, "100")
    block(bridge, rels)
    withdraw_only(bridge, rels)
    wid = int(bridge.ok(alice, "burnForEvm", D("20"), S(ALICE_EVM)))
    w = bridge.getj("getWithdrawal", L(wid))
    assert w["kind"] == 0 and w["amount"] == "20.000000" and w["to"] == ALICE_EVM     # no bridge fee while blocked
    bridge.fails(alice, "migrate", D("10"), S(NEW_CREDITS), S(ALICE_EVM), prefix="state")   # no migration yet
    bridge.accounts()


def test_migration_proposal_needs_withdraw_only(bridge, clock, rels):
    """Decision 27, §8.10 step 6: refused (state) unless blocked and a vault view with withdrawOnly = 1
    was attested while blocked (ruling b: a withdrawOnly view before the Credits block records no limit)."""
    bridge.fails(rels[0].node, "propose", S("migration"), S(NEW_CONTRACT), S(NEW_VAULT), prefix="state")
    withdraw_only(bridge, rels, blocked=5)
    assert bridge.getj("getState")["blockDepositLimit"] == -1
    block(bridge, rels)
    assert bridge.getj("getState")["blockDepositLimit"] == -1
    bridge.fails(rels[0].node, "propose", S("migration"), S(NEW_CONTRACT), S(NEW_VAULT), prefix="state")
    withdraw_only(bridge, rels)
    assert bridge.getj("getState")["blockDepositLimit"] == 8
    mid = int(bridge.ok(rels[0].node, "propose", S("migration"), S(NEW_CONTRACT), S(NEW_VAULT)))
    assert bridge.getj("getProposal", L(mid))["kind"] == "migration"


def test_migrate_after_effective(bridge, clock, rels, alice):
    """§5.4 migrate, Decision 27: open from the migration proposal's executedAt + 7 days; a kind-1
    record to the new vault with creditsTo and the user's fallback; no bridge fee; the claim hash is
    the EIP-712 reference (§6.2)."""
    mint(bridge, 0, alice, "100")
    executed = migration(bridge, clock, rels)
    bridge.fails(alice, "migrate", D("40"), S(NEW_CREDITS), S(ALICE_EVM), prefix="time")
    at(bridge, clock, executed + 7 * DAY_MS - 1)
    bridge.fails(alice, "migrate", D("40"), S(NEW_CREDITS), S(ALICE_EVM), prefix="time")
    at(bridge, clock, executed + 7 * DAY_MS)
    before = bridge.accounts()
    wid = int(bridge.ok(alice, "migrate", D("40"), S(NEW_CREDITS), S(ALICE_EVM)))
    after = bridge.accounts()
    assert bal(bridge, alice) == Decimal("99.95") - Decimal("40")
    assert Decimal(after["supply"]) == Decimal(before["supply"]) - Decimal("40")       # no bridge fee
    assert after["fund"] == before["fund"]
    w = bridge.getj("getWithdrawal", L(wid))
    assert w == {"id": wid, "kind": 1, "from": b58(alice), "to": NEW_VAULT, "creditsTo": NEW_CREDITS,
                 "fallback": ALICE_EVM, "amount": "40.000000", "time": clock.now, "hash": w["hash"]}
    ref = "0x" + eip712.claim_struct(wid, 1, NEW_VAULT, 40_000_000, key("alice-on-the-new-contract"),
                                     ALICE_EVM).hex()
    assert w["hash"] == ref
    assert w["hash"] == bridge.get("claimHash", L(wid), bm.I(1), S(NEW_VAULT), D("40"), S(NEW_CREDITS),
                                   S(ALICE_EVM))
    bridge.fails(alice, "migrate", D("100"), S(NEW_CREDITS), S(ALICE_EVM), prefix="amount")  # balance 59.95
    # burnForEvm stays open beside it
    assert int(bridge.ok(alice, "burnForEvm", D("10"), S(ALICE_EVM))) == wid + 1


def test_migrate_address_edges(bridge, clock, rels, alice):
    """Decision 28: the fallback is never the USDC token, this vault or zero (the vault refuses such a
    claim for ever), nor the new vault; creditsTo is never all zero nor this contract (address)."""
    mint(bridge, 0, alice, "100")
    executed = migration(bridge, clock, rels)
    at(bridge, clock, executed + 7 * DAY_MS)
    for fb in (USDC_TOKEN, bm.DEFAULT_VAULT, ZERO_EVM, NEW_VAULT, "0x" + "A1" * 20, "0x" + "a1" * 19):
        bridge.fails(alice, "migrate", D("10"), S(NEW_CREDITS), S(fb), prefix="address")
    for to in (b58(bytes(32)), bridge.address, NEW_CONTRACT, "not-base58-0OIl", b58(b"\x01" * 31)):
        bridge.fails(alice, "migrate", D("10"), S(to), S(ALICE_EVM), prefix="address")
    bridge.fails(alice, "migrate", D("0"), S(NEW_CREDITS), S(ALICE_EVM), prefix="amount")
    bridge.fails(alice, "migrate", D("10.0000001"), S(NEW_CREDITS), S(ALICE_EVM), prefix="amount")
    bridge.fails(alice, "migrate", D("2001"), S(NEW_CREDITS), S(ALICE_EVM), prefix="cap")   # > daily cap 2,000
    assert int(bridge.ok(alice, "migrate", D("10"), S(NEW_CREDITS), S(ALICE_EVM))) == 0


def leave(b, rel):
    nonce = b.getj("getRelayer", L(rel.id))["bindNonce"]
    b.ok(rel.node, "leave", S(bm.leave_sig(rel, nonce)))


def test_end_of_life_bond_rule(plain, clock):
    """§8.10 step 5, Decision 19, fix rounds 1-2, the vault emptied: a relayer the vault dropped before
    the block keeps the normal exit rule; a bound relayer the set could lose withdraws at the end of
    life (365 days with userUsdc below 1 %) once the vault applied a set without it; the last two
    members (no set of 2 without them) are refused while userUsdc > 0 before 730 days, and leave and
    withdraw once the attested userUsdc is 0. Every relayer gets its bond."""
    bridge = plain
    rels = normal(bridge, clock, 4)
    attest_vault(bridge, rels, user_usdc="100000", next_deposit=8)
    leave(bridge, rels[3])                                              # before the block: set 1
    clock.advance(hours=1)
    attest_vault(bridge, rels[:3], user_usdc="100000", next_deposit=8, nonce=1)   # the vault dropped R3
    clock.advance(hours=1)
    block(bridge, rels[:3])
    blocked_at = clock.now
    leave(bridge, rels[2])                                              # after the block: set 2
    stay = rels[:2]
    withdraw_only(bridge, stay, user_usdc="100000", nonce=2)           # the vault applied set 2
    at(bridge, clock, blocked_at + 31 * DAY_MS, stay)
    bridge.ok(rels[3].node, "withdrawBond")                             # not bound: the normal exit rule
    bridge.fails(rels[2].node, "withdrawBond", prefix="time")           # bound: end of life
    at(bridge, clock, blocked_at + 364 * DAY_MS, stay)
    attest_vault(bridge, stay, user_usdc="999.999999", next_deposit=8, wo=1, blocked=8, nonce=2)
    bridge.fails(rels[2].node, "withdrawBond", prefix="time")
    at(bridge, clock, blocked_at + 365 * DAY_MS, stay)
    attest_vault(bridge, stay, user_usdc="1000", next_deposit=8, wo=1, blocked=8, nonce=2)    # exactly 1 %
    bridge.fails(rels[2].node, "withdrawBond", prefix="time")
    at(bridge, clock, blocked_at + 365 * DAY_MS + HOUR_MS, stay)
    attest_vault(bridge, stay, user_usdc="999.999999", next_deposit=8, wo=1, blocked=8, nonce=2)
    bridge.ok(rels[2].node, "withdrawBond")
    nonce = bridge.getj("getRelayer", L(rels[1].id))["bindNonce"]
    bridge.fails(rels[1].node, "leave", S(bm.leave_sig(rels[1], nonce)), prefix="state")   # set below 2, funds left
    at(bridge, clock, blocked_at + 365 * DAY_MS + 2 * HOUR_MS, stay)
    attest_vault(bridge, stay, user_usdc="0", next_deposit=8, wo=1, blocked=8, nonce=2)      # the vault is empty
    leave(bridge, rels[1])
    leave(bridge, rels[0])                                              # the last member too
    assert bridge.getj("getThresholds")["n"] == 0
    left = clock.now
    clock.set(left + 30 * DAY_MS - 1)
    bridge.fails(rels[0].node, "withdrawBond", prefix="time")           # 30 days after leaving
    clock.set(left + 30 * DAY_MS)
    bridge.ok(rels[1].node, "withdrawBond")
    bridge.ok(rels[0].node, "withdrawBond")
    for rel in rels:
        assert claimable(bridge, rel.csreturn) == Decimal("100000"), rel.name
    bridge.accounts()


def test_end_of_life_last_members_at_730_days(plain, clock):
    """Fix round 2: with funds left in the vault, the members the set could lose need the vault to
    apply a set without them (state, then 30 days); the last two leave and withdraw only from
    blockedAt + 730 days. Every relayer gets its bond."""
    bridge = plain
    rels = normal(bridge, clock, 4)
    attest_vault(bridge, rels, user_usdc="100000", next_deposit=8)
    block(bridge, rels)
    blocked_at = clock.now
    leave(bridge, rels[3])                                              # set 1
    leave(bridge, rels[2])                                              # set 2
    stay = rels[:2]
    withdraw_only(bridge, stay, user_usdc="100000", nonce=1)           # the vault applied set 1 only
    at(bridge, clock, blocked_at + 365 * DAY_MS, stay)
    attest_vault(bridge, stay, user_usdc="999.999999", next_deposit=8, wo=1, blocked=8, nonce=1)
    bridge.ok(rels[3].node, "withdrawBond")                             # out of set 1, applied
    bridge.fails(rels[2].node, "withdrawBond", prefix="state")          # set 2 not applied by the vault
    at(bridge, clock, blocked_at + 365 * DAY_MS + HOUR_MS, stay)
    attest_vault(bridge, stay, user_usdc="999.999999", next_deposit=8, wo=1, blocked=8, nonce=2)
    bridge.fails(rels[2].node, "withdrawBond", prefix="time")           # 30 days after the vault's removal
    at(bridge, clock, blocked_at + 395 * DAY_MS + HOUR_MS, stay)
    bridge.ok(rels[2].node, "withdrawBond")
    at(bridge, clock, blocked_at + 730 * DAY_MS - 1, stay)
    nonce = bridge.getj("getRelayer", L(rels[1].id))["bindNonce"]
    bridge.fails(rels[1].node, "leave", S(bm.leave_sig(rels[1], nonce)), prefix="state")   # userUsdc > 0
    at(bridge, clock, blocked_at + 730 * DAY_MS, stay)
    leave(bridge, rels[1])
    leave(bridge, rels[0])
    clock.set(blocked_at + 760 * DAY_MS - 1)
    bridge.fails(rels[1].node, "withdrawBond", prefix="time")
    clock.set(blocked_at + 760 * DAY_MS)
    bridge.ok(rels[1].node, "withdrawBond")
    bridge.ok(rels[0].node, "withdrawBond")
    for rel in rels:
        assert claimable(bridge, rel.csreturn) == Decimal("100000"), rel.name
    bridge.accounts()


def test_end_of_life_vault_never_applies_set(plain, clock):
    """Fix round 3: the vault never applies the sets recorded after the block (the last members have no
    reason to sign them): the members the set could lose are refused (state) before the final release
    and paid from blockedAt + 730 days, like the last two. Every relayer gets its bond."""
    bridge = plain
    rels = normal(bridge, clock, 4)
    attest_vault(bridge, rels, user_usdc="100000", next_deposit=8)
    block(bridge, rels)
    blocked_at = clock.now
    withdraw_only(bridge, rels, user_usdc="100000", nonce=0)           # the vault keeps set 0 for ever
    at(bridge, clock, blocked_at + 365 * DAY_MS, rels)
    attest_vault(bridge, rels, user_usdc="999.999999", next_deposit=8, wo=1, blocked=8, nonce=0)
    leave(bridge, rels[3])                                              # set 1, never applied
    leave(bridge, rels[2])                                              # set 2, never applied
    stay = rels[:2]
    at(bridge, clock, blocked_at + 400 * DAY_MS, stay)
    bridge.fails(rels[3].node, "withdrawBond", prefix="state")
    bridge.fails(rels[2].node, "withdrawBond", prefix="state")
    at(bridge, clock, blocked_at + 730 * DAY_MS - 1, stay)
    bridge.fails(rels[2].node, "withdrawBond", prefix="state")
    at(bridge, clock, blocked_at + 730 * DAY_MS, stay)
    bridge.ok(rels[3].node, "withdrawBond")                             # the final fallback
    bridge.ok(rels[2].node, "withdrawBond")
    leave(bridge, rels[1])
    leave(bridge, rels[0])
    clock.set(blocked_at + 760 * DAY_MS)
    bridge.ok(rels[1].node, "withdrawBond")
    bridge.ok(rels[0].node, "withdrawBond")
    for rel in rels:
        assert claimable(bridge, rel.csreturn) == Decimal("100000"), rel.name
    bridge.accounts()


def test_end_of_life_all_four_leave_in_any_order(plain, clock):
    """Fix round 3: all four members are still in the set at the final release (a view attested after
    the block shows an empty vault); they leave in any order and all four are paid 30 days later, with
    no vault condition."""
    bridge = plain
    rels = normal(bridge, clock, 4)
    attest_vault(bridge, rels, user_usdc="100000", next_deposit=8)
    block(bridge, rels)
    blocked_at = clock.now
    withdraw_only(bridge, rels, user_usdc="100000", nonce=0)
    at(bridge, clock, blocked_at + 365 * DAY_MS, rels)
    attest_vault(bridge, rels, user_usdc="0", next_deposit=8, wo=1, blocked=8, nonce=0)
    for i in (1, 3, 0, 2):
        leave(bridge, rels[i])
    left = clock.now
    clock.set(left + 30 * DAY_MS - 1)
    bridge.fails(rels[2].node, "withdrawBond", prefix="time")
    clock.set(left + 30 * DAY_MS)
    for i in (2, 0, 3, 1):
        bridge.ok(rels[i].node, "withdrawBond")
    for rel in rels:
        assert claimable(bridge, rel.csreturn) == Decimal("100000"), rel.name
    bridge.accounts()


def test_end_of_life_zero_needs_post_block_view(bridge, clock, rels):
    """Fix round 3: a userUsdc of 0 attested before the block (no view attested after it) does not
    release anyone early: only blockedAt + 730 days does."""
    clock.advance(hours=1)
    attest_vault(bridge, rels, user_usdc="0", next_deposit=8)          # before the block
    block(bridge, rels)
    blocked_at = clock.now
    at(bridge, clock, blocked_at + 365 * DAY_MS, rels)
    leave(bridge, rels[2])                                              # 3 -> 2: a set is recorded
    nonce = bridge.getj("getRelayer", L(rels[1].id))["bindNonce"]
    bridge.fails(rels[1].node, "leave", S(bm.leave_sig(rels[1], nonce)), prefix="state")   # set below 2
    at(bridge, clock, blocked_at + 400 * DAY_MS, rels[:2])
    bridge.fails(rels[2].node, "withdrawBond", prefix="state")          # no vault update, no final release
    at(bridge, clock, blocked_at + 730 * DAY_MS, rels[:2])
    bridge.ok(rels[2].node, "withdrawBond")
    leave(bridge, rels[1])
    leave(bridge, rels[0])


def test_close_epoch_distributes_remaining_fund_once(bridge, clock, rels, alice):
    """§8.10 step 4, fix round 1: the next closeEpoch after the block credits the remaining
    buybackFund once, in csUSDC, with the same split (no payee lists: all to csReturn), the rounding
    to the csUSDC dust. No bridge fee is charged while blocked, so nothing is stranded later."""
    mint(bridge, 0, alice, "1000")
    bridge.ok(alice, "burnForEvm", D("100"), S(ALICE_EVM))
    assert bridge.accounts()["fund"] == "0.100000"
    block(bridge, rels)
    assert bridge.getj("getState")["epochCloseDue"] is True
    dust = Decimal(bridge.accounts()["usdcDust"])
    assert bridge.ok(key("anyone"), "closeEpoch") == "done"
    for rel in rels:
        assert bal(bridge, rel.csreturn) == Decimal("0.033333")
    a = bridge.accounts()
    assert a["fund"] == "0.000000" and Decimal(a["usdcDust"]) == dust + Decimal("0.000001")
    assert bridge.getj("getState")["epochCloseDue"] is False
    wid = int(bridge.ok(alice, "burnForEvm", D("100"), S(ALICE_EVM)))
    assert bridge.getj("getWithdrawal", L(wid))["amount"] == "100.000000"    # no bridge fee while blocked
    mint(bridge, 1, alice, "50")
    assert bal(bridge, alice) == Decimal("1000") - Decimal("0.05") - Decimal("200") + Decimal("50")
    assert bridge.ok(key("anyone"), "closeEpoch") == "done"
    assert bridge.accounts()["fund"] == "0.000000"
    for rel in rels:
        assert bal(bridge, rel.csreturn) == Decimal("0.033333")


def test_close_epoch_blocked_with_an_empty_fund(bridge, clock, rels, alice):
    """Fix round 1: blocked with nothing in the fund, the distribution closes with nothing; no fee
    arrives later, so nothing is ever due."""
    block(bridge, rels)
    assert bridge.getj("getState")["epochCloseDue"] is False
    assert bridge.ok(key("anyone"), "closeEpoch") == "done"
    mint(bridge, 0, alice, "100")
    assert bal(bridge, alice) == Decimal("100")
    bridge.ok(alice, "burnForEvm", D("10"), S(ALICE_EVM))
    assert bridge.accounts()["fund"] == "0.000000"
    assert bridge.ok(key("anyone"), "closeEpoch") == "done"
    assert bridge.getj("getState")["epochCloseDue"] is False
