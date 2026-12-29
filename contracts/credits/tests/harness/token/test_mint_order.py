"""Token's MintOrder (plan Task 15; spec §5.5.3, §5.4, Decision 24): T of Token's copy, the window of 256 over
depositId (`limit` beyond it, never `done`, review H-3), the hard caps, the split into net, fee and a kind-1 credit,
the block (review C-2), N1, and the `mintOrders` target end."""
from decimal import Decimal

import certs
import contract as cm
import tenv

ALICE = cm.key("t-alice")
BOB = cm.key("t-bob")


def accounts_unchanged(t, f):
    before = (t.c.get("getAccounts"), t.c.get("getOrdersApplied"), t.c.get("getChannels"))
    f()
    assert (t.c.get("getAccounts"), t.c.get("getOrdersApplied"), t.c.get("getChannels")) == before


def test_mint_order_t_members_of_token_copy(deploy, clock):
    """T = 2 of 3: one signature `signature`; a non-member's signature is ignored; T members apply it."""
    t = tenv.setup(deploy, clock)
    cert = t.order_cert(0, ALICE, 5_000_000)
    accounts_unchanged(t, lambda: t.refused(t.signer.resign(cert, [0]), "signature"))
    stranger = certs.TestSigner(certs.make_keys(1, "t-stranger"), chain_id=137, bridge=tenv.REG, vault=tenv.VAULT)
    one = t.signer.resign(cert, [1]).sigs
    extra = stranger.resign(cert).sigs
    sigs = "".join(sorted([one, extra], key=lambda x: t.signer.recover(t.signer.digest_of(cert), x)))
    t.refused(certs.Cert(cert.type, cert.fields, cert.payload, sigs), "signature")
    assert t.c.relay(t.relayer, t.signer.resign(cert, [1, 2])) == "applied"
    assert t.balance(ALICE) == 5
    # after SignerSet 1 only the new set counts
    nxt = tenv.members(certs.make_keys(3, "t-member-next"))
    assert t.c.relay(t.relayer, t.signer.signer_set(1, nxt)) == "applied"
    t.refused(t.order_cert(1, ALICE, 1_000_000), "signature")
    t.signer = certs.TestSigner(certs.make_keys(3, "t-member-next"), chain_id=137, bridge=tenv.REG, vault=tenv.VAULT)
    assert t.order(1, ALICE, 1_000_000) == "applied"


def test_mint_order_credits_net_fee_conversion(deploy, clock):
    """Net to `to`, fee to buybackFund, conversion to EXCHANGE as a kind-1 credit (to, conversion, maxCsPrice)."""
    t = tenv.setup(deploy, clock)
    assert t.order(0, ALICE, 97_750_000, 251_000, 1_999_000, 70_000) == "applied"
    assert t.balance(ALICE) == Decimal("97.75")
    a = t.accounts()
    assert a == {"supply": Decimal("100"), "exchange": Decimal("1.999"), "dust": 0, "fund": Decimal("0.251"),
                 "residuals": Decimal("1.999"), "parked": 0}
    assert t.c.get("getCredit", cm.L(0)) == f"0|1|0x{ALICE.hex()}|1999000|70000|{clock.now}|1999000"
    assert t.c.get("getCredit", cm.L(1)) == ""
    assert t.c.get("getOrdersApplied") == "1|1"
    assert Decimal(str(t.c.get("totalSupply"))) == 100
    # an order without conversion opens no credit
    assert t.order(1, BOB, 2_000_000, 50_000) == "applied"
    assert t.c.get("getCredit", cm.L(1)) == ""
    assert t.accounts()["fund"] == Decimal("0.301")
    # the credits source end: hashStruct(ExchangeCredit) of the record as created
    leaf = certs.struct_hash("ExchangeCredit", [tenv.REG, 0, 1, ALICE, 1_999_000, 70_000])
    assert t.c.channels()["credits:source"] == (1, "0x" + certs.acc("credits", [("0", leaf)])[1].hex())


