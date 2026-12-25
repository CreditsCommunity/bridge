"""Registry's flags, slashes and decisions (plan Task 26; spec §5.8, §5.9.3, plan Decision 5): the status rules, the flag
sequence per (source, wallet, reason), the allowed source/reason pairs, the Slashed certificate, admitVersion /
retireVersion / block, the status refresh and the Rejected slots."""
import json

import certs
import contract as cm
from renv import (ACTIVE, APPLIED, DAY, EXITED, EXITING, INACTIVE, REJECTED, SLASHED, Env, Relayer, VERSION)

TOKEN, ATTEST, TALLY, MINT, REWARDS = 1, 5, 6, 9, 10
PARTICIPATION, CONDITIONS, DIVERGENCE, ORPHANS, UNFOUNDED = 1, 2, 4, 8, 16


def normal(deploy, clock, n=5):
    r = Env(deploy, clock)
    fs = [Relayer(f"f{i}") for i in range(n)]
    r.to_normal(fs)
    return r, fs


def maj(fs):
    return list(range(len(fs) // 2 + 1))


def flag(r, fs, who, source, reason, seq, on=True, signers=None, at=None):
    at = r.clock.now if at is None else at
    c = r.signer_of(fs).cert("RelayerFlag", [source, seq, who.node, reason, on, at],
                             signers=maj(fs) if signers is None else signers)
    return c


def send(r, fs, who, source, reason, seq, on=True, **kw):
    return r.relay(flag(r, fs, who, source, reason, seq, on, **kw))


def rec(r, i):
    return r.relayer(i)


def test_inactive_while_any_reason_active_again_without_vote(deploy, clock):
    r, fs = normal(deploy, clock)
    a = fs[4]
    assert send(r, fs, a, ATTEST, CONDITIONS, 1) == "applied"
    assert rec(r, 4)["status"] == "Inactive" and rec(r, 4)["inactiveReasons"] == CONDITIONS
    assert send(r, fs, a, TOKEN, UNFOUNDED, 1) == "applied"
    assert rec(r, 4)["inactiveReasons"] == CONDITIONS | UNFOUNDED
    assert send(r, fs, a, ATTEST, CONDITIONS, 2, on=False) == "applied"
    assert rec(r, 4)["status"] == "Inactive"                       # one reason left
    assert send(r, fs, a, TOKEN, UNFOUNDED, 2, on=False) == "applied"
    assert rec(r, 4)["status"] == "Active" and rec(r, 4)["inactiveReasons"] == 0       # no vote
    assert r.state()["active"] == 5


def test_flag_seq_per_source_wallet_reason(deploy, clock):
    r, fs = normal(deploy, clock)
    a, b = fs[3], fs[4]
    assert send(r, fs, a, ATTEST, CONDITIONS, 5) == "applied"
    # an older or equal seq for the same (source, wallet, reason) is received (counted) or done, never applied
    assert send(r, fs, a, ATTEST, CONDITIONS, 4, on=False) == "received"
    assert rec(r, 3)["inactiveReasons"] == CONDITIONS
    r.relay_refused(flag(r, fs, a, ATTEST, CONDITIONS, 4, on=False), "done")
    r.relay_refused(flag(r, fs, a, ATTEST, CONDITIONS, 5), "done")
    # another wallet, another reason, another source have their own last seq
    assert send(r, fs, b, ATTEST, CONDITIONS, 4) == "applied"
    assert send(r, fs, a, TALLY, DIVERGENCE, 1) == "applied"
    assert send(r, fs, a, REWARDS, PARTICIPATION, 1) == "applied"
    assert send(r, fs, a, ATTEST, CONDITIONS, 6, on=False) == "applied"
    assert r.c.get("getCertDone", cm.S("RelayerFlag"), cm.S(f"{ATTEST}:{a.b58}:{CONDITIONS}:5")) == "applied"
    assert r.c.get("getCertDone", cm.S("RelayerFlag"), cm.S(f"{ATTEST}:{a.b58}:{CONDITIONS}:4")) in ("applied", "received")
    # a flag for an unknown wallet is received, counted, never an error
    x = Relayer("nobody")
    assert send(r, fs, x, ATTEST, CONDITIONS, 9) == "received"


def test_flag_source_reason_pairs_revision_9_6(deploy, clock):
    r, fs = normal(deploy, clock)
    a = fs[4]
    ok = [(TOKEN, UNFOUNDED), (MINT, ORPHANS), (ATTEST, CONDITIONS), (REWARDS, PARTICIPATION), (TALLY, DIVERGENCE)]
    for i, (s, why) in enumerate(ok):
        assert send(r, fs, a, s, why, 1) == "applied", (s, why)
    # every other pair is `state`: Custody (2) and Bonds (8) emit none, Mint with 8 only, Token with 16 only
    bad = [(2, CONDITIONS), (8, ORPHANS), (TOKEN, ORPHANS), (MINT, UNFOUNDED), (ATTEST, DIVERGENCE), (TALLY, CONDITIONS),
           (TOKEN, PARTICIPATION), (TALLY, PARTICIPATION), (REWARDS, DIVERGENCE), (REWARDS, CONDITIONS), (4, CONDITIONS), (7, UNFOUNDED), (3, ORPHANS), (ATTEST, 3), (TALLY, 5), (1, 0)]
    for s, why in bad:
        r.relay_refused(flag(r, fs, a, s, why, 2), "state")
    # below a majority the flag is refused with `signatures` and changes nothing
    r.relay_refused(flag(r, fs, fs[3], ATTEST, CONDITIONS, 3, signers=[0, 1]), "signature")
    assert rec(r, 3)["status"] == "Active"


def test_participation_not_applied_below_max_3_t(deploy, clock):
    """Participation reason: an Active relayer goes Inactive for it alone only while at least max(3, T) stay Active; the
    flag waits (never refused) and applies by updateStatus once there is room. T of 5 members is 3."""
    r, fs = normal(deploy, clock)
    for i in (4, 3):
        assert send(r, fs, fs[i], REWARDS, PARTICIPATION, 1) == "applied"
    assert rec(r, 4)["status"] == "Inactive" and rec(r, 3)["status"] == "Inactive"       # 3 stay Active: allowed
    assert send(r, fs, fs[2], REWARDS, PARTICIPATION, 1) == "applied"                      # not applied: only 2 would stay
    assert rec(r, 2)["status"] == "Active" and rec(r, 2)["inactiveReasons"] == PARTICIPATION
    assert r.state()["active"] == 3
    # a recovery makes room: updateStatus applies the waiting reason
    assert send(r, fs, fs[4], REWARDS, PARTICIPATION, 2, on=False) == "applied"
    assert rec(r, 4)["status"] == "Active"
    r.c.ok(Relayer("anyone").node, "updateStatus", cm.L(2))
    assert rec(r, 2)["status"] == "Inactive"
    assert r.state()["active"] == 3


def test_divergence_member_7_days(deploy, clock):
    """Divergence alone keeps the relayer in the signer set for 7 days (M7), then it leaves the next set."""
    r, fs = normal(deploy, clock)
    n0 = r.state()["setNonce"]
    assert send(r, fs, fs[4], TALLY, DIVERGENCE, 1) == "applied"
    assert rec(r, 4)["status"] == "Inactive"
    assert r.state()["setNonce"] == n0                              # still a member
    clock.advance(days=6)
    r.c.ok(fs[0].node, "updateStatus", cm.L(4))
    assert r.state()["setNonce"] == n0
    clock.advance(days=2)
    r.c.ok(fs[0].node, "updateStatus", cm.L(4))
    assert r.state()["setNonce"] == n0 + 1
    s = json.loads(r.c.get("getSignerSet", cm.L(n0 + 1)))
    assert fs[4].signer(0) not in s["signers"] and len(s["signers"]) == 4
    # a second reason ends membership at once
    r2, gs = normal(deploy, clock)
    assert send(r2, gs, gs[4], TALLY, DIVERGENCE, 1) == "applied"
    assert send(r2, gs, gs[4], ATTEST, CONDITIONS, 1) == "applied"
    assert r2.state()["setNonce"] == 1


def test_unfounded_30_days(deploy, clock):
    """Token's unfounded flag (reason 16, set after 30 days of unfounded claims at the source) is an ordinary reason."""
    r, fs = normal(deploy, clock)
    assert send(r, fs, fs[4], TOKEN, UNFOUNDED, 1) == "applied"
    assert rec(r, 4)["status"] == "Inactive"
    clock.advance(days=30)
    assert send(r, fs, fs[4], TOKEN, UNFOUNDED, 2, on=False) == "applied"
    assert rec(r, 4)["status"] == "Active"


def slashed(r, fs, who, sid, key=0, signers=None):
    c = r.signer_of(fs).cert("Slashed", [sid, who.node, who.signer(key), r.clock.now, cm.key("prover"), 1_000_000],
                             signers=maj(fs) if signers is None else signers)
    return c


def test_slashed_terminal_out_of_next_set_keeps_slash_id(deploy, clock):
    r, fs = normal(deploy, clock)
    a = fs[4]
    n0 = r.state()["setNonce"]
    assert r.relay(slashed(r, fs, a, 7)) == "applied"
    x = rec(r, 4)
    assert x["status"] == "Slashed" and x["slashId"] == 7
    assert r.state()["setNonce"] == n0 + 1
    assert a.signer(0) not in json.loads(r.c.get("getSignerSet", cm.L(n0 + 1)))["signers"]
    r.relay_refused(slashed(r, fs, a, 7), "done")
    # terminal: no flag, no leave, no rotation brings it back; the record is never compacted
    assert send(r, fs, a, ATTEST, CONDITIONS, 1) == "received"
    assert send(r, fs, a, ATTEST, CONDITIONS, 2, on=False) == "received"
    for _ in range(3):
        clock.advance(days=40)
        r.c.ok(fs[0].node, "updateStatus", cm.L(0))
    assert rec(r, 4)["status"] == "Slashed" and rec(r, 4)["slashId"] == 7
    assert r.c.get("getCertDone", cm.S("Slashed"), cm.S("7")) == "applied"
    # a Slashed for a wallet unknown is counted and not applied
    assert r.relay(slashed(r, fs, Relayer("ghost"), 9)) == "received"
    r.relay_refused(slashed(r, fs, fs[3], 10, signers=[0, 1]), "signature")
    # no key is compared: Bonds slashes for any key of the bond's life, and Registry follows it (review F2 M-5)
    assert r.relay(slashed(r, fs, fs[3], 8, key=5)) == "applied"
    assert rec(r, 3)["status"] == "Slashed" and rec(r, 3)["slashId"] == 8


def decision(r, fs, pid, kind, key="", value="", seq=1, signers=None, at=None):
    at = r.clock.now if at is None else at
    return r.signer_of(fs).cert("Decision", [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value), at],
                                f"{key}|{value}", signers=maj(fs) if signers is None else signers)


def versions(r):
    return {v["version"]: v["retiresAt"] for v in json.loads(r.c.get("getVersions"))}


def test_version_admit_retire_14_days_grace(deploy, clock):
    r, fs = normal(deploy, clock)
    assert versions(r) == {VERSION: -1}
    assert r.relay(decision(r, fs, 1, 2, "1.1.0")) == "applied"
    assert versions(r) == {VERSION: -1, "1.1.0": -1}
    r.relay_refused(decision(r, fs, 2, 2, "1.1.0", seq=2), "state")                      # already admitted
    r.relay_refused(decision(r, fs, 3, 3, "9.9.9"), "state")                             # not admitted
    r.relay_refused(decision(r, fs, 4, 2, "1.2.0", value="x"), "mismatch")
    r.relay_refused(decision(r, fs, 5, 2, "bad version"), "version")
    r.relay_refused(decision(r, fs, 6, 1, "bridgeFee", "1"), "state")                    # Registry holds no param
    r.relay_refused(decision(r, fs, 7, 4, "x", "1"), "state")
    now = clock.now
    assert r.relay(decision(r, fs, 8, 3, VERSION, seq=3)) == "applied"
    assert versions(r)[VERSION] == now + 14 * DAY
    # the retired version stays valid for applications 14 days, then not
    x = Relayer("late")
    r.apply(x)
    clock.advance(days=14, hours=1)
    y = Relayer("later")
    r.refused(y, "version")
    r.relay_refused(decision(r, fs, 9, 2, "1.3.0", seq=1, signers=[0]), "signature")
    # at most 16 versions: the 17th is `limit`
    for i in range(10):
        r.relay(decision(r, fs, 20 + i, 2, f"2.{i}.0"))
    assert len(versions(r)) == 11 and VERSION not in versions(r)       # 1.0.0 retired 14 days ago: pruned
    for i in range(10, 15):
        r.relay(decision(r, fs, 20 + i, 2, f"2.{i}.0"))
    assert len(versions(r)) == 16
    r.relay_refused(decision(r, fs, 99, 2, "3.0.0"), "limit")
    assert r.c.get("getCertDone", cm.S("Decision"), cm.S("8")) == "applied"


def test_block_closes_apply_activate(deploy, clock):
    r, fs = normal(deploy, clock)
    x = Relayer("x")
    rid = r.apply(x)
    assert r.relay(decision(r, fs, 1, 9, "", "")) == "applied"
    y = Relayer("y")
    r.refused(y, "blocked")
    r.c.fails(Relayer("anyone").node, "activate", cm.L(rid), prefix="blocked")
    # leaving, rotation, relay of certificates and updateStatus stay open
    r.c.ok(fs[0].node, "updateStatus", cm.L(0))
    assert send(r, fs, fs[4], ATTEST, CONDITIONS, 1) == "applied"


def test_block_target_answers_risk_class(deploy, clock):
    """block is a `now` risk: it applies at once; admitVersion likewise; retireVersion is a lowering (pending is not used by
    Registry's majority rule: it applies at once and the old version stays 14 days). A repeat block is `done`."""
    r, fs = normal(deploy, clock)
    assert r.relay(decision(r, fs, 1, 9, "", "")) == "applied"
    r.relay_refused(decision(r, fs, 1, 9, "", ""), "done")
    assert r.c.get("getCertDone", cm.S("Decision"), cm.S("1")) == "applied"
    assert r.state()["blocked"] is True


def test_status_published_with_next_seq(deploy, clock):
    r, fs = normal(deploy, clock)
    s0 = r.status(fs[4])["seq"]
    send(r, fs, fs[4], ATTEST, CONDITIONS, 1)
    s1 = r.status(fs[4])
    assert s1["seq"] > s0 and s1["status"] == INACTIVE
    assert r.state()["statusSeq"] >= s1["seq"]
    send(r, fs, fs[4], ATTEST, CONDITIONS, 2, on=False)
    s2 = r.status(fs[4])
    assert s2["seq"] > s1["seq"] and s2["status"] == ACTIVE


def test_refreshes_at_most_16_per_call(deploy, clock):
    """updateStatus refreshes the named record and at most 15 others (16 in all) in one call; the rest wait."""
    # the cap of 16 itself is a unit test (RegistryTest.refreshAllStopsAt16); here the call refreshes the waiting ones
    r, fs = normal(deploy, clock, n=5)
    for i in (4, 3, 2):
        send(r, fs, fs[i], REWARDS, PARTICIPATION, 1)
    assert r.state()["active"] >= 3
    before = [rec(r, i)["status"] for i in range(5)]
    r.c.ok(fs[0].node, "updateStatus", cm.L(0))
    after = [rec(r, i)["status"] for i in range(5)]
    assert before == after == ["Active", "Active", "Active", "Inactive", "Inactive"]     # no room yet: nothing changes


def rec_of(r, c):
    v = certs.parse_fields(c.type, c.fields)
    return certs.key(c.type, v), certs.struct_hash(c.type, [r.reg] + v)


def test_flag_slash_decision_channel_target_acc(deploy, clock):
    """The target ends `flags.<source>`, `slashes` and `decisions.registry` count every certificate once on its first
    receipt, also a superseded flag (a repeat adds nothing)."""
    r, fs = normal(deploy, clock)
    f5 = flag(r, fs, fs[4], ATTEST, CONDITIONS, 5)
    f4 = flag(r, fs, fs[4], ATTEST, CONDITIONS, 4, on=False)
    t1 = flag(r, fs, fs[3], TALLY, DIVERGENCE, 1)
    m1 = flag(r, fs, fs[3], MINT, ORPHANS, 1)
    w1 = flag(r, fs, fs[3], REWARDS, PARTICIPATION, 1)
    k1 = flag(r, fs, fs[2], TOKEN, UNFOUNDED, 1)
    sl = slashed(r, fs, fs[1], 1)
    d1 = decision(r, fs, 1, 2, "1.1.0")
    for c in (f5, f4, t1, m1, w1, k1, sl, d1):
        r.relay(c)
    for c in (f4, f5, d1, sl):
        r.relay_refused(c, "done")
    sent = {id(c): rec_of(r, c) for c in (f5, f4, t1, m1, w1, k1, sl, d1)}

    def resend(keys):
        pass

    certs.check_channel(r.c, "flags.attest", "target", [sent[id(f5)]], resend=resend, superseded=[sent[id(f4)]])
    certs.check_channel(r.c, "flags.tally", "target", [sent[id(t1)]], resend=resend)
    certs.check_channel(r.c, "flags.mint", "target", [sent[id(m1)]], resend=resend)
    certs.check_channel(r.c, "flags.rewards", "target", [sent[id(w1)]], resend=resend)
    certs.check_channel(r.c, "flags.token", "target", [sent[id(k1)]], resend=resend)
    certs.check_channel(r.c, "slashes", "target", [sent[id(sl)]], resend=resend)
    certs.check_channel(r.c, "decisions.registry", "target", [sent[id(d1)]], resend=resend)


def test_full_table_of_rejected_never_blocks_application_or_activation(deploy, clock):
    """64 records with 61 fresh Rejected ones: a new application evicts the oldest Rejected (never an Active record) and a
    bootstrap activation needs no new slot (T26 check; SPEC-AMEND T38: the 7-day keep yields to a full table)."""
    r, fs = normal(deploy, clock, n=3)
    rejected = []
    while len(r.relayers()) < 64:
        batch = [Relayer(f"x{len(rejected) + i}") for i in range(min(8, 64 - len(r.relayers())))]
        ids = [r.apply(x) for x in batch]
        for rid, x in zip(ids, batch):
            vs = r.relayer(rid)["voteStart"]
            assert r.relay(r.outcome_cert(fs, rid, vs, passed=False, signers=[0, 1])) == "applied"
            assert r.relayer(rid)["status"] == "Rejected"
        rejected += ids
        clock.advance(minutes=1)
    assert len(r.relayers()) == 64 and len(rejected) == 61
    n = Relayer("newcomer")
    rid = r.apply(n)                                   # not `limit`: the oldest Rejected leaves
    assert r.relayer(rid)["status"] == "Applied"
    assert r.relayer(rejected[0]) == {} and r.relayer(rejected[1])["status"] == "Rejected"
    assert [r.relayer(i)["status"] for i in (0, 1, 2)] == ["Active"] * 3
    assert len(r.relayers()) == 64
    # a second application also evicts the next oldest, one Rejected record per new one
    r.apply(Relayer("newcomer2"))
    assert r.relayer(rejected[1]) == {} and len(r.relayers()) == 64
    # the same on a bootstrap table: applicants already hold their slot, activateBootstrap adds none
    b = Env(deploy, clock)
    founders = [Relayer(f"b{i}") for i in range(3)]
    for x in founders:
        b.apply(x)
    b.conditions(founders)
    b.c.ok(founders[0].node, "activateBootstrap")
    assert b.state()["active"] == 3


def admit_one(r, fs, x):
    rid = r.apply(x)
    vs = r.relayer(rid)["voteStart"]
    r.relay(r.outcome_cert(fs, rid, vs, passed=True, signers=maj(fs)))
    r.relay(r.day_cert(fs, [rid], signers=list(range(max(2, min(len(fs) // 2 + 1, 7))))))
    assert r.c.ok(Relayer("anyone").node, "activate", cm.L(rid)) == "Active"
    return rid


def test_flag_survives_exit_and_reapply_and_old_certificates_change_nothing(deploy, clock):
    """The seq floor and the raised bit of a flag live in the node wallet's floors row: flagged, gone, applied again, the flag
    is still on; an old `on` or `off` certificate (seq not above the floor) changes nothing; a newer `off` lowers it."""
    r, fs = normal(deploy, clock, n=3)
    x = Relayer("again", nkeys=2)
    rid = admit_one(r, fs, x)
    on1 = flag(r, fs, x, ATTEST, CONDITIONS, 5, signers=[0, 1, 2])
    assert r.relay(on1) == "applied" and r.relayer(rid)["status"] == "Inactive"
    r.c.ok(x.node, "leave", cm.S(r.leave_sig(x, r.relayer(rid)["bindNonce"])))
    clock.advance(days=31)
    r.c.ok(fs[0].node, "updateStatus", cm.L(0))
    assert r.relayer(rid) == {}                                      # compacted: only the floors row is left
    # a certificate for the gone wallet: an old one changes nothing, a newer one lands on the row
    assert send(r, fs, x, ATTEST, CONDITIONS, 4, on=False, signers=[0, 1, 2]) == "received"
    x2 = Relayer("again", nkeys=3)
    x2.keys = certs.make_keys(3, "again2")                           # the old keys are spent
    rid2 = admit_one(r, fs, x2)
    got = r.relayer(rid2)
    assert got["status"] == "Inactive" and got["inactiveReasons"] == CONDITIONS      # still on after the reapply
    clock.advance(minutes=5)
    # replays: the old on (seq 5), an old off (seq 3) and an equal seq change nothing
    for c in (on1, flag(r, fs, x2, ATTEST, CONDITIONS, 3, on=False, signers=[0, 1, 2]),
              flag(r, fs, x2, ATTEST, CONDITIONS, 5, on=False, signers=[0, 1, 2])):
        code = r.c.call(r.caller, "relay", *r.relay_args(c))
        assert not code["ok"] or code["ret"] == "received"
        got = r.relayer(rid2)
        assert got["status"] == "Inactive" and got["inactiveReasons"] == CONDITIONS
    # a newer off lowers it; a newer on raises it again
    assert send(r, fs, x2, ATTEST, CONDITIONS, 6, on=False, signers=[0, 1, 2]) == "applied"
    assert r.relayer(rid2)["status"] == "Active" and r.relayer(rid2)["inactiveReasons"] == 0
    assert send(r, fs, x2, ATTEST, CONDITIONS, 7, signers=[0, 1, 2]) == "applied"
    assert r.relayer(rid2)["status"] == "Inactive"


def test_retired_versions_and_subjects_are_pruned(deploy, clock):
    """Admit and retire many versions: once 14 days pass the entry and its two decision subjects are dropped, so neither the 16
    versions nor the 256 subjects fill up; an application on the newest works; an old certificate never applies again."""
    r, fs = normal(deploy, clock, n=3)
    first = decision(r, fs, 1, 2, "9.0.0")
    assert r.relay(first) == "applied"
    pid = 2
    for i in range(1, 131):
        v = f"9.{i}.0"
        assert r.relay(decision(r, fs, pid, 2, v)) == "applied"
        assert r.relay(decision(r, fs, pid + 1, 3, f"9.{i - 1}.0")) == "applied"
        pid += 2
        clock.advance(days=15)
    assert len(versions(r)) <= 3
    x = Relayer("late")
    r.c.ok(x.node, "applyRelayer", *r.apply_args(x, version="9.130.0"))
    # replays of the very first admit (id 1, seq 1) and a retire change nothing
    r.relay_refused(first, "done")
    assert "9.0.0" not in versions(r)


def test_replay_of_a_higher_id_applied_earlier_is_done_after_the_prune(deploy, clock):
    """Proposal ids need not grow with a subject's seq: every certificate of a dropped version is refused `done` after the
    prune (its executedAt is more than 14 days old): ids 9 and 5 of the first life, 3 and 4 of the second."""
    r, fs = normal(deploy, clock, n=3)
    t = clock.now
    first = decision(r, fs, 9, 2, "8.0.0", seq=1, at=t)
    retire1 = decision(r, fs, 5, 3, "8.0.0", seq=1, at=t)
    assert r.relay(first) == "applied"
    assert r.relay(retire1) == "applied"
    assert r.relay(decision(r, fs, 3, 2, "8.0.0", seq=2, at=t)) == "applied"
    assert r.relay(decision(r, fs, 4, 3, "8.0.0", seq=2, at=t)) == "applied"
    clock.advance(days=15)
    r.c.ok(fs[0].node, "updateStatus", cm.L(0))                                  # a call that succeeds persists the drop
    assert "8.0.0" not in versions(r)
    r.relay_refused(first, "done")
    r.relay_refused(retire1, "done")
    r.relay_refused(decision(r, fs, 3, 2, "8.0.0", seq=2, at=t), "done")
    r.relay_refused(decision(r, fs, 4, 3, "8.0.0", seq=2, at=t), "done")


def test_decision_executed_at_above_2p63_is_refused(deploy, clock):
    """A uint64 executedAt at or above 2^63 is refused (review N1): `mismatch` from the canonical parse; 2^63 - 1 is `time`."""
    r, fs = normal(deploy, clock, n=3)
    for at in (2 ** 63, 2 ** 64 - 1):
        r.relay_refused(decision(r, fs, 1, 2, "8.0.0", at=at), "mismatch")
        r.relay_refused(decision(r, fs, 2, 9, "k", at=at), "mismatch")
    r.relay_refused(decision(r, fs, 1, 2, "8.0.0", at=2 ** 63 - 1), "time")


def test_decision_executed_in_the_future_is_time(deploy, clock):
    """An executedAt more than an hour ahead of now is `time`; now and now + 1 h are accepted."""
    r, fs = normal(deploy, clock, n=3)
    t = clock.now
    r.relay_refused(decision(r, fs, 1, 2, "8.0.0", at=t + 2 * 3600_000), "time")
    r.relay_refused(decision(r, fs, 1, 2, "8.0.0", at=t + 3600_000 + 1), "time")
    r.relay_refused(decision(r, fs, 2, 9, "k", at=t + 2 * 3600_000), "time")
    assert r.relay(decision(r, fs, 1, 2, "8.0.0", at=t)) == "applied"
    assert r.relay(decision(r, fs, 2, 2, "8.1.0", at=t + 3600_000)) == "applied"


def test_lower_id_admit_of_a_new_version_after_a_prune_applies(deploy, clock):
    """Execution order is not id order (Gov): proposal 9 retires a version on day 0 and its subject is pruned on day 16;
    proposal 5, executed on day 20, still admits a new version. Judged by age, never by id."""
    r, fs = normal(deploy, clock, n=3)
    t = clock.now
    assert r.relay(decision(r, fs, 8, 2, "8.0.0", at=t)) == "applied"
    assert r.relay(decision(r, fs, 9, 3, "8.0.0", at=t)) == "applied"
    clock.advance(days=16)
    r.c.ok(fs[0].node, "updateStatus", cm.L(0))
    assert "8.0.0" not in versions(r)
    clock.advance(days=4)
    assert r.relay(decision(r, fs, 5, 2, "9.0.0", at=clock.now)) == "applied"
    assert "9.0.0" in versions(r)
    r.relay_refused(decision(r, fs, 9, 3, "8.0.0", at=t), "done")
    r.relay_refused(decision(r, fs, 6, 2, "9.1.0", at=clock.now - 14 * 86_400_000), "done")


def test_decision_with_seen_proposal_id_and_newer_seq_applies(deploy, clock):
    """decisionWin only counts: a Decision whose per-subject seq is newer is never refused for its proposal id."""
    r, fs = normal(deploy, clock, n=3)
    assert r.relay(decision(r, fs, 50, 9, "k1", seq=1)) == "applied"
    assert r.relay(decision(r, fs, 50, 9, "k2", seq=1)) == "applied"
    r.relay_refused(decision(r, fs, 50, 9, "k2", seq=1), "done")


def test_slashed_after_compaction_keeps_its_row_and_refuses_reapply(deploy, clock):
    r, fs = normal(deploy, clock, n=3)
    x = Relayer("gone", nkeys=2)
    rid = admit_one(r, fs, x)
    r.c.ok(x.node, "leave", cm.S(r.leave_sig(x, r.relayer(rid)["bindNonce"])))
    clock.advance(days=31)
    r.c.ok(fs[0].node, "updateStatus", cm.L(0))
    assert r.relayer(rid) == {}
    assert r.relay(slashed(r, fs, x, 77, signers=[0, 1, 2])) == "applied"
    assert r.status(x)["status"] == SLASHED
    r.c.fails(x.node, "applyRelayer", *r.apply_args(x), prefix="state")
