"""Mint's mints (plan Task 20; spec §5.5b, §5.4): `mint` applies a Mint certificate at T of Mint's copy once, inside the
window of the vault's next deposit id and mintedBelow; the order (net, fee, conversion) by the arithmetic of revision
8 §5.7.1 step 2 with the swap fee on the budget (R2); no conversion to a genesis address (N8); no fee and no conversion
while blocked, ids below the block limit; never refused by a table (N1); the last 256 records and 1,024 orders;
the `mints` and `mintOrders` channel ends."""
import json
import pathlib
from decimal import Decimal

import certs
import contract as cm
import menv
import tenv

ALICE = menv.TO
BOB = cm.key("m-bob")
CREDITS = pathlib.Path(__file__).resolve().parents[3]


def unchanged(m, f):
    before = [m.c.get(g) for g in ("getMintedBelow", "getChannels", "getVaultView", "getState")]
    f()
    assert [m.c.get(g) for g in ("getMintedBelow", "getChannels", "getVaultView", "getState")] == before


def test_mint_window(deploy, clock):
    """An id must be below the vault's next deposit id + 4,096 and below mintedBelow + 256 (`limit`)."""
    m = menv.setup(deploy, clock)
    unchanged(m, lambda: m.refused(m.cert(256, ALICE, 1_000_000), "limit"))      # 256 above mintedBelow
    assert m.mint(0, ALICE, 1_000_000) == "applied"
    assert m.c.get("getMintedBelow") == "1|1"
    unchanged(m, lambda: m.refused(m.cert(256, ALICE, 1_000_000), "limit"))      # still beyond mintedBelow + 256
    assert m.view(next_deposit=100, clock=clock) == "applied"
    assert m.mint(256, ALICE, 1_000_000) == "applied"                              # 255 above mintedBelow
    assert m.c.get("getMintedBelow") == "1|257"
    unchanged(m, lambda: m.refused(m.cert(257, ALICE, 1_000_000), "limit"))      # 256 above mintedBelow
    assert m.mint(255, ALICE, 1_000_000) == "applied"
    assert [m.c.get("getCertDone", cm.S("Mint"), cm.S(str(i))) for i in (0, 1, 255, 256, 257)] == [
        "applied", "none", "applied", "applied", "none"]


def test_mint_window_over_the_view(deploy, clock):
    """The bound over the vault view: 4,095 above its nextDepositId is taken, 4,096 is refused `limit` as before, by
    `mint` and by `mintMany`, with mintedBelow far enough that only this bound speaks; mintedBelow + 256 still refuses
    on its own."""
    m = menv.setup(deploy, clock)
    certs_ = [m.cert(i, ALICE, 1_000_000) for i in range(3_856)]                  # the view's nextDepositId stays 0
    for i in range(0, len(certs_), 16):
        entries = "\n".join(f"{c.fields}#{c.sigs}" for c in certs_[i:i + 16])
        assert m.c.ok(m.relayer, "mintMany", cm.S(entries)) == "\n".join(["applied"] * 16)
    assert m.c.get("getMintedBelow") == "3856|3856"
    far, last = m.cert(4_096, ALICE, 1_000_000), m.cert(4_095, ALICE, 1_000_000)
    near = m.cert(4_094, ALICE, 1_000_000)
    unchanged(m, lambda: m.refused(far, "limit: window"))                          # 240 above mintedBelow
    entries = "\n".join(f"{c.fields}#{c.sigs}" for c in (near, far))
    assert m.c.ok(m.relayer, "mintMany", cm.S(entries)) == "applied\nlimit"
    assert m.c.ok(m.relayer, "mint", *menv.mint_args(last)) == "applied"
    assert m.view(next_deposit=1, clock=clock) == "applied"
    assert m.c.ok(m.relayer, "mint", *menv.mint_args(far)) == "applied"            # it was the view
    assert m.view(next_deposit=100, clock=clock) == "applied"                      # the view takes ids below 4,196
    over = m.cert(3_856 + 256, ALICE, 1_000_000)
    unchanged(m, lambda: m.refused(over, "limit: window"))                         # mintedBelow + 256 on its own
    entries = f"{over.fields}#{over.sigs}"
    assert m.c.ok(m.relayer, "mintMany", cm.S(entries)) == "limit"


