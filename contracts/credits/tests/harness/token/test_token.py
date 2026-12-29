"""Token's ledger on the executor (plan Task 15; spec §5.5.2, D24): the legacy token tests, the holder policy, the
EXCHANGE account and the bridge's own addresses, allowances, payable, and the types Token carries."""
from decimal import Decimal

import certs
import contract as cm
import tenv

ALICE = cm.key("t-alice")
BOB = cm.key("t-bob")
CAROL = cm.key("t-carol")
SPENDER = cm.key("t-spender")


def test_clock_reaches_contract(deploy, clock):
    t = tenv.setup(deploy, clock)
    clock.set(1_800_000_000_000)
    assert int(t.c.get("getTime")) == 1_800_000_000_000


def test_token_metadata(deploy, clock):
    t = tenv.setup(deploy, clock)
    assert t.c.get("getName") == "Credits Bridged USDC" and t.c.get("getSymbol") == "csUSDC"
    assert t.c.get("getDecimal") == 6 and Decimal(str(t.c.get("totalSupply"))) == 0


def test_token_standard_detected(deploy, clock, executor):
    """§12.1: community 3 or 4; official 1518 0, 3 or 4 (the one accepted trace difference)."""
    t = tenv.setup(deploy, clock)
    allowed = {"community": (3, 4), "official": (0, 3, 4)}.get(executor, (0, 3, 4))
    assert t.c.contract.token_standard in allowed


def test_burn_setfrozen_register(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "5")
    t.c.fails(ALICE, "burn", cm.D("1"), prefix="use burnForEvm")
    t.c.fails(ALICE, "setFrozen", cm.B(True), prefix="state")
    before = t.c.contract.state
    t.c.ok(ALICE, "register")
    assert t.balance(ALICE) == 5 and t.c.contract.state == before


def test_payable_throws_returns_cs(deploy, clock):
    """Token holds no CS: every payment throws (`state`), so the node returns it; nothing changes."""
    t = tenv.setup(deploy, clock)
    for data in (b"", b"bond", b"ask|0.05"):
        r = t.c.pay(ALICE, "10", data)
        assert not r["ok"] and cm.error_message(r["error"]).startswith("state")
        assert not r.get("emitted")