def test_exchange_never_swept_to_dust(deploy, clock):
    """Review M-5: a conversion of a few thousandths stays in EXCHANGE, never in usdcDust."""
    t = tenv.setup(deploy, clock)
    assert t.order(0, ALICE, 3_000_000, 0, 5_000) == "applied"
    a = t.accounts()
    assert a["exchange"] == Decimal("0.005") and a["dust"] == 0 and a["residuals"] == Decimal("0.005")
    assert t.balance(tenv.EXCHANGE) == 0                     # not an owner argument


def test_mint_order_hard_caps(deploy, clock):
    """MAX_DEPOSIT, fee ≤ 2 csUSDC + 1 % of the order, CONVERSION_MAX_HARD 100 `cap`; to = EXCHANGE (the zero key) `address`;
    nothing changes; the exact caps apply."""
    t = tenv.setup(deploy, clock)
    for args in ((1_000_000_000_001, 0, 0), (999_898_000_001, 2_000_000, 100_000_000), (96_999_999, 3_000_001, 0),
                 (0, 2_020_203, 0), (1, 0, 100_000_001), (0, 0, 0)):
        accounts_unchanged(t, lambda: t.refused(t.order_cert(0, ALICE, *args), "cap"))
    accounts_unchanged(t, lambda: t.refused(t.order_cert(0, bytes(32), 1_000_000), "address"))
    assert t.c.get("getCertDone", cm.S("MintOrder"), cm.S("0")) == "none"
    assert t.order(0, ALICE, 999_898_000_000, 2_000_000, 100_000_000) == "applied"
    assert t.accounts()["supply"] == Decimal("1000000")


def test_mint_order_fee_bound_exact(deploy, clock):
    """fee = 2 csUSDC + floor(1 % of net + fee + conversion) is applied; one unit more is refused and not recorded."""
    t = tenv.setup(deploy, clock)
    accounts_unchanged(t, lambda: t.refused(t.order_cert(0, ALICE, 96_999_999, 3_000_001), "cap"))
    assert t.order(0, ALICE, 97_000_000, 3_000_000) == "applied"
    a = t.accounts()
    assert a["supply"] == 100 and a["fund"] == 3 and t.balance(ALICE) == 97


def test_mint_order_waiting_across_a_cut_and_a_raise(deploy, clock):
    """An order computed before the parameters changed is applied with its own fee: the bound does not depend on them."""
    t = tenv.setup(deploy, clock)
    assert t.decide(1, tenv.K_PARAM, "bridgeFeeRate", "0") == "applied"
    assert t.order(0, ALICE, 99_000_000, 1_000_000) == "applied"            # made at 1 %
    assert t.decide(2, tenv.K_PARAM, "bridgeFeeRate", "0.01", seq=2).startswith("pending ")
    assert t.order(1, BOB, 99_950_000, 50_000) == "applied"                  # made at the minimum
    a = t.accounts()
    assert a["supply"] == 200 and a["fund"] == Decimal("1.05")


def test_mint_order_pending_at_block_credited_in_full(deploy, clock):
    """Review C-2: `block` reaches Token first; an order with fee and conversion is credited in full to `to`."""
    t = tenv.setup(deploy, clock)
    assert t.decide(1, tenv.K_BLOCK, executed_at=clock.now) == "applied"
    assert t.c.get("getState").split("|")[1:3] == ["1", str(clock.now)]
    assert t.order(0, ALICE, 97_750_000, 251_000, 1_999_000, 70_000) == "applied"
    assert t.balance(ALICE) == 100
    a = t.accounts()
    assert a["fund"] == 0 and a["exchange"] == 0 and a["residuals"] == 0 and a["supply"] == 100
    assert t.c.get("getCredit", cm.L(0)) == ""
    assert t.c.channels()["credits:source"][0] == 0
    # transfers stay open while blocked; toExchange answers `blocked`
    t.transfer(ALICE, BOB, "1")
    t.c.fails(ALICE, "toExchange", cm.D("1"), cm.D("0"), prefix="blocked")