def test_mint_once_done(deploy, clock):
    """Each id once, in the same and in a later block, whatever the data signed (H1: T already attested one)."""
    m = menv.setup(deploy, clock)
    cert = m.cert(3, ALICE, 5_000_000)
    assert m.c.ok(m.relayer, "mint", *menv.mint_args(cert)) == "applied"
    unchanged(m, lambda: m.refused(cert, "done"))
    clock.advance(seconds=1)
    unchanged(m, lambda: m.refused(cert, "done"))
    unchanged(m, lambda: m.refused(m.cert(3, BOB, 9_000_000, tx=menv.tx_hash(99)), "done"))   # other data, same id
    assert m.c.get("getMint", cm.L(3)).split("|")[:2] == ["3", "1"]


def test_mint_needs_t_members_of_mint_copy(deploy, clock):
    """T = 2 of 3: one signature `signature`; a non-member's signature is ignored; after a SignerSet only the new set."""
    m = menv.setup(deploy, clock)
    cert = m.cert(0, ALICE, 5_000_000)
    unchanged(m, lambda: m.refused(m.signer.resign(cert, [0]), "signature"))
    stranger = certs.TestSigner(certs.make_keys(1, "m-stranger"), chain_id=137, bridge=menv.REG, vault=menv.VAULT)
    one = m.signer.resign(cert, [1]).sigs
    extra = stranger.resign(cert).sigs
    sigs = "".join(sorted([one, extra], key=lambda x: m.signer.recover(m.signer.digest_of(cert), x)))
    unchanged(m, lambda: m.refused(certs.Cert(cert.type, cert.fields, cert.payload, sigs), "signature"))
    assert m.c.ok(m.relayer, "mint", *menv.mint_args(m.signer.resign(cert, [1, 2]))) == "applied"
    nxt = menv.members(certs.make_keys(3, "m-member-next"))
    assert m.c.relay(m.relayer, m.signer.signer_set(1, nxt)) == "applied"
    unchanged(m, lambda: m.refused(m.cert(1, ALICE, 1_000_000), "signature"))        # the old members no longer count
    m.signer = certs.TestSigner(certs.make_keys(3, "m-member-next"), chain_id=137, bridge=menv.REG, vault=menv.VAULT)
    assert m.mint(1, ALICE, 1_000_000) == "applied"


def test_order_arithmetic_matches_certs(deploy, clock):
    """net + fee + conversion = amount, equal to the reference of certs.mint_order for each amount: the swap fee on
    the budget (R2), the budget raised to conversionMin from n = 10, capped at conversionMax, a deposit below the fee."""
    m = menv.setup(deploy, clock)
    amounts = [3_000_000, 5_000_000, 20_050_000, 100_000_000, 999_999_000, 1_000_000_000, 40_000, 1, 1_000_000_000_000]
    assert m.view(next_deposit=len(amounts), clock=clock) == "applied"
    for did, a in enumerate(amounts):
        assert m.mint(did, ALICE, a, price=70_000) == "applied"
        net, fee, conv = certs.mint_order(a)
        assert net + fee + conv == a
        assert m.order(did) == (ALICE, net, fee, conv, 70_000), a
    assert m.order(2)[1:4] == (18_949_750, 101_250, 999_000)                     # the minimum of 1 at n ≥ 10