def test_transfer_without_balance_fails_and_keeps_state(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.c.fails(ALICE, "transfer", cm.S(cm.b58(BOB)), cm.D("1"), prefix="amount")


def test_transfer_to_invalid_address_refused(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "5")
    t.c.fails(ALICE, "transfer", cm.S("not-base58-0OIl"), cm.D("1"), prefix="address")
    t.c.fails(ALICE, "transfer", cm.S(cm.b58(b"\x01" * 31)), cm.D("1"), prefix="address")


def test_transfer_to_bridge_contract_refused(deploy, clock):
    """No csUSDC to the nine bridge addresses of the genesis (Registry's included), Token's own, or EXCHANGE."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "50")
    t.c.ok(ALICE, "approve", cm.S(cm.b58(SPENDER)), cm.D("50"))
    for to in [tenv.addr(n) for n in tenv.NAMES] + [tenv.REG]:
        t.c.fails(ALICE, "transfer", cm.S(cm.b58(to)), cm.D("1"), prefix="address")
        t.c.fails(SPENDER, "transferFrom", cm.S(cm.b58(ALICE)), cm.S(cm.b58(to)), cm.D("1"), prefix="address")
    t.c.fails(ALICE, "transfer", cm.S(t.c.address), cm.D("1"), prefix="address")
    t.c.fails(ALICE, "transfer", cm.S(tenv.EXCHANGE), cm.D("1"), prefix="address")
    t.c.fails(SPENDER, "transferFrom", cm.S(tenv.EXCHANGE), cm.S(cm.b58(BOB)), cm.D("1"), prefix="address")
    t.c.fails(ALICE, "approve", cm.S(tenv.EXCHANGE), cm.D("1"), prefix="address")
    assert t.balance(ALICE) == 50


def test_approve_and_getters(deploy, clock):
    """D24: a new allowance needs a csUSDC balance; a zero stores nothing; more than 6 decimals `amount`."""
    t = tenv.setup(deploy, clock)
    t.c.fails(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("2.5"), prefix="state")
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))
    assert t.allowance(ALICE, BOB) == 0
    t.c.fails(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0.0000001"), prefix="amount")
    t.fund(ALICE, "3")
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("2.5"))
    assert t.allowance(ALICE, BOB) == Decimal("2.5")
    assert Decimal(str(t.c.get("allowance", cm.S("nope"), cm.S(cm.b58(BOB))))) == 0


def test_new_holder_needs_1_csusdc(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "10")
    t.c.fails(ALICE, "transfer", cm.S(cm.b58(BOB)), cm.D("0.999999"), prefix="amount")
    assert t.c.get("getBounds").startswith("1/")
    t.transfer(ALICE, BOB, "1")
    t.transfer(ALICE, BOB, "0.000001")              # an existing holder may receive less
    assert t.balance(BOB) == Decimal("1.000001")
    t.transfer(BOB, CAROL, "1")                     # BOB keeps 0.000001: swept
    assert t.balance(BOB) == 0 and t.accounts()["dust"] == Decimal("0.000001")


def test_rest_below_001_to_dust(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "5")
    t.fund(BOB, "5")
    t.transfer(ALICE, BOB, "4.990001")              # ALICE would keep 0.009999
    assert t.balance(ALICE) == 0 and t.balance(BOB) == Decimal("9.990001")
    a = t.accounts()
    assert a["dust"] == Decimal("0.009999") and a["supply"] == 10
    t.transfer(BOB, ALICE, "1")
    t.transfer(ALICE, BOB, "0.99")                  # exactly 0.01 left: no sweep
    assert t.balance(ALICE) == Decimal("0.01")
    assert t.c.get("getBounds").startswith("2/")


def test_transfer_from_rest_rule_and_from_eq_to(deploy, clock):
    """transferFrom never leaves its owner 0 < rest < 0.01 (`amount`); emptying it drops its allowances; from = to
    moves nothing and spends the allowance (legacy)."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "10")
    t.c.ok(ALICE, "approve", cm.S(cm.b58(SPENDER)), cm.D("100"))
    args = (cm.S(cm.b58(ALICE)), cm.S(cm.b58(BOB)))
    t.c.fails(SPENDER, "transferFrom", *args, cm.D("9.995"), prefix="amount")
    t.c.ok(SPENDER, "transferFrom", cm.S(cm.b58(ALICE)), cm.S(cm.b58(ALICE)), cm.D("4"))
    assert t.balance(ALICE) == 10 and t.allowance(ALICE, SPENDER) == 96
    t.c.ok(SPENDER, "transferFrom", *args, cm.D("3"))
    assert t.balance(BOB) == 3 and t.allowance(ALICE, SPENDER) == 93
    t.c.fails(CAROL, "transferFrom", *args, cm.D("1"), prefix="amount")      # no allowance
    t.c.ok(SPENDER, "transferFrom", *args, cm.D("7"))                       # empties ALICE
    assert t.balance(ALICE) == 0 and t.allowance(ALICE, SPENDER) == 0
    assert t.accounts()["dust"] == 0


def test_allowances_512_20_owner_with_balance(deploy, clock):
    """At most 20 spenders per owner and 512 allowances in all (`limit`); a new one only from an owner with a balance
    (`state`); changing or zeroing one is always fine."""
    t = tenv.setup(deploy, clock)
    owners = [cm.key(f"t-owner-{i}") for i in range(26)]
    for o in owners:
        t.fund(o, "1")
    t.c.fails(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("1"), prefix="state")
    for i in range(512):
        t.c.ok(owners[i // 20], "approve", cm.S(cm.b58(cm.key(f"t-sp-{i}"))), cm.D("1"))
    assert t.c.get("getBounds").split("|")[1] == "512/512"
    t.c.fails(owners[0], "approve", cm.S(cm.b58(BOB)), cm.D("1"), prefix="limit")   # 20 per owner
    t.c.fails(owners[25], "approve", cm.S(cm.b58(BOB)), cm.D("1"), prefix="limit")  # 512 in all
    t.c.ok(owners[25], "approve", cm.S(cm.b58(cm.key("t-sp-500"))), cm.D("7"))      # changing one
    t.c.ok(owners[25], "approve", cm.S(cm.b58(cm.key("t-sp-500"))), cm.D("0"))      # zeroing one: room
    t.c.ok(owners[25], "approve", cm.S(cm.b58(BOB)), cm.D("1"))
    assert t.allowance(owners[25], BOB) == 1


def test_types_cover_received_and_emitted(deploy, clock):
    """Token accepts Genesis, SignerSet, VaultView, MintOrder, ExchangeDebits and Decision; Mint (N15)
    and every type it neither receives nor emits is refused `state`."""
    t = tenv.setup(deploy, clock)
    s = t.signer
    mint = s.cert("Mint", [0, ALICE, 5_000_000, 0, b"\x11" * 32])
    assert t.refused(mint, "state") == "state: certificate type not accepted"
    status = s.cert("RelayerStatus", [1, 0, ALICE, 1, BOB, 0, 0])
    assert t.refused(status, "state") == "state: certificate type not accepted"
    debits = s.cert("ExchangeDebits", [0, 0, None], f"0:0:0:{cm.b58(ALICE)}:1.000000")
    assert t.c.relay(t.relayer, debits) == "applied"                        # Task 18: a void debit
    burn = s.cert("Burn", [0, 0, ALICE, "0x" + "11" * 20, 1, bytes(32), "0x" + "22" * 20])
    assert t.refused(burn, "state") == "state: type"                       # emitted, never received
    t.refused(t.decision(1, tenv.K_PARAM, "minDeposit", "5.000000"), "state")  # Mint's key (L4)
    t.refused(t.decision(2, tenv.K_CONFLICT, "", "0x" + "00" * 32), "state")  # not a Token kind


def test_methods_of_later_tasks_present(deploy, clock):
    """Every method exists: migrate answers `state` until a migration target (Task 18); pause and approveUnpause
    (Task 19, details in test_pause.py) answer `not relayer` to a caller outside the copy."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "10")
    assert t.c.fails(ALICE, "migrate", cm.D("5"), cm.S(cm.b58(BOB)), cm.S("0x" + "11" * 20), prefix="state") \
        == "state: migration"
    for m, args in (("pause", (cm.S("x"),)),
                    ("approveUnpause", (cm.L(1), cm.B(False)))):
        t.c.fails(ALICE, m, *args, prefix="not relayer")
