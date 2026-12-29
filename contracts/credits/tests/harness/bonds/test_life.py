"""Bonds' end of life (plan Task 14; spec 9.8 §5.6.5, §8.10, Q2-B): the block at once, the hold on the members at the
block, `bondRelease` (majority, 7 days, Bonds' hard checks at arrival and at application), the final release by time
alone, and the decision table (subjects, the proposalId window)."""
from decimal import Decimal

import contract as cm
from benv import Relayer, emitted, linked, DAY, HOUR, K_BLOCK, K_BOND, K_BOND_RELEASE, RS_CANCELLED

YEAR = 365 * DAY


def blocked(deploy, clock, n=4):
    b, f = linked(deploy, clock, n)
    assert b.decide(1, K_BLOCK, "", "") == "applied"
    return b, f, clock.now


def release(b, pid, key, **k):
    return b.decide(pid, K_BOND_RELEASE, key, "", **k)


def release_cert(b, pid, key, **k):
    return b.decision_cert(pid, K_BOND_RELEASE, key, "", **k)


def rel(b, key):
    return b.c.get("getRelease", cm.S(key))


def test_block_at_once_bond_and_releases_follow_end_of_life(deploy, clock):
    b, f = linked(deploy, clock)
    assert b.decide(1, K_BOND, "", "60000.000000") == "applied"
    clock.advance(days=30)
    assert b.decide(2, K_BLOCK, "", "") == "applied"
    at = clock.now
    assert rel(b, f[0].b58) == f"1|{at}|1|0" and rel(b, "final") == f"1|{at}|3|0"
    assert b.state()["blocked"] == 1
    a = Relayer("a0")
    assert b.c.fails(a.node, "payable", cm.D("10000"), cm.h.v_bytes(b"bond"), prefix="blocked") == "blocked: closed"
    b.c.fails(a.node, "bindBond", *b.bind_args(a), prefix="blocked")
    assert b.c.fails(f[0].node, "withdrawBond", prefix="blocked") == "blocked: end of life"
    assert b.c.fails(b.relayer, "releaseExcessBond", cm.S(f[1].b58), prefix="blocked") == "blocked: end of life"


def test_no_release_without_bond_release_even_after_730_days(deploy, clock):
    b, f, at = blocked(deploy, clock)
    b.exit(f, [f[0]])
    clock.advance(days=731)
    assert b.clear(f[0]) == "applied"
    assert b.c.fails(f[0].node, "withdrawBond", prefix="blocked") == "blocked: end of life"
    assert b.c.fails(f[1].node, "withdrawBond", prefix="blocked") == "blocked: end of life"


def test_bond_release_majority_7_days(deploy, clock):
    b, f, at = blocked(deploy, clock)
    clock.set(at + 730 * DAY)
    cert = release_cert(b, 2, "final")
    assert b.refused(b.signer.resign(cert, [0, 1]), "signature") == "signature: below the threshold"   # majority 3
    assert b.c.relay(b.relayer, b.signer.resign(cert, [0, 1, 2])) == f"pending {clock.now + 7 * DAY}"
    clock.advance(days=7, ms=-1)
    b.c.fails(f[0].node, "withdrawBond", prefix="blocked")
    clock.advance(ms=1)
    res = b.c.call(f[0].node, "withdrawBond")                      # the lazy run applies it first
    assert res["ok"] and emitted(res) == [(cm.b58(f[0].ret), Decimal(100000))]
    assert rel(b, "final").endswith("|1")


def test_bond_release_early_hard_checks(deploy, clock):
    """An early release: blocked, a member at the block, 365 days after the block, out of the copy, the vault view
    showing it (removedFromVaultAt + 30 days), its bond held; otherwise `state` at arrival."""
    b, f = linked(deploy, clock, 4)
    assert b.refused(release_cert(b, 2, f[0].b58), "state") == "state: bondRelease"     # not blocked
    a = b.bonded(Relayer("a0"))
    assert b.decide(1, K_BLOCK, "", "") == "applied"
    at = clock.now
    clock.set(at + YEAR)
    assert b.refused(release_cert(b, 2, f[0].b58), "state") == "state: bondRelease"     # still in the copy
    b.exit(f, [f[0]])
    assert b.refused(release_cert(b, 2, f[0].b58), "state") == "state: bondRelease"     # removed less than 30 days
    clock.advance(days=30)
    assert b.refused(release_cert(b, 2, a.b58), "state") == "state: bondRelease"        # not a member at the block
    assert b.refused(release_cert(b, 2, "x"), "address")
    assert release(b, 2, f[0].b58).startswith("pending")


def test_bond_release_final_730_or_empty_view(deploy, clock):
    b, f, at = blocked(deploy, clock)
    clock.set(at + 730 * DAY - 1)
    assert b.refused(release_cert(b, 2, "final"), "state") == "state: bondRelease"
    assert b.view(0, 1) == "applied"                               # an hour after the block, users still hold USDC
    assert b.refused(release_cert(b, 2, "final"), "state") == "state: bondRelease"
    clock.advance(hours=1)
    assert b.view(0, 0) == "applied"
    assert release(b, 2, "final").startswith("pending")


