"""Relayer lifecycle in Normal (§7.6, §7.7, §8.6; §5.4 submitDigest, updateStatus, leave,
withdrawBond; plan Decision 14): digests and divergence, condition inactivity, leave with the Leave
signature and the bond release after the vault removed the relayer. Four founders in Normal (T = 3)."""
from decimal import Decimal

import pytest

import bridge as bm
from bridge import (DAY_MS, HOUR_MS, L, S, attest, attest_vault, b58, bind_sigs, conditions_payload, day_of,
                    leave_sig, normal)


@pytest.fixture
def bridge(ex, bytecode, recorder, clock, executor):
    b = bm.deploy(ex, recorder, bytecode, executor=executor)
    b.rels = normal(b, clock, 4)
    return b


@pytest.fixture
def rels4(bridge):
    return bridge.rels


def digest(i: int) -> str:
    return "0x" + f"{i:02x}" * 32


def submit(b, rel, period, h, version="v1") -> str:
    return b.ok(rel.node, "submitDigest", L(period), S(h), S(version))


def record(b, rel) -> dict:
    return b.getj("getRelayer", L(rel.id))


def signers(b) -> list:
    return b.getj("getSignerSet", L(-1))["signers"]


def leave(b, rel):
    nonce = record(b, rel)["bindNonce"]
    b.ok(rel.node, "leave", S(leave_sig(rel, nonce)))


def test_snapshot_at_first_call_of_the_hour(bridge, clock, rels4):
    """§7.6: the snapshot is taken by the first call of an hour (in Normal) and kept for the hour."""
    assert bridge.get("getSnapshot") == ""                      # the link call ran in AwaitingVault
    hour = clock.now // HOUR_MS
    bridge.ok(rels4[0].node, "updateStatus", L(rels4[0].id))
    snap = bridge.getj("getSnapshot")
    assert snap == {"period": hour, "totalSupply": "0.000000", "nextWithdrawalId": 0, "signerNonce": 0,
                    "mintedBelow": 0}
    assert submit(bridge, rels4[0], hour, digest(1)) == "pending 1"
    bridge.fails(rels4[0].node, "submitDigest", L(hour), S(digest(2)), S("v1"), prefix="limit")   # once a period
    bridge.fails(rels4[1].node, "submitDigest", L(hour - 1), S(digest(1)), S("v1"), prefix="time")  # no snapshot
    bridge.fails(rels4[1].node, "submitDigest", L(hour + 1), S(digest(1)), S("v1"), prefix="time")
    bridge.fails(rels4[1].node, "submitDigest", L(hour), S("0x12"), S("v1"), prefix="mismatch")
    bridge.fails(rels4[1].node, "submitDigest", L(hour), S(digest(1)), S("v9"), prefix="version")
    bridge.fails(bm.key("alice"), "submitDigest", L(hour), S(digest(1)), S("v1"), prefix="not relayer")
    clock.advance(hours=1)
    assert submit(bridge, rels4[1], hour, digest(1)) == "pending 2"     # the previous hour, still kept
    assert bridge.getj("getSnapshot")["period"] == hour + 1             # that call took the new hour's
    clock.advance(hours=1)
    bridge.fails(rels4[2].node, "submitDigest", L(hour), S(digest(1)), S("v1"), prefix="time")


def test_digest_divergence_marks(bridge, clock, rels4):
    """§7.7: R3 differs from the digest T = 3 others agree on in 3 periods (before, after and among
    them) → divergence in 3 of the last 24 → Inactive; it stays in the signer set (Decision 14: 7 days)
    and is out of N and T at once. 24 hours later its marks are out of the window: Active again."""
    odd = rels4[3]
    for k in range(3):
        bridge.ok(rels4[0].node, "updateStatus", L(odd.id))          # takes the hour's snapshot
        p = bridge.getj("getSnapshot")["period"]
        assert p == clock.now // HOUR_MS
        if k == 0:
            assert submit(bridge, odd, p, digest(9)) == "pending 1"
        assert submit(bridge, rels4[0], p, digest(1)) == "pending 1"
        if k == 2:
            assert submit(bridge, odd, p, digest(9)) == "pending 1"
        assert submit(bridge, rels4[1], p, digest(1)) == "pending 2"
        assert submit(bridge, rels4[2], p, digest(1)) == "accepted"
        if k == 1:
            assert submit(bridge, odd, p, digest(9)) == "divergent"
            bridge.fails(odd.node, "submitDigest", L(p), S(digest(1)), S("v1"), prefix="limit")
        d = [x for x in bridge.getj("getDigests") if x["period"] == p][0]
        assert d["accepted"] == digest(1) and d["marked"] == [odd.slot]
        assert record(bridge, odd)["divergences"] == k + 1
        clock.advance(hours=1)
    assert bridge.ok(rels4[0].node, "updateStatus", L(odd.id)) == "Inactive"
    rec = record(bridge, odd)
    assert rec["status"] == "Inactive" and rec["inactiveReasons"] == 4 and rec["divergences"] == 3
    assert bridge.getj("getThresholds")["n"] == 3
    assert odd.evm_signer.address.lower() in signers(bridge)            # still a member (7 days)
    assert bridge.getj("getSignerSet", L(-1))["nonce"] == 0
    # an Inactive relayer may still submit: its digest is compared, not counted
    p = bridge.getj("getSnapshot")["period"]
    assert submit(bridge, odd, p, digest(1)) == "pending 0"
    clock.advance(hours=24)
    assert bridge.ok(rels4[1].node, "updateStatus", L(odd.id)) == "Active"
    assert record(bridge, odd)["divergences"] == 0
    assert bridge.getj("getThresholds")["n"] == 4


