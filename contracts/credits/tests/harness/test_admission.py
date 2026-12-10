"""Community voters and admission after activation (§5.4 registerVoter, voteApplication, activate;
§5.8 voters; §8.5 steps 5-6; D18, D19, D20). Three founders in Normal (N = 3, T = 2), applicant R4,
community voters V1..V6 registered before the application and attested eligible."""
import pytest

import bridge as bm
from bridge import (DAY_MS, B, L, S, apply_relayer, attest, attest_voters, b58, conditions_payload, day_of,
                    voter_key)

VOTERS = [f"V{i}" for i in range(1, 7)]


def open_ids(b) -> list:
    return [r["id"] for r in b.getj("getRelayers") if r["status"] in ("Applied", "Active", "Inactive")]


def attest_conditions(b, rels, subject, value="111"):
    """T relayers of rels attest today's conditions: subject value, everyone else open 111."""
    today = day_of(b.get("getTime"))
    ids = open_ids(b)
    for a in rels[:b.getj("getThresholds")["t"]]:
        attest(b, a, today, "conditions", conditions_payload(ids, {i: "111" for i in ids} | {subject.id: value}, a.id))


def register(b, name) -> int:
    return b.ok(voter_key(name), "registerVoter")


def application(b, rel) -> dict:
    return b.getj("getApplication", L(rel.id))


def vote(b, who: bytes, rel, yes=True):
    return b.ok(who, "voteApplication", L(rel.id), B(yes))


def vote_fails(b, who: bytes, rel, prefix, yes=True):
    return b.fails(who, "voteApplication", L(rel.id), B(yes), prefix=prefix)


def setup(b, clock, *, values=None, applicant_as_voter=False):
    """Normal with R0-R2; V1..V6 registered and attested (values: name -> E, default all 1); one
    minute later R4 applies and its conditions are accepted true today. Returns (rels, r4)."""
    rels = bm.normal(b, clock, 3)
    r4 = bm.make_relayers(5)[4]
    entries = {}
    for name in VOTERS:
        register(b, name)
        entries[voter_key(name)] = (values or {}).get(name, "1")
    if applicant_as_voter:
        b.ok(r4.node, "registerVoter")
        entries[r4.node] = "1"
    assert attest_voters(b, rels[:2], entries) == ["accepted"]
    clock.advance(minutes=1)                                   # registered strictly before appliedAt
    apply_relayer(b, r4)
    attest_conditions(b, rels, r4)
    return rels, r4


def test_admitted_when_both_thirds_reached(bridge, clock):
    """D19: N = 3 → ceil(3/3) = 1 relayer yes; E = 3 + 6 = 9 → 3 yes in all. Two yes (one of them a
    relayer's) are not enough; the third passes, and activate makes R4 Active."""
    rels, r4 = setup(bridge, clock)
    a = application(bridge, r4)
    assert (a["n"], a["e"], a["needRelayers"], a["needTotal"]) == (3, 9, 1, 3)
    assert a["voteEnd"] == a["appliedAt"] + 14 * DAY_MS
    vote(bridge, voter_key("V1"), r4)
    vote(bridge, rels[0].node, r4)
    a = application(bridge, r4)
    assert (a["yesRelayers"], a["yesTotal"], a["passes"], a["passedAt"]) == (1, 2, False, 0)
    bridge.fails(rels[1].node, "activate", L(r4.id), prefix="vote")
    vote(bridge, voter_key("V2"), r4, yes=False)                 # a no counts for nothing
    bridge.fails(rels[1].node, "activate", L(r4.id), prefix="vote")
    vote(bridge, voter_key("V3"), r4)
    a = application(bridge, r4)
    assert (a["yesTotal"], a["votesNo"], a["passes"]) == (3, 1, True) and a["passedAt"] == clock.now
    assert bridge.ok(rels[1].node, "activate", L(r4.id)) == "Active"
    rec = bridge.getj("getRelayer", L(r4.id))
    assert rec["status"] == "Active" and rec["founder"] is False
    assert bridge.getj("getThresholds")["n"] == 4
    bridge.fails(rels[1].node, "activate", L(r4.id), prefix="state")