def test_conversion_skipped_to_each_genesis_address(deploy, clock):
    """N8: to one of the ten genesis addresses there is no conversion (no swap fee either); the fee is the bridge fee."""
    m = menv.setup(deploy, clock)
    assert len(menv.GENESIS_ADDRESSES) == 10
    assert m.view(next_deposit=20, clock=clock) == "applied"
    for did, to in enumerate(menv.GENESIS_ADDRESSES):
        assert m.mint(did, to, 100_000_000) == "applied"
        assert m.order(did) == (to, 99_500_000, 500_000, 0, 0)
        assert certs.mint_order(100_000_000, to_is_genesis=True) == (99_500_000, 500_000, 0)
    last = len(menv.GENESIS_ADDRESSES)
    assert m.mint(last, ALICE, 100_000_000) == "applied"
    assert m.order(last)[1:4] == certs.mint_order(100_000_000)


def test_blocked_ids_below_limit_no_fee_no_conversion(deploy, clock):
    """While blocked: no fee, no conversion; the first withdrawOnly view sets blockDepositLimit = blockedDepositId and
    only ids below it mint (`blocked`); a later view does not move it; not blocked, a view sets nothing."""
    m = menv.setup(deploy, clock)
    assert m.decide(1, menv.K_BLOCK, executed_at=clock.now) == "applied"
    assert m.c.get("getState").split("|")[1:3] == ["1", str(clock.now)]
    assert m.mint(0, ALICE, 100_000_000, price=5) == "applied"                    # blocked, no limit yet: any id of the window
    assert m.order(0) == (ALICE, 100_000_000, 0, 0, 5) == (ALICE, *certs.mint_order(100_000_000, blocked=True), 5)
    assert m.view(withdraw_only=False, blocked_id=9, clock=clock) == "applied"   # not withdrawOnly: no limit
    assert m.c.get("getState").split("|")[4] == "-1"
    clock.advance(hours=1)
    assert m.view(withdraw_only=True, blocked_id=5, next_deposit=20, clock=clock) == "applied"
    assert m.c.get("getState").split("|")[4] == "5"
    clock.advance(hours=1)
    assert m.view(withdraw_only=True, blocked_id=8, next_deposit=20, clock=clock) == "applied"
    assert m.c.get("getState").split("|")[4] == "5"                               # the first one stays
    assert m.mint(4, ALICE, 100_000_000) == "applied"
    assert m.order(4)[1:4] == (100_000_000, 0, 0)
    unchanged(m, lambda: m.refused(m.cert(5, ALICE, 1_000_000), "blocked"))
    unchanged(m, lambda: m.refused(m.cert(7, ALICE, 1_000_000), "blocked"))
    free = menv.setup(deploy, clock)
    clock.advance(hours=1)
    assert free.view(withdraw_only=True, blocked_id=5, next_deposit=20, clock=clock) == "applied"
    assert free.c.get("getState").split("|")[4] == "-1"
    assert free.mint(7, ALICE, 100_000_000) == "applied"
    assert free.order(7)[1:4] == certs.mint_order(100_000_000)                 # not blocked: fee and conversion


def test_mint_never_refused_by_a_table(deploy, clock):
    """N1: the 257th mint evicts the oldest record, yet every mint applies; an evicted record still reads as minted."""
    m = menv.setup(deploy, clock)
    n = 260
    assert m.view(next_deposit=n, clock=clock) == "applied"
    for did in range(n):
        assert m.mint(did, ALICE if did % 2 else BOB, 2_000_000 + did) == "applied"
    assert m.c.get("getMintedBelow") == f"{n}|{n}"
    assert m.c.get("getMint", cm.L(3)) == "3|2|||0||0"                           # evicted: minted, no record
    assert m.c.get("getMint", cm.L(4)).split("|")[1] == "1"
    rec = m.c.get("getMint", cm.L(n - 1)).split("|")
    assert rec[:2] == [str(n - 1), "1"] and rec[3:] == ["7", str(clock.now), "", "0"]   # the mask of all three signers
    assert m.c.get("getMint", cm.L(n)) == f"{n}|0|||0||0"
    assert m.c.get("getMint", cm.L(4)).split("|")[2] == "0x" + certs.struct_hash(
        "Mint", [menv.REG, 4, BOB, 2_000_004, 0, menv.tx_hash(4)]).hex()