def test_leave_needs_evm_wallet_signature(bridge, clock, rels4):
    """§5.4 leave: the Leave signature of evmWallet with the current bindNonce, then + 1; an empty
    signature while Active and a used nonce are refused (`signature`)."""
    r = rels4[3]
    nonce = record(bridge, r)["bindNonce"]
    bridge.fails(r.node, "leave", S(""), prefix="signature")
    bridge.fails(r.node, "leave", S(leave_sig(r, nonce + 1)), prefix="signature")
    bridge.fails(r.node, "leave", S(leave_sig(rels4[2], nonce)), prefix="signature")   # another wallet's
    w, _ = bind_sigs(r, nonce)                                     # setRelayerReturn uses the nonce
    bridge.ok(r.node, "setRelayerReturn", S(b58(r.csreturn)), S(w))
    bridge.fails(r.node, "leave", S(leave_sig(r, nonce)), prefix="signature")         # replayed nonce
    bridge.ok(r.node, "leave", S(leave_sig(r, nonce + 1)))
    rec = record(bridge, r)
    assert rec["status"] == "Exiting" and rec["bindNonce"] == nonce + 2 and rec["founder"] is False
    s = bridge.getj("getSignerSet", L(-1))
    assert s["nonce"] == 1 and r.evm_signer.address.lower() not in s["signers"] and len(s["signers"]) == 3
    bridge.fails(r.node, "leave", S(leave_sig(r, nonce + 2)), prefix="state")         # already Exiting
    assert bridge.getj("getThresholds")["n"] == 3


def test_leave_keeps_two_members(bridge, rels4):
    """Decision 14: a voluntary leave that would take the signer set below 2 members is refused."""
    leave(bridge, rels4[3])
    leave(bridge, rels4[2])
    assert len(signers(bridge)) == 2
    nonce = record(bridge, rels4[1])["bindNonce"]
    bridge.fails(rels4[1].node, "leave", S(leave_sig(rels4[1], nonce)), prefix="state")