def test_voter_registered_after_application_not_counted(bridge, clock):
    """Finding 5c: V7 registers after R4 applied; even attested eligible it neither votes nor counts in E."""
    rels, r4 = setup(bridge, clock)
    register(bridge, "V7")
    clock.advance(days=1)
    entries = {voter_key(n): "1" for n in VOTERS + ["V7"]}
    assert attest_voters(bridge, rels[:2], entries) == ["accepted"]
    assert bridge.getj("getVoter", S(b58(voter_key("V7"))))["eligible"] == 1
    m = vote_fails(bridge, voter_key("V7"), r4, "vote")
    assert "after the application" in m
    assert application(bridge, r4)["e"] == 9


def test_ineligible_voter_cannot_vote(bridge, clock):
    """Only voters with an accepted eligibility true vote: V5 unknown (u), V6 accepted false (by
    more than half of the active relayers), V8 not registered. E counts the 4 eligible ones."""
    rels, r4 = setup(bridge, clock, values={"V5": "u", "V6": "0"})
    assert bridge.getj("getVoter", S(b58(voter_key("V5"))))["eligible"] == -1
    assert bridge.getj("getVoter", S(b58(voter_key("V6"))))["eligible"] == 0
    vote_fails(bridge, voter_key("V5"), r4, "vote")
    vote_fails(bridge, voter_key("V6"), r4, "vote")
    vote_fails(bridge, voter_key("V8"), r4, "vote")
    assert application(bridge, r4)["e"] == 3 + 4
    vote(bridge, voter_key("V1"), r4)


def test_vote_own_application_refused(bridge, clock):
    """Review focus 5: R4's node wallet, a registered eligible voter before applying, cannot vote on
    its own application."""
    rels, r4 = setup(bridge, clock, applicant_as_voter=True)
    assert bridge.getj("getVoter", S(b58(r4.node)))["eligible"] == 1
    m = vote_fails(bridge, r4.node, r4, "vote")
    assert "own application" in m


def test_vote_once_final(bridge, clock):
    """One vote per wallet, final: a voter's and a relayer's second vote are refused."""
    rels, r4 = setup(bridge, clock)
    vote(bridge, voter_key("V1"), r4, yes=False)
    vote_fails(bridge, voter_key("V1"), r4, "vote")
    vote(bridge, rels[0].node, r4)
    vote_fails(bridge, rels[0].node, r4, "vote", yes=False)
    a = application(bridge, r4)
    assert (a["votesNo"], a["votesYesRelayers"], a["votesYesVoters"]) == (1, 1, 0)


def test_rejected_after_14_days(bridge, clock):
    """D19, L2: without a pass by voteEnd, activate marks the application Rejected; withdrawBond 7
    days later credits the bond to csReturn and compacts the record."""
    rels, r4 = setup(bridge, clock)
    vote(bridge, rels[0].node, r4)                              # 1 of 3 in all: not passed
    end = application(bridge, r4)["voteEnd"]
    clock.set(end - 1)
    bridge.fails(rels[0].node, "activate", L(r4.id), prefix="vote")
    clock.set(end)
    vote_fails(bridge, voter_key("V1"), r4, "time")
    assert bridge.ok(rels[0].node, "activate", L(r4.id)) == "Rejected"
    rec = bridge.getj("getRelayer", L(r4.id))
    assert rec["status"] == "Rejected" and rec["slot"] == -1
    assert application(bridge, r4)["rejectedAt"] == end
    bridge.fails(r4.node, "withdrawBond", prefix="time")
    bridge.pay_fails(r4.node, "100000", "bond", "state")       # a Rejected record still holds its bond
    clock.advance(days=7)
    bridge.ok(r4.node, "withdrawBond")
    assert bm.Decimal(bridge.get("getCsClaimable", S(b58(r4.csreturn)))) == bm.Decimal("100000")
    assert bridge.get("getRelayer", L(r4.id)) == ""
    bridge.accounts()
    r = bridge.pay(r4.node, "100000", "bond")                   # compacted: it may apply again (new signer, M1)
    assert r["ok"], r["error"]
    w, s = bm.bind_sigs(r4, bridge.get("getApplyNonce", S(b58(r4.node))))
    bridge.fails(r4.node, "applyRelayer", S(r4.evm_wallet.address.lower()), S(r4.evm_signer.address.lower()),
                 S(b58(r4.csreturn)), S(r4.url), S(r4.api), S("v1"), S(w), S(s), prefix="address")