def test_orders_kept_1024(deploy, clock):
    """Mint keeps the last 1,024 orders (and 256 records): older ones read as ""."""
    m = menv.setup(deploy, clock)
    n = 1100
    assert m.view(next_deposit=n, clock=clock) == "applied"
    for did in range(n):
        assert m.mint(did, ALICE, 1_000_000 + did) == "applied"
    assert m.order(n - 1024 - 1) is None and m.order(n - 1024) is not None
    assert m.c.get("getOrder", cm.L(0)) == "" and m.c.get("getOrder", cm.L(75)) == ""
    assert sum(m.order(76)[1:4]) == 1_000_076
    lines = m.c.get("getOrdersFrom", cm.L(70), cm.I(10)).split("\n")
    assert [int(x.split("|")[0]) for x in lines] == list(range(76, 80))
    assert m.c.get("getMint", cm.L(n - 256 - 1)).split("|")[1] == "2" and m.c.get("getMint", cm.L(n - 256)).split("|")[1] == "1"


def test_order_getter_matches_mint_order_cert(deploy, clock):
    """getOrder(id) is the MintOrder relay fields as a relayer signs them; the cert built from it is accepted by Token,
    which credits the net, the fee to the fund and the conversion to EXCHANGE as a kind-1 credit; the `mintOrders`
    source end counts hashStruct(MintOrder)."""
    m = menv.setup(deploy, clock)
    t = tenv.setup(deploy, clock)                              # the same set 0 and bridge: the same signer
    assert m.mint(0, ALICE, 100_000_000, price=70_000) == "applied"
    text = m.c.get("getOrder", cm.L(0))
    values = certs.parse_fields("MintOrder", text)
    assert text == certs.fields_text("MintOrder", values)
    net, fee, conv = certs.mint_order(100_000_000)
    assert values == [0, ALICE, net, fee, conv, 70_000]
    assert m.c.get("getOrdersFrom", cm.L(0), cm.I(5)) == text
    assert t.c.relay(t.relayer, t.signer.cert("MintOrder", values)) == "applied"
    assert t.balance(ALICE) == Decimal(net) / 10 ** 6
    assert t.accounts()["fund"] == Decimal(fee) / 10 ** 6 and t.accounts()["exchange"] == Decimal(conv) / 10 ** 6
    assert t.c.get("getCredit", cm.L(0)).startswith(f"0|1|0x{ALICE.hex()}|{conv}|70000|")
    leaf = certs.struct_hash("MintOrder", [menv.REG] + values)
    assert m.c.channels()["mintOrders:source"] == (1, "0x" + certs.acc("mintOrders", [("0", leaf)])[1].hex())
    assert t.c.channels()["mintOrders:target"] == m.c.channels()["mintOrders:source"]       # the two ends agree


def test_mints_channel_order_independent(deploy, clock):
    """Decision 18 on the `mints` target end: deposits 2, 0, 1 give the same (count, acc) as certs.acc of 0, 1, 2."""
    m = menv.setup(deploy, clock)
    deposits = {i: (i, ALICE, 1_000_000 * (i + 1), 0, menv.tx_hash(i)) for i in (2, 0, 1)}
    for did in (2, 0):
        assert m.mint(did, ALICE, deposits[did][2]) == "applied"
    records = [(str(i), certs.struct_hash("Mint", [menv.REG] + list(deposits[i]))) for i in (0, 1, 2)]

    def resend(keys):
        for k in keys:
            assert m.mint(int(k), ALICE, deposits[int(k)][2]) == "applied"
    certs.check_channel(m.c, "mints", "target", records, resend=resend)
    assert m.c.channels()["mints:target"][0] == 3


