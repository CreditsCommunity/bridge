"""The band by certificate (plan Task 11; spec §5.7.3, revisions 9.6-9.8): `relay BandDay` at a majority, for a day
newer than the held one and today or yesterday, inside the compounding ratchet of BAND_DOWN_MAX 20 % and BAND_UP_MAX
100 % per elapsed day; the relayers' value as certs.band_day, a pure function of on-chain values."""
from decimal import Decimal

import certs
import contract as cm
import xenv
from test_asks import S1, S2, BUYER

DAY = 86_400_000
U = 10 ** 6
BASE = {"bandDown": Decimal("0.05"), "bandUp": Decimal("0.2"), "bandMinTrade": 100 * U, "bandIdleDays": 3}
PARAMS = {"previous": BASE, "current": BASE, "executedAt": 0}


def setup(deploy, clock, **kw):
    x = xenv.audit(xenv.setup(deploy, clock, **kw))
    x.g = clock.now // DAY                     # the genesis day: the held band's day
    return x


def band_day(x, values, signers=None):
    return x.signer.cert("BandDay", values, signers=signers)


def relay(x, values, signers=None):
    return x.c.relay(x.relayer, band_day(x, values, signers))


def refused(x, values, prefix, signers=None):
    cert = band_day(x, values, signers)
    return x.c.fails(x.relayer, "relay", cm.v_str(cert.type), cm.v_str(cert.fields), cm.v_str(cert.payload),
                     cm.v_str(cert.sigs), prefix=prefix)


def market(x):
    """(ref, floor, ceil, day) of the held band in units."""
    r, f, c, d = x.c.get("getMarket").split("|")[:4]
    return int(Decimal(r) * U), int(Decimal(f) * U), int(Decimal(c) * U), int(d)


def sums(x, day, threshold=1):
    """(Σ CS, Σ csUSDC, last qualifying day) of getBandDay(day) at threshold index t (0: 10, 1: 100, ...)."""
    p = x.c.get("getBandDay", cm.L(day)).split("|")
    o = 1 + 4 * threshold
    return int(Decimal(p[o]) * U), int(Decimal(p[o + 1]) * U), int(p[o + 3])


def down(ref, n):
    for _ in range(n):
        ref = ref * 80 // 100 if ref > 1 else ref
    return max(1, ref)


def at_day(clock, d):
    clock.set(max(clock.now, d * DAY))


def test_band_day_majority(deploy, clock):
    x = setup(deploy, clock, n=14)
    at_day(clock, x.g + 1)
    v = [x.g + 1, 50_000, 47_500, 60_000]
    refused(x, v, "signature", signers=list(range(7)))
    assert relay(x, v, signers=list(range(8))) == "applied"
    assert market(x) == (50_000, 47_500, 60_000, x.g + 1)
    x.i4()


def test_band_day_today_or_yesterday_at_utc_midnight(deploy, clock):
    x = setup(deploy, clock)
    g = x.g
    clock.set((g + 2) * DAY - 1)                                    # the last millisecond of day g + 1
    refused(x, [g + 2, 50_000, 47_500, 60_000], "time")            # tomorrow
    clock.set((g + 2) * DAY)                                        # 00:00 UTC of day g + 2
    refused(x, [g + 3, 50_000, 47_500, 60_000], "time")
    assert relay(x, [g + 1, 50_000, 47_500, 60_000]) == "applied"  # yesterday
    assert relay(x, [g + 2, 50_000, 47_500, 60_000]) == "applied"  # today
    clock.set((g + 5) * DAY)
    refused(x, [g + 3, 50_000, 47_500, 60_000], "time")            # two days back
    assert x.c.get("getCertDone", cm.S("BandDay"), cm.S(str(g + 3))) == "stale"
    assert x.c.get("getCertDone", cm.S("BandDay"), cm.S(str(g + 4))) == "none"
    assert x.c.get("getCertDone", cm.S("BandDay"), cm.S(str(g + 2))) == "applied"
    assert x.c.get("getCertDone", cm.S("BandDay"), cm.S(str(g))) == "stale"   # the genesis band
    x.i4()


