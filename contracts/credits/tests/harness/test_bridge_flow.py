"""§16.1 with three founders: the first deposits and withdrawals end to end (no asks in the book, so
the conversion buys nothing and a deposit mints amount − bridge fee; with asks: test_band_conversion.py).
The contract is in Normal (normal(3)), the link set a conservative price of 0.02, and the vault view
says userUsdc = 600, nextDepositId = 2."""
from decimal import Decimal

import pytest

import bridge as bm
import eip712
from bridge import D, L, S, attest, attest_vault, b58, key, normal

TX0 = "0x" + "a0" * 32
TX1 = "0x" + "a1" * 32
BOB_EVM = "0x" + "b0" * 20


@pytest.fixture
def bridge(ex, bytecode, recorder, clock, executor):
    b = bm.deploy(ex, recorder, bytecode, executor=executor)
    b.rels = normal(b, clock, 3)
    attest_vault(b, b.rels, user_usdc="600", next_deposit=2)
    return b


@pytest.fixture
def rels(bridge):
    return bridge.rels


@pytest.fixture
def erin():
    return key("erin")


def approve(bridge, rel, dep_id, to, amount, tx, version="v1"):
    return bridge.ok(rel.node, "approveMint", L(dep_id), S(b58(to)), D(amount), D("0"), S(tx), S(version))


def mint(bridge, rels, dep_id, to, amount, tx):
    assert approve(bridge, rels[0], dep_id, to, amount, tx) == "pending 1"
    assert approve(bridge, rels[1], dep_id, to, amount, tx) == "minted"


def test_deposit_minted_at_two_of_three(bridge, clock, rels, alice):
    assert bridge.getj("getVaultView")["nextDepositId"] == 2
    assert approve(bridge, rels[0], 0, alice, "100", TX0) == "pending 1"
    assert Decimal(bridge.get("balanceOf", S(b58(alice)))) == 0
    assert approve(bridge, rels[1], 0, alice, "100", TX0) == "minted"
    assert approve(bridge, rels[2], 0, alice, "100", TX0) == "done"
    assert Decimal(bridge.get("balanceOf", S(b58(alice)))) == Decimal("99.95")
    assert bridge.getj("getMint", L(0))["status"] == "minted"
    assert int(bridge.get("getMintedBelow")) == 1
    a = bridge.accounts()
    assert a["supply"] == "100.000000" and a["fund"] == "0.050000"


def test_approve_mint_id_beyond_window_refused(bridge, rels, alice):
    """ids < min(attested nextDepositId (2) + MINT_AHEAD (256), mintedBelow (0) + MINT_WINDOW (256, D24))."""
    bridge.fails(rels[0].node, "approveMint", L(2 + 256), S(b58(alice)), D("100"), D("0"), S(TX0), S("v1"),
                 prefix="limit")
    bridge.fails(rels[0].node, "approveMint", L(256), S(b58(alice)), D("100"), D("0"), S(TX0), S("v1"),
                 prefix="limit")
    assert approve(bridge, rels[0], 255, alice, "100", TX0) == "pending 1"


def test_burn_records_withdrawal_0(bridge, rels, bob):
    """§16.1 step 8 and requirement e: the outer burnForEvm end to end."""
    mint(bridge, rels, 1, bob, "500", TX1)
    before = bridge.accounts()
    bal = Decimal(bridge.get("balanceOf", S(b58(bob))))
    next_id = int(bridge.get("getNextWithdrawalId"))
    assert next_id == 0
    wid = int(bridge.ok(bob, "burnForEvm", D("200"), S(BOB_EVM)))
    assert wid == next_id
    assert int(bridge.get("getNextWithdrawalId")) == next_id + 1
    after = bridge.accounts()                                          # I5 checked inside
    assert Decimal(bridge.get("balanceOf", S(b58(bob)))) == bal - Decimal("200")
    assert Decimal(after["supply"]) == Decimal(before["supply"]) - Decimal("199.95")
    assert Decimal(after["fund"]) == Decimal(before["fund"]) + Decimal("0.05")
    w = bridge.getj("getWithdrawal", L(wid))
    assert w["id"] == 0 and w["kind"] == 0 and w["from"] == b58(bob) and w["to"] == BOB_EVM
    assert w["amount"] == "199.950000" and w["creditsTo"] == "" and w["fallback"] == ""
    ref = "0x" + eip712.claim_struct(0, 0, BOB_EVM, 199_950_000, bytes(32), "0x" + "00" * 20).hex()
    assert w["hash"] == ref
    assert w["hash"] == bridge.get("claimHash", L(wid), bm.I(0), S(BOB_EVM), D("199.95"), S(""), S(""))


def test_burn_address_edges(bridge, rels, bob):
    mint(bridge, rels, 1, bob, "500", TX1)
    for addr in ("0x" + "B0" * 20, "0x" + "00" * 20, bm.DEFAULT_VAULT, "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359",
                 "0x" + "b" * 41, "0x" + "b" * 39, BOB_EVM[2:]):
        bridge.fails(bob, "burnForEvm", D("10"), S(addr), prefix="address")


def test_burn_above_daily_cap_refused(bridge, rels, erin):
    """§16.2B: a withdrawal whose net is above the daily cap (2,000) is refused; split it."""
    mint(bridge, rels, 0, erin, "6300", TX0)
    assert int(bridge.ok(erin, "burnForEvm", D("1200"), S(BOB_EVM))) == 0
    bridge.fails(erin, "burnForEvm", D("5000"), S(BOB_EVM), prefix="cap")
    bridge.fails(erin, "burnForEvm", D("2000.050001"), S(BOB_EVM), prefix="cap")
    assert int(bridge.ok(erin, "burnForEvm", D("2000.05"), S(BOB_EVM))) == 1