def test_withdraw_bond_waits_for_vault_and_30_days(bridge, clock, rels4):
    """C2: withdrawBond needs the vault view to show a set with nonce ≥ exitNonce, 30 days after
    leave and 30 days after the vault applied that set."""
    r = rels4[3]
    leave(bridge, r)
    exit_nonce = bridge.getj("getSignerSet", L(-1))["nonce"]
    assert exit_nonce == 1
    bridge.fails(r.node, "withdrawBond", prefix="state")
    clock.advance(days=30)
    bridge.fails(r.node, "withdrawBond", prefix="state")                  # the vault still holds set 0
    # requirement e: a view of a set never recorded is refused
    bridge.fails(rels4[0].node, "attest", L(clock.now // HOUR_MS), S("vault"),
                 S(bm.vault_payload(user_usdc="0", next_deposit=0, nonce=2)), S("v1"), prefix="mismatch")
    attest_vault(bridge, rels4[:3], user_usdc="0", next_deposit=0, nonce=exit_nonce)
    removed_at = clock.now
    bridge.fails(r.node, "withdrawBond", prefix="time")                   # 30 days after the vault removal
    # requirement e: a newer view with a lower signerNonce is refused
    clock.advance(hours=1)
    bridge.fails(rels4[0].node, "attest", L(clock.now // HOUR_MS), S("vault"),
                 S(bm.vault_payload(user_usdc="0", next_deposit=0, nonce=0)), S("v1"), prefix="mismatch")
    clock.set(removed_at + 30 * DAY_MS - 1)
    bridge.fails(r.node, "withdrawBond", prefix="time")
    clock.set(removed_at + 30 * DAY_MS)
    before = bridge.accounts()
    bridge.ok(r.node, "withdrawBond")
    assert Decimal(bridge.get("getCsClaimable", S(b58(r.csreturn)))) == Decimal("100000")
    assert bridge.get("getRelayer", L(r.id)) == ""                         # Exited, compacted
    after = bridge.accounts()
    assert Decimal(after["bonds"]) == Decimal(before["bonds"]) - 100000
    assert Decimal(after["csClaimable"]) == Decimal(before["csClaimable"]) + 100000
    bridge.fails(r.node, "withdrawBond", prefix="not relayer")


def test_bond_goes_only_to_csreturn(bridge, clock, rels4):
    """D15: the bond goes to csClaimable[csReturn] only; the node wallet's claimable stays 0."""
    r = rels4[2]
    leave(bridge, r)
    attest_vault(bridge, [rels4[0], rels4[1], rels4[3]], user_usdc="0", next_deposit=0, nonce=1)
    clock.advance(days=30)
    bridge.ok(r.node, "withdrawBond")
    assert Decimal(bridge.get("getCsClaimable", S(b58(r.node)))) == 0
    assert Decimal(bridge.get("getCsClaimable", S(b58(r.csreturn)))) == Decimal("100000")
    bridge.ok(r.node, "deliverCs", S(b58(r.csreturn)))                    # anyone may deliver it
    assert Decimal(bridge.get("getCsClaimable", S(b58(r.csreturn)))) == 0


def condition_day(bridge, clock, rels, subject, value):
    """The three others attest subject's three conditions as value today; returns the last answer."""
    today = day_of(clock.now)
    ids = [x.id for x in rels]
    out = None
    for rel in rels:
        if rel is not subject:
            out = attest(bridge, rel, today, "conditions", conditions_payload(ids, {subject.id: value}, rel.id))
    return out


def keep_up(bridge, clock, rels, subject):
    """Task 15: what else is expected of the relayers today (Decision 17): this hour's digest,
    yesterday's report and the subject's own conditions (all unknown), so that the participation
    rule (§8.6) does not interfere with a test that spans epochs."""
    hour = clock.now // HOUR_MS
    today = day_of(clock.now)
    [report] = bm.participation_payloads(today - 1, [x.node for x in rels])
    for rel in rels:
        submit(bridge, rel, hour, digest(7))
        attest(bridge, rel, today - 1, "participation", report)
    attest(bridge, subject, today, "conditions", conditions_payload([x.id for x in rels], {}, subject.id))


def test_leave_without_sig_after_180_days_inactive(bridge, clock, rels4):
    """§8.6 and finding 12: R3's conditions are accepted false for 30 days (more than half of the
    active relayers) → Inactive (fail days counted); after 180 days Inactive it may leave with an
    empty signature; the bond still goes to csReturn only."""
    r = rels4[3]
    for d in range(30):
        keep_up(bridge, clock, rels4, r)
        condition_day(bridge, clock, rels4, r, "000")
        rec = record(bridge, r)
        assert rec["status"] == ("Inactive" if d == 29 else "Active"), (d, rec)
        clock.advance(days=1)
    assert record(bridge, r)["inactiveReasons"] == 2
    assert r.evm_signer.address.lower() not in signers(bridge)            # out of the set at once
    nonce = record(bridge, r)["bindNonce"]
    bridge.fails(r.node, "leave", S(""), prefix="signature")
    inactive_since = clock.now - DAY_MS
    clock.set(inactive_since + 180 * DAY_MS - 1)
    bridge.fails(r.node, "leave", S(""), prefix="signature")
    clock.set(inactive_since + 180 * DAY_MS)
    bridge.ok(r.node, "leave", S(""))
    rec = record(bridge, r)
    assert rec["status"] == "Exiting" and rec["bindNonce"] == nonce + 1
    attest_vault(bridge, rels4[:3], user_usdc="0", next_deposit=0, nonce=1)
    clock.advance(days=30)
    bridge.ok(r.node, "withdrawBond")
    assert Decimal(bridge.get("getCsClaimable", S(b58(r.csreturn)))) == Decimal("100000")
    assert Decimal(bridge.get("getCsClaimable", S(b58(r.node)))) == 0


def test_conditions_true_again_reactivates(bridge, clock, rels4):
    """§8.6: when all conditions are accepted true again → Active with the same bond, no vote."""
    r = rels4[3]
    for _ in range(30):
        keep_up(bridge, clock, rels4, r)
        condition_day(bridge, clock, rels4, r, "000")
        clock.advance(days=1)
    assert record(bridge, r)["status"] == "Inactive"
    assert condition_day(bridge, clock, rels4, r, "111").startswith(("accepted", "pending"))
    rec = record(bridge, r)
    assert rec["status"] == "Active" and rec["bondCs"] == "100000.000000"
    assert r.evm_signer.address.lower() in signers(bridge)


def test_lifecycle_methods_closed_before_normal(ex, bytecode, recorder, clock, executor):
    """§5.12: submitDigest and updateStatus only from Normal on."""
    b = bm.deploy(ex, recorder, bytecode, executor=executor)
    rels = bm.make_relayers(3)
    bm.bootstrap(b, clock, rels)
    b.fails(rels[0].node, "updateStatus", L(0), prefix="state")
    b.fails(rels[0].node, "submitDigest", L(clock.now // HOUR_MS), S(digest(1)), S("v1"), prefix="state")


def test_repeat_accepts_report_after_threshold_drop(bridge, clock, rels4):
    """Task 9 fix 1: N = 4, T = 3. R0 and R1 report X for two days ago, R2 reports Y, R3 nothing. R3
    becomes Inactive (digest divergence) → N = 3, T = 2: every active relayer has sent, but a repeat
    of X by a relayer that backs it is re-evaluated and accepts the day; another hash stays `limit`."""
    a, b, c, d = rels4
    day = day_of(clock.now) - 2                                            # (yesterday's: Bootstrap's)
    [x] = bm.participation_payloads(day, [r.node for r in rels4])
    [y] = bm.participation_payloads(day, [a.node])
    assert attest(bridge, a, day, "participation", x) == "pending 1"
    assert attest(bridge, b, day, "participation", x) == "pending 2"
    assert attest(bridge, c, day, "participation", y) == "pending 1"
    assert attest(bridge, a, day, "participation", x) == "pending 2"      # a repeat: no `limit`
    assert day not in bridge.getj("getReportDays")["days"]
    for _ in range(3):                                                     # R3 diverges in 3 periods
        bridge.ok(a.node, "updateStatus", L(d.id))
        p = bridge.getj("getSnapshot")["period"]
        submit(bridge, d, p, digest(9))
        submit(bridge, a, p, digest(1))
        submit(bridge, b, p, digest(1))
        assert submit(bridge, b, p, digest(1)) == "pending 2"             # digest repeat: re-counted
        assert submit(bridge, c, p, digest(1)) == "accepted"
        assert submit(bridge, d, p, digest(9)) == "divergent"             # its own again: no new mark
        clock.advance(hours=1)
    assert record(bridge, d)["status"] == "Inactive" and record(bridge, d)["divergences"] == 3
    assert bridge.getj("getThresholds")["t"] == 2
    bridge.fails(c.node, "attest", L(day), S("participation"), S(x), S("v1"), prefix="limit")   # other hash
    assert attest(bridge, a, day, "participation", x) == "accepted"
    assert day in bridge.getj("getReportDays")["days"]
    assert attest(bridge, b, day, "participation", x) == "accepted"       # idempotent


def test_digest_repeat_accepts_after_threshold_drop(bridge, clock, rels4):
    """Task 9 fix 1 for digests: in hour h R0 and R1 send X, R2 sends Y (T = 3: pending). In hour h+1
    R3 gets its third divergence mark → Inactive, T = 2. R0's repeat of X for hour h (the previous
    hour) is re-counted: accepted, and R2 gets its mark."""
    a, b, c, d = rels4
    for _ in range(2):                                                     # two marks for R3
        bridge.ok(a.node, "updateStatus", L(d.id))
        p = bridge.getj("getSnapshot")["period"]
        for r in (a, b, c):
            submit(bridge, r, p, digest(1))
        submit(bridge, d, p, digest(9))
        clock.advance(hours=1)
    bridge.ok(a.node, "updateStatus", L(d.id))
    h = bridge.getj("getSnapshot")["period"]
    assert submit(bridge, a, h, digest(3)) == "pending 1"
    assert submit(bridge, b, h, digest(3)) == "pending 2"
    assert submit(bridge, c, h, digest(4)) == "pending 1"
    clock.advance(hours=1)
    bridge.ok(a.node, "updateStatus", L(d.id))
    p = bridge.getj("getSnapshot")["period"]
    for r in (a, b, c):
        submit(bridge, r, p, digest(1))
    submit(bridge, d, p, digest(9))                                        # third mark
    assert record(bridge, d)["status"] == "Inactive"
    assert record(bridge, c)["divergences"] == 0
    assert submit(bridge, a, h, digest(3)) == "accepted"                  # re-counted at T = 2
    assert record(bridge, c)["divergences"] == 1
    bridge.fails(c.node, "submitDigest", L(h), S(digest(3)), S("v1"), prefix="limit")