def test_band_day_ratchet_edges(deploy, clock):
    """review L-5: the ratchet compounds over the d elapsed days; floor and ceil at their bounds."""
    for n in (1, 3):
        x = setup(deploy, clock)
        d = x.g + n
        at_day(clock, d)
        lo, hi = down(50_000, n), 50_000 * 2 ** n
        refused(x, [d, lo - 1, lo - 1, lo], "cap")
        refused(x, [d, hi + 1, hi + 1, hi + 2], "cap")
        assert relay(x, [d, lo if n == 1 else hi, lo if n == 1 else hi, (lo if n == 1 else hi) + 1]) == "applied"
    # floor and ceil around ref 60,000: ceil6(ref × 0.8) ≤ floor ≤ ref, ref + 0.000001 ≤ ceil ≤ floor6(ref × 2)
    x = setup(deploy, clock)
    d = x.g + 1
    at_day(clock, d)
    refused(x, [d, 60_000, 47_999, 60_001], "cap")
    refused(x, [d, 60_000, 60_001, 60_002], "cap")
    refused(x, [d, 60_000, 60_000, 60_000], "cap")
    refused(x, [d, 60_000, 48_000, 120_001], "cap")
    assert relay(x, [d, 60_000, 48_000, 120_000]) == "applied"
    assert market(x) == (60_000, 48_000, 120_000, d)
    # the price limits: never below 0.000001, never above 10^6
    x = setup(deploy, clock, price=1)
    d = x.g + 1
    at_day(clock, d)
    refused(x, [d, 0, 0, 1], "cap")
    assert relay(x, [d, 1, 1, 2]) == "applied"
    x = setup(deploy, clock, price=10 ** 12)
    d = x.g + 1
    at_day(clock, d)
    refused(x, [d, 10 ** 12 + 1, 10 ** 12 + 1, 10 ** 12 + 2], "cap")
    assert relay(x, [d, 10 ** 12, 10 ** 12, 10 ** 12 + 1]) == "applied"


def test_band_day_after_missing_days_continues_from_held(deploy, clock):
    """review M-7: days withheld, then one certificate computed from the held band and the last qualifying day."""
    x = setup(deploy, clock)
    g = x.g
    x.ask(S1, "100000", "0.05")
    x.credit(0, 0, BUYER, 100 * U)                                  # day g qualifies at 100
    at_day(clock, g + 5)                                            # days g + 1 .. g + 4 had no BandDay
    cs, usdc, lq = sums(x, g + 4)
    assert (cs, usdc, lq) == (0, 0, g)
    v = certs.band_day((g, 50_000), (g + 5, cs, usdc), lq, PARAMS, False)
    assert v == [g + 5, 45_125, 42_869, 54_150]                     # two days of decay, from the held band
    assert relay(x, v) == "applied"
    assert market(x) == tuple(v[1:]) + (g + 5,)
    x.i4()


def test_band_day_for_yesterday_reads_day_before_on_chain(deploy, clock):
    """spec 9.8, review L-a: at today T, yesterday's BandDay reads getBandDay(T − 2), still on chain; T − 3 is not."""
    x = setup(deploy, clock)
    g = x.g
    x.ask(S1, "100000", "0.05")
    at_day(clock, g + 1)
    x.credit(0, 0, BUYER, 200 * U)                                  # day g + 1 qualifies: 4,000 CS for 200
    at_day(clock, g + 3)
    assert sums(x, g + 1) == (4_000 * U, 200 * U, g + 1)
    assert x.c.get("getBandDay", cm.L(g)) == ""                     # a fourth day back: evicted
    v = certs.band_day((g, 50_000), (g + 2, *sums(x, g + 1)[:2]), sums(x, g + 1)[2], PARAMS, False)
    assert v[1] == 50_000
    assert relay(x, v) == "applied"                                 # yesterday's band
    x.i4()


def test_missing_day_keeps_band_no_decay(deploy, clock):
    x = setup(deploy, clock)
    before = market(x)
    x.ask(S1, "100", "0.0475")
    clock.advance(days=10)
    assert market(x) == before
    x.credit(0, 0, BUYER, U)                                        # matching still inside the held band
    assert x.claimable(BUYER) == Decimal("1") / Decimal("0.0475") // Decimal("0.000001") * Decimal("0.000001")
    x.i4()


