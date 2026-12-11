"""Attestations in Bootstrap (§5.8, §5.14, plan Decisions 9-10): relayer conditions attested by the
other applicants, participation reports in chunks and in any order, getTrust/getReportDays."""
import pytest

from bridge import (DAY_MS, I, L, S, apply_relayer, attest, b58, bootstrap, conditions_payload, day_of, key,
                    make_relayers, participation_payloads)


@pytest.fixture
def rels():
    return make_relayers(4)


@pytest.fixture
def r1():
    return make_relayers(1, prefix="A")[0]


def conditions(bridge, rel):
    return bridge.getj("getConditions", L(rel.id))


def test_conditions_accepted_by_majority_of_other_applicants(bridge, clock, rels):
    for r in rels:
        apply_relayer(bridge, r)
    today = day_of(clock.now)
    ids = [r.id for r in rels]
    subject, bad = rels[0], rels[3]
    values = {subject.id: "111", bad.id: "000"}
    assert attest(bridge, rels[1], today, "conditions", conditions_payload(ids, values, rels[1].id)) == "pending 1"
    assert conditions(bridge, subject)["today"] == "uuu"
    # 2 of the 3 other applicants: more than half
    assert attest(bridge, rels[2], today, "conditions", conditions_payload(ids, values, rels[2].id)) == "accepted"
    assert conditions(bridge, subject) == {"id": subject.id, "okSince": today * DAY_MS, "failSince": 0,
                                           "acceptedDay": today, "today": "111", "yesterday": "uuu",
                                           "conditionDivergences": 0}
    c = conditions(bridge, bad)
    assert c["today"] == "000" and c["failSince"] == today * DAY_MS and c["okSince"] == 0
    # one submission per relayer and day; the own entry is always uuu; today or yesterday only
    bridge.fails(rels[1].node, "attest", L(today), S("conditions"),
                 S(conditions_payload(ids, values, rels[1].id)), S("v1"), prefix="limit")
    own = conditions_payload(ids, {rels[3].id: "111"}, -1)
    bridge.fails(rels[3].node, "attest", L(today), S("conditions"), S(own), S("v1"), prefix="mismatch")
    bridge.fails(rels[3].node, "attest", L(today - 2), S("conditions"),
                 S(conditions_payload(ids, values, rels[3].id)), S("v1"), prefix="time")
    bridge.fails(rels[3].node, "attest", L(today + 1), S("conditions"),
                 S(conditions_payload(ids, values, rels[3].id)), S("v1"), prefix="time")
    bridge.fails(rels[3].node, "attest", L(today), S("conditions"), S("99:111"), S("v1"), prefix="mismatch")
    bridge.fails(rels[3].node, "attest", L(today), S("conditions"), S(f"{ids[1]}:111,{ids[0]}:111"), S("v1"),
                 prefix="mismatch")                                  # not sorted by id
    # the next day the previous day's values stay readable, the runs go on
    clock.advance(days=1)
    c = conditions(bridge, subject)
    assert c["today"] == "uuu" and c["yesterday"] == "111" and c["okSince"] == today * DAY_MS


def test_conditions_with_three_need_unanimity_of_others(bridge, clock, rels):
    three = rels[:3]
    for r in three:
        apply_relayer(bridge, r)
    today = day_of(clock.now)
    ids = [r.id for r in three]
    values = {three[0].id: "111"}
    assert attest(bridge, three[1], today, "conditions", conditions_payload(ids, values, three[1].id)) == "pending 1"
    assert conditions(bridge, three[0])["today"] == "uuu"
    assert attest(bridge, three[2], today, "conditions", conditions_payload(ids, values, three[2].id)) == "accepted"
    assert conditions(bridge, three[0])["today"] == "111"
    # yesterday's period is still open
    assert attest(bridge, three[1], today - 1, "conditions",
                  conditions_payload(ids, values, three[1].id)) == "pending 1"


