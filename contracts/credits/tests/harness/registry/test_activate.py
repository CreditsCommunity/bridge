"""Registry's `activate`, the VoteOutcome and ConditionsDay certificates, `post` and the channels they count (plan Task 25;
spec §5.8)."""
import json

import certs
import contract as cm
from renv import (ACTIVE, APPLIED, DAY, REJECTED, Env, Relayer, VERSION)


def normal(deploy, clock, n=3, patch=None):
    r = Env(deploy, clock, c=deploy("CsUsdcRegistry", patch=patch) if patch else None)
    fs = [Relayer(f"f{i}") for i in range(n)]
    r.to_normal(fs)
    return r, fs


def majority(members):
    return list(range(len(members) // 2 + 1))


def threshold(members):
    return list(range(max(2, min(len(members) // 2 + 1, 7))))


def outcome(r, members, rid, passed=True, at=None, vote_start=None):
    vs = r.relayer(rid)["voteStart"] if vote_start is None else vote_start
    return r.relay(r.outcome_cert(members, rid, vs, passed, at, signers=majority(members)))


def listed(r, members, ids, day=None):
    return r.relay(r.day_cert(members, ids, day, signers=threshold(members)))


def act(r, rid, caller=None):
    return r.c.ok(caller or Relayer("anyone").node, "activate", cm.L(rid))


def test_activate_needs_passed_vote_matching_vote_start_and_conditions_day(deploy, clock):
    r, fs = normal(deploy, clock)
    x = Relayer("x")
    rid = r.apply(x)
    vs = r.relayer(rid)["voteStart"]
    assert vs == clock.now and r.relayer(rid)["voteEnd"] == vs + 14 * DAY
    assert act(r, rid) == "voting"
    # a VoteOutcome of another voteStart, an unknown application and a non-applicant are refused, nothing recorded
    r.relay_refused(r.outcome_cert(fs, rid, vs - 1, signers=majority(fs)), "mismatch")
    r.relay_refused(r.outcome_cert(fs, 99, vs, signers=majority(fs)), "state")
    r.relay_refused(r.outcome_cert(fs, 0, 0, signers=majority(fs)), "state")             # a founder is not Applied
    assert act(r, rid) == "voting"
    assert outcome(r, fs, rid) == "applied"
    assert act(r, rid) == "passed"                                                         # no ConditionsDay yet
    # a ConditionsDay that does not list it, or one that is two days old, does not activate
    listed(r, fs, [0, 1, 2])
    assert act(r, rid) == "passed"
    assert r.c.get("getCertDone", cm.S("VoteOutcome"), cm.S(f"{rid}:{vs}")) == "applied"
    clock.advance(days=1)
    listed(r, fs, [rid])                                                                   # today's lists it
    assert act(r, rid) == "Active"
    st = r.state()
    assert st["active"] == 4 and st["setNonce"] == 1 and st["signerKeys"] == 4
    assert r.relayer(rid)["status"] == "Active" and r.status(x)["status"] == ACTIVE
    s1 = json.loads(r.c.get("getSignerSet", cm.L(1)))
    assert x.signer(0) in s1["signers"] and len(s1["signers"]) == 4 and s1["freezeFounders"] is True
    assert r.channel("sets:source")[0] == 1
    r.c.fails(Relayer("anyone").node, "activate", cm.L(rid), prefix="state")              # no longer Applied
    r.c.fails(Relayer("anyone").node, "activate", cm.L(77), prefix="not relayer")


def test_activate_with_yesterdays_conditions_day(deploy, clock):
    r, fs = normal(deploy, clock)
    x, y = Relayer("x"), Relayer("y")
    rx, ry = r.apply(x), r.apply(y)
    outcome(r, fs, rx)
    outcome(r, fs, ry)
    listed(r, fs, [rx, ry])
    clock.advance(days=1)
    assert act(r, rx) == "Active"                                                          # yesterday counts
    clock.advance(days=1)
    assert act(r, ry) == "passed"                                                          # two days old does not


def test_vote_outcome_majority_not_t(deploy, clock):
    """H4: a VoteOutcome needs a majority of the latest set, a ConditionsDay only `T`; the two differ from 14 members
    (T = 7, majority 8)."""
    r, fs = normal(deploy, clock)
    members = list(fs)
    ids = []
    batches = [8, 3]
    n = 0
    for size in batches:
        xs = [Relayer(f"g{n + i}") for i in range(size)]
        n += size
        rids = [r.apply(x) for x in xs]
        for rid in rids:
            outcome(r, members, rid)
        listed(r, members, rids)
        for x, rid in zip(xs, rids):
            assert act(r, rid) == "Active"
            members.append(x)
        clock.advance(days=1)
    assert len(members) == 14 and r.state()["active"] == 14
    y, z = Relayer("y"), Relayer("z")
    ry, rz = r.apply(y), r.apply(z)
    vs = r.relayer(ry)["voteStart"]
    # 7 of 14 sign: enough for `T`, not for a majority
    r.relay_refused(r.outcome_cert(members, ry, vs, signers=list(range(7))), "signature")
    assert outcome(r, members, ry) == "applied"                                            # 8 of 14
    assert listed(r, members, [ry]) == "applied"
    clock.advance(days=1)
    r.relay_refused(r.day_cert(members, [ry], signers=list(range(6))), "signature")
    assert r.relay(r.day_cert(members, [ry], signers=list(range(7)))) == "applied"          # 7 of 14: T
    assert act(r, ry) == "Active"
    assert act(r, rz) == "voting"


def test_retries_until_passed_at_90_days_then_rejected(deploy, clock):
    r, fs = normal(deploy, clock)
    x = Relayer("x")
    rid = r.apply(x)
    outcome(r, fs, rid)
    passed_at = clock.now
    clock.advance(days=89)
    assert act(r, rid) == "passed"
    clock.advance(days=1, minutes=-1)
    assert act(r, rid) == "passed" and r.relayer(rid)["status"] == "Applied"
    clock.advance(minutes=1)
    assert act(r, rid) == "Rejected"
    assert r.relayer(rid)["status"] == "Rejected" and r.status(x)["status"] == REJECTED
    assert clock.now == passed_at + 90 * DAY
    r.c.fails(Relayer("anyone").node, "updateStatus", cm.L(rid), prefix="state")


def test_rejected_on_failed_outcome_and_at_vote_end_90(deploy, clock):
    r, fs = normal(deploy, clock)
    x, y, z = Relayer("x"), Relayer("y"), Relayer("z")
    rx, ry, rz = r.apply(x), r.apply(y), r.apply(z)
    seq = r.status(x)["seq"]
    assert outcome(r, fs, rx, passed=False) == "applied"                                   # rejected at once
    assert r.relayer(rx)["status"] == "Rejected" and r.status(x)["seq"] > seq
    assert act(r, rx) == "Rejected"
    r.relay_refused(r.outcome_cert(fs, rx, r.relayer(rx)["voteStart"], signers=majority(fs)), "state")
    # no outcome: the lapse is voteEnd + 90 days (the spec's safety valve), however the call comes
    clock.advance(days=14 + 90, minutes=-1)
    assert act(r, ry) == "voting"
    clock.advance(minutes=1)
    assert act(r, ry) == "Rejected" and r.relayer(rz)["status"] == "Rejected"
    # an outcome that arrives after voteEnd, inside the grace, still activates
    w = Relayer("w")
    rw = r.apply(w)
    vs = r.relayer(rw)["voteStart"]
    clock.advance(days=20)
    outcome(r, fs, rw, at=vs + 13 * DAY)
    listed(r, fs, [rw])
    assert act(r, rw) == "Active"


def test_outcome_once_and_passed_at_bounds(deploy, clock):
    r, fs = normal(deploy, clock)
    x = Relayer("x")
    rid = r.apply(x)
    vs = r.relayer(rid)["voteStart"]
    r.relay_refused(r.outcome_cert(fs, rid, vs, at=vs - 1, signers=majority(fs)), "time")
    r.relay_refused(r.outcome_cert(fs, rid, vs, at=clock.now + 1, signers=majority(fs)), "time")
    r.relay_refused(r.outcome_cert(fs, rid, vs, signers=[0]), "signature")
    assert outcome(r, fs, rid) == "applied"
    r.relay_refused(r.outcome_cert(fs, rid, vs, signers=majority(fs)), "done")
    # a second application of the same relayer gets a new voteStart: its outcome is its own key
    assert r.c.get("getCertDone", cm.S("VoteOutcome"), cm.S(f"{rid}:{vs + 1}")) == "none"


def test_64_active_limit(deploy, clock):
    """`N < 64`: with no room the activation answers `passed` and retries later (the limit is patched to 4 members)."""
    r, fs = normal(deploy, clock, patch=("registry.memberCount(now) >= Registry.MAX)", "registry.memberCount(now) >= 4)"))
    x, y = Relayer("x"), Relayer("y")
    rx, ry = r.apply(x), r.apply(y)
    outcome(r, fs, rx)
    outcome(r, fs, ry)
    listed(r, fs, [rx, ry])
    assert act(r, rx) == "Active"
    assert act(r, ry) == "passed" and r.relayer(ry)["status"] == "Applied"
    assert r.state()["active"] == 4


def test_blocked_is_not_reachable_yet(deploy, clock):
    """`activate` is closed in Bootstrap and AwaitingVault (`state`); Task 26 closes it again while blocked."""
    r = Env(deploy, clock)
    a = Relayer("a")
    r.apply(a)
    r.c.fails(a.node, "activate", cm.L(0), prefix="state")
    r.c.fails(a.node, "updateStatus", cm.L(0), prefix="state")


def test_update_status_refreshes_active_and_inactive_only(deploy, clock):
    r, fs = normal(deploy, clock)
    assert r.c.ok(fs[0].node, "updateStatus", cm.L(0)) == "Active"
    seq = r.state()["statusSeq"]
    assert r.c.ok(fs[0].node, "updateStatus", cm.L(0)) == "Active" and r.state()["statusSeq"] == seq   # no change: nothing published
    r.c.fails(fs[0].node, "updateStatus", cm.L(9), prefix="not relayer")
    x = Relayer("x")
    rid = r.apply(x)
    r.c.fails(fs[0].node, "updateStatus", cm.L(rid), prefix="state")


def test_post_records_nothing(deploy, clock):
    """`post` is the on-chain fallback for the signatures of every certificate (spec §7.10), also of the types Registry
    does not carry, so it takes any type name of 1-32 ASCII letters, one that names no certificate included
    ("Nonsense": Registry has no catalogue to know it by, and readers skip it). It changes nothing and emits nothing;
    another name is `state`, a bad signature `signature`, a key that is not printable text `address`."""
    r = Env(deploy, clock)
    sig = "0x" + "11" * 65
    before = r.c.contract.state
    assert len(certs.NAMES) == 21
    for t in (*certs.NAMES, "Nonsense", "x", "A" * 32):
        res = r.c.call(Relayer("p").node, "post", cm.S(t), cm.S("some:key"), cm.S(sig))
        assert res["ok"] and not res["emitted"], (t, res)
    assert r.c.contract.state == before
    for t in ("", "A" * 33, "Mint1", "Mint ", " Mint", "Mint(", "M\u00efnt"):
        r.c.fails(Relayer("p").node, "post", cm.S(t), cm.S("k"), cm.S(sig), prefix="state")
    r.c.fails(Relayer("p").node, "post", cm.S("Genesis"), cm.S("k"), cm.S("0x12"), prefix="signature")
    r.c.fails(Relayer("p").node, "post", cm.S("Genesis"), cm.S("k" * 129), cm.S(sig), prefix="address")
    r.c.fails(Relayer("p").node, "post", cm.S("Genesis"), cm.S(""), cm.S(sig), prefix="address")
    assert r.c.contract.state == before


def test_conditions_and_votes_channel_target_acc(deploy, clock):
    """`conditionsDays` (key day) and `voteOutcomes` (key relayerId:voteStart) count each record once on first receipt;
    a repeat is `done` and adds nothing; the other ends stay as they were."""
    r, fs = normal(deploy, clock)
    x, y = Relayer("x"), Relayer("y")
    rx, ry = r.apply(x), r.apply(y)
    recs = []
    for rid in (rx, ry):
        vs = r.relayer(rid)["voteStart"]
        outcome(r, fs, rid)
        recs.append((f"{rid}:{vs}", certs.struct_hash("VoteOutcome", [r.reg, rid, vs, True, clock.now])))
    day = r.day()
    listed(r, fs, [rx])
    days = [(str(day), certs.struct_hash("ConditionsDay", [r.reg, day, certs.payload_hash(str(rx))]))]

    def resend(keys):
        raise AssertionError(f"nothing to re-send: {keys}")
    certs.check_channel(r.c, "voteOutcomes", "target", recs, resend=resend)
    certs.check_channel(r.c, "conditionsDays", "target", days, resend=resend)
    r.relay_refused(r.day_cert(fs, [rx, ry], signers=threshold(fs)), "done")
    assert r.channel("conditionsDays:target")[0] == 1 and r.channel("voteOutcomes:target")[0] == 2
    assert r.channel("decisions.registry:target")[0] == 0
    # a ConditionsDay of a future day, below T, or with a payload that is not canonical
    r.relay_refused(r.day_cert(fs, [rx], day=day + 1, signers=threshold(fs)), "time")
    clock.advance(days=1)
    r.relay_refused(r.day_cert(fs, [rx], signers=[0]), "signature")
    r.relay_refused(r.signer_of(fs).cert("ConditionsDay", [r.day(), None], "5,1", signers=threshold(fs)), "mismatch")
    assert r.relay(r.day_cert(fs, [rx, ry], signers=threshold(fs))) == "applied"
    assert r.c.get("getCertDone", cm.S("ConditionsDay"), cm.S(str(r.day()))) == "applied"
    assert r.c.get("getCertDone", cm.S("ConditionsDay"), cm.S(str(r.day() + 1))) == "none"