def test_burn_below_min_withdrawal_refused(bridge, rels, bob):
    mint(bridge, rels, 1, bob, "500", TX1)
    bridge.fails(bob, "burnForEvm", D("4.99"), S(BOB_EVM), prefix="amount")
    assert int(bridge.ok(bob, "burnForEvm", D("5"), S(BOB_EVM))) == 0


def test_unadmitted_version_refused(bridge, rels, alice):
    bridge.fails(rels[0].node, "approveMint", L(0), S(b58(alice)), D("100"), D("0"), S(TX0), S("v2"),
                 prefix="version")
    hour = int(bridge.get("getTime")) // bm.HOUR_MS
    bridge.fails(rels[0].node, "attest", L(hour), S("vault"), S(bm.vault_payload(user_usdc="600", next_deposit=2)),
                 S("v2"), prefix="version")
    assert approve(bridge, rels[0], 0, alice, "100", TX0, version="v1") == "pending 1"


def test_invariants_after_flow(bridge, rels, alice, bob):
    mint(bridge, rels, 0, alice, "100", TX0)
    mint(bridge, rels, 1, bob, "500", TX1)
    bridge.ok(bob, "burnForEvm", D("200"), S(BOB_EVM))
    a = bridge.accounts()                                            # Σbalances + bidEscrow + fund == supply
    assert a["supply"] == "400.050000"                               # = USDC of users left in the vault
    assert a["fund"] == "0.150000"
    assert Decimal(a["balances"]) == Decimal("99.95") + Decimal("299.95")


def test_holder_policy(bridge, rels, alice, bob, erin):
    """D24: a new holder needs 1 csUSDC; a balance left below 0.01 goes to the dust (I5 exact)."""
    mint(bridge, rels, 0, alice, "10.05", TX0)                       # 10 net
    bridge.fails(alice, "transfer", S(b58(bob)), D("0.999999"), prefix="amount")
    bridge.ok(alice, "approve", S(b58(erin)), D("10"))
    assert Decimal(bridge.get("allowance", S(b58(alice)), S(b58(erin)))) == Decimal("10")
    bridge.fails(erin, "transferFrom", S(b58(alice)), S(b58(bob)), D("0.5"), prefix="amount")
    bridge.ok(alice, "transfer", S(b58(bob)), D("1"))
    bridge.ok(alice, "transfer", S(b58(bob)), D("0.25"))              # an existing holder takes any amount
    assert Decimal(bridge.get("balanceOf", S(b58(bob)))) == Decimal("1.25")
    bridge.fails(erin, "transferFrom", S(b58(alice)), S(b58(bob)), D("8.745"), prefix="amount")  # never sweeps
    bridge.ok(alice, "transfer", S(b58(bob)), D("8.745"))             # alice keeps 0.005: swept
    assert Decimal(bridge.get("balanceOf", S(b58(alice)))) == 0
    assert Decimal(bridge.get("allowance", S(b58(alice)), S(b58(erin)))) == 0   # gone with the balance
    a = bridge.accounts()                                             # I5 with usdcDust, checked inside
    assert a["usdcDust"] == "0.005000" and a["supply"] == "10.050000"
    assert Decimal(a["balances"]) == Decimal("9.995")


def test_signer_set_hash_matches(bridge, rels):
    rs = sorted(rels, key=lambda r: r.evm_signer.address.lower())
    ref = "0x" + eip712.signer_set_struct(0, [r.evm_signer.address.lower() for r in rs], [r.node for r in rs],
                                          [r.evm_wallet.address.lower() for r in rs], [], False).hex()
    s0 = bridge.getj("getSignerSet", L(0))
    assert s0["hash"] == ref
    assert bridge.getj("getLink")["initialSetHash"] == ref
    assert bm.link_payload(bridge).split("|")[2] == ref


def test_vault_view_period_current_or_previous_hour(bridge, clock, rels):
    """Requirement b: a vault view is attested for the current or the previous hour only, so one
    slot cannot push a pending honest hour out with a far-future one."""
    hour = clock.now // bm.HOUR_MS
    payload = bm.vault_payload(user_usdc="650", next_deposit=3)
    bridge.fails(rels[2].node, "attest", L(hour + 1), S("vault"), S(payload), S("v1"), prefix="time")
    bridge.fails(rels[2].node, "attest", L(hour + 1000), S("vault"), S(payload), S("v1"), prefix="time")
    bridge.fails(rels[2].node, "attest", L(hour - 2), S("vault"), S(payload), S("v1"), prefix="time")
    clock.advance(hours=1)
    assert attest(bridge, rels[0], hour + 1, "vault", payload) == "pending 1"
    assert attest(bridge, rels[1], hour + 1, "vault", payload) == "accepted"
    vv = bridge.getj("getVaultView")
    assert vv["nextDepositId"] == 3 and vv["userUsdc"] == "650.000000" and vv["period"] == hour + 1
    # a late submission joins the accepted view (an older view accepted later is ignored: LifeTest)
    assert attest(bridge, rels[2], hour + 1, "vault", payload) == "accepted"
    bridge.fails(rels[2].node, "attest", L(hour - 1), S("vault"), S(payload), S("v1"), prefix="time")