def test_participation_report_chunks_and_any_order(bridge, clock, rels):
    three = rels[:3]
    for r in three:
        apply_relayer(bridge, r)
    today = day_of(clock.now)
    wallets = [key(f"trusted-node-{i}") for i in range(70)]
    d3 = participation_payloads(today - 3, wallets)
    assert len(d3) == 2
    w = b58(wallets[5])
    assert attest(bridge, three[0], today - 3, "participation", d3[0]) == "pending 1"
    assert attest(bridge, three[1], today - 3, "participation", d3[0]) == "accepted"     # chunk 0
    assert bridge.getj("getReportDays") == {"baseDay": today, "days": []}               # day not complete
    assert attest(bridge, three[0], today - 3, "participation", d3[1]) == "pending 1"
    assert attest(bridge, three[1], today - 3, "participation", d3[1]) == "accepted"
    assert bridge.getj("getReportDays") == {"baseDay": today, "days": [today - 3]}
    assert attest(bridge, three[2], today - 3, "participation", d3[1]) == "accepted"     # late: counted only
    # an older day afterwards: days are independent
    d10 = participation_payloads(today - 10, wallets[:3] + [three[0].node])
    assert len(d10) == 1
    attest(bridge, three[1], today - 10, "participation", d10[0])
    assert attest(bridge, three[2], today - 10, "participation", d10[0]) == "accepted"
    assert bridge.getj("getReportDays") == {"baseDay": today, "days": [today - 10, today - 3]}
    assert bridge.getj("getTrust", S(w)) == {"wallet": w, "trusted": 1, "trustedDays": 1, "reportDays": 2}
    t0 = bridge.getj("getTrust", S(b58(wallets[0])))
    assert t0["trusted"] == 1 and t0["trustedDays"] == 2
    absent = b58(key("never-trusted"))
    assert bridge.getj("getTrust", S(absent))["trusted"] == -1                         # 2 report days < 20
    # a single chunk whose list hash is wrong is refused
    bad = participation_payloads(today - 4, wallets[:3])[0].split("|")
    bad[3] = "0x" + "00" * 32
    bridge.fails(three[0].node, "attest", L(today - 4), S("participation"), S("|".join(bad)), S("v1"),
                 prefix="mismatch")
    # malformed: day differs from the period, unsorted wallets, a chunk count above 2
    ok = participation_payloads(today - 4, wallets[:3])[0]
    bridge.fails(three[0].node, "attest", L(today - 5), S("participation"), S(ok), S("v1"), prefix="mismatch")
    parts = ok.split("|")
    ws = parts[4].split(",")
    parts[4] = ",".join([ws[1], ws[0], ws[2]])
    bridge.fails(three[0].node, "attest", L(today - 4), S("participation"), S("|".join(parts)), S("v1"),
                 prefix="mismatch")
    bridge.fails(three[0].node, "attest", L(today - 4), S("participation"),
                 S(f"{today - 4}|0|3|{parts[3]}|{ws[0]}"), S("v1"), prefix="mismatch")


def test_participation_report_for_30_days_before_deploy(bridge, clock, rels):
    three = rels[:3]
    bootstrap(bridge, clock, three, activate=False)   # yesterday's report included
    today = day_of(clock.now)
    assert bridge.getj("getReportDays")["days"] == [today - 1]
    old = participation_payloads(today - 30, [r.node for r in three])[0]
    attest(bridge, three[0], today - 30, "participation", old)
    assert attest(bridge, three[1], today - 30, "participation", old) == "accepted"
    assert bridge.getj("getReportDays")["days"] == [today - 30, today - 1]
    older = participation_payloads(today - 31, [r.node for r in three])[0]
    bridge.fails(three[0].node, "attest", L(today - 31), S("participation"), S(older), S("v1"), prefix="time")
    current = participation_payloads(today, [r.node for r in three])[0]
    bridge.fails(three[0].node, "attest", L(today), S("participation"), S(current), S("v1"), prefix="time")
    for r in three:
        assert conditions(bridge, r)["today"] == "111"
        assert bridge.getj("getTrust", S(b58(r.node)))["trustedDays"] == 2


def test_attest_by_non_applicant_refused(bridge, alice, rels):
    today = day_of(bridge.get("getTime"))
    bridge.fails(alice, "attest", L(today), S("conditions"), S("0:111"), S("v1"), prefix="not relayer")
    apply_relayer(bridge, rels[0])
    bridge.fails(alice, "attest", L(today), S("conditions"), S("0:111"), S("v1"), prefix="not relayer")
    bridge.fails(alice, "attest", L(today - 1), S("participation"),
                 S(participation_payloads(today - 1, [alice])[0]), S("v1"), prefix="not relayer")


