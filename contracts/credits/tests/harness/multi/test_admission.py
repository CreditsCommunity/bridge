"""Admission of a relayer end to end across the ten contracts (plan Task 34; spec §5.8, §5.9.1, §5.9.2, §8.5): the applicant
applies in Registry and bonds and locks in Bonds, the members attest its four conditions in Attest with `B` read from Bonds,
the community vote runs in Tally, the VoteOutcome and the ConditionsDay reach Registry, `activate` makes it Active and the new
set reaches the vault and the nine copies; and the Bind flow: a key rotation reaches Bonds before the set that names it."""
import json
from decimal import Decimal

import contract as cm
from relay import invariants
from relay.bridge import Relayer
from relay.world import World

import aenv  # noqa: E402  (the attest env: its directory is on the path once relay.bridge is imported)

DAY = 86_400_000
VERSION = "1.0.0"


def rid_of(w, r):
    return next(i for i in range(len(w.b.relayers) + 4) if (json.loads(w["Registry"].get("getRelayer", cm.L(i)) or "{}")).get("nodeWallet") == r.b58)


def bond_b(w, r):
    """`B` as a member reads it in Bonds: held, bound, locked, the whole bond."""
    t = w["Bonds"].get("getBond", cm.S(r.b58)).split("|")
    return "1" if len(t) > 7 and t[7] == "1" and Decimal(t[4]) >= 100_000 else "0"