def test_older_day_done_same_day_done(deploy, clock):
    x = setup(deploy, clock)
    g = x.g
    at_day(clock, g + 2)
    assert relay(x, [g + 2, 50_000, 47_500, 60_000]) == "applied"
    refused(x, [g + 1, 50_000, 47_500, 60_000], "done")
    refused(x, [g + 2, 50_000, 47_500, 60_000], "done")
    refused(x, [g + 2, 51_000, 48_450, 61_200], "done")             # the same day with other values
    assert x.c.get("getCertDone", cm.S("BandDay"), cm.S(str(g + 1))) == "stale"
    x.i4()


def test_matching_uses_new_band_parked_asks(deploy, clock):
    x = setup(deploy, clock)
    g = x.g
    x.ask(S1, "100", "0.05")
    at_day(clock, g + 1)
    assert relay(x, [g + 1, 60_000, 55_000, 70_000]) == "applied"
    x.c.fails(S2, "payable", cm.D("100"), cm.h.v_bytes(b"ask|0.05"), prefix="limit")     # below the new floor
    x.ask(S2, "100", "0.065")
    x.credit(0, 0, BUYER, 13 * U // 10)                             # 20 CS at 0.065, not the parked ask
    assert x.claimable(BUYER) == Decimal("20")
    assert x.c.get("getAsk", cm.L(1)).split("|")[3] == "100.000000"
    r = x.c.call(S1, "cancelAsk", cm.L(1))                          # a parked ask can be cancelled: emitted to its maker
    assert r["ok"] and xenv.emitted_cs(r) == [(cm.b58(S1), Decimal("100"))]
    assert x.claimable(S1) == 0
    x.i4()


def test_reference_band_day_matches_certs(deploy, clock):
    """A day of fills, the governed parameters, certs.band_day → applied."""
    x = setup(deploy, clock)
    g = x.g
    x.ask(S1, "100000", "0.05")
    x.ask(S2, "100000", "0.055")
    x.credit(0, 0, BUYER, 4_000 * U)                                # 80,000 CS at 0.05
    x.credit(1, 0, BUYER, 1_100 * U)                                # 20,000 CS at 0.05, then 0.055
    x.credit(2, 0, S1, 50 * U)                                      # below 100: not at the threshold
    at_day(clock, g + 1)
    cs, usdc, lq = sums(x, g)
    assert lq == g and cs > 0
    v = certs.band_day((g, 50_000), (g + 1, cs, usdc), lq, PARAMS, False)
    assert v[1] == usdc * U // cs
    assert relay(x, v) == "applied"
    assert market(x) == tuple(v[1:]) + (g + 1,)
    x.i4()


def band(x):
    """getBand, the free getter, checked to have asked the node for no block time."""
    calls = x.c.contract.ex.stub.calls
    before = calls.count("GetDateTime")
    out = x.c.get("getBand")
    assert calls.count("GetDateTime") == before, "getBand read the block time"
    return out


def test_get_band_is_the_held_band_and_reads_no_time(deploy, clock):
    x = setup(deploy, clock)
    g = x.g
    assert band(x) == f"{g}|0.050000|0.047500|0.060000"
    # the control: a timed getter is seen by the same count; getMarket (revision 9.30) reads none either
    calls = x.c.contract.ex.stub.calls
    before = calls.count("GetDateTime")
    x.c.get("getBandDay", cm.L(g))
    assert calls.count("GetDateTime") > before
    before = calls.count("GetDateTime")
    r, f, c, d = x.c.get("getMarket").split("|")[:4]
    assert calls.count("GetDateTime") == before
    assert band(x) == f"{d}|{r}|{f}|{c}"                            # same units and formatting
    at_day(clock, g + 1)
    assert relay(x, [g + 1, 60_000, 48_000, 120_000]) == "applied"
    held = f"{g + 1}|0.060000|0.048000|0.120000"
    assert band(x) == held
    state = x.c.contract.state
    clock.set((g + 6) * DAY + 1)                                    # a later day, nothing called since
    assert band(x) == held                                          # not rolled, the day still the applied one
    assert x.c.contract.state == state
    x.i4()
