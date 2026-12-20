"""The per-slash reserve rules of Gov (plan Task 33; spec §5.9.3)."""
import certs
import contract as cm
import govenv
from govenv import DAY, VOTING, setup, slashed
from test_gov import pass_and_execute

NODE = cm.key("g-rr-node")
NODE2 = cm.key("g-rr-node2")


def test_uphold_immediate_two_thirds_by_slash_id_without_slashed(deploy, clock):
    g = setup(deploy, clock)
    pid = g.propose(0, "reserve", "4242", "uphold")                 # Gov holds no Slashed of 4242 (Bonds checks the slash)
    assert g.proposal(pid)["twoThirds"] is True
    assert g.vote_n(pid, 4) == "pending 4"
    assert g.vote(4, pid) == "passed"
    assert g.execute(pid) == "executed"                              # at passedAt, before the end of the vote
    d = g.decision(pid)
    assert d["targets"] == ["Bonds"] and d["key"] == "4242" and d["value"] == "uphold" and d["seq"] == 1
    g.refused_propose(1, "reserve", "not-a-number", "uphold", "mismatch")
    g.refused_propose(1, "reserve", cm.b58(NODE), "return", "mismatch")                 # a node wallet is no key any more: `<slashId>:r`
    g.refused_propose(1, "reserve", "4242:p", "return", "mismatch")
    cancel = g.propose(1, "reserve", "4242", "cancel")
    g.vote_n(cancel, 5)
    assert g.execute(cancel) == "executed" and g.decision(cancel)["seq"] == 2          # one subject (12, "4242") for both


def test_early_return_allowed(deploy, clock):
    g = setup(deploy, clock)
    assert slashed(g, 1, NODE) == "applied"
    pid = g.propose(0, "reserve", "1:r", "return")                         # days after the slash, no appeal checked by Gov
    g.vote_n(pid, 6)  # a recent victim still counts in N: 8, two thirds 6
    clock.advance(ms=VOTING)
    assert g.execute(pid) == "executed"
    assert g.decision(pid)["value"] == "return"
    # an early return leaves the prover's share: not "all of it", so not pooled at 30 days; the prover can still be paid
    clock.advance(days=17)
    assert govenv.slash_json(g, 1)["pooled"] is False
    g.propose(1, "reserve", "1:p", "prover")
    clock.advance(days=60)                                                     # 91 days after the arrival
    assert govenv.slash_json(g, 1)["pooled"] is True
    g.refused_propose(1, "reserve", "1:r", "return", "state")
    g.refused_propose(1, "reserve", "1:p", "prover", "state")


def test_pooling_rules_and_pool_reimburse(deploy, clock):
    g = setup(deploy, clock)
    listing = f"{cm.b58(cm.key('g-rr-payee'))}:1.500000"
    h = "0x" + certs.payload_hash(listing).hex()
    g.refused_propose(0, "reserve", "pool", "reimburse|" + h, "state")                   # nothing pooled yet
    assert slashed(g, 1, NODE) == "applied"
    clock.advance(days=89)
    assert slashed(g, 2, NODE2) == "applied"
    g.refused_propose(0, "reserve", "pool", "reimburse|" + h, "state")
    assert govenv.slash_json(g, 1)["pooled"] is False
    clock.advance(days=1)
    assert govenv.slash_json(g, 1)["pooled"] is True and govenv.slash_json(g, 2)["pooled"] is False
    g.refused_propose(0, "reserve", "1:r", "return", "state")                     # a pooled slash: refused
    g.refused_propose(0, "reserve", "1:p", "prover", "state")
    g.propose(0, "reserve", "2:r", "return")                                      # another one stays open
    pid = g.propose(1, "reserve", "pool", "reimburse|" + h)
    g.attach(pid, listing)
    g.vote_n(pid, 6)  # a recent victim still counts in N: 8, two thirds 6
    clock.advance(ms=VOTING)
    assert g.execute(pid) == "executed"
    assert g.decision(pid)["value"] == "reimburse|" + h + "|" + listing