def test_mint_orders_channel_source_acc(deploy, clock):
    """The `mintOrders` source end counts the orders as created, in any order, with hashStruct(MintOrder)."""
    m = menv.setup(deploy, clock)
    for did in (1, 0, 2):
        assert m.mint(did, ALICE if did else BOB, 10_000_000 * (did + 1)) == "applied"
    records = []
    for did in (0, 1, 2):
        values = certs.parse_fields("MintOrder", m.c.get("getOrder", cm.L(did)))
        records.append((str(did), certs.struct_hash("MintOrder", [menv.REG] + values)))
    assert m.c.channels()["mintOrders:source"] == (3, "0x" + certs.acc("mintOrders", records)[1].hex())


def test_snapshot_and_getters(deploy, clock):
    """The first call of the hour takes the snapshot: mintedBelow, nextOrderId, mismatch, copy nonce, then the
    six channel ends (count, acc); the parameters at the genesis; payable throws `state`."""
    m = menv.setup(deploy, clock)
    assert m.mint(0, ALICE, 1_000_000) == "applied"
    clock.advance(hours=1)
    assert m.mint(1, ALICE, 1_000_000) == "applied"
    snap = m.c.get("getSnapshot").split("\n")
    assert len(snap) == 2 and snap[0].split("|")[1:5] == ["0", "0", "0", "-1"]
    assert len(snap[1].split("|")) == 1 + 4 + 12 and snap[1].split("|")[1:5] == ["1", "1", "0", "0"]
    assert m.c.get("getParams") == "0.050000|5.000000|0.020000|1.000000|20.000000|0.001000|0.005000"
    assert [k.split("|")[0] for k in m.c.get("getChannels").split("\n")] == [
        "mints", "mintOrders", "sets", "flags.mint", "participation.mint", "decisions.mint"]
    m.c.fails(m.relayer, "payable", cm.D("1"), cm.v_bytes(b""), prefix="state")


def test_amount_checks(deploy, clock):
    """A deposit above MAX_DEPOSIT 1,000,000 is `cap`; zero, negative or more than 6 decimals `amount`; a bad hash
    `mismatch`; a bad `to` `address`; nothing changes."""
    m = menv.setup(deploy, clock)
    c = m.cert(0, ALICE, 1_000_000)
    args = list(menv.mint_args(c))
    def call(i, v, prefix):
        a = list(args)
        a[i] = v
        unchanged(m, lambda: m.c.fails(m.relayer, "mint", *a, prefix=prefix))
    call(2, cm.D("1000000.000001"), "cap")
    call(2, cm.D("0"), "amount")
    call(2, cm.D("-1"), "amount")
    call(2, cm.D("1.0000001"), "amount")
    call(3, cm.D("-1"), "amount")
    call(4, cm.S("0x" + "AB" * 32), "mismatch")
    call(4, cm.S("0x12"), "mismatch")
    call(1, cm.S("nope"), "address")
    assert m.c.get("getMintedBelow") == "0|0"


def test_types_cover_received_and_emitted():
    """The manifest lists exactly what Mint receives (VaultView, Mint, Decision) and emits (MintOrder, RelayerFlag,
    Participation), plus SignerSet and Genesis; the gen file carries those type strings and nulls the others."""
    manifest = json.loads((CREDITS / "manifest.json").read_text())["contracts"]["CsUsdcMint"]
    assert sorted(manifest["types"]) == ["Decision", "Mint", "MintOrder", "Participation", "RelayerFlag", "VaultView"]
    assert "Json" in manifest["forbid"] and manifest["wave"] == 2 and "bounds" not in manifest
    gen = (CREDITS / "gen" / "CsUsdcMint.java").read_text()
    for name in ("Burn", "ExchangeCredit", "ExchangeDebits", "Slashed", "RelayerStatus", "Payout", "BandDay"):
        assert f"null, // type:{name}\n" in gen
    for name in ("SignerSet", "Genesis", "VaultView", "Mint", "MintOrder", "Decision", "RelayerFlag", "Participation"):
        assert f"\"{name}(" in gen and f"null, // type:{name}\n" not in gen
