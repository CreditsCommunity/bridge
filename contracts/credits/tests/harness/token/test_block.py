"""Token blocked (plan Task 18, B3; spec §5.5.4 migrate, §5.5.5, §8.10, review C-2): burns without the bridge fee,
toExchange refused `blocked`, the buyback slices go on, a mint order credited in full; and migrate: only while blocked
with a migration target, from 7 days after the `migration` decision arrived (`time`), no fee, a burn request of kind 1
whose `to` is the new vault, the new Credits address neither zero, a contract of this bridge nor the new Token."""
from decimal import Decimal

import certs
import contract as cm
import tenv

ALICE = cm.key("t-alice")
BOB = cm.key("t-bob")
EVM = "0x" + "11" * 20
USDC = "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359"   # USDC_TOKEN of the harness network (polygon)
NEW_TOKEN = cm.key("t-new-token")
NEW_VAULT = "0x" + "9e" * 20
HOUR = 3_600_000


def block(t, clock, pid=1):
    assert t.decide(pid, tenv.K_BLOCK, executed_at=clock.now) == "applied"


def migrate(t, who, amount, to, fallback=EVM):
    return t.c.ok(who, "migrate", cm.D(amount), cm.S(cm.b58(to) if isinstance(to, bytes) else to), cm.S(fallback))


def migrate_refused(t, who, amount, to, fallback, prefix):
    to = cm.b58(to) if isinstance(to, bytes) else to
    return t.c.fails(who, "migrate", cm.D(amount), cm.S(to), cm.S(fallback), prefix=prefix)


def test_burn_fee_none_while_blocked(deploy, clock):
    """No bridge fee on burnForEvm once blocked: the whole amount is the request's net."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    block(t, clock)
    assert t.c.ok(ALICE, "burnForEvm", cm.D("10"), cm.S(EVM)) == 0
    assert t.c.get("getBurn", cm.L(0)).split("|")[4] == "10000000"
    a = t.accounts()
    assert a["fund"] == 0 and a["supply"] == 90


def test_to_exchange_refused_blocked(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    block(t, clock)
    assert t.c.fails(ALICE, "toExchange", cm.D("10"), cm.D("0"), prefix="blocked") == "blocked: closed"
    assert t.balance(ALICE) == 100


def test_slices_continue_while_blocked(deploy, clock):
    """§5.5.5: the remaining buybackFund keeps leaving as slices while blocked, nothing stranded."""
    t = tenv.setup(deploy, clock)
    assert t.order(t.next_id, ALICE, 5_000_000, 1_680_000) == "applied"
    t.next_id += 1
    block(t, clock)
    clock.set(tenv.T0 + 168 * HOUR)
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))
    assert t.c.get("getCredit", cm.L(0)).split("|")[1:4:2] == ["2", "10000"]
    assert t.accounts()["fund"] == Decimal("1.67")


def test_mint_order_with_fee_while_blocked_credited_in_full(deploy, clock):
    """The plan's `test_mint_order_with_fee_refused_while_blocked`, as spec 9.8 has it (review C-2, N1): an order with a
    fee and a conversion is never refused while blocked; the whole of it goes to `to`, nothing to the fund or EXCHANGE."""
    t = tenv.setup(deploy, clock)
    block(t, clock)
    assert t.order(0, ALICE, 7_000_000, 2_000_000, 1_000_000, 70_000) == "applied"
    assert t.balance(ALICE) == 10
    a = t.accounts()
    assert a["fund"] == 0 and a["exchange"] == 0 and t.c.get("getCredit", cm.L(0)) == ""


def test_migrate_rules(deploy, clock):
    """migrate only while blocked with a migration target (`state`), from 7 days after the decision arrived (`time`);
    minWithdrawal ≤ amount (`amount`) ≤ dailyCap (`cap`), a balance (`amount`); no fee; the whole amount burnt; burn
    request of kind 1: from the caller, to the new vault, creditsTo the new address, fallback the user's."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "5000")
    migrate_refused(t, ALICE, "10", BOB, EVM, "state")                  # not blocked
    block(t, clock)
    migrate_refused(t, ALICE, "10", BOB, EVM, "state")                  # blocked, no migration target
    t.withdraw_only(clock)
    arrived = clock.now
    assert t.decide(2, tenv.K_MIGRATION, cm.b58(NEW_TOKEN), NEW_VAULT, executed_at=arrived - 1000) == "applied"
    assert t.c.get("getState").split("|")[1:3] == ["1", str(arrived)]  # the block's blockedAt is kept
    migrate_refused(t, ALICE, "10", BOB, EVM, "time")
    clock.set(arrived + tenv.WEEK - 1)
    migrate_refused(t, ALICE, "10", BOB, EVM, "time")
    clock.set(arrived + tenv.WEEK)
    migrate_refused(t, ALICE, "4.999999", BOB, EVM, "amount")           # below minWithdrawal
    migrate_refused(t, ALICE, "4000.000001", BOB, EVM, "cap")           # above dailyCap
    migrate_refused(t, ALICE, "10.0000001", BOB, EVM, "amount")
    migrate_refused(t, BOB, "10", ALICE, EVM, "amount")                 # no balance
    before = t.accounts()
    assert int(migrate(t, ALICE, "4000", BOB)) == 0
    assert t.balance(ALICE) == 1000
    a = t.accounts()
    assert a["fund"] == before["fund"] and a["supply"] == before["supply"] - 4000
    want = certs.fields_text("Burn", [0, 1, ALICE, NEW_VAULT, 4_000_000_000, BOB, EVM]).split("|") + [str(clock.now)]
    assert t.c.get("getBurn", cm.L(0)) == "|".join(want)
    assert t.c.channels()["burns:source"][0] == 1


def test_migrate_new_address_bridge_refused(deploy, clock):
    """The new Credits address: canonical, not all zero, not one of this bridge's contracts (this Token included), not
    the new bridge's Token; the fallback: valid, not zero, not the vault, not USDC_TOKEN, not the new vault (`address`).
    A migration decision naming a contract of this bridge or the vault is refused `address`."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    block(t, clock)
    t.withdraw_only(clock)
    for pid, (key, value) in enumerate(((cm.b58(tenv.addr("custody")), NEW_VAULT), (cm.b58(NEW_TOKEN), tenv.VAULT),
                                        (cm.b58(NEW_TOKEN), USDC), (cm.b58(bytes(32)), NEW_VAULT))):
        t.refused(t.decision(pid + 2, tenv.K_MIGRATION, key, value), "address")
    assert t.decide(9, tenv.K_MIGRATION, cm.b58(NEW_TOKEN), NEW_VAULT) == "applied"
    clock.advance(ms=tenv.WEEK)
    for to in (bytes(32), NEW_TOKEN, tenv.addr("custody"), tenv.addr("mint"), tenv.REG, t.c.address, "x", "0x" + "11" * 32):
        migrate_refused(t, ALICE, "10", to, EVM, "address")
    for fb in ("0x" + "00" * 20, tenv.VAULT, USDC, NEW_VAULT, "0x" + "AB" * 20, ""):
        migrate_refused(t, ALICE, "10", BOB, fb, "address")
    assert int(migrate(t, ALICE, "10", BOB)) == 0
