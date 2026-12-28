"""Asks, cancels, the fill accumulator (plan Task 9; spec §5.7.3, §5.7.2)."""
from decimal import Decimal

import certs
import contract as cm
import xenv

S1, S2, BUYER = cm.key("x-seller-1"), cm.key("x-seller-2"), cm.key("x-buyer")
DAY = 86_400_000
NONE = "|0.000000|0.000000|0|-1" * 4


def debits(x):
    return [line.split("|") for line in x.c.gett("getDebitsFrom", cm.L(0), cm.I(100))]


def test_ask_rules(deploy, clock):
    x = xenv.setup(deploy, clock)
    assert x.ask(S1, "10", "0.05") == "ask 1"
    assert x.c.get("getAsk", cm.L(1)) == f"1|{cm.b58(S1)}|0.050000|10.000000|{clock.now}"
    x.c.fails(S1, "payable", cm.D("9.999999"), cm.h.v_bytes(b"ask|0.05"), prefix="amount")
    x.c.fails(S1, "payable", cm.D("10"), cm.h.v_bytes(b"ask|0.047499"), prefix="limit")     # below the floor
    x.c.fails(S1, "payable", cm.D("10"), cm.h.v_bytes(b"ask|0.060001"), prefix="limit")     # above the ceiling
    x.c.fails(S1, "payable", cm.D("10"), cm.h.v_bytes(b"ask|0.0500001"), prefix="amount")   # 7 decimals
    assert x.ask(S1, "10", "0.0475") == "ask 2"
    assert x.ask(S1, "10", "0.06") == "ask 3"
    for i in range(17):
        x.ask(S1, "10", "0.055")
    x.c.fails(S1, "payable", cm.D("10"), cm.h.v_bytes(b"ask|0.05"), prefix="limit")         # 20 per wallet
    assert x.ask(S2, "12.5", "0.05") == "ask 21"
    assert [a.split("|")[0] for a in x.c.gett("getAsks", cm.I(3))] == ["2", "1", "21"]     # price, then oldest
    assert len(x.c.gett("getAsks", cm.I(500))) == 21
    book = x.c.gett("getAsks", cm.I(100))
    assert x.c.gett("getAsksFrom", cm.I(0), cm.I(10)) + x.c.gett("getAsksFrom", cm.I(10), cm.I(100)) == book
    for start, count in ((21, 10), (-1, 10), (0, -1)):
        assert x.c.get("getAsksFrom", cm.I(start), cm.I(count)) == ""
    assert x.c.get("getAccounts").startswith("212.500000|")


def test_cancel_every_state(deploy, clock):
    """Exchange has Unlinked and Normal only (no pause, no block): cancel needs Normal and the owner."""
    x = xenv.setup(deploy, clock)
    x.ask(S1, "10", "0.05")
    x.c.fails(S2, "cancelAsk", cm.L(1), prefix="state")
    x.c.fails(S1, "cancelAsk", cm.L(9), prefix="state")
    r = x.c.call(S1, "cancelAsk", cm.L(1))                          # I-2: emitted to the caller, never through a claim
    assert r["ok"] and xenv.emitted_cs(r) == [(cm.b58(S1), Decimal("10"))]
    assert x.claimable(S1) == 0
    x.c.fails(S1, "cancelAsk", cm.L(1), prefix="state")
    assert x.c.get("getAsks", cm.I(10)) == ""
    assert x.c.get("getAccounts") == "0.000000|0.000000|0.000000|0.000000"


def test_small_returns_emitted_or_dust(deploy, clock):
    x = xenv.setup(deploy, clock)
    x.ask(S1, "10", "0.05")
    x.ask(S2, "10", "0.05")
    assert x.credit(0, 0, BUYER, 475_000) == "applied"           # 9.5 CS of ask 1
    r = x.c.call(S1, "cancelAsk", cm.L(1))
    assert r["ok"] and xenv.emitted_cs(r) == [(cm.b58(S1), Decimal("0.5"))]
    assert x.claimable(S1) == 0
    assert x.credit(1, 0, BUYER, 499_975) == "applied"           # 9.9995 CS of ask 2
    r = x.c.call(S2, "cancelAsk", cm.L(2))
    assert r["ok"] and r["emitted"] == []
    assert x.c.get("getAccounts").endswith("|0.000500|0.000000")    # 0.0005 CS to the dust
    assert x.claimable(BUYER) == Decimal("19.4995")


