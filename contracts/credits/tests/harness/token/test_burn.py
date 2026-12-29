"""Token's burn requests (plan Task 16; spec §5.5.4, §5.5.1 `burns`, §5.5.2 C1 and N2, §7.11): revision 8's checks of
burnForEvm, the fee to buybackFund (none while blocked), the net burnt, request w of kind 0 recorded with its Burn
fields, the last 512 kept in full and no roots (revision 9.6), no throttle, and the `burns` source end whose
recordHash is hashStruct(Burn) of the record as created."""
from decimal import Decimal

import certs
import contract as cm
import tenv

ALICE = cm.key("t-alice")
BOB = cm.key("t-bob")
EVM = "0x" + "11" * 20
USDC = "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359"   # USDC_TOKEN of the harness network (polygon)
ZERO20 = "0x" + "00" * 20


def burn(t, who, amount, to=EVM):
    return t.c.ok(who, "burnForEvm", cm.D(amount), cm.S(to))


def refused(t, who, amount, to, prefix):
    return t.c.fails(who, "burnForEvm", cm.D(amount), cm.S(to), prefix=prefix)


def burn_values(w, frm, net, to=EVM, kind=0, credits_to=bytes(32), fallback=ZERO20):
    """The Burn fields after bridge, as the relayers sign them."""
    return [w, kind, frm, to, net, credits_to, fallback]


def leaf(values):
    return certs.struct_hash("Burn", [tenv.REG] + values)


def test_burn_rules(deploy, clock):
    """amount ≥ minWithdrawal (`amount`), net ≤ dailyCap (`cap`), evmAddress (`address`), a balance (`amount`); the fee
    to buybackFund, the net burnt; request w returned, ids from 0; no fee while blocked."""
    t = tenv.setup(deploy, clock)
    t.c.fails(ALICE, "burnForEvm", cm.D("5"), cm.S(EVM), prefix="amount")      # no balance
    t.fund(ALICE, "5000")
    refused(t, ALICE, "4.999999", EVM, "amount")                               # below minWithdrawal 5
    refused(t, ALICE, "0", EVM, "amount")
    refused(t, ALICE, "5.0000001", EVM, "amount")                              # 7 decimals
    refused(t, ALICE, "4020.100503", EVM, "cap")                               # net above dailyCap 4,000
    for bad in ("0x" + "11" * 19, "0x" + "AB" * 20, "11" * 21, ZERO20, tenv.VAULT, USDC, ""):
        refused(t, ALICE, "5", bad, "address")
    refused(t, BOB, "5", EVM, "amount")                                        # BOB has nothing
    refused(t, ALICE, "5000.000001", EVM, "cap")
    assert t.c.get("getNextWithdrawalId") == 0
    assert burn(t, ALICE, "4020.100502") == 0                                  # fee 0.5 %, net exactly dailyCap
    assert t.balance(ALICE) == Decimal("979.899498")
    a = t.accounts()
    assert a["supply"] == Decimal("1000") and a["fund"] == Decimal("20.100502") and a["dust"] == 0
    assert t.c.get("getBurn", cm.L(0)) == "|".join(
        certs.fields_text("Burn", burn_values(0, cm.key("t-alice"), 4_000_000_000)).split("|") + [str(clock.now)])
    assert burn(t, ALICE, "5", "0x" + "ab" * 20) == 1
    assert t.c.get("getNextWithdrawalId") == 2
    assert t.balance(ALICE) == Decimal("974.899498")
    assert t.accounts()["fund"] == Decimal("20.150502")
    # blocked: no bridge fee, the whole amount burnt (SPEC-AMEND §8.10)
    assert t.decide(1, tenv.K_BLOCK, executed_at=clock.now) == "applied"
    assert burn(t, ALICE, "5") == 2
    assert t.accounts()["fund"] == Decimal("20.150502") and t.accounts()["supply"] == Decimal("990.05")
    assert t.c.get("getBurn", cm.L(2)).split("|")[4] == "5000000"
    # a balance left below 0.01 goes to the dust with the entry
    t.fund(BOB, "5.005")
    assert burn(t, BOB, "5") == 3
    assert t.balance(BOB) == 0 and t.accounts()["dust"] == Decimal("0.005")
    a = t.accounts()
    assert a["supply"] == a["dust"] + a["fund"] + t.balance(ALICE)            # I5


def test_burn_fee_is_half_percent_above_10(deploy, clock):
    """fee = max(bridgeFee 0.05, floor(amount × 0.005)): the two meet at 10 csUSDC; the fee is rounded down."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "1000")
    fund = 0
    for amount, fee in (("5", 50_000), ("10", 50_000), ("10.000199", 50_000), ("10.0002", 50_001),
                        ("123.456789", 617_283), ("200", 1_000_000)):
        w = burn(t, ALICE, amount)
        units = int(Decimal(amount) * 10 ** 6)
        fund += fee
        assert t.c.get("getBurn", cm.L(w)).split("|")[4] == str(units - fee), amount
        assert fee == certs.bridge_fee(units)
        assert t.accounts()["fund"] == Decimal(fund) / 10 ** 6, amount
    a = t.accounts()
    assert a["supply"] == a["fund"] + t.balance(ALICE)                         # supply = minted − burnt, I5


def test_burn_closed_before_genesis(deploy, clock):
    keys, ms, h = tenv.set0()
    c = deploy("CsUsdcToken", tenv.consts_for(h))
    c.fails(ALICE, "burnForEvm", cm.D("5"), cm.S(EVM), prefix="state")


def test_burn_hash_by_contract_initiator_validated_first(deploy, clock):
    """The request's `from` is the caller and its leaf is computed by Token from the stored record (no hash or sender
    from the caller); the caller is checked before any ledger move: every refusal changes nothing, and a refused
    burn records no id."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "20")
    refused(t, ALICE, "20.000001", EVM, "amount")                              # above the balance
    refused(t, ALICE, "20", USDC, "address")
    assert t.c.get("getNextWithdrawalId") == 0 and t.c.get("getBurn", cm.L(0)) == ""
    assert t.c.channels()["burns:source"][0] == 0
    assert burn(t, ALICE, "20") == 0
    assert t.balance(ALICE) == 0
    values = burn_values(0, ALICE, 19_900_000)
    assert t.c.get("getBurn", cm.L(0)).rsplit("|", 1)[0] == certs.fields_text("Burn", values)
    assert t.c.channels()["burns:source"] == (1, "0x" + certs.acc("burns", [("0", leaf(values))])[1].hex())
    # the relayers' Burn for Custody is the record: its digest signs exactly these fields
    cert = t.signer.cert("Burn", values)
    assert cert.fields == certs.fields_text("Burn", values)