def test_zero_path_needs_post_block_view(deploy, clock):
    b, f = linked(deploy, clock)
    clock.set((clock.now // HOUR) * HOUR + HOUR // 2)
    assert b.view(0, 0) == "applied"                               # held before the block (its hour starts before)
    assert b.decide(1, K_BLOCK, "", "") == "applied"
    assert b.refused(release_cert(b, 2, "final"), "state") == "state: bondRelease"
    clock.advance(hours=1)
    assert b.view(0, 0) == "applied"
    assert release(b, 2, "final").startswith("pending")


def test_final_release_last_two_members(deploy, clock):
    """The last two members, whom no set can drop, leave by time alone at the final release: no BondClear, no exit."""
    b, f, at = blocked(deploy, clock, 2)
    clock.set(at + 730 * DAY)
    assert release(b, 2, "final").startswith("pending")
    clock.advance(days=7)
    for r in f:
        res = b.c.call(r.node, "withdrawBond")
        assert res["ok"] and emitted(res) == [(cm.b58(r.ret), Decimal(100000))]


def test_final_release_frees_member_added_after_block(deploy, clock):
    """Spec §5.6.5: at the final release every bound bond still in the copy leaves by time alone, also a relayer
    that became a member after the block (it is not bound by the end of life, but no set can drop the last members),
    without exit or BondClear; Bonds' own hard checks stay: a slashed one is never paid."""
    b, f = linked(deploy, clock, 2)
    a, s = b.bonded(Relayer("a0")), b.bonded(Relayer("a1"))
    for r in (a, s):
        b.c.ok(r.node, "lockBond")
    assert b.decide(1, K_BLOCK, "", "") == "applied"
    at = clock.now
    every = f + [a, s]
    b.signer_set(1, [r.member() for r in every], [r.keys[0] for r in every])
    assert rel(b, a.b58) == f"1|{at}|0|0"                          # not a member at the block
    assert b.slash(s, 0) == "applied"
    assert b.c.fails(a.node, "withdrawBond", prefix="state") == "state: member"
    clock.set(at + 730 * DAY)
    assert release(b, 2, "final").startswith("pending")
    clock.advance(days=7)
    for r in [a] + f:
        res = b.c.call(r.node, "withdrawBond")
        assert res["ok"] and emitted(res) == [(cm.b58(r.ret), Decimal(100000))], res["error"]
    assert b.c.fails(s.node, "withdrawBond", prefix="state") == "state: no bond"
    assert b.accounts() == "0.000000|0.000000|100000.000000"


def test_final_release_frees_member_added_after_block_then_dropped(deploy, clock):
    """Coordinator ruling on Task 14 fix round 1: at the final release every held, locked bond leaves by time alone,
    also a relayer that joined after the block and was dropped from the copy again, with no BondClear (it may be
    unreachable at the end of life)."""
    b, f = linked(deploy, clock, 3)
    a = b.bonded(Relayer("a0"))
    b.c.ok(a.node, "lockBond")
    assert b.decide(1, K_BLOCK, "", "") == "applied"
    at = clock.now
    b.signer_set(1, [r.member() for r in f + [a]], [r.keys[0] for r in f + [a]])
    b.exit(f + [a], [a])                                            # dropped again, left, the view shows it
    assert b.bond(a)["clearedExitNonce"] == "-1"
    clock.set(at + 730 * DAY)
    assert b.c.fails(a.node, "withdrawBond", prefix="state") == "state: no BondClear"   # before it: BondClear path
    assert release(b, 2, "final").startswith("pending")
    clock.advance(days=7)
    res = b.c.call(a.node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(a.ret), Decimal(100000))], res["error"]


def test_bond_release_refused_relayed_again_later(deploy, clock):
    b, f, at = blocked(deploy, clock)
    b.exit(f, [f[0]])
    clock.set(at + YEAR - 1)
    cert = release_cert(b, 2, f[0].b58)          # Gov executes it now (a decision executed 14 days ago is a replay: done)
    assert b.refused(cert, "state") == "state: bondRelease"
    assert b.c.get("getCertDone", cm.S("Decision"), cm.S("2")) == "none"
    clock.advance(ms=1)
    assert b.c.relay(b.relayer, cert) == f"pending {clock.now + 7 * DAY}"


def test_bond_release_skipped_when_slashed_meanwhile(deploy, clock):
    b, f, at = blocked(deploy, clock, 5)
    b.exit(f, [f[0]])
    clock.set(at + YEAR)
    assert release(b, 2, f[0].b58).startswith("pending")
    assert b.slash(f[0], 0) == "applied"
    clock.advance(days=7)
    b.c.fails(f[0].node, "withdrawBond", prefix="state")           # the lazy run skipped it; slashed anyway
    assert rel(b, f[0].b58) == f"1|{at}|1|0"


def test_bond_release_non_member_at_block_keeps_normal_rules(deploy, clock):
    b, f = linked(deploy, clock)
    a = b.bonded(Relayer("a0"))
    b.c.ok(a.node, "lockBond")
    assert b.decide(1, K_BLOCK, "", "") == "applied"
    assert rel(b, a.b58).split("|")[2] == "0"
    b.c.fails(a.node, "withdrawBond", prefix="time")
    b.status(a, 1, RS_CANCELLED)
    clock.advance(days=7)
    res = b.c.call(a.node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(a.ret), Decimal(100000))]


