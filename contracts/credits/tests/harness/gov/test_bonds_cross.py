"""Gov and Bonds together (Gov fix round 1; review I-1, I-3, I-4): the decisions Gov executes, relayed to Bonds with the same copy,
and what Bonds pays. The founders of Bonds are Gov's members; Gov receives the Slashed Bonds made."""
import pathlib
import sys
from decimal import Decimal

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "bonds"))

import benv  # noqa: E402
import certs  # noqa: E402
import contract as cm  # noqa: E402
import govenv  # noqa: E402
from benv import DAY, PROVER, emitted  # noqa: E402

EVIDENCE = "0x" + "ab" * 32


def both(deploy, clock, n=7):
    """A Bonds with n bonded founders, one of them (f[0]) slashed by a FalseClaim, and a Gov with the same copy that holds the Slashed."""
    b, f = benv.linked(deploy, clock, n)
    assert b.slash(f[0], 0) == "applied"
    s, cert = b.genesis_cert(f)
    h = "0x" + certs.struct_hash("SignerSet", certs.signer_set_values(0, [r.member() for r in f], False)).hex()
    c = deploy("CsUsdcGov", {"REGISTRY_KEY": cm.b58(benv.REG), "SET0_HASH": h})
    g = govenv.G(c, b.signer, [r.member() for r in f], {}, clock)
    assert c.relay(g.relayer, cert) == "applied"
    rec = b.slash_rec(0)
    slashed = b.signer.cert("Slashed", [0, f[0].node, rec["signer"], int(rec["slashedAt"]), PROVER,
                                        int(Decimal(rec["reserveCs"]) * 10 ** 6)])
    assert c.relay(g.relayer, slashed) == "applied"
    return b, f, g


def to_bonds(b, g, pid):
    d = g.decision(pid)
    return b.decide(d["proposalId"], d["kind"], d["key"], d["value"], seq=d["seq"], executed_at=d["executedAt"])


def pay(b, pid):
    return b.c.call(b.relayer, "payReserve", cm.L(pid), cm.I(0))


def test_second_payout_decision_waits_so_bonds_loses_neither(deploy, clock):
    """I-4: a `return` still pending in Bonds and a `prover` of the same node subject: Bonds keeps only the newest pending, so Gov
    holds the second until the first is past Bonds' whole window (14 d + 1 h to arrive, 7 d pending); then both pay (return 90,000 to the csReturn, the share to the prover)."""
    b, f, g = both(deploy, clock)
    t0 = clock.now
    ret = g.propose(0, "reserve", f[0].b58, "return")
    g.vote_n(ret, 5)
    clock.set(t0 + 7 * DAY)
    prv = g.propose(1, "reserve", f[0].b58, "prover")                # its window (to day 42) reaches past the hold
    g.vote_n(prv, 5)
    clock.set(t0 + 14 * DAY)
    assert g.execute(ret) == "executed"
    assert to_bonds(b, g, ret).startswith("pending")
    g.refused_execute(prv, "time")
    clock.set(t0 + 14 * DAY + 21 * DAY + govenv.HOUR - 1)
    g.refused_execute(prv, "time")                                  # 21 d + 1 h: Bonds' whole window
    clock.advance(ms=1)
    assert g.execute(prv) == "executed"
    assert to_bonds(b, g, prv).startswith("pending")
    res = pay(b, ret)
    assert res["ok"] and emitted(res) == [(cm.b58(f[0].ret), Decimal(90000))]
    clock.advance(days=7)
    res = pay(b, prv)
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]
    assert b.c.get("getReserve").startswith("0.000000|0.000000")


def test_early_return_then_auto_prover_pays_the_share(deploy, clock):
    """I-1: an early return leaves the share: Gov does not pool at 30 days, makes the automatic prover, and Bonds pays the 10 %."""
    b, f, g = both(deploy, clock)
    t0 = clock.now
    ret = g.propose(0, "reserve", f[0].b58, "return")
    g.vote_n(ret, 5)
    clock.set(t0 + 14 * DAY)
    assert g.execute(ret) == "executed"
    assert to_bonds(b, g, ret).startswith("pending")
    clock.set(t0 + 30 * DAY)
    g.propose(2, "param", "swapFee", "0.001")                      # any call runs the lazy step
    auto = [p for p in (g.proposal(i) for i in range(4)) if p and p["value"] == "prover"]
    assert len(auto) == 1 and g.c.getj("getState")["records"] >= 2
    assert json_slash(g)["pooled"] is False
    g.vote_n(auto[0]["id"], 5)
    clock.advance(ms=govenv.VOTING)
    assert g.execute(auto[0]["id"]) == "executed"
    assert to_bonds(b, g, auto[0]["id"]).startswith("pending")
    assert pay(b, ret)["ok"]
    clock.advance(days=7)
    res = pay(b, auto[0]["id"])
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]


def json_slash(g):
    return govenv.slash_json(g, 0)


def test_prover_after_an_upheld_appeal_is_not_pooled_at_90_days(deploy, clock):
    """I-3: the appeal on day 29, the uphold on day 76; the manual prover executes on day 90 (Gov pooled at arrival + 90 d before
    the fix and refused it); Gov pools 90 days after the uphold and Bonds pays the share."""
    b, f, g = both(deploy, clock)
    t0 = clock.now
    clock.set(t0 + 29 * DAY)
    b.c.ok(f[0].node, "appeal", cm.L(0), cm.S(EVIDENCE))
    clock.set(t0 + 76 * DAY)
    up = g.propose(0, "reserve", "0", "uphold")
    prv = g.propose(1, "reserve", f[0].b58, "prover")
    g.vote_n(up, 5)
    g.vote_n(prv, 5)
    assert g.execute(up) == "executed"
    assert to_bonds(b, g, up) == "applied"
    clock.set(t0 + 90 * DAY)
    assert json_slash(g)["pooled"] is False
    assert g.execute(prv) == "executed"
    assert to_bonds(b, g, prv).startswith("pending")
    clock.advance(days=7)
    res = pay(b, prv)
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]
    clock.set(t0 + 166 * DAY)
    assert json_slash(g)["pooled"] is True