def test_payable_other_text_throws(deploy, clock):
    x = xenv.setup(deploy, clock)
    for text, prefix in ((b"bond", "state"), (b"sell|0.05", "state"), (b"", "state"), (b"ASK|0.05", "state"),
                         (b"ask|", "amount"), (b"ask|-1", "amount"), (b"ask|0.05|1", "amount"),
                         (b"ask|1e2", "amount"), (b"ask|0", "amount"), (b"ask| 0.05", "amount"),
                         (b"ask|" + b"1" * 125, "state")):
        x.c.fails(S1, "payable", cm.D("10"), cm.h.v_bytes(text), prefix=prefix)
    assert x.c.get("getAsks", cm.I(10)) == ""


def test_ask_open_while_blocked(deploy, clock):
    """Spec 9.6 §5.7.3: Exchange receives no Decision (no block), so asks stay open whatever Gov decided."""
    x = xenv.setup(deploy, clock)
    d = x.signer.cert("Decision", [1, 9, 1, certs.payload_hash("block"), certs.payload_hash("1"), clock.now],
                      "block|1")
    x.c.fails(x.relayer, "relay", cm.S(d.type), cm.S(d.fields), cm.S(d.payload), cm.S(d.sigs), prefix="state")
    assert x.ask(S1, "10", "0.05") == "ask 1"


def test_fill_accumulator_four_thresholds_taker_ne_maker(deploy, clock):
    x = xenv.setup(deploy, clock)
    x.ask(S1, "1000000", "0.05")
    for i, usdc in enumerate((10, 100, 1000, 10000)):
        assert x.credit(i, 0, BUYER, usdc * 10 ** 6) == "applied"
    assert x.credit(4, 0, S1, 9_999_999) == "applied"              # self fill: display only
    assert x.credit(5, 0, BUYER, 9_999_999) == "applied"           # below 10 csUSDC
    day = clock.now // DAY
    assert x.c.get("getBandDay", cm.L(day)) == (
        f"{day}|222200.000000|11110.000000|4|{day}|222000.000000|11100.000000|3|{day}"
        f"|220000.000000|11000.000000|2|{day}|200000.000000|10000.000000|1|{day}")
    assert x.c.get("getBandDay", cm.L(day - 1)) == f"{day - 1}" + NONE     # in range: zeros, nothing before
    assert x.c.get("getBandDay", cm.L(day - 3)) == ""
    # conservation: each credit's debits name it and sum to its amount
    ds = debits(x)
    assert all(Decimal(d[4]) > 0 for d in ds)
    assert sum(Decimal(d[4]) for d in ds if d[1] == "3") == Decimal("10000")
    assert [d[2] for d in ds if d[1] == "3"] == ["1"] and ds[3][3] == cm.b58(S1) and ds[3][0] == "3"


def test_last_qualifying_day_per_threshold(deploy, clock):
    x = xenv.setup(deploy, clock)
    x.ask(S1, "1000000", "0.05")
    d0 = clock.now // DAY
    x.credit(0, 0, BUYER, 10_000 * 10 ** 6)
    clock.advance(days=2)
    x.credit(1, 0, BUYER, 10 * 10 ** 6)
    d2 = d0 + 2
    assert x.c.get("getBandDay", cm.L(d2)) == (
        f"{d2}|200.000000|10.000000|1|{d2}|0.000000|0.000000|0|{d0}|0.000000|0.000000|0|{d0}"
        f"|0.000000|0.000000|0|{d0}")
    assert x.c.get("getBandDay", cm.L(d0)).startswith(f"{d0}|200000.000000|")       # the day before still kept
    # an idle day carries the last qualifying days as of the day before
    assert x.c.get("getBandDay", cm.L(d0 + 1)) == f"{d0 + 1}" + f"|0.000000|0.000000|0|{d0}" * 4
    clock.advance(days=1)
    x.credit(2, 0, BUYER, 10 * 10 ** 6)
    assert x.c.get("getBandDay", cm.L(d0)) == ""                                      # a fourth day back is gone