def test_512_burns_one_block_all_accepted(deploy, clock):
    """N2: no throttle; 512 requests in one block (one timestamp) are all recorded, ids 0..511."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "3000")
    for w in range(512):
        assert burn(t, ALICE, "5") == w
    assert t.c.get("getNextWithdrawalId") == 512
    assert t.balance(ALICE) == Decimal("440")
    assert t.accounts()["fund"] == Decimal("25.6")
    assert t.c.channels()["burns:source"][0] == 512
    assert t.c.get("getBurn", cm.L(0)) != "" and t.c.get("getBurn", cm.L(511)).endswith(f"|{clock.now}")


def test_last_512_kept_older_evicted_no_root(deploy, clock):
    """The last 512 requests in full; an older one answers "" (kept by the archives, rebuilt by replay, C1); no root
    getter exists (revision 9.6); getBurnsFrom lists kept ones, at most 100."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "3000")
    for w in range(515):
        clock.advance(ms=1)
        assert burn(t, ALICE, "5") == w
    assert [t.c.get("getBurn", cm.L(w)) for w in (0, 1, 2)] == ["", "", ""]
    assert t.c.get("getBurn", cm.L(3)).startswith("3|0|")
    assert t.c.get("getBurn", cm.L(514)).endswith(f"|{clock.now}")
    assert t.c.get("getBurn", cm.L(515)) == ""
    lines = t.c.get("getBurnsFrom", cm.L(0), cm.I(10)).split("\n")
    assert [int(x.split("|")[0]) for x in lines] == list(range(3, 10))
    lines = t.c.get("getBurnsFrom", cm.L(400), cm.I(500)).split("\n")
    assert [int(x.split("|")[0]) for x in lines] == list(range(400, 500))
    assert t.c.get("getBurnsFrom", cm.L(515), cm.I(5)) == ""
    for name in ("getBurnRoot", "getBurnFoldRoot", "getWithdrawalRoot"):
        r = t.c.contract.get(name, cm.L(0))
        assert not r["ok"]


def test_burn_leaf_is_hash_struct_burn(deploy, clock):
    """R3: each burn's recordHash on the `burns` source end is hashStruct(Burn) of the record as created, so the
    relayers' archive check of a replayed record and Custody's Burn certificate use the same struct."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    t.fund(BOB, "100")
    burn(t, ALICE, "10", "0x" + "ab" * 20)
    burn(t, BOB, "7.5")
    recs = [burn_values(0, ALICE, 9_950_000, "0x" + "ab" * 20), burn_values(1, BOB, 7_450_000)]
    for v in recs:
        text = t.c.get("getBurn", cm.L(v[0]))
        assert certs.struct_hash("Burn", [tenv.REG] + certs.parse_fields("Burn", text.rsplit("|", 1)[0])) == leaf(v)
    assert t.c.channels()["burns:source"] == (2, "0x" + certs.acc("burns", [(str(v[0]), leaf(v)) for v in recs])[1].hex())


def test_burns_channel_source_acc(deploy, clock):
    """Decision 18 at the `burns` source end: counter and accumulator over every request, oldest evicted included."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    recs = []
    for w, amount in enumerate(("5", "6", "7.25")):
        burn(t, ALICE, amount)
        recs.append((str(w), leaf(burn_values(w, ALICE, int(Decimal(amount) * 10 ** 6) - 50_000))))
    assert t.c.channels()["burns:source"] == (3, "0x" + certs.acc("burns", recs)[1].hex())
    others = {k: v for k, v in t.c.channels().items() if k != "burns:source"}
    assert others["credits:source"][0] == 0


def test_exchange_not_a_holder(deploy, clock):
    """Controller ruling (Task 16): EXCHANGE is a system account. With HOLDER_CAP 3, two users and EXCHANGE, a third
    user still joins; getState and getBounds count users only."""
    t = tenv.setup(deploy, clock, HOLDER_CAP="3")
    assert t.order(t.next_id, ALICE, 3_000_000, 0, 1_000_000) == "applied"   # conversion: EXCHANGE gets an entry
    t.next_id += 1
    t.fund(BOB, "3")
    assert t.accounts()["exchange"] == 1
    assert t.c.get("getBounds").startswith("2/3|") and t.c.get("getState").split("|")[4] == "2"
    t.transfer(ALICE, cm.key("t-carol"), "1")
    assert t.c.get("getBounds").startswith("3/3|")
    t.c.fails(BOB, "transfer", cm.S(cm.b58(cm.key("t-dave"))), cm.D("1"), prefix="limit")
