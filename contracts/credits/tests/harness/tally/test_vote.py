"""Tally's voters and the community vote on the executor (plan Task 29; spec §5.9.2, D18, D19): `registerVoter` in every
state with 1,024 slots and eviction, a voter with an open vote never evicted, who may vote (strictly before voteStart,
eligible now, a member as a relayer), one vote per wallet, the thirds rule, the rejection at voteEnd, the VoteOutcome
record on the `voteOutcomes` source end and the certificate types.

Fourteen members: T = 7, the majority 8. A vote needs ceil(14/3) = 5 member yes and ceil(E/3) yes in all, E the eligible
voters registered before voteStart plus the members.
"""
import certs
import contract as cm
import tallyenv
from tallyenv import DAY, VOTE_MS, Y, setup, voter_key, deploy_tally


def unlinked(deploy, clock, n=14):
    c, keys, ms, h, consts = deploy_tally(deploy, n)
    signer = certs.TestSigner(keys, chain_id=137, bridge=tallyenv.REG, vault=tallyenv.VAULT)
    return Y(c, signer, ms, consts, clock), h


def genesis(y, h):
    assert y.c.relay(y.relayer, tallyenv.genesis_cert(y.signer, y.members, h)) == "applied"
    y.mirror_up()


def voters_ready(y, count, yes=None):
    """count voters registered, a second later all attested eligible (or the given ones)."""
    for i in range(count):
        y.register(voter_key(i))
    y.clock.advance(seconds=1)
    y.eligible({voter_key(i): "1" for i in range(count)} if yes is None else yes)


# ---- registerVoter, 1,024 slots, eviction ---------------------------------------------------------------------

def test_register_voter_every_state_1024_slots_eviction(deploy, clock):
    """registerVoter works before the genesis and in Normal; a wallet registers once (`state`); 1,024 slots; a full table
    evicts the oldest voter accepted false (the lowest slot among equals), never one eligible or unknown, else `limit`; the
    lazy step then frees stale voters (90 days without a positive value), at most 50 per call."""
    y, h = unlinked(deploy, clock)
    assert y.register(voter_key(0)) == 0                                       # Unlinked: open
    assert y.state()["state"] == 0 and y.state()["voters"] == 1
    y.c.fails(voter_key(1), "voteApplication", cm.L(900), cm.B(True), prefix="state")
    y.c.fails(y.node(0), "submitVoters", cm.L(1), cm.I(0), cm.S("0|1|"), cm.S(tallyenv.VERSION), prefix="state")
    genesis(y, h)
    y.c.fails(voter_key(0), "registerVoter", prefix="state")                  # once
    for i in range(1, 1024):
        assert y.register(voter_key(i)) == i
    assert y.state()["voters"] == 1024
    y.c.fails(cm.key("y-late"), "registerVoter", prefix="limit")              # nobody is evictable
    assert y.voter(voter_key(300)) == {"slot": 300, "wallet": cm.b58(voter_key(300)), "registeredAt": clock.now,
                                       "eligible": -1, "lastPositiveDay": -1}
    y.eligible({voter_key(5): "1"})
    y.not_eligible({voter_key(700): "0", voter_key(300): "0"})
    assert y.voter(voter_key(300))["eligible"] == 0 and y.voter(voter_key(5))["eligible"] == 1
    new1, new2 = cm.key("y-new-1"), cm.key("y-new-2")
    assert y.c.ok(new1, "registerVoter") == 300                                # the oldest accepted false (ties: lowest slot)
    assert y.voter(voter_key(300)) == {}
    assert y.c.ok(new2, "registerVoter") == 700
    y.c.fails(cm.key("y-new-3"), "registerVoter", prefix="limit")
    assert y.state()["voters"] == 1024
    # 91 days later every voter has gone without a positive value for 90 days: one call frees the first 48 (the lazy
    # step: one budget of 50, of which the hourly snapshot and the pruning of the old attestation took one each) and the
    # caller takes the lowest free slot
    clock.advance(days=91)
    assert y.c.ok(cm.key("y-new-4"), "registerVoter") == 0
    assert y.state()["voters"] == 1024 - 48 + 1
    assert y.voter(voter_key(47)) == {} and y.voter(voter_key(48))["slot"] == 48