def test_attest_payload_over_4kb_refused(bridge, r1):
    apply_relayer(bridge, r1)
    today = day_of(bridge.get("getTime"))
    big = f"{r1.id}:uuu," + "x" * 4096
    bridge.fails(r1.node, "attest", L(today), S("conditions"), S(big[:4097]), S("v1"), prefix="limit")
    bridge.fails(r1.node, "attest", L(today), S("conditions"), S(big[:4096]), S("v1"), prefix="mismatch")
    bridge.fails(r1.node, "attest", L(today), S("conditions"), S(f"{r1.id}:uuu"), S(""), prefix="version")
    bridge.fails(r1.node, "attest", L(today), S("nonsense"), S(f"{r1.id}:uuu"), S("v1"), prefix="mismatch")
    bridge.fails(r1.node, "attest", L(0), S("vault"), S("1|2|3|4|5|0|0"), S("v1"), prefix="state")


def test_bootstrap_nothing_accepted_below_three_applicants(bridge, clock, rels):
    """Fix round 1: in Bootstrap nothing is accepted before 3 applicants are counted, 2 votes at least."""
    a, b = rels[0], rels[1]
    apply_relayer(bridge, a)
    today = day_of(clock.now)
    alone = participation_payloads(today - 1, [a.node])[0]
    assert attest(bridge, a, today - 1, "participation", alone) == "pending 1"     # 1 applicant
    assert bridge.getj("getReportDays")["days"] == []
    apply_relayer(bridge, b)
    ids = [a.id, b.id]
    assert attest(bridge, b, today, "conditions", conditions_payload(ids, {a.id: "111"}, b.id)) == "pending 1"
    assert conditions(bridge, a)["today"] == "uuu"                                # 2 applicants
    both = participation_payloads(today - 2, [a.node, b.node])[0]
    attest(bridge, a, today - 2, "participation", both)
    assert attest(bridge, b, today - 2, "participation", both) == "pending 2"
    assert bridge.getj("getReportDays")["days"] == []
    att = bridge.getj("getAttestation", S("participation"), L(today - 2), I(0))
    assert att["kind"] == "participation" and att["period"] == today - 2 and att["chunk"] == 0
    assert len(att["hashes"]) == 1 and att["hashes"][0]["count"] == 2 and att["hashes"][0]["state"] == "open"
    assert sorted(att["hashes"][0]["slots"]) == sorted([a.slot, b.slot]) and att["evicted"] == []
    assert bridge.get("getAttestation", S("participation"), L(today - 3), I(0)) == ""
    # a third applicant: quorum reached; its vote makes 2 of the 2 others for a
    c = rels[2]
    apply_relayer(bridge, c)
    assert attest(bridge, c, today, "conditions",
                  conditions_payload(ids + [c.id], {a.id: "111"}, c.id)) == "accepted"
    assert conditions(bridge, a)["today"] == "111"
    assert attest(bridge, c, today - 2, "participation", both) == "accepted"
    assert bridge.getj("getReportDays")["days"] == [today - 2]
    assert bridge.getj("getAttestation", S("participation"), L(today - 2), I(0))["hashes"][0]["state"] == "done"


def test_bootstrap_conditions_overturned_by_later_applicants(bridge, clock):
    """Fix round 1: a Bootstrap outcome is re-evaluated against the current applicants."""
    rels = make_relayers(6)
    for r in rels[:3]:
        apply_relayer(bridge, r)
    today = day_of(clock.now)
    a = rels[0]
    ids = [r.id for r in rels[:3]]
    attest(bridge, rels[1], today, "conditions", conditions_payload(ids, {a.id: "111"}, rels[1].id))
    assert attest(bridge, rels[2], today, "conditions",
                  conditions_payload(ids, {a.id: "111"}, rels[2].id)) == "accepted"
    assert conditions(bridge, a)["today"] == "111"
    for r in rels[3:5]:
        apply_relayer(bridge, r)
    ids = [r.id for r in rels[:5]]
    # 2 yes of 4 others is no longer more than half
    assert conditions(bridge, a)["today"] == "uuu"
    attest(bridge, rels[3], today, "conditions", conditions_payload(ids, {a.id: "000"}, rels[3].id))
    assert attest(bridge, rels[4], today, "conditions",
                  conditions_payload(ids, {a.id: "000"}, rels[4].id)).startswith("pending")
    assert conditions(bridge, a)["today"] == "uuu"                         # 2 yes, 2 no: neither
    # a sixth applicant voting no: 3 of 5 others say false
    apply_relayer(bridge, rels[5])
    ids = [r.id for r in rels]
    assert attest(bridge, rels[5], today, "conditions",
                  conditions_payload(ids, {a.id: "000"}, rels[5].id)) == "accepted"
    c = conditions(bridge, a)
    assert c["today"] == "000" and c["failSince"] == today * DAY_MS and c["okSince"] == 0
