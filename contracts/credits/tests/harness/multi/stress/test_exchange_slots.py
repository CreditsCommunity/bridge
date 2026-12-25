"""Exchange's claim table (1,024 slots; buys and conversions stop at 768, the last 256 are for rewards and returned asks).
Faults: an undeliverable claim is only ever evicted when the table is FULL, but the table stops growing at 768."""
from decimal import Decimal

import certs
import contract as cm
import pytest
import xenv

DAY = 86_400_000
SELLER = cm.key("s-seller")
OPEN_TO_BUYS = 768


def filled(deploy, clock):
    """768 conversions of a 5 USDC deposit (0.0989 csUSDC each) to 768 addresses nobody can deliver to (contracts)."""
    x = xenv.audit(xenv.setup(deploy, clock))
    x.ask(SELLER, 100_000, "0.05")
    net, fee, conv = certs.mint_order(5 * 10 ** 6)
    for i in range(OPEN_TO_BUYS):
        assert x.credit(i, 1, cm.key(f"s-contract-{i}"), conv) == "applied"
    assert x.c.get("getBounds").split("|")[1] == f"{OPEN_TO_BUYS}/1024"
    return x, conv


def buy(x, cid, who, units=10 ** 7):
    x.credit(cid, 0, who, units)
    return x.claimable(who)


def test_768_undeliverable_claims_stop_every_new_buyer(deploy, clock, report):
    x, conv = filled(deploy, clock)
    newcomer = cm.key("s-newcomer")
    got = buy(x, 1000, newcomer)
    report("claims-768", cost_usdc=5 * OPEN_TO_BUYS, conversion=str(Decimal(conv) / 10 ** 6), newcomer_cs=str(got))
    assert got == 0                                               # the known limit of §5.7.3: buys nothing, the csUSDC goes back
    x.i4()


@pytest.mark.xfail(strict=True, reason="S1-1: Exchange evicts an undeliverable claim only from a full table of 1,024, but buys and "
                                       "conversions stop at 768: 768 of them stop new buyers for ever, not for 180 days")
def test_undeliverable_claims_are_evicted_after_180_days(deploy, clock, report):
    """§3.3 item 29 and §5.7.3: "at most 768 of them, and each is evicted after 180 days untouched"."""
    x, _ = filled(deploy, clock)
    t0 = clock.now
    cid = 1000
    got = {}
    for days in (181, 400, 3650):
        clock.set(t0 + days * DAY)
        # the band a year later: the relayers certify each day; here the held band still holds the seller's price
        got[days] = str(buy(x, cid, cm.key(f"s-late-{days}")))
        had = x.claimable(cm.key("s-contract-0"))                 # the control: the market is open, a wallet with a claim buys
        assert buy(x, cid + 1, cm.key("s-contract-0")) > had
        cid += 2
    report("claims-768-later", newcomer_cs=got, table=x.c.get("getBounds").split("|")[1])
    x.i4()
    assert Decimal(got[181]) > 0
