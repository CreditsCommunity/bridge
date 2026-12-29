"""Gov and Bonds together (Gov fix round 2; reviews I-1 to I-4, N-1 to N-3): the decisions Gov executes, relayed to Bonds with the same copy,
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


def relay_slashed(b, g, f, sid):
    """Gov receives the Slashed of slash sid of Bonds."""
    rec = b.slash_rec(sid)
    node = next(r for r in f if r.b58 == rec["nodeWallet"])
    slashed = b.signer.cert("Slashed", [sid, node.node, rec["signer"], int(rec["slashedAt"]), PROVER,
                                        int(Decimal(rec["reserveCs"]) * 10 ** 6)])
    assert g.c.relay(g.relayer, slashed) == "applied"


def both(deploy, clock, n=7):
    """A Bonds with n bonded founders, one of them (f[0]) slashed by a FalseClaim, and a Gov with the same copy that holds the Slashed."""
    b, f = benv.linked(deploy, clock, n)
    assert b.slash(f[0], 0) == "applied"
    s, cert = b.genesis_cert(f)
    h = "0x" + certs.struct_hash("SignerSet", certs.signer_set_values(0, [r.member() for r in f], False)).hex()
    c = deploy("CsUsdcGov", {"REGISTRY_KEY": cm.b58(benv.REG), "SET0_HASH": h})
    g = govenv.G(c, b.signer, [r.member() for r in f], {}, clock)
    assert c.relay(g.relayer, cert) == "applied"
    relay_slashed(b, g, f, 0)
    return b, f, g


def to_bonds(b, g, pid):
    d = g.decision(pid)
    return b.decide(d["proposalId"], d["kind"], d["key"], d["value"], seq=d["seq"], executed_at=d["executedAt"])


def pay(b, pid):
    return b.c.call(b.relayer, "payReserve", cm.L(pid), cm.I(0))


def auto_prover(g, key):
    """The newest automatic prover proposal of key (creator nobody)."""
    found = [p for p in (g.proposal(i) for i in range(12)) if p and p["value"] == "prover" and p["key"] == key]
    assert found
    return found[-1]["id"]


def json_slash(g, sid=0):
    return govenv.slash_json(g, sid)


def test_return_and_prover_of_one_slash_pass_together_and_both_pay(deploy, clock):
    """N-2: a `return` and a `prover` of one slash pass together and execute the same day: they are two subjects, nothing waits
    (the Gov hold is gone), and Bonds pays 90,000 to the csReturn and 10,000 to the prover."""
    b, f, g = both(deploy, clock)
    t0 = clock.now
    ret = g.propose(0, "reserve", "0:r", "return")
    prv = g.propose(1, "reserve", "0:p", "prover")
    g.vote_n(ret, 5)
    g.vote_n(prv, 5)
    clock.set(t0 + 14 * DAY)
    assert g.execute(ret) == "executed"
    assert g.execute(prv) == "executed"
    assert to_bonds(b, g, ret).startswith("pending")
    assert to_bonds(b, g, prv).startswith("pending")
    clock.advance(days=7)
    res = pay(b, ret)
    assert res["ok"] and emitted(res) == [(cm.b58(f[0].ret), Decimal(90000))]
    res = pay(b, prv)
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]
    assert b.c.get("getReserve").startswith("0.000000|0.000000")


def test_early_return_then_auto_prover_pays_the_share(deploy, clock):
    """I-1: an early return leaves the share: Gov does not pool at 30 days, makes the automatic prover, and Bonds pays the 10 %."""
    b, f, g = both(deploy, clock)
    t0 = clock.now
    ret = g.propose(0, "reserve", "0:r", "return")
    g.vote_n(ret, 5)
    clock.set(t0 + 14 * DAY)
    assert g.execute(ret) == "executed"
    assert to_bonds(b, g, ret).startswith("pending")
    clock.set(t0 + 30 * DAY)
    g.propose(2, "param", "swapFee", "0.001")                      # any call runs the lazy step
    auto = auto_prover(g, "0:p")
    assert json_slash(g)["pooled"] is False
    g.vote_n(auto, 5)
    clock.advance(ms=govenv.VOTING)
    assert g.execute(auto) == "executed"
    assert to_bonds(b, g, auto).startswith("pending")
    assert pay(b, ret)["ok"]
    clock.advance(days=7)
    res = pay(b, auto)
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]


def test_auto_prover_after_a_late_uphold_is_paid_despite_the_relay_delay(deploy, clock):
    """N-1 (the review's I-3 case): appeal on day 29, `uphold` executed in Gov on day 80 (Bonds applies it at once and records its
    executedAt as the pooling date's start). Gov re-arms the automatic prover (made day 110, executed day 124), the relayers deliver
    it on day 125 and Bonds applies it on day 132: past slashedAt/appealAt + 90 d (day 119, the old guard that judged the application
    time), before the uphold + 90 d (day 170) Gov and Bonds both use. It is paid."""
    b, f, g = both(deploy, clock)
    t0 = clock.now
    clock.set(t0 + 29 * DAY)
    b.c.ok(f[0].node, "appeal", cm.L(0), cm.S(EVIDENCE))
    clock.set(t0 + 79 * DAY)
    up = g.propose(0, "reserve", "0", "uphold")
    g.vote_n(up, 5)
    clock.set(t0 + 80 * DAY)
    assert g.execute(up) == "executed"
    assert to_bonds(b, g, up) == "applied"
    assert b.slash_rec(0)["appealAt"] == str(t0 + 80 * DAY)
    clock.set(t0 + 110 * DAY)
    g.propose(2, "param", "swapFee", "0.001")                      # the lazy step: the automatic prover, re-armed by the uphold
    auto = auto_prover(g, "0:p")
    assert g.proposal(auto)["votingEnd"] == t0 + 110 * DAY + govenv.VOTING
    g.vote_n(auto, 5)
    clock.advance(ms=govenv.VOTING)
    assert g.execute(auto) == "executed"                          # day 124
    clock.advance(days=1)                                         # the relayers are a day late
    assert to_bonds(b, g, auto).startswith("pending")
    clock.advance(days=7)                                         # applied on day 132, past day 119
    assert clock.now > t0 + 119 * DAY
    res = pay(b, auto)
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]
    assert json_slash(g)["pooled"] is False and clock.now < t0 + 170 * DAY


def test_late_prover_past_the_pooling_date_is_refused_and_the_pool_never_reaches_the_node(deploy, clock):
    """M-2, N-1: a `prover` and a `return` Gov executes after day 90 (Gov refuses them at propose and execute; a proposal made
    earlier and executed on day 90 is refused at execution) never reach the node; and a decision with executedAt on day 90
    that a stale relayer still delivers is dropped by Bonds when applied: the pooled CS stays in the reserve for a reimburse."""
    b, f, g = both(deploy, clock)
    t0 = clock.now
    ret = g.propose(0, "reserve", "0:r", "return")
    prv = g.propose(1, "reserve", "0:p", "prover")
    g.vote_n(ret, 5)
    g.vote_n(prv, 5)
    clock.set(t0 + 90 * DAY)
    assert json_slash(g)["pooled"] is True
    g.refused_execute(ret, "state")                                # Gov: pooled
    g.refused_execute(prv, "state")
    g.refused_propose(2, "reserve", "0:r", "return", "state")
    # a stale decision (executedAt on day 90, as if Gov had executed it) is judged by Bonds as well
    assert b.decide(77, 12, "0:r", "return", executed_at=clock.now).startswith("pending")
    clock.advance(days=7)
    assert b.c.fails(b.relayer, "payReserve", cm.L(77), cm.I(0), prefix="state") == "state: payout"
    assert b.c.get("getReserve").startswith("100000.000000|10000.000000")


def test_two_slashes_of_one_node_are_paid_by_their_own_keys(deploy, clock):
    """Two lives of one node wallet: slash 0 settles (return and prover), the node rebonds and is slashed again (slash 1). Gov
    proposes per slash (`0:p`, `1:p`): the automatic prover of slash 1 is its own, and Bonds pays slash 1's share to the prover."""
    b, f, g = both(deploy, clock)
    t0 = clock.now
    ret = g.propose(0, "reserve", "0:r", "return")
    prv = g.propose(1, "reserve", "0:p", "prover")
    g.vote_n(ret, 5)
    g.vote_n(prv, 5)
    clock.set(t0 + 14 * DAY)
    assert g.execute(ret) == "executed" and g.execute(prv) == "executed"
    assert to_bonds(b, g, ret).startswith("pending") and to_bonds(b, g, prv).startswith("pending")
    clock.advance(days=7)
    assert pay(b, ret)["ok"] and pay(b, prv)["ok"]
    assert b.bond(f[0]) == {}                                     # settled: f[0] may bond again
    b.pay(f[0])
    b.bind(f[0], 3, 3)
    b.c.ok(f[0].node, "lockBond")
    assert b.slash(f[0], 1, key=3) == "applied"
    relay_slashed(b, g, f, 1)
    t1 = clock.now
    clock.set(t1 + 30 * DAY)
    g.propose(2, "param", "swapFee", "0.001")
    auto = auto_prover(g, "1:p")
    assert g.proposal(auto)["key"] == "1:p"
    g.vote_n(auto, 5)
    clock.advance(ms=govenv.VOTING)
    assert g.execute(auto) == "executed"
    assert to_bonds(b, g, auto).startswith("pending")
    clock.advance(days=7)
    res = pay(b, auto)
    assert res["ok"] and emitted(res) == [(cm.b58(PROVER), Decimal(10000))]


def test_two_reimbursements_of_one_key_spaced_by_gov_are_both_paid(deploy, clock):
    """Review I-1: Bonds keeps the newest pending decision of a subject (`12:pool`). Gov refuses a second reimburse for the key (at propose and at execute) for
    21 d + 1 h after the first executed, so the first is applied before the second arrives: both pay."""
    b, f, g = both(deploy, clock)
    t0 = clock.now
    clock.set(t0 + 90 * DAY)                                       # slash 0 is pooled: `pool` is proposable
    w1, w2 = cm.key("g-cross-payee-1"), cm.key("g-cross-payee-2")
    l1, l2 = f"{cm.b58(w1)}:30000.000000", f"{cm.b58(w2)}:20000.000000"

    def listing(text):
        return "reimburse|0x" + certs.payload_hash(text).hex()

    p1 = g.propose(0, "reserve", "pool", listing(l1))
    g.propose(2, "reserve", "pool", listing(l2))                           # an unvoted one beside it blocks nothing, and fails
    g.attach(p1, l1)
    g.vote_n(p1, 5)
    clock.advance(ms=govenv.VOTING)
    assert g.execute(p1) == "executed"
    e1 = clock.now
    assert to_bonds(b, g, p1).startswith("pending")
    clock.set(e1 + 21 * DAY + govenv.HOUR - 1)
    g.refused_propose(1, "reserve", "pool", listing(l2), "state")           # inside the window
    clock.advance(ms=1)
    p2 = g.propose(1, "reserve", "pool", listing(l2))
    g.attach(p2, l2)
    g.vote_n(p2, 5)
    clock.advance(ms=govenv.VOTING)
    assert g.execute(p2) == "executed"
    assert to_bonds(b, g, p2).startswith("pending")
    res = pay(b, p1)
    assert res["ok"] and emitted(res) == [(cm.b58(w1), Decimal(30000))]
    clock.advance(days=7)
    res = pay(b, p2)
    assert res["ok"] and emitted(res) == [(cm.b58(w2), Decimal(20000))]
