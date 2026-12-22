"""One epoch across the ten contracts (plan Task 34; spec §5.7.4, §5.9.2, §5.10): the buyback slices fill the pot; Mint, Attest
and Tally close the epoch and their Participation (source 9, 5, 6) reaches Rewards; the members' Payees reach Rewards;
closeAccounting writes the Payout parts, which go to Exchange (it credits the wallets' claims); a member that did not sign Mint's
certificates is flagged for low participation (source 10, reason 1) and Registry makes it Inactive."""
import json
from decimal import Decimal

import contract as cm
from relay.bridge import T0, Relayer
from relay.world import World

import aenv  # noqa: E402  (the attest env: its directory is on the path once relay.bridge is imported)

DAY = 86_400_000
EPOCH = 7 * DAY
ALICE = cm.key("m-alice")
SELLER = cm.key("m-seller")
VERSION = "1.0.0"


def to_epoch_end(w, epoch=0, plus=0):
    """The clock at the end of `epoch` (plus ms), the relayers working on the way."""
    left = T0 + (epoch + 1) * EPOCH + plus - w.clock.now
    assert left > 0
    return w.advance(hours=left // 3_600_000) + ([] if left % 3_600_000 == 0 else _ms(w, left % 3_600_000))


def _ms(w, ms):
    w.clock.advance(ms=ms)
    return w.sim.pump()


def daily_reports(w, until_ms, rid):
    """Every member attests the participation report of the day before, each day, until the clock reaches until_ms (the work
    Attest expects of a member); the relayers pump after each day."""
    log = []
    while w.clock.now + DAY <= until_ms:
        log += w.advance(days=1)
        day = w.clock.now // DAY - 1
        for r in w.b.relayers:
            w["Attest"].ok(r.node, "attest", cm.L(day + 1), cm.S("conditions"), cm.S(f"{rid}:1111"), cm.S(VERSION))
            w["Attest"].ok(r.node, "attest", cm.L(day), cm.S("participation"), cm.S(aenv.report(day, [1, 2, 3])), cm.S(VERSION))
    left = until_ms - w.clock.now
    if left > 0:
        w.clock.advance(ms=left)
        log += w.sim.pump()
    return log


def tick_closers(w):
    """Attest and Tally close their epoch at their next successful call (their lazy step): a member's participation report
    and a voter's registration."""
    day = w.clock.now // DAY - 1
    w["Attest"].ok(w.b.relayers[0].node, "attest", cm.L(day), cm.S("participation"), cm.S(aenv.report(day, [1, 2, 3])), cm.S(VERSION))
    w["Tally"].ok(cm.key(f"m-voter-tick-{w.clock.now}"), "registerVoter")


def activity(w, n=3):
    ref, floor, ceil = w["Exchange"].get("getMarket").split("|")[:3]
    w.ask(SELLER, 1000, ceil)                                     # the band has moved with the days: ask at its ceiling
    for i in range(n):
        w.vault.deposit(cm.key(f"m-user-{i}"), 100, max_cs_price=ceil)
    w.settle()


def test_epoch_participation_payees_payout_to_exchange(deploy, clock):
    w = World(deploy, clock)
    # epoch 0 is the genesis epoch: the founders' statuses reached Rewards after t0, so nobody is a member "since before" it and it
    # pays nobody; the work of epoch 1 is what is paid
    w.advance(hours=(T0 + EPOCH + 3_600_000 - clock.now) // 3_600_000)
    activity(w)
    applicant = Relayer("epoch-applicant")                        # the conditions every member attests each day are its
    w.sim.watch(applicant)
    rid = w.b.reg_env.apply(applicant)
    w.settle()
    log = daily_reports(w, T0 + 2 * EPOCH + 2 * 3_600_000, rid)
    tick_closers(w)
    log += w.sim.pump()
    got = {x for x in log if x.startswith("Participation 1:") and x.endswith("-> Rewards: applied")}
    assert {"Participation 1:5 -> Rewards: applied", "Participation 1:9 -> Rewards: applied"} <= got, log
    acc = json.loads(w["Rewards"].get("getAccounting", cm.L(1)))
    assert acc["sources"] & 3 == 3 and acc["closed"] == 0
    # the node API reading of each member: its payees (wallet, whole CS)
    for i, r in enumerate(w.b.relayers):
        w.sim.payees[(1, r.b58)] = [(cm.key(f"m-payee-{i}-{k}"), 10 * (k + 1)) for k in range(2)]
    log = w.advance(days=2)
    assert len([x for x in log if x.startswith("Payees 1:") and x.endswith("-> Rewards: applied")]) == len(w.b.relayers), [x for x in log if "Payees" in x]
    assert w["Rewards"].ok(cm.key("m-anyone"), "closeAccounting", cm.L(1)) == "done"
    acc = json.loads(w["Rewards"].get("getAccounting", cm.L(1)))
    assert acc["closed"] == 1 and acc["eligible"] == len(w.b.relayers) and acc["parts"] >= 1, acc
    ppb = 0
    for j in range(acc["parts"]):
        p = json.loads(w["Rewards"].get("getPayout", cm.L(1), cm.I(j)))
        ppb += sum(int(e.split(":")[1]) for e in p["payload"].split(","))
    assert 0 < ppb <= 10 ** 9
    log = w.settle()
    assert [x for x in log if x.startswith("Payout 1:") and x.endswith("-> Exchange: applied")], log
    assert w["Exchange"].get("getPot", cm.L(1))


def test_low_participation_flag_reaches_registry_as_inactive(deploy, clock):
    """Relayer 4 signs none of Mint's certificates in epoch 0 (done 0 of expected N): Rewards raises its participation flag at
    the next call after the close (source 10, reason 1), the relayers certify it, Registry makes relayer 4 Inactive; channels aligned."""
    w = World(deploy, clock)
    w.sim.silent = {4}
    activity(w)
    to_epoch_end(w, 0, plus=2 * 3_600_000)
    tick_closers(w)
    w.sim.pump()
    for i, r in enumerate(w.b.relayers):
        w.sim.payees[(0, r.b58)] = [(cm.key(f"m-payee-{i}"), 10)]
    w.advance(days=2)
    assert w["Rewards"].ok(cm.key("m-anyone"), "closeAccounting", cm.L(0)) == "done"
    w.sim.silent = set()
    tick = Relayer("tick")
    w.sim.watch(tick)
    w.b.reg_env.apply(tick)                               # a status to Rewards: its lazy step raises the flag
    log = w.settle()
    assert any(x.startswith("RelayerFlag 10:") and x.endswith("-> Registry: applied") for x in log), log
    rid = next(i for i in range(5) if json.loads(w["Registry"].get("getRelayer", cm.L(i)))["nodeWallet"] == w.b.relayers[4].b58)
    assert json.loads(w["Registry"].get("getRelayer", cm.L(rid)))["status"] == "Inactive"
