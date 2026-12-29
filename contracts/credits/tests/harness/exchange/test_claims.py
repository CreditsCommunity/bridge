"""CS claims (plan Task 9; spec §5.7.3, N8, P4, R4): delivery to the claim's wallet, untouched, the 180-day
eviction of a full table, the dust into the next pot, scale 6."""
from decimal import Decimal

import contract as cm
import xenv
from test_asks import S1, BUYER, fill_claims

DAY = 86_400_000


def test_deliver_to_claim_wallet(deploy, clock):
    x = xenv.setup(deploy, clock)
    x.ask(S1, "100", "0.05")
    x.credit(0, 0, BUYER, 1_000_000)                              # 20 CS
    anyone = cm.key("x-anyone")
    r = x.c.call(anyone, "deliverCs", cm.S(cm.b58(BUYER)))
    assert r["ok"] and xenv.emitted_cs(r) == [(cm.b58(BUYER), Decimal("20"))]
    assert x.claimable(BUYER) == 0
    x.c.fails(BUYER, "claimCs", prefix="amount")
    x.credit(1, 0, BUYER, 1_000_000)
    r = x.c.call(BUYER, "claimCs")
    assert r["ok"] and xenv.emitted_cs(r) == [(cm.b58(BUYER), Decimal("20"))]
    x.c.fails(anyone, "deliverCs", cm.S("not-base58-0OIl"), prefix="address")


def test_untouched_definition(deploy, clock):
    """Untouched since the last credit or the last delivery: a credit moves untouchedSince."""
    x = xenv.setup(deploy, clock)
    x.ask(S1, "100", "0.05")
    t1 = clock.now
    x.credit(0, 0, BUYER, 1_000_000)
    assert x.c.get("getClaims", cm.I(0), cm.I(10)) == f"{cm.b58(BUYER)}|20.000000|{t1}"
    t2 = clock.advance(days=3)
    x.credit(1, 1, BUYER, 50_000)                                 # a conversion adds 1 CS
    assert x.c.get("getClaims", cm.I(0), cm.I(10)) == f"{cm.b58(BUYER)}|21.000000|{t2}"
    clock.advance(days=40)
    x.c.ok(BUYER, "claimCs")
    assert x.c.get("getClaims", cm.I(0), cm.I(10)) == ""


def test_buys_stop_before_the_reserved_slots_until_a_claim_is_180_days_old(deploy, clock):
    """Final review I-2 and S1-1: with 768 claims nobody delivers, a buy or conversion for a new wallet buys nothing at
    179 days (only rewards and returned asks fill the last 256 slots: ClaimsTest); at 200 days the claim untouched
    longest gives way to it, to the CS dust, and the table still holds 768."""
    x = xenv.setup(deploy, clock, n=2)
    t0 = clock.now
    fill_claims(x)
    x.ask(S1, "1000", "0.05")
    before = x.c.get("getClaims", cm.I(0), cm.I(100))
    clock.set(t0 + 179 * DAY)
    assert x.credit(768, 0, BUYER, 1_000_000) == "applied"
    assert x.claimable(BUYER) == 0
    assert x.c.get("getCreditApplied", cm.L(768)).startswith("1.000000|0.000000|")
    assert x.c.get("getClaims", cm.I(0), cm.I(100)) == before
    assert x.c.get("getAccounts").split("|")[2] == "0.000000"
    clock.set(t0 + 200 * DAY)
    assert x.credit(769, 1, BUYER, 1_000_000) == "applied"
    assert x.claimable(BUYER) == Decimal("20")
    assert x.c.get("getBounds").split("|")[1] == "768/1024"
    assert x.c.get("getAccounts").split("|")[2] == "0.002000"      # one claim of 0.002 CS went to the dust


def test_claim_at_least_0001_never_dropped(deploy, clock):
    x = xenv.setup(deploy, clock, n=2)
    fill_claims(x)
    x.ask(S1, "1000", "0.05")
    before = x.c.get("getClaims", cm.I(0), cm.I(100))
    clock.advance(days=30)
    assert x.credit(768, 1, BUYER, 1_000_000) == "applied"        # even a conversion: no room, buys nothing
    assert x.claimable(BUYER) == 0
    assert x.c.get("getClaims", cm.I(0), cm.I(100)) == before
    assert x.c.get("getAccounts").split("|")[2] == "0.000000"


def test_dust_joins_next_pot(deploy, clock):
    """Spec §5.7.3: Exchange's CS dust joins the next epoch's reward pot at the roll."""
    x = xenv.setup(deploy, clock)
    s2 = cm.key("x-seller-2")
    x.ask(s2, "10", "0.05")
    x.credit(0, 0, BUYER, 499_975)                                # leaves 0.0005 CS on the ask
    x.c.ok(s2, "cancelAsk", cm.L(0 + 1))
    assert x.c.get("getAccounts").endswith("|0.000500|0.000000")
    assert x.c.get("getEpoch") == 0
    clock.set(xenv.T0 + 7 * DAY)
    x.ask(S1, "10", "0.05")                                       # any call rolls
    assert x.c.get("getEpoch") == 1
    assert x.c.get("getAccounts").endswith("|0.000000|0.000500")
    assert x.c.get("getPot", cm.L(1)) == "1|0.000500|0.000000|0|0"


def test_claims_credited_at_scale_6(deploy, clock):
    x = xenv.setup(deploy, clock, price=33_333)
    x.ask(S1, "100", "0.033333")
    x.credit(0, 1, BUYER, 1)                                      # 0.000001 csUSDC buys 0.00003 CS
    assert x.claimable(BUYER) == Decimal("0.00003")
    x.credit(1, 0, BUYER, 1_000_000)                              # 1 csUSDC: 30.0003 CS for 1.000000
    assert x.claimable(BUYER) == Decimal("30.00033")
    assert x.c.get("getCreditApplied", cm.L(1)).startswith("1.000000|1.000000|")
    assert x.c.get("getClaims", cm.I(0), cm.I(1)).split("|")[1] == "30.000330"


def test_cancel_ask_is_emitted_whatever_the_claim_table_holds(deploy, clock):
    """Final review I-2: cancelAsk pays its caller at once (a claim table full of undeliverable claims used to fail
    the cancel with `limit: claims`); the maker's own claim, if any, is left alone."""
    x = xenv.setup(deploy, clock, n=2)
    fill_claims(x)
    s3 = cm.key("x-seller-3")
    x.ask(s3, "25", "0.05")
    assert x.c.get("getAsk", cm.L(2)).split("|")[1] == cm.b58(s3)
    before = x.c.get("getClaims", cm.I(0), cm.I(100))
    r = x.c.call(s3, "cancelAsk", cm.L(2))
    assert r["ok"] and xenv.emitted_cs(r) == [(cm.b58(s3), Decimal("25"))]
    assert x.c.get("getClaims", cm.I(0), cm.I(100)) == before
    assert x.claimable(s3) == 0