def test_rejected_bond_not_withdrawn_compacted_lazily(bridge, clock):
    """Task 18: a Rejected record whose bond is not withdrawn is compacted by the lazy update of any
    call 30 days after the rejection, its bond credited to csReturn; getBounds counts it until then."""
    rels, r4 = setup(bridge, clock)
    end = application(bridge, r4)["voteEnd"]
    clock.set(end)
    assert bridge.ok(rels[0].node, "activate", L(r4.id)) == "Rejected"
    b = bridge.getj("getBounds")
    assert b["relayers"] == {"size": 4, "bound": 64} and b["applications"] == {"size": 0, "bound": 8}
    clock.set(end + 30 * DAY_MS - 1)
    bridge.ok(rels[0].node, "updateStatus", L(rels[0].id))
    assert bridge.getj("getRelayer", L(r4.id))["status"] == "Rejected"
    clock.set(end + 30 * DAY_MS)
    bridge.ok(rels[0].node, "updateStatus", L(rels[0].id))
    assert bridge.get("getRelayer", L(r4.id)) == ""
    assert bm.Decimal(bridge.get("getCsClaimable", S(b58(r4.csreturn)))) == bm.Decimal("100000")
    assert bridge.getj("getBounds")["relayers"]["size"] == 3
    bridge.fails(r4.node, "withdrawBond", prefix="not relayer")
    bridge.accounts()


def test_vote_clock_stops_while_paused(bridge, clock):
    """Finding 9: a 2-day pause during the vote moves voteEnd by 2 days; activate is refused while
    paused, voteApplication is not."""
    rels, r4 = setup(bridge, clock)
    end = application(bridge, r4)["voteEnd"]
    bridge.ok(rels[0].node, "pause", S("test"))
    vote(bridge, voter_key("V1"), r4)
    bridge.fails(rels[0].node, "activate", L(r4.id), prefix="paused")
    clock.advance(days=2)
    nonce = bridge.getj("getState")["pause"]["nonce"]
    for r in rels:
        bridge.ok(r.node, "approveUnpause", L(nonce), B(False))
    assert application(bridge, r4)["voteEnd"] == end + 2 * DAY_MS


def test_activate_waits_for_fresh_conditions(bridge, clock):
    """§8.5 step 6, Decision 23: the vote passes with conditions accepted 3 days ago → passedAt is
    recorded, R4 stays Applied ("passed"); once today's conditions are accepted true → Active."""
    rels, r4 = setup(bridge, clock)
    clock.advance(days=3)
    for who in (voter_key("V1"), voter_key("V2"), rels[0].node):
        vote(bridge, who, r4)
    passed = application(bridge, r4)["passedAt"]
    assert passed == clock.now
    assert bridge.ok(rels[2].node, "activate", L(r4.id)) == "passed"
    assert bridge.getj("getRelayer", L(r4.id))["status"] == "Applied"
    attest_conditions(bridge, rels, r4)
    assert bridge.getj("getConditions", L(r4.id))["acceptedDay"] == day_of(clock.now)
    assert bridge.ok(rels[2].node, "activate", L(r4.id)) == "Active"
    assert application(bridge, r4)["passedAt"] == passed


def test_new_signer_set_on_activation(bridge, clock):
    """Requirement d: the admission records signer set 1 (nonce + 1) with the 4 Active relayers,
    sorted by signer, freezeFounders true."""
    rels, r4 = setup(bridge, clock)
    for who in (voter_key("V1"), voter_key("V2"), rels[0].node):
        vote(bridge, who, r4)
    assert bridge.ok(r4.node, "activate", L(r4.id)) == "Active"
    s = bridge.getj("getSignerSet", L(1))
    assert len(s["signers"]) == 4 and s["signers"] == sorted(s["signers"])
    assert r4.evm_signer.address.lower() in s["signers"] and b58(r4.node) in s["nodeWallets"]
    assert s["freezeFounders"] is True and bridge.getj("getState")["signerNonce"] == 1


