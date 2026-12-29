"""Tally's Decision handler on the executor (plan Task 31b; spec §5.9.2, §5.12): admitVersion, retireVersion and block at
once (a majority of the copy), the replay guards of Attest's `decision()` (the proposal-id window, the subject seq, the age
bound of a replay after the prune, the executedAt skew), `blocked` closing `voteApplication` only. Fourteen members: the
majority is 8."""
import certs
import contract as cm
import tallyenv
from tallyenv import DAY, K_ADMIT, K_BLOCK, K_RETIRE, VERSION, setup, voter_key

K_PARAM = 1


def test_kinds_and_refusals(deploy, clock):
    y = setup(deploy, clock)
    assert y.decide(1, K_ADMIT, "2.0.0") == "applied"
    assert y.params()["versions"] == [VERSION, "2.0.0"]
    assert y.c.ok(y.node(0), "submitDigest", cm.L(y.hour), cm.S("0x" + "11" * 32), cm.S("2.0.0")).startswith("pending")
    y.refused_cert(y.decision(2, K_ADMIT, "2.0.0", seq=2), "state")                           # already admitted
    y.refused_cert(y.decision(3, K_RETIRE, "9.9.9"), "state")
    y.refused_cert(y.decision(4, K_ADMIT, "2.0.0", "x", seq=3), "mismatch")
    y.refused_cert(y.decision(5, K_ADMIT, "bad version"), "version")
    y.refused_cert(y.decision(6, K_ADMIT, "3.0.0", signers=list(range(7))), "signature")        # T, not a majority
    y.refused_cert(y.decision(7, K_PARAM, "ownerShare", "0.6"), "state")                         # Rewards' kind, not Tally's
    y.refused_cert(y.decision(8, 7, "minDeposit", "6"), "state")
    assert y.decide(9, K_RETIRE, "2.0.0") == "applied"
    y.refused_cert(y.decision(10, K_RETIRE, "2.0.0", seq=2), "state")                           # already retiring
    assert y.decide(11, K_BLOCK) == "applied"
    assert y.state()["blocked"] is True and y.params()["blocked"] is True


def test_versions_14_days_prune_and_limit(deploy, clock):
    """A retired version stays valid 14 days, is dropped 1 hour (the skew) later with its subjects; a replay of an older
    decision of a dropped subject is `done`; at most 16 versions."""
    y = setup(deploy, clock)
    t0 = clock.now
    assert y.decide(1, K_ADMIT, "2.0.0") == "applied"
    assert y.decide(2, K_RETIRE, "2.0.0") == "applied"
    clock.advance(days=14, seconds=-1)
    assert y.digest(0, y.hour, "0x" + "11" * 32, version="2.0.0") == "pending 1"
    clock.advance(seconds=1)
    y.refused_digest(1, y.hour, "0x" + "11" * 32, "version", version="2.0.0")                   # retired
    assert "2.0.0" in y.params()["versions"]
    clock.advance(hours=1)
    y.tick()                                                                                     # a call that succeeds persists the drop
    assert "2.0.0" not in y.params()["versions"]
    y.refused_cert(y.decision(1, K_ADMIT, "2.0.0", seq=1, executed_at=t0), "done")
    assert y.decide(60, K_ADMIT, "2.0.0", seq=1) == "applied"                                    # a newer proposal admits it again
    for k in range(14):
        assert y.decide(100 + k, K_ADMIT, f"3.{k}.0") == "applied"
    y.refused_cert(y.decision(200, K_ADMIT, "4.0.0"), "limit")


def test_replay_of_a_higher_id_applied_earlier_is_done_after_the_prune(deploy, clock):
    """Proposal ids need not grow with a subject's seq. Both certificates of the first life (ids 9 and 5) and of the second
    (3, 4) are refused `done` once the version is dropped: their executedAt is more than 14 days old (age bound)."""
    y = setup(deploy, clock)
    t = clock.now
    first = y.decision(9, K_ADMIT, "2.0.0", seq=1, executed_at=t)
    assert y.c.relay(y.relayer, first) == "applied"
    retire1 = y.decision(5, K_RETIRE, "2.0.0", seq=1, executed_at=t)
    assert y.c.relay(y.relayer, retire1) == "applied"
    assert y.decide(3, K_ADMIT, "2.0.0", seq=2, executed_at=t) == "applied"          # re-admitted while retiring, lower id
    assert y.decide(4, K_RETIRE, "2.0.0", seq=2, executed_at=t) == "applied"
    clock.advance(days=14, hours=1)
    y.tick()
    assert "2.0.0" not in y.params()["versions"]
    y.refused_cert(first, "done")
    y.refused_cert(retire1, "done")
    for pid, kind, seq in ((3, K_ADMIT, 2), (4, K_RETIRE, 2)):
        y.refused_cert(y.decision(pid, kind, "2.0.0", seq=seq, executed_at=t), "done")