def test_voter_with_open_vote_not_evicted(deploy, clock):
    """A voter with a vote on an open application is never evicted at a registration, even accepted false; registering
    again is `state`, so a registration never resets the vote. Once the application is decided its votes are dropped and the
    voter may go."""
    y = setup(deploy, clock)
    x = voter_key(0)
    for i in range(1024):
        y.register(voter_key(i))
    clock.advance(seconds=1)
    y.eligible({x: "1"})
    rid = y.apply()
    y.vote(x, rid, True)
    clock.advance(days=1)
    y.not_eligible({x: "0", voter_key(7): "0"})
    assert y.voter(x)["eligible"] == 0 and y.voter(voter_key(7))["eligible"] == 0
    y.c.fails(x, "registerVoter", prefix="state")
    assert y.c.ok(cm.key("y-new-1"), "registerVoter") == 7                     # X (slot 0) is evictable but for its vote
    y.c.fails(cm.key("y-new-2"), "registerVoter", prefix="limit")
    assert y.voter(x)["slot"] == 0
    y.refused_vote(x, rid, "vote")                                             # and it cannot vote again
    # past voteEnd the next call rejects the application and drops its votes: X is evictable now
    clock.advance(days=14)
    assert y.c.ok(cm.key("y-new-3"), "registerVoter") == 0
    assert y.voter(x) == {}
    assert y.outcome(rid)["passed"] is False


# ---- who may vote ---------------------------------------------------------------------------------------------

def test_vote_only_registered_strictly_before_vote_start(deploy, clock):
    """A voter counts when registered strictly before voteStart (a registration in the same millisecond or later does not),
    eligible now; an unknown or false value, a wallet that is no voter and the applicant are refused `vote`."""
    y = setup(deploy, clock)
    early, unknown, no, nobody = voter_key(1), voter_key(2), voter_key(3), voter_key(9)
    for k in (early, unknown, no):
        y.register(k)
    clock.advance(seconds=10)
    same = voter_key(4)
    y.register(same)
    rid = y.apply()                                                            # voteStart = the millisecond of `same`
    assert y.application(rid)["voteStart"] == clock.now
    clock.advance(seconds=1)
    late = voter_key(5)
    y.register(late)
    applicant = cm.key(f"y-applicant-{rid}")
    y.register(applicant)
    y.not_eligible({early: "1", same: "1", late: "1", applicant: "1", no: "0"})       # 8 members: the 1s at T, the 0 at the majority
    for who in (same, late, unknown, no, nobody, applicant):
        y.refused_vote(who, rid, "vote")
    y.vote(early, rid, True)
    assert y.application(rid)["yesTotal"] == 1 and y.application(rid)["e"] == 14 + 1     # 14 members + `early`
    y.refused_vote(early, rid, "vote")                                         # once, final
    y.refused_vote(early, 12345, "state")                                      # no such application
    y.refused_vote(early, 100, "state")                                        # an Active record
    # a vote window of 0 is no application: an Applied record the mirror holds without one
    y.set_status(777, cm.key("y-bare"), 0)
    y.refused_vote(early, 777, "state")


def test_member_votes_as_relayer_once(deploy, clock):
    """A member of the copy votes as a relayer (no registration needed); a wallet that is also a registered voter still
    votes once; a no is shown and never counted."""
    y = setup(deploy, clock)
    v = y.node(3)                                                              # member 3 is a registered voter too
    y.register(v)
    clock.advance(seconds=1)
    y.eligible({v: "1"})
    clock.advance(seconds=1)
    rid = y.apply()
    clock.advance(seconds=1)
    y.vote(y.node(0), rid, True)
    y.vote(y.node(1), rid, False)
    a = y.application(rid)
    assert (a["yesRelayers"], a["votesNo"], a["yesTotal"], a["decided"]) == (1, 1, 1, 0)
    y.refused_vote(y.node(0), rid, "vote")
    y.refused_vote(y.node(1), rid, "vote", yes=True)
    y.vote(v, rid, True)                                                       # as a relayer, and marked as a voter too
    y.refused_vote(v, rid, "vote")
    a = y.application(rid)
    assert (a["yesRelayers"], a["yesTotal"], a["e"]) == (2, 2, 14)             # the member counts once in E