def test_mint_order_beyond_window_limit_not_done(deploy, clock):
    """Review H-3: an order at mintedBelow + 256 is refused `limit`, not recorded, getCertDone `none`; it applies
    once the window has moved."""
    t = tenv.setup(deploy, clock)
    accounts_unchanged(t, lambda: t.refused(t.order_cert(256, ALICE, 1_000_000), "limit"))
    assert t.c.get("getCertDone", cm.S("MintOrder"), cm.S("256")) == "none"
    assert t.order(0, ALICE, 1_000_000) == "applied"
    assert t.c.get("getOrdersApplied") == "1|1"
    assert t.order(256, ALICE, 1_000_000) == "applied"
    assert t.c.get("getCertDone", cm.S("MintOrder"), cm.S("256")) == "applied"
    assert t.c.get("getOrdersApplied") == "1|257"
    t.refused(t.order_cert(257, ALICE, 1_000_000), "limit")


def test_mint_order_once_any_order_window_256(deploy, clock):
    """No strict order: ids applied out of order, each once (`done` in the same and a later block); the watermark
    follows the lowest gap."""
    t = tenv.setup(deploy, clock)
    for did in (3, 1, 255, 0):
        assert t.order(did, ALICE, 1_000_000) == "applied"
    assert t.c.get("getOrdersApplied") == "2|256"
    t.refused(t.order_cert(3, ALICE, 1_000_000), "done")
    clock.advance(seconds=1)
    t.refused(t.order_cert(0, ALICE, 1_000_000), "done")
    t.refused(t.order_cert(1, BOB, 2_000_000), "done")       # another order with an applied id: done
    assert t.order(2, ALICE, 1_000_000) == "applied"
    assert t.c.get("getOrdersApplied") == "4|256"
    assert t.balance(ALICE) == 5
    assert [t.c.get("getCertDone", cm.S("MintOrder"), cm.S(str(i))) for i in (0, 4, 255, 259)] == [
        "applied", "none", "applied", "none"]


def test_mint_order_never_refused_by_holder_table(deploy, clock):
    """N1: with the holder table full (HOLDER_CAP 3 in this variant) a mint order still creates its holder, even below
    1 csUSDC; a transfer to a new holder is refused `limit`; EXCHANGE's entry is not counted (Task 16 ruling)."""
    t = tenv.setup(deploy, clock, HOLDER_CAP="3")
    for i in range(3):
        t.fund(cm.key(f"t-holder-{i}"), "2")
    assert t.c.get("getBounds").startswith("3/3|")
    t.fund(ALICE, "0.5")
    assert t.balance(ALICE) == Decimal("0.5")
    assert t.c.get("getBounds").startswith("4/3|")
    t.c.fails(cm.key("t-holder-0"), "transfer", cm.S(cm.b58(BOB)), cm.D("1"), prefix="limit")
    assert t.order(t.next_id, BOB, 3_000_000, 0, 1_000_000) == "applied"   # its conversion: EXCHANGE, beyond the cap
    assert t.balance(BOB) == 3 and t.accounts()["exchange"] == 1
    assert t.c.get("getBounds").startswith("5/3|")         # EXCHANGE is a system account, not a holder (Task 16)


def test_mint_orders_channel_target_order_independent(deploy, clock):
    """Decision 18 (a)-(b) on the `mintOrders` target end: equal in any order; a withheld order is a counter gap
    repaired by its re-send."""
    t = tenv.setup(deploy, clock)
    orders = [(2, ALICE, 1_000_000, 0, 0, 0), (0, BOB, 2_000_000, 10_000, 0, 0), (1, ALICE, 3_000_000, 0, 20_000, 9)]
    certs_by_id = {o[0]: t.order_cert(*o) for o in orders}
    for did in (2, 0):
        assert t.c.relay(t.relayer, certs_by_id[did]) == "applied"
    records = [(str(o[0]), certs.struct_hash("MintOrder", [tenv.REG] + list(o))) for o in orders]

    def resend(keys):
        for k in keys:
            assert t.c.relay(t.relayer, certs_by_id[int(k)]) == "applied"
    certs.check_channel(t.c, "mintOrders", "target", records, resend=resend)
    assert t.c.get("getOrdersApplied") == "3|3"