def attest_voters(w, voters):
    day = w.clock.now // DAY
    payload = "0|1|" + ",".join(f"{cm.b58(k)}:1" for k in sorted(voters))
    n = len(w.b.relayers)
    for r in w.b.relayers[:max(2, min(n // 2 + 1, 7))]:
        w["Tally"].ok(r.node, "submitVoters", cm.L(day), cm.I(0), cm.S(payload), cm.S(VERSION))


def test_admission_end_to_end(deploy, clock):
    """Relayer 5 is admitted: apply (Registry), bond and lock (Bonds), conditions attested by T members with `B` read from
    Bonds, a vote of members and community voters in Tally; Registry activates it; the set of six reaches the vault and the
    nine copies, and Bonds counts its key."""
    w = World(deploy, clock)
    w.settle()                                                       # the statuses of the founders are in every copy
    voter_keys = [cm.key(f"m-voter-{i}") for i in range(3)]
    for k in voter_keys:
        w["Tally"].ok(k, "registerVoter")
    clock.advance(seconds=1)
    attest_voters(w, voter_keys)
    clock.advance(seconds=1)
    a = Relayer("applicant")
    w.sim.watch(a)
    rid = w.b.reg_env.apply(a)
    assert json.loads(w["Registry"].get("getRelayer", cm.L(rid)))["status"] == "Applied"
    assert bond_b(w, a) == "0"
    w.b.bond(a)
    assert bond_b(w, a) == "0"                                       # bonded and bound, not yet locked: C-1
    w["Bonds"].ok(a.node, "lockBond")
    assert bond_b(w, a) == "1"
    log = w.settle()
    assert any(x.startswith(f"RelayerStatus {a.b58}:") and x.endswith("-> Tally: applied") for x in log)
    day = clock.now // DAY
    for r in w.b.relayers[:3]:
        w["Attest"].ok(r.node, "attest", cm.L(day), cm.S("conditions"), cm.S(f"{rid}:11{'1' if bond_b(w, a) == '1' else '0'}1"),
                       cm.S(VERSION))
    for k in voter_keys[:2]:
        w["Tally"].ok(k, "voteApplication", cm.L(rid), cm.B(True))
    for r in w.b.relayers[:2]:                                       # a third of the members (2 of 5) and a third of the 8 eligible
        w["Tally"].ok(r.node, "voteApplication", cm.L(rid), cm.B(True))
    assert w["Registry"].ok(cm.key("m-anyone"), "activate", cm.L(rid)) == "voting"       # no VoteOutcome relayed yet
    w.clock.advance(days=1)
    day = clock.now // DAY - 1
    w["Attest"].ok(w.b.relayers[0].node, "attest", cm.L(day), cm.S("participation"), cm.S(aenv.report(day, [1, 2])), cm.S(VERSION))
    log = w.sim.pump()                                               # Attest closed the day (its lazy step): ConditionsDay is relayed
    assert any(x.endswith("-> Registry: applied") and x.startswith("VoteOutcome") for x in log), log
    assert any(x.endswith("-> Registry: applied") and x.startswith("ConditionsDay") for x in log), log
    assert w["Registry"].ok(cm.key("m-anyone"), "activate", cm.L(rid)) == "Active"
    log = w.settle()
    nonce = json.loads(w["Registry"].get("getSignerSet", cm.L(-1)))["nonce"]
    assert nonce == 1 and w.vault.signer_nonce == 1
    assert a.signer(0) in json.loads(w["Registry"].get("getSignerSet", cm.L(1)))["signers"]
    assert f"SignerSet 1 -> Bonds: applied" in log and f"SignerSet 1 -> Gov: applied" in log


def test_key_rotation_bindnonce_flow_registry_to_bonds_to_every_copy(deploy, clock):
    """Check (b): relayer 3 rotates its signer key in Registry (a new Bind at the record's bindNonce); anyone records the same
    Bind in Bonds (`bindUpdate`, both signatures); Bonds then takes the next signer set (the new key) and every copy and the
    vault follow with signatures of the new key; the old key no longer signs. Bonds' bindNonce equals Registry's."""
    w = World(deploy, clock)
    r = w.b.relayers[3]
    rid = rid_of(w, r)
    rec = json.loads(w["Registry"].get("getRelayer", cm.L(rid)))
    nonce = rec["bindNonce"]
    ws, ss = w.b.reg_env.bind_sigs(r, 1, nonce)
    w["Registry"].ok(r.node, "rotateSigner", cm.S(r.signer(1)), cm.S(ws), cm.S(ss))
    r.cur = 1
    rec = json.loads(w["Registry"].get("getRelayer", cm.L(rid)))
    assert rec["bindNonce"] == nonce + 1
    before = w["Bonds"].get("getBond", cm.S(r.b58)).split("|")
    assert before[3] == str(nonce - 1)                               # Bonds holds the last Bind it saw (nonce-1) until the update is relayed
    res = w["Bonds"].ok(cm.key("m-anyone"), "bindUpdate", cm.S(r.b58), cm.S(r.signer(1)), cm.S(cm.b58(r.ret)), cm.L(nonce),
                        cm.S(ws), cm.S(ss))
    assert res == "applied"
    after = w["Bonds"].get("getBond", cm.S(r.b58)).split("|")
    assert after[3] == str(nonce) and int(after[3]) + 1 == rec["bindNonce"]          # both count the Binds the same way
    log = w.settle()
    s1 = json.loads(w["Registry"].get("getSignerSet", cm.L(-1)))
    assert s1["nonce"] >= 1 and r.signer(1) in s1["signers"] and r.signer(0) not in s1["signers"]
    assert f"SignerSet {s1['nonce']} -> Bonds: applied" in log
    assert w.vault.signer_nonce == s1["nonce"]


def test_squatters_cannot_keep_an_honest_applicant_out(deploy, clock):
    """I-4: eight squatting wallets hold every application slot. At 3 days an honest applicant takes the oldest one, is
    listed by a ConditionsDay, stays while new wallets displace every other application, and becomes Active."""
    w = World(deploy, clock)
    w.settle()
    voter_keys = [cm.key(f"m-voter-{i}") for i in range(3)]
    for k in voter_keys:
        w["Tally"].ok(k, "registerVoter")
    clock.advance(seconds=1)
    attest_voters(w, voter_keys)
    env = w.b.reg_env
    squat = [Relayer(f"squat-{i}") for i in range(8)]
    w.sim.watch(*squat)
    for s in squat:
        env.apply(s)
    w.settle()
    a = Relayer("honest")
    w.sim.watch(a)
    env.refused(a, "limit")
    clock.advance(days=3)
    rid = env.apply(a)
    assert json.loads(w["Registry"].get("getRelayerStatus", cm.S(squat[0].b58)))["status"] == 7          # Cancelled
    w.b.bond(a)
    w["Bonds"].ok(a.node, "lockBond")
    w.settle()
    day = clock.now // DAY
    for r in w.b.relayers[:3]:
        w["Attest"].ok(r.node, "attest", cm.L(day), cm.S("conditions"), cm.S(f"{rid}:11{bond_b(w, a)}1"), cm.S(VERSION))
    for k in voter_keys[:2]:
        w["Tally"].ok(k, "voteApplication", cm.L(rid), cm.B(True))
    for r in w.b.relayers[:2]:
        w["Tally"].ok(r.node, "voteApplication", cm.L(rid), cm.B(True))
    w.clock.advance(days=1)
    day = clock.now // DAY - 1
    w["Attest"].ok(w.b.relayers[0].node, "attest", cm.L(day), cm.S("participation"), cm.S(aenv.report(day, [1, 2])),
                   cm.S(VERSION))
    log = w.sim.pump()
    assert any(x.endswith("-> Registry: applied") and x.startswith("ConditionsDay") for x in log), log
    assert json.loads(w["Registry"].get("getRelayer", cm.L(rid)))["listed"] == 1
    # seven new wallets displace the seven squatters that are older; then the honest application is the oldest
    more = [Relayer(f"squat2-{i}") for i in range(14)]
    w.sim.watch(*more)
    for s in more[:7]:
        env.apply(s)
    w.clock.advance(days=3)
    for s in more[7:]:
        env.apply(s)
    env.refused(Relayer("squat3"), "limit")                          # only the honest one is old, and it is listed
    assert json.loads(w["Registry"].get("getRelayer", cm.L(rid)))["status"] == "Applied"
    assert sum(x["status"] == "Applied" for x in json.loads(w["Registry"].get("getRelayers"))) == 8
    w.settle()
    day = clock.now // DAY
    for r in w.b.relayers[:3]:
        w["Attest"].ok(r.node, "attest", cm.L(day), cm.S("conditions"), cm.S(f"{rid}:11{bond_b(w, a)}1"), cm.S(VERSION))
    w.clock.advance(days=1)
    day = clock.now // DAY - 1
    w["Attest"].ok(w.b.relayers[0].node, "attest", cm.L(day), cm.S("participation"), cm.S(aenv.report(day, [1, 2])),
                   cm.S(VERSION))
    w.sim.pump()
    assert w["Registry"].ok(cm.key("m-anyone"), "activate", cm.L(rid)) == "Active"
    w.settle()


def test_late_vote_outcome_of_a_displaced_application(deploy, clock):
    """I-4, the relay window: a vote passes in Tally, the record is displaced in Registry before the VoteOutcome arrives.
    Registry refuses it and nothing comes back; Tally has counted it on `voteOutcomes`, so that channel stays one record
    behind at Registry (as for an application cancelled with its outcome in flight)."""
    w = World(deploy, clock)
    w.settle()
    voter_keys = [cm.key(f"m-voter-{i}") for i in range(3)]
    for k in voter_keys:
        w["Tally"].ok(k, "registerVoter")
    clock.advance(seconds=1)
    attest_voters(w, voter_keys)
    clock.advance(seconds=1)
    env = w.b.reg_env
    squat = [Relayer(f"late-{i}") for i in range(8)]
    w.sim.watch(*squat)
    ids = [env.apply(s) for s in squat]
    w.settle()
    clock.advance(days=3)
    for k in voter_keys[:2]:
        w["Tally"].ok(k, "voteApplication", cm.L(ids[0]), cm.B(True))
    for r in w.b.relayers[:2]:
        w["Tally"].ok(r.node, "voteApplication", cm.L(ids[0]), cm.B(True))
    assert w["Tally"].get("getVoteOutcome", cm.L(ids[0])).split("|")[2] == "1"          # passed, not yet relayed
    a = Relayer("late-honest")
    w.sim.watch(a)
    rid = env.apply(a)                                                                  # displaces squat[0]
    back = env.apply(squat[0])                                                          # its new application
    log = w.sim.pump()
    assert not any(x.startswith("VoteOutcome") and x.endswith("-> Registry: applied") for x in log), log
    assert w["Registry"].get("getRelayer", cm.L(ids[0])) == ""
    for i in (rid, back):
        rec = json.loads(w["Registry"].get("getRelayer", cm.L(i)))
        assert rec["status"] == "Applied", rec
        assert w["Registry"].ok(cm.key("m-anyone"), "activate", cm.L(i)) == "voting"
    assert invariants.alignment(w.b)["voteOutcomes"] == "lag 1"