def test_end_of_life_on_every_bond_out_path(deploy, clock):
    """withdrawBond and releaseExcessBond hold a member at the block until its bondRelease; then they pay under their
    other rules (an early release keeps BondClear)."""
    b, f = linked(deploy, clock, 4)
    assert b.decide(1, K_BOND, "", "60000.000000") == "applied"
    assert b.decide(2, K_BLOCK, "", "") == "applied"
    at = clock.now
    b.exit(f, [f[0]])
    clock.set(at + YEAR)
    for m, args in (("withdrawBond", ()), ("releaseExcessBond", (cm.S(f[0].b58),))):
        assert b.c.fails(f[0].node, m, *args, prefix="blocked") == "blocked: end of life"
    assert release(b, 3, f[0].b58).startswith("pending")
    clock.advance(days=7)
    res = b.c.call(b.relayer, "releaseExcessBond", cm.S(f[0].b58))
    assert res["ok"] and emitted(res) == [(cm.b58(f[0].ret), Decimal(40000))]
    assert b.c.fails(f[0].node, "withdrawBond", prefix="state") == "state: no BondClear"
    assert b.c.fails(b.relayer, "releaseExcessBond", cm.S(f[1].b58), prefix="blocked") == "blocked: end of life"


def test_early_release_needs_bond_clear_final_does_not(deploy, clock):
    b, f, at = blocked(deploy, clock)
    b.exit(f, [f[0]])
    clock.set(at + YEAR)
    assert release(b, 2, f[0].b58).startswith("pending")
    clock.advance(days=7)
    assert b.c.fails(f[0].node, "withdrawBond", prefix="state") == "state: no BondClear"
    assert b.clear(f[0]) == "applied"
    res = b.c.call(f[0].node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(f[0].ret), Decimal(100000))]
    clock.set(at + 730 * DAY)
    assert release(b, 3, "final").startswith("pending")
    clock.advance(days=7)
    res = b.c.call(f[1].node, "withdrawBond")                      # a member, no exit, no BondClear
    assert res["ok"] and emitted(res) == [(cm.b58(f[1].ret), Decimal(100000))]


def test_block_target_answers_risk_class(deploy, clock):
    """Task 7 carry (Target.risk(9, "")): the block is a risk class Bonds holds, applied at once, once."""
    b, f = linked(deploy, clock)
    assert b.decide(1, K_BLOCK, "", "") == "applied"
    at = clock.now
    clock.advance(days=1)
    assert b.decide(2, K_BLOCK, "", "", seq=2) == "applied"        # a later block changes nothing
    assert rel(b, "final").split("|")[:2] == ["1", str(at)]


def test_decision_subjects_ceiling(deploy, clock):
    """Task 7 carry: 256 (kind, key) subjects, never evicted; the 257th new subject `limit`, an old one still moves."""
    b, f = linked(deploy, clock)
    for i in range(256):
        assert b.decide(1 + i, K_BLOCK, f"k{i}", "") == "applied"
    assert b.c.get("getBounds").split("|")[7] == "256/256"
    assert b.refused(b.decision_cert(300, K_BLOCK, "k256", ""), "limit") == "limit: too many subjects"
    assert b.decide(301, K_BLOCK, "k3", "", seq=2) == "applied"


def test_decisions_channel_seqwin_over_proposal_id(deploy, clock):
    """Task 8 carry: a decision below the proposalId window is applied when its (kind, key) seq is newer, not counted,
    and answers `late`; one received inside the window `applied`; one never received `none`."""
    b, f = linked(deploy, clock)
    assert b.decide(1000, K_BLOCK, "a", "") == "applied"           # the window is now [745, 1000]
    n0 = b.c.channels()["decisions.bonds:target"][0]
    assert b.decide(5, K_BOND, "", "60000.000000") == "applied"
    assert b.c.get("getParams") == "60000.000000|50000.000000"
    assert b.c.channels()["decisions.bonds:target"][0] == n0
    assert b.c.get("getCertDone", cm.S("Decision"), cm.S("5")) == "late"
    assert b.c.get("getCertDone", cm.S("Decision"), cm.S("1000")) == "applied"
    assert b.c.get("getCertDone", cm.S("Decision"), cm.S("6")) == "none"
    assert b.c.get("getCertDone", cm.S("Decision"), cm.S("999")) == "none"