def test_claim_slot_check_hoisted(deploy, clock):
    """No claim room for the buyer: the credit buys nothing, before any ask moves; the amount goes back."""
    x = xenv.setup(deploy, clock, n=2)
    fill_claims(x)
    before = x.c.get("getAsks", cm.I(100))
    assert x.credit(768, 0, BUYER, 1_000_000) == "applied"
    assert x.c.get("getAsks", cm.I(100)) == before
    assert x.c.get("getCreditApplied", cm.L(768)) == "1.000000|0.000000|768|768"
    assert x.c.get("getDebit", cm.L(768)).startswith(f"768|768|0|{cm.b58(BUYER)}|1.000000|")
    assert x.claimable(BUYER) == 0


def test_types_cover_received_and_emitted(deploy, clock):
    """Exchange accepts ExchangeCredit, BandDay and Payout (plus SignerSet, Genesis); every other type `state`."""
    x = xenv.setup(deploy, clock)
    z = b"\0" * 32
    for t, vals in (("VaultView", [1, 1, 1, 1, 1, 0, False, 0]), ("Mint", [1, z, 1, 1, z]),
                    ("Burn", [1, 0, z, "0x" + "11" * 20, 1, z, "0x" + "11" * 20]),
                    ("ExchangeDebits", [1, 1, certs.payload_hash("")]),
                    ("MintOrder", [1, z, 1, 1, 1, 1]), ("BondClear", [z, 1, 1])):
        cert = x.signer.cert(t, vals)
        x.c.fails(x.relayer, "relay", cm.S(t), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs), prefix="state")
    assert x.credit(0, 1, BUYER, 1) == "applied"


def fill_claims(x, cs_each_units=100):
    """The claim table full for buys and conversions: 768 claims of 0.002 CS (kind-1 credits of 0.0001 csUSDC at 0.05:
    exempt), one per wallet, ids 0-767. The last 256 slots are for rewards and returned asks (final review I-2)."""
    x.ask(S1, "1000", "0.05")
    for i in range(768):
        x.credit(i, 1, cm.key(f"x-claim-{i}"), cs_each_units)
    assert x.c.get("getBounds").split("|")[1] == "768/1024"


def test_qualifying_today_leaves_earlier_days(deploy, clock):
    """Fix round 1: lastQualifying is a pure on-chain input. A qualifying fill today changes neither
    getBandDay(today - 1) nor getBandDay(today - 2); an idle day answers its carried value."""
    x = xenv.setup(deploy, clock)
    x.ask(S1, "1000000", "0.05")
    d0 = clock.now // DAY
    x.credit(0, 0, BUYER, 10 * 10 ** 6)                            # day d0 qualifies at 10
    clock.advance(days=2)
    d2 = d0 + 2
    y1 = x.c.get("getBandDay", cm.L(d2 - 1))
    y2 = x.c.get("getBandDay", cm.L(d2 - 2))
    assert y1 == f"{d2 - 1}|0.000000|0.000000|0|{d0}" + "|0.000000|0.000000|0|-1" * 3
    x.credit(1, 0, BUYER, 10_000 * 10 ** 6)                        # today qualifies at every threshold
    assert x.c.get("getBandDay", cm.L(d2 - 1)) == y1
    assert x.c.get("getBandDay", cm.L(d2 - 2)) == y2
    assert x.c.get("getBandDay", cm.L(d2)).endswith(f"|{d2}")