def test_passes_third_of_members_and_third_of_eligible_max1_guard(deploy, clock):
    """D19: the vote passes as soon as ceil(N/3) members and ceil(E/3) in all said yes, with at least one member yes and
    one yes in all. 14 members and 6 voters: E = 20, so 5 members and 7 in all; the vote that completes it decides."""
    y = setup(deploy, clock)
    voters_ready(y, 6)
    rid = y.apply()
    clock.advance(seconds=1)
    a = y.application(rid)
    assert (a["n"], a["e"], a["needRelayers"], a["needTotal"], a["passes"]) == (14, 20, 5, 7, False)
    for i in range(4):
        y.vote(y.node(i), rid, True)
    y.vote(voter_key(0), rid, True)
    y.vote(voter_key(1), rid, True)
    y.vote(voter_key(2), rid, False)
    a = y.application(rid)
    assert (a["yesRelayers"], a["yesTotal"], a["decided"], a["passes"]) == (4, 6, 0, False)
    assert y.outcome(rid) == {}
    y.vote(y.node(4), rid, True)                                               # 5 members, 7 in all
    a = y.application(rid)
    assert (a["decided"], a["passedAt"]) == (1, clock.now)                     # decided: its votes are dropped
    assert y.outcome(rid) == {"relayerId": rid, "voteStart": a["voteStart"], "passed": True, "passedAt": clock.now}
    y.refused_vote(voter_key(3), rid, "state")                                 # decided: no more votes


def test_passes_needs_a_member_yes_even_when_the_voters_are_enough(deploy, clock):
    """3 members and 3 voters: E = 6, 2 yes in all and 1 member are needed. Three voters saying yes are not enough."""
    y = setup(deploy, clock, n=3)
    for i in range(3):
        y.register(voter_key(i))
    clock.advance(seconds=1)
    y.eligible({voter_key(i): "1" for i in range(3)}, members=2)
    rid = y.apply()
    clock.advance(seconds=1)
    for i in range(3):
        y.vote(voter_key(i), rid, True)
    a = y.application(rid)
    assert (a["yesTotal"], a["yesRelayers"], a["decided"], a["passes"]) == (3, 0, 0, False)
    y.vote(y.node(2), rid, True)
    assert y.application(rid)["decided"] == 1 and y.outcome(rid)["passed"] is True


# ---- the end of the vote, the record ------------------------------------------------------------------------

def test_rejected_at_vote_end(deploy, clock):
    """The vote runs in block time: a vote at voteEnd - 1 ms counts, from voteEnd the application is rejected by the first
    call that succeeds (the call that is refused is reverted, so the record comes with the next one)."""
    y = setup(deploy, clock)
    voters_ready(y, 2)
    rid = y.apply()
    vs = y.application(rid)["voteStart"]
    y.vote(y.node(0), rid, True)
    clock.set(vs + VOTE_MS - 1)
    y.vote(voter_key(0), rid, True)
    assert y.application(rid)["yesTotal"] == 2
    clock.set(vs + VOTE_MS)
    y.refused_vote(voter_key(1), rid, "state")                                 # decided by this very call, then refused: reverted
    assert y.outcome(rid) == {}
    y.c.ok(cm.key("y-anyone"), "registerVoter")                                # any successful call records the outcome
    assert y.outcome(rid) == {"relayerId": rid, "voteStart": vs, "passed": False, "passedAt": 0}
    a = y.application(rid)
    assert (a["decided"], a["passedAt"]) == (2, 0)
    y.refused_vote(voter_key(1), rid, "state")
    # a second application nobody voted on is rejected too
    rid2 = y.apply(vote_start=clock.now)
    clock.advance(ms=VOTE_MS)
    y.c.ok(cm.key("y-anyone-2"), "registerVoter")
    assert y.outcome(rid2)["passed"] is False