def test_lower_id_admit_of_a_new_version_after_a_prune_applies(deploy, clock):
    """Execution order is not id order (Gov): a fresh decision is judged by its age, never by its id."""
    y = setup(deploy, clock)
    t = clock.now
    assert y.decide(8, K_ADMIT, "2.0.0", executed_at=t) == "applied"
    assert y.decide(9, K_RETIRE, VERSION, executed_at=t) == "applied"
    clock.advance(days=14, hours=1)
    y.tick()
    assert VERSION not in y.params()["versions"]
    assert y.decide(5, K_ADMIT, "3.0.0", executed_at=clock.now - DAY) == "applied"


def test_decision_executed_at_above_2p63_is_refused(deploy, clock):
    """A uint64 executedAt at or above 2^63 is `mismatch` at the canonical parse; 2^63 - 1 is far ahead of now: `time`."""
    y = setup(deploy, clock)
    for at in (2 ** 63, 2 ** 64 - 1):
        y.refused_cert(y.decision(1, K_ADMIT, "2.0.0", executed_at=at), "mismatch")
        y.refused_cert(y.decision(2, K_BLOCK, executed_at=at), "mismatch")
    y.refused_cert(y.decision(1, K_ADMIT, "2.0.0", executed_at=2 ** 63 - 1), "time")


def test_decision_executed_in_the_future_is_time(deploy, clock):
    """An executedAt more than an hour ahead of now is `time`; now and now + 1 h are accepted."""
    y = setup(deploy, clock)
    t = clock.now
    y.refused_cert(y.decision(1, K_ADMIT, "2.0.0", executed_at=t + 2 * 3600_000), "time")
    y.refused_cert(y.decision(1, K_ADMIT, "2.0.0", executed_at=t + 3600_000 + 1), "time")
    y.refused_cert(y.decision(2, K_BLOCK, executed_at=t + 2 * 3600_000), "time")
    assert y.decide(1, K_ADMIT, "2.0.0", executed_at=t) == "applied"
    assert y.decide(2, K_ADMIT, "3.0.0", executed_at=t + 3600_000) == "applied"


def test_blocked_closes_only_the_vote(deploy, clock):
    """B3: a block decision closes `voteApplication` (`blocked`); every other method stays open (spec §5.12)."""
    y = setup(deploy, clock)
    y.register(voter_key(0))
    clock.advance(seconds=1)
    y.eligible({voter_key(0): "1"})
    rid = y.apply()
    clock.advance(seconds=1)
    y.vote(voter_key(0), rid, True)
    rid2 = y.apply()
    assert y.decide(20, K_BLOCK) == "applied"
    y.refused_vote(y.node(0), rid2, "blocked")
    y.register(voter_key(1))                                                                     # registerVoter stays open
    assert y.digest(0, y.hour, "0x" + "11" * 32) == "pending 1"                                  # so does submitDigest
    assert y.decide(21, K_ADMIT, "2.0.0") == "applied"                                           # and a versions decision


def test_decisions_channel_and_cert_done(deploy, clock):
    """`decisions.tally` (target) counts each proposal id once on its first receipt; getCertDone: applied, late, none."""
    y = setup(deploy, clock)
    cs = {pid: y.decision(pid, kind, key) for pid, (kind, key) in enumerate(((K_ADMIT, "2.0.0"), (K_ADMIT, "3.0.0"), (K_BLOCK, "")), 1)}
    for c in cs.values():
        assert y.c.relay(y.relayer, c) == "applied"

    def rec(pid):
        v = certs.parse_fields("Decision", cs[pid].fields)
        return (certs.key("Decision", v), certs.struct_hash("Decision", [REG] + v))
    REG = tallyenv.REG
    n, acc = y.c.channels()["decisions.tally:target"]
    assert (n, bytes.fromhex(acc[2:])) == certs.acc("decisions.tally", [rec(p) for p in cs])
    y.refused_cert(cs[1], "done")
    assert y.c.channels()["decisions.tally:target"][0] == 3
    assert y.c.get("getCertDone", cm.S("Decision"), cm.S("2")) == "applied"
    assert y.c.get("getCertDone", cm.S("Decision"), cm.S("77")) == "none"
