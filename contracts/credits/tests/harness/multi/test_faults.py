"""Relay faults across the ten contracts (plan Task 35; spec §12.1, §3.3 items 15, 20, 34, review M-1): fewer than T relayers online
move nothing and the bridge resumes; a certificate type that is withheld shows as a lag on its channel and nothing moves wrongly;
duplicates, reordering and replay change nothing; a skipped status or a withheld BandDay shows and recovers."""
from decimal import Decimal

import pytest

import certs
import contract as cm
from relay import invariants
from relay.sim import Faults, Fact
from relay.world import World

DAY = 86_400_000
ALICE = cm.key("m-alice")
SELLER = cm.key("m-seller")
EVM = "0x" + "22" * 20
PROVER = cm.key("m-prover")


def lag(w, channel):
    return invariants.alignment(w.b, w.vault)[channel]


def test_t_minus_1_offline_nothing_moves_then_resumes(deploy, clock):
    """Five relayers, T = 3: with two online (T - 1) no certificate reaches its threshold, nothing moves; with three back it flows."""
    w = World(deploy, clock, faults=Faults(colluders=[2, 3, 4], collude_types=tuple(certs_types())))
    w.vault.deposit(ALICE, 100)
    log = w.sim.pump()
    assert not [x for x in log if x.endswith(": applied")], log
    assert w.balance(ALICE) == 0
    w.check(settled=False)
    w.sim.colluders = [3, 4]                                  # T online again
    w.settle()
    assert w.balance(ALICE) > 0


def certs_types():
    return [t.split("(")[0] for t in certs.TYPES]


def test_withhold_mint_order_deposit_waits_in_mint(deploy, clock):
    w = World(deploy, clock, faults=Faults(withhold={"MintOrder"}))
    did = w.vault.deposit(ALICE, 100)
    w.settle(settled=False)
    assert w["Mint"].get("getMint", cm.L(did)).split("|")[1] == "1"           # recorded in Mint, order issued
    assert w["Mint"].get("getOrder", cm.L(did)) != ""
    assert w.balance(ALICE) == 0 and lag(w, "mintOrders") == "lag 1"
    w.sim.withhold = set()
    w.settle()
    assert w.balance(ALICE) > 0 and lag(w, "mintOrders") == "aligned"


def scenario(w, what):
    """Alice funded and the trigger of `what`; returns the channel that lags while the type is withheld."""
    if what == "MintOrder":
        w.vault.deposit(ALICE, 50)
        return "mintOrders"
    if what == "Burn":
        w["Token"].ok(ALICE, "burnForEvm", cm.D("20"), cm.S(EVM))
        return "burns"
    if what == "ExchangeCredit":
        w["Token"].ok(ALICE, "toExchange", cm.D("20"), cm.D("0.06"))
        return "credits"
    if what == "ExchangeDebits":
        w["Token"].ok(ALICE, "toExchange", cm.D("20"), cm.D("0.06"))
        return "debits"
    raise AssertionError(what)


@pytest.mark.parametrize("what", ["MintOrder", "Burn", "ExchangeCredit", "ExchangeDebits"])
def test_withhold_each_type_nothing_moves_wrongly(what, deploy, clock):
    w = World(deploy, clock)
    w.ask(SELLER, 1000, "0.05")
    w.vault.deposit(ALICE, 100)
    w.settle()
    w.sim.withhold = {what}
    ch = scenario(w, what)
    w.sim.withhold = {what}
    w.settle(settled=False)                                     # the invariants hold with the type withheld
    assert lag(w, ch).startswith("lag"), (what, invariants.alignment(w.b, w.vault))
    w.sim.withhold = set()
    w.settle()
    assert lag(w, ch) == "aligned"


def test_reorder_duplicate_replay_done_and_state_equal(deploy, clock):
    w = World(deploy, clock, faults=Faults(reorder=True, duplicate=True, replay=True))
    w.ask(SELLER, 1000, "0.05")
    w.vault.deposit(ALICE, 100, max_cs_price="0.06")
    w.settle()
    w["Token"].ok(ALICE, "burnForEvm", cm.D("20"), cm.S(EVM))
    w["Token"].ok(ALICE, "toExchange", cm.D("10"), cm.D("0.06"))
    log = w.settle()
    again = [x for x in log if "duplicate" in x or "replay" in x]
    assert again and not [x for x in again if x.endswith(" applied")], [x for x in again if x.endswith(" applied")]
    # every repeat answers done (or is counted received for a superseding record): never applied twice
    assert all(("error: done" in x or "received" in x or "error: " in x) for x in again)
    assert not [x for x in w.settle() if ": applied" in x]
    w.check()


def test_skipped_status_change_shows_misalignment(deploy, clock):
    """Decision 18: a status change the relayers skip leaves `statuses` lagging at its targets; once relayed it aligns."""
    from relay.bridge import Relayer
    w = World(deploy, clock, faults=Faults(withhold={"RelayerStatus"}))
    w.settle(settled=False)
    a = Relayer("fault-applicant")
    w.sim.watch(a)
    w.b.reg_env.apply(a)
    w.settle(settled=False)
    assert lag(w, "statuses").startswith("lag")
    w.sim.withhold = set()
    w.settle()
    assert lag(w, "statuses") == "aligned"


def test_band_day_withheld_band_frozen(deploy, clock):
    """§3.3 item 34: without the BandDay certificate the band does not move however much traded; with it, it does."""
    w = World(deploy, clock, faults=Faults(withhold={"BandDay"}))
    w.ask(SELLER, 100_000, "0.055")
    w.vault.deposit(ALICE, 400)
    w.settle()
    g = clock.now // DAY
    w["Token"].ok(ALICE, "toExchange", cm.D("110"), cm.D("0.06"))
    w.settle()
    clock.set((g + 1) * DAY + 3_600_000)
    w.settle(settled=False)
    assert Decimal(w["Exchange"].get("getMarket").split("|")[0]) == Decimal("0.05")
    assert int(w["Exchange"].get("getMarket").split("|")[3]) == g                      # the day has not rolled
    w.sim.withhold = set()
    w.settle()
    assert Decimal(w["Exchange"].get("getMarket").split("|")[0]) == Decimal("0.055")


def test_false_claim_before_bind_refused_then_applies(deploy, clock):
    """Review M-1: a FalseClaim for a key Bonds has not bound is refused `state` (the relayer cannot be slashed on a key it never
    bonded); once the key is bound and locked the same certificate applies."""
    from relay.bridge import Relayer
    w = World(deploy, clock)
    w.settle()
    a = Relayer("late-binder")
    w.sim.watch(a)
    rid = w.b.reg_env.apply(a)
    w.sim.inject(Fact("FalseClaim", [0, a.signer(0), 0, b"\x11" * 32, PROVER, clock.now], "", ("Bonds",)))
    w.sim.silent = set()
    f = w.sim.extra[-1]
    ans = w.sim.t.relay("Bonds", w.sim.cert(f, "Bonds"))
    assert ans.startswith("error: state"), ans
    assert w["Bonds"].get("getSlash", cm.L(0)) == ""
    w.b.bond(a)
    w["Bonds"].ok(a.node, "lockBond")
    ans = w.sim.t.relay("Bonds", w.sim.cert(f, "Bonds"))
    assert ans == "applied", ans
    assert w["Bonds"].get("getSlash", cm.L(0)) != ""