def test_outcome_getter_matches_vote_outcome_cert(deploy, clock):
    """getVoteOutcome is the VoteOutcome the relayers sign: its fields hash to the record of the source end (the key
    `relayerId:voteStart`), for a passed and a rejected application; Registry takes passedAt between voteStart and now."""
    y = setup(deploy, clock, n=3)
    y.register(voter_key(0))
    clock.advance(seconds=1)
    y.eligible({voter_key(0): "1"}, members=2)
    rid = y.apply()
    clock.advance(seconds=5)
    y.vote(y.node(0), rid, True)                                               # E = 4, needs 1 member and 2 in all
    y.vote(voter_key(0), rid, True)
    o = y.outcome(rid)
    assert o["passed"] is True and o["voteStart"] <= o["passedAt"] <= clock.now and o["relayerId"] == rid
    rid2 = y.apply()
    clock.advance(ms=VOTE_MS)
    y.c.ok(cm.key("y-anyone"), "registerVoter")
    o2 = y.outcome(rid2)
    assert o2["passed"] is False and o2["passedAt"] == 0
    recs = [(f"{o['relayerId']}:{o['voteStart']}", y.outcome_cert(o)), (f"{o2['relayerId']}:{o2['voteStart']}", y.outcome_cert(o2))]
    assert y.c.channels()["voteOutcomes:source"] == _end(recs)


def _end(recs):
    n, acc = certs.acc("voteOutcomes", recs)
    return n, "0x" + acc.hex()


def test_vote_outcomes_channel_source_acc(deploy, clock):
    """The `voteOutcomes` source end counts one record per decided application, once: none while open, one after the
    decision, never again (a later call, a vote, the passing of time); the other ends of Tally stay at zero."""
    y = setup(deploy, clock, n=3)
    assert y.c.channels()["voteOutcomes:source"] == _end([])
    y.register(voter_key(0))
    clock.advance(seconds=1)
    y.eligible({voter_key(0): "1"}, members=2)
    rid = y.apply()
    clock.advance(seconds=1)
    y.vote(voter_key(0), rid, True)
    assert y.c.channels()["voteOutcomes:source"] == _end([])
    y.vote(y.node(1), rid, False)
    assert y.c.channels()["voteOutcomes:source"] == _end([])
    y.vote(y.node(2), rid, True)                                               # 1 member and 2 in all
    o = y.outcome(rid)
    rec = (f"{rid}:{o['voteStart']}", y.outcome_cert(o))
    assert y.c.channels()["voteOutcomes:source"] == _end([rec])
    clock.advance(days=30)
    y.c.ok(cm.key("y-anyone"), "registerVoter")
    y.c.ok(cm.key("y-anyone-2"), "registerVoter")
    assert y.c.channels()["voteOutcomes:source"] == _end([rec])
    ch = y.c.channels()
    assert ch["flags.tally:source"][0] == ch["participation.tally:source"][0] == ch["decisions.tally:target"][0] == 0
    assert ch["statuses:target"][0] == 3 + 1 and ch["sets:target"][0] == 0


def test_types_cover_received_and_emitted(deploy, clock):
    """Tally relays Genesis, SignerSet, RelayerStatus and Decision; the VoteOutcome it emits is carried to be hashed but is not
    accepted by `relay`; every other type of the catalogue is `state`."""
    y = setup(deploy, clock, n=3)
    vals = {"VoteOutcome": [1, 1, True, 1], "ConditionsDay": [1, certs.payload_hash("")], "Mint": [1, cm.key("x"), 1, 1, cm.key("y")],
            "Burn": [1, 1, cm.key("x"), "0x" + "11" * 20, 1, cm.key("z"), "0x" + "22" * 20]}
    for t, v in vals.items():
        y.refused_cert(y.signer.cert(t, v), "state")
    p = "0:0"
    y.refused_cert(y.signer.cert("Participation", [0, 5, certs.payload_hash(p)], p), "state")           # Rewards', not Tally's
    y.refused_cert(y.signer.cert("Payees", [0, y.node(0), certs.payload_hash("")], ""), "state")
    assert y.decide(1, tallyenv.K_BLOCK) == "applied"                                                    # a Decision is accepted
    assert y.relay_status(500, 100, y.node(0), tallyenv.ACTIVE) == "applied"             # RelayerStatus is accepted
