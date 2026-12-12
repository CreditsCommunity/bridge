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


def test_evict_only_180_days_untouched_when_full(deploy, clock):
    """A full table: 179 days untouched keeps every claim (a buy for a new wallet buys nothing); at 180 days the
    oldest untouched claim goes to the dust and makes room."""
    x = xenv.setup(deploy, clock, n=2)
    t0 = clock.now
    fill_claims(x)
    x.ask(S1, "1000", "0.05")
    clock.set(t0 + 179 * DAY)
    assert x.credit(1024, 0, BUYER, 1_000_000) == "applied"
    assert x.claimable(BUYER) == 0
    assert x.c.get("getCreditApplied", cm.L(1024)).startswith("1.000000|0.000000|")
    clock.set(t0 + 180 * DAY + 2_000_000)
    assert x.credit(1025, 0, BUYER, 1_000_000) == "applied"
    assert x.claimable(BUYER) == Decimal("20")
    # the oldest untouched claim; every claim was credited at the same time, so the lowest key goes
    lowest = min(cm.key(f"x-claim-{i}") for i in range(1024))
    assert x.claimable(lowest) == 0
    assert sum(1 for i in range(0, 1024, 97) if x.claimable(cm.key(f"x-claim-{i}")) == 0) <= 1
    assert x.c.get("getBounds").split("|")[1] == "1024/1024"
    # the evicted 0.002 CS went to the dust (or already joined a pot at an epoch roll)
    acc = x.c.get("getAccounts").split("|")
    assert Decimal(acc[2]) + Decimal(acc[3]) == Decimal("0.002")


def test_claim_at_least_0001_never_dropped(deploy, clock):
    x = xenv.setup(deploy, clock, n=2)
    fill_claims(x)
    x.ask(S1, "1000", "0.05")
    before = x.c.get("getClaims", cm.I(0), cm.I(100))
    clock.advance(days=30)
    assert x.credit(1024, 1, BUYER, 1_000_000) == "applied"       # even a conversion: no room, buys nothing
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