def test_bootstrap_applicant_gets_vote_end(bridge, clock):
    """Requirement a and fix round 1: an applicant still Applied when the link makes the state Normal
    gets its vote from then (voteStart = link time, 14 days). Voters registered before the link count
    even though they registered after its Bootstrap application, so the relayers alone do not admit it
    (D18: after activation the community votes); a voter registered after the link does not count.
    registerVoter is open in Bootstrap."""
    rels = bm.make_relayers(4)
    bm.bootstrap(bridge, clock, rels[:3], activate=False)
    clock.advance(minutes=1)
    apply_relayer(bridge, rels[3])
    clock.advance(minutes=1)
    for name in ("V1", "V2", "V3"):                             # after the application, before Normal
        register(bridge, name)
    bridge.ok(rels[0].node, "activateBootstrap")
    assert bridge.getj("getRelayer", L(rels[3].id))["status"] == "Applied"
    assert application(bridge, rels[3])["voteEnd"] == 0
    clock.advance(hours=2)
    bm.link(bridge, clock, rels[:3])
    start = clock.now
    a = application(bridge, rels[3])
    assert (a["voteStart"], a["voteEnd"]) == (start, start + 14 * DAY_MS)
    clock.advance(minutes=1)
    register(bridge, "V4")                                     # after the vote started
    entries = {voter_key(n): "1" for n in ("V1", "V2", "V3", "V4")}
    assert attest_voters(bridge, rels[:2], entries) == ["accepted"]
    a = application(bridge, rels[3])
    assert (a["n"], a["e"], a["needRelayers"], a["needTotal"]) == (3, 6, 1, 2)
    vote(bridge, rels[0].node, rels[3])
    assert application(bridge, rels[3])["passes"] is False     # one relayer alone is not enough
    bridge.fails(rels[1].node, "activate", L(rels[3].id), prefix="vote")
    vote_fails(bridge, voter_key("V4"), rels[3], "vote")
    vote(bridge, voter_key("V1"), rels[3])
    assert application(bridge, rels[3])["passes"] is True
    attest_conditions(bridge, rels[:3], rels[3])
    assert bridge.ok(rels[1].node, "activate", L(rels[3].id)) == "Active"


def test_voters_attestation_and_getters(bridge, clock):
    """§5.8 voters: positive at T (2 of 3), negative at more than half (2 of 3); a voters chunk
    again is a repeat (no `limit`), another payload `limit`; getVoters lists the registered voters."""
    rels = bm.normal(bridge, clock, 3)
    slots = [register(bridge, n) for n in ("V1", "V2")]
    assert slots == [0, 1]
    bridge.fails(voter_key("V1"), "registerVoter", prefix="state")
    entries = {voter_key("V1"): "1", voter_key("V2"): "0"}
    [p] = bm.voters_payloads(entries)
    today = day_of(clock.now)
    assert attest(bridge, rels[0], today, "voters", p) == "pending 1"
    assert attest(bridge, rels[0], today, "voters", p) == "pending 1"          # repeat
    [other] = bm.voters_payloads({voter_key("V1"): "0", voter_key("V2"): "0"})
    bridge.fails(rels[0].node, "attest", L(today), S("voters"), S(other), S("v1"), prefix="limit")
    assert attest(bridge, rels[1], today, "voters", p) == "accepted"
    vs = bridge.getj("getVoters", bm.I(0), bm.I(100))
    assert [(v["slot"], v["eligible"]) for v in vs] == [(0, 1), (1, 0)]
    assert vs[0]["wallet"] == b58(voter_key("V1"))
    assert bridge.getj("getVoter", S(b58(voter_key("V1"))))["lastPositiveDay"] == today
    assert bridge.get("getVoter", S(b58(voter_key("V9")))) == ""
    bridge.fails(rels[0].node, "attest", L(today - 2), S("voters"), S(p), S("v1"), prefix="time")
    bridge.fails(rels[2].node, "attest", L(today), S("voters"), S("0|1|" + b58(voter_key("V1")) + ":x"),
                 S("v1"), prefix="mismatch")


def test_rels7_fixture(bridge, rels7):
    """F15: rels7 = three founders and four relayers admitted through admit(): 7 Active, set of 7."""
    assert len(rels7) == 7
    assert bridge.getj("getThresholds")["n"] == 7
    assert len(bridge.getj("getSignerSet", L(-1))["signers"]) == 7
