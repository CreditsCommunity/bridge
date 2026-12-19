"""Attest on the executor (plan Task 27; spec §5.9.1): the genesis, the copy and the mirror of Registry's records, the
`conditions` tally per element (D, T, F and B), the participation reports and their trusted days, the exact-payload rules
(one submission, the same payload again, four hashes, eviction and rejoin), the divergence count, the `statuses` and
`sets` channels, and the statuses Registry itself emits.

Fourteen members: T = 7 and the majority 8. Relayer i is key i, node wallet t-node-i, relayer id 100 + i, mirror slot i.
"""
import json
import pathlib
import sys

import aenv
import certs
import contract as cm
from aenv import A, APPLIED, ACTIVE, DAY, EXITED, K_COND, K_PART, VERSION, report, setup

CREDITS = pathlib.Path(__file__).resolve().parents[3]
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "registry"))


def relay_args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


# ---- genesis, state, the callers -----------------------------------------------------------------------------

def test_genesis_wrong_set0_hash_once_and_before_it(deploy, clock):
    """H6: another SET0_HASH refuses the genesis; once applied it is `done`; before it only Genesis and the getters."""
    keys, ms, h = aenv.set0(3)
    other = aenv.set0(3, "a-other")[2]
    c = deploy("CsUsdcAttest", aenv.consts_for(other))
    s = certs.TestSigner(keys, chain_id=137, bridge=aenv.REG, vault=aenv.VAULT)
    who = cm.key("a-user")
    cert = aenv.genesis_cert(s, ms, h)
    c.fails(who, "relay", *relay_args(cert), prefix="mismatch")
    c2 = deploy("CsUsdcAttest", aenv.consts_for(h))
    c2.fails(who, "relay", *relay_args(aenv.genesis_cert(s, ms, h, signers=[0])), prefix="signature")
    # before the genesis: every other type and `attest` are `state`
    c2.fails(who, "relay", *relay_args(s.cert("RelayerStatus", [1, 1, cm.key("n"), 1, cm.key("c"), 0, 0])), prefix="state")
    c2.fails(who, "attest", cm.L(1), cm.S(K_COND), cm.S("1:1111"), cm.S(VERSION), prefix="state")
    assert aenv.parse("getState", c2.get("getState")) == {"state": 0, "copyNonce": -1, "n": 0, "t": 0, "relayers": 0, "blocked": False}
    assert c2.get("getAttestation", cm.S(K_COND), cm.L(1), cm.I(0)) == ""
    assert c2.relay(who, cert) == "applied"
    c2.fails(who, "relay", *relay_args(cert), prefix="done")
    assert aenv.parse("getState", c2.get("getState")) == {"state": 3, "copyNonce": 0, "n": 3, "t": 2, "relayers": 0, "blocked": False}
    assert c2.get("getCertDone", cm.S("Genesis"), cm.S("0")) == "applied"
    assert c2.get("getGenesis") != ""


def test_payable_throws_and_only_members_with_a_status_attest(deploy, clock):
    """No CS is ever kept; the caller is a member of the copy whose status the mirror holds; the version is admitted."""
    a = setup(deploy, clock, n=3, mirror=False)
    r = a.c.call(cm.key("a-x"), "payable", cm.D("1"), cm.v_bytes(b"x"))
    assert not r["ok"] and "state: payable" in r["error"]
    day = a.today
    # a member the mirror does not know yet
    a.refused(0, day, K_COND, "1:1111", "not relayer")
    assert a.relay_status(1, 100, a.node(0), ACTIVE) == "applied"
    assert a.relay_status(2, 101, a.node(1), ACTIVE) == "applied"
    # a wallet outside the copy, with a status of its own
    outsider = cm.key("a-outsider")
    assert a.relay_status(3, 150, outsider, ACTIVE) == "applied"
    a.refused(0, day, K_COND, "101:uuuu,150:1111", "not relayer", who=outsider)
    a.refused(0, day, K_COND, "101:1111", "version", version="9.9.9")
    a.refused(0, day, K_COND, "101:1111", "version", version="")
    a.refused(0, day, "vault", "101:1111", "mismatch")
    for bad in ("", "101:1111 ", "101:11 11", "x" * 4097):
        a.refused(0, day, K_COND, bad, "mismatch")
    assert a.attest(0, day, K_COND, "101:1111") == "pending 1"


# ---- the mirror ------------------------------------------------------------------------------------------------

def test_mirror_follows_status_seq(deploy, clock):
    """The mirror applies a status by the wallet's own seq (M6), counts an older one once (`received`) then `done`,
    takes a new id for the same wallet as a new life in the same slot, and a status needs a majority of the copy."""
    a = setup(deploy, clock, n=3, mirror=False)
    n0, n1 = a.node(0), a.node(1)
    assert a.conditions(100) == {}
    assert a.relay_status(5, 100, n0, APPLIED) == "applied"
    c = a.conditions(100)
    assert (c["slot"], c["status"], c["nodeWallet"]) == (0, APPLIED, cm.b58(n0))
    # an older seq: counted, not applied; then `done`
    older = a.status_cert(4, 100, n0, ACTIVE, signers=[0, 1])
    assert a.c.relay(a.relayer, older) == "received"
    a.refused_cert(older, "done")
    a.refused_cert(a.status_cert(5, 100, n0, ACTIVE, signers=[0, 1]), "done")
    assert a.conditions(100)["status"] == APPLIED
    assert a.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{cm.b58(n0)}:5")) == "applied"
    assert a.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{cm.b58(n0)}:4")) == "received"
    assert a.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{cm.b58(n0)}:9")) == "none"
    assert a.relay_status(6, 100, n0, ACTIVE) == "applied"
    assert a.conditions(100)["status"] == ACTIVE
    # another wallet has its own seq: a lower number still applies
    assert a.relay_status(2, 101, n1, ACTIVE) == "applied"
    assert a.conditions(101)["slot"] == 1
    # a new id for the same wallet: a new life in slot 0; the old id is gone
    assert a.relay_status(7, 200, n0, APPLIED) == "applied"
    assert a.conditions(100) == {}
    c = a.conditions(200)
    assert (c["slot"], c["status"]) == (0, APPLIED)
    # a status needs a majority of the copy (2 of 3), the certificate must be canonical
    a.refused_cert(a.status_cert(8, 200, n0, ACTIVE, signers=[0]), "signature")
    a.refused_cert(a.status_cert(8, 200, n0, 8, signers=[0, 1]), "mismatch")
    assert a.state()["relayers"] == 2


def test_statuses_and_sets_channels_acc(deploy, clock):
    """Decision 18 (a)-(c): the `statuses` and `sets` target ends equal the accumulators of what was relayed."""
    a = setup(deploy, clock, n=3, mirror=False)
    n0, n1 = a.node(0), a.node(1)
    sent = {1: a.status_cert(1, 100, n0, APPLIED, signers=[0, 1]), 2: a.status_cert(2, 101, n1, ACTIVE, signers=[0, 1]),
            4: a.status_cert(4, 100, n0, ACTIVE, signers=[0, 1])}
    for seq in (4, 2):
        a.c.relay(a.relayer, sent[seq])
    assert a.c.relay(a.relayer, sent[1]) == "received"            # superseded by seq 4: counted, not applied
    held = a.status_cert(3, 101, n1, EXITED, signers=[0, 1])       # withheld at first

    def rec(cert):
        v = certs.parse_fields("RelayerStatus", cert.fields)
        return (f"{cm.b58(v[2])}:{v[0]}", certs.struct_hash("RelayerStatus", [a.signer.bridge] + v))

    by_key = {rec(c)[0]: c for c in (sent[1], sent[2], sent[4], held)}
    certs.check_channel(a.c, "statuses", "target", [rec(sent[2]), rec(sent[4]), rec(held)], superseded=[rec(sent[1])],
                        resend=lambda keys: [a.c.call(a.relayer, "relay", *relay_args(by_key[k])) for k in keys])
    assert a.conditions(101)["status"] == EXITED
    sets = []
    for nonce, ms in ((1, a.members[:2]), (2, a.members), (3, a.members[1:])):
        assert a.c.relay(a.relayer, a.signer.signer_set(nonce, ms, signers=[0, 1] if nonce < 3 else [1, 2])) == "applied"
        sets.append((str(nonce), certs.struct_hash("SignerSet", certs.signer_set_values(nonce, ms, True))))
    certs.check_channel(a.c, "sets", "target", sets, resend=lambda keys: None)
    assert a.c.get("getCertDone", cm.S("SignerSet"), cm.S("3")) == "applied"
    assert a.c.get("getCertDone", cm.S("SignerSet"), cm.S("4")) == "none"


# ---- conditions -------------------------------------------------------------------------------------------------

def test_conditions_dtfb_per_element_positive_t_negative_majority(deploy, clock):
    """D, T, F and B are tallied one by one: a positive value at T = 7, a negative one at the majority 8, decided once.
    B is the relayers' reading of Bonds' getBond and getKey (a bond of bondAmount bound and locked for the node wallet
    with the key Registry records); the contract tallies it like the other three."""
    a = setup(deploy, clock)
    d = a.today
    for i in range(6):
        assert a.attest(i, d, K_COND, "112:1u01,113:1111") == f"pending {i + 1}"
    assert a.conditions(113)["today"] == "uuuu"
    assert a.attest(6, d, K_COND, "112:1u01,113:1111") == "pending 7"      # 113 decided; 112's F has 7 no, not 8
    assert a.conditions(113)["today"] == "1111"
    assert a.conditions(112)["today"] == "1uu1"                            # D and B positive at 7, F not negative yet
    assert a.attest(7, d, K_COND, "112:uu0u") == "accepted"                # the 8th no: F decided false
    assert a.conditions(112)["today"] == "1u01"
    assert a.conditions(113)["okSince"] == d * DAY and a.conditions(113)["failSince"] == 0
    c = a.conditions(112)
    assert c["failSince"] == d * DAY and c["acceptedDay"] == d and c["okSince"] == 0
    # a negative at 7 of 8 needed: yesterday 7 no for 113's D decide nothing, the 8th decides
    for i in range(7):
        a.attest(i, d - 1, K_COND, "113:0uuu")
    assert a.conditions(113)["yesterday"] == "uuuu"
    assert a.attest(7, d - 1, K_COND, "113:0uuu") == "accepted"
    assert a.conditions(113)["yesterday"] == "0uuu"
    # a decided value is final: opposite submissions later change nothing
    for i in range(8, 12):
        a.attest(i, d, K_COND, "112:0uuu")
    assert a.conditions(112)["today"] == "1u01"
    # the pending submissions are the submitters' slots
    assert a.c.get("getAttestation", cm.S(K_COND), cm.L(d), cm.I(0)) == ""      # element tallies are not exact keys


def test_own_entry_uuuu(deploy, clock):
    """The submitter's own entry says nothing about itself: `uuuu`."""
    a = setup(deploy, clock)
    for bad in ("112:1uuu", "112:uuu0", "112:0000"):
        a.refused(12, a.today, K_COND, bad, "mismatch")
    assert a.attest(12, a.today, K_COND, "112:uuuu,113:1111") == "pending 1"
    # the entries are sorted by id, once each, four values of 1, 0 or u, of a relayer the mirror holds
    for bad in ("113:1111,112:1111", "113:1111,113:1111", "113:111", "113:11111", "113:11x1", "999:1111",
                "0113:1111", "113:1111,", ",113:1111", "113:1111;112:1111"):
        a.refused(11, a.today, K_COND, bad, "mismatch")


def test_period_validated_before_slot_used(deploy, clock):
    """A period that is not today or yesterday (conditions), or not one of the 30 days before today (reports), is `time`
    before any slot is taken: the relayer can still submit the right period."""
    a = setup(deploy, clock)
    d = a.today
    for p in (d - 2, d + 1, 0):
        a.refused(0, p, K_COND, "113:1111", "time")
    a.refused(0, d, K_PART, report(d, [1]), "time")
    a.refused(0, d - 31, K_PART, report(d - 31, [1]), "time")
    a.refused(0, d - 3, K_PART, report(d - 4, [1]), "mismatch")          # the payload's day differs from the period
    assert a.attestation(K_PART, d - 3) == {}
    assert a.attest(0, d, K_COND, "113:1111") == "pending 1"
    assert a.attest(0, d - 3, K_PART, report(d - 3, [1])) == "pending 1"
    assert a.attestation(K_PART, d - 3)["hashes"][0]["slots"] == [0]
    # one submission per relayer and (kind, period): the same payload again records nothing (§5.9.1), another is `limit`
    assert a.attest(0, d, K_COND, "113:1111") == "pending 1"
    a.refused(0, d, K_COND, "113:1110", "limit")
    a.refused(0, d, K_COND, "112:1111,113:1111", "limit")
    a.refused(0, d, K_COND, "112:1111", "limit")


def test_condition_divergence_two_days_rewards_only(deploy, clock):
    """A value that differs from the decided one on two consecutive days is one divergence of its submitter; the decided
    values, the runs and every output stay as they are (rewards only: no flag, no status)."""
    a = setup(deploy, clock)
    d = a.today
    for day in (d - 1, d):
        for i in range(7):
            a.attest(i, day, K_COND, "112:1uuu")
    a.attest(13, d - 1, K_COND, "112:0uuu")
    assert a.conditions(113)["conditionDivergences"] == 0               # one day alone is no pair
    a.attest(13, d, K_COND, "112:0uuu")
    assert a.conditions(113)["conditionDivergences"] == 1
    for i in list(range(7)) + [12]:
        assert a.conditions(100 + i)["conditionDivergences"] == 0
    c = a.conditions(112)
    assert (c["today"], c["yesterday"]) == ("1uuu", "1uuu")
    assert a.c.channels()["flags.attest:source"][0] == 0
    assert a.c.channels()["participation.attest:source"][0] == 0
    assert a.state()["relayers"] == 14


# ---- participation -----------------------------------------------------------------------------------------------

def accept(a, day, wallets, who=range(7)):
    out = None
    for i in who:
        out = a.attest(i, day, K_PART, report(day, wallets))
    return out


def test_same_payload_reevaluates_other_limit(deploy, clock):
    """The same payload again records nothing and is judged by the T of now (a threshold drop after a smaller copy);
    another payload for the same key is `limit`."""
    a = setup(deploy, clock)
    day = a.today - 1
    p = report(day, [1, 2])
    for i in range(6):
        assert a.attest(i, day, K_PART, p) == f"pending {i + 1}"
    assert a.attest(0, day, K_PART, p) == "pending 6"                   # nothing new
    a.refused(0, day, K_PART, report(day, [3]), "limit")
    a.refused(1, day, K_PART, report(day, [3]), "limit")
    assert a.attestation(K_PART, day)["hashes"][0]["count"] == 6
    # the copy drops to 11 members (T = 6): the same payload again is accepted at once
    assert a.c.relay(a.relayer, a.signer.signer_set(1, a.members[:11], signers=list(range(7)))) == "applied"
    assert a.report_days()["days"] == []
    assert a.attest(0, day, K_PART, p) == "accepted"
    assert a.report_days()["days"] == [day]
    # a removed member no longer attests
    a.refused(12, day, K_PART, p, "not relayer")


def test_conditions_resend_reevaluates_after_the_copy_shrinks(deploy, clock):
    """§5.9.1: the same conditions payload again records nothing and is judged by the T of now. Six of 14 say yes (T = 7),
    every member has submitted; the copy drops to 11 (T = 6): a re-send decides the element, once (no double vote, no double
    divergence), and a different payload is still `limit`."""
    a = setup(deploy, clock)
    d = a.today
    for i in range(6):
        assert a.attest(i, d, K_COND, "113:1111") == f"pending {i + 1}"
    for i in range(6, 13):
        a.attest(i, d, K_COND, "113:uuuu")
    a.attest(13, d, K_COND, "112:uuuu")
    assert a.attest(0, d, K_COND, "113:1111") == "pending 14"           # nothing new, T = 7 still not met
    assert a.conditions(113)["today"] == "uuuu"
    assert a.c.relay(a.relayer, a.signer.signer_set(1, a.members[:11], signers=list(range(7)))) == "applied"
    a.refused(0, d, K_COND, "113:0000", "limit")
    assert a.attest(0, d, K_COND, "113:1111") == "accepted"             # T = 6 now: the six yes votes decide
    c = a.conditions(113)
    assert c["today"] == "1111" and c["okSince"] > 0 and c["conditionDivergences"] == 0
    assert a.attest(0, d, K_COND, "113:1111") == "accepted"             # again: nothing changes
    assert a.conditions(113) == c


def test_four_hashes_eviction_rejoin_only_existing(deploy, clock):
    """Four payload hashes per key; a fifth evicts the open hash with the fewest counted submitters (ties: the newest);
    an evicted slot may only rejoin a hash still present (`evicted` otherwise, nothing recorded)."""
    a = setup(deploy, clock)
    day = a.today - 1
    lists = [[10 + i] for i in range(6)]
    for i in range(4):
        a.attest(i, day, K_PART, report(day, lists[i]))
    assert a.attest(4, day, K_PART, report(day, lists[0])) == "pending 2"     # slot 4 backs hash 0
    assert len(a.attestation(K_PART, day)["hashes"]) == 4
    assert a.attest(5, day, K_PART, report(day, lists[5])) == "pending 1"     # the fifth: hash 3 (newest of the ties) goes
    t = a.attestation(K_PART, day)
    assert len(t["hashes"]) == 4 and t["evicted"] == [3]
    assert sorted(h["count"] for h in t["hashes"]) == [1, 1, 1, 2]
    # slot 3 re-sends its own hash: it is absent, nothing is recorded
    assert a.attest(3, day, K_PART, report(day, lists[3])) == "evicted"
    assert a.attestation(K_PART, day)["evicted"] == [3]
    # it may rejoin one that is present
    assert a.attest(3, day, K_PART, report(day, lists[0])) == "pending 3"
    t = a.attestation(K_PART, day)
    assert t["evicted"] == [] and [h["slots"] for h in t["hashes"] if h["count"] == 3] == [[0, 3, 4]]


def test_participation_days_independent_or_ed(deploy, clock):
    """Days are accepted in any order, each at T; the reports of a day are OR-ed; a wallet in any accepted report is trusted."""
    a = setup(deploy, clock)
    d = a.today
    assert accept(a, d - 8, [5]) == "accepted"
    assert accept(a, d - 3, [1, 2]) == "accepted"
    assert a.report_days() == {"baseDay": d, "days": [d - 8, d - 3]}
    # another report of day d - 3 from other relayers: its wallets join, the day counts once
    assert accept(a, d - 3, [3], who=range(7, 14)) == "accepted"
    assert a.report_days()["days"] == [d - 8, d - 3]
    for w, days in ((5, 1), (1, 1), (2, 1), (3, 1)):
        t = a.trust(aenv.wallet(w))
        assert (t["trusted"], t["trustedDays"], t["reportDays"]) == (1, days, 2), w
    assert a.trust(aenv.wallet(9)) == {"wallet": cm.b58(aenv.wallet(9)), "trusted": -1, "trustedDays": 0, "reportDays": 2}
    # a report below T does not count; the same day's days next to it are untouched
    for i in range(6):
        a.attest(i, d - 5, K_PART, report(d - 5, [8]))
    assert a.report_days()["days"] == [d - 8, d - 3]
    # a chunked list: two chunks of 64 and 6 wallets form one sorted list whose keccak is listHash
    allw = list(range(100, 170))
    lh = certs.keccak(b"".join(aenv.wallet(w) for w in allw))
    c0 = aenv.chunk_payload(d - 2, 0, 2, lh, allw[:64])
    c1 = aenv.chunk_payload(d - 2, 1, 2, lh, allw[64:])
    for i in range(7):
        a.attest(i, d - 2, K_PART, c0)
    assert a.report_days()["days"] == [d - 8, d - 3]                           # chunk 0 accepted, waiting
    assert a.attestation(K_PART, d - 2, 0)["hashes"][0]["state"] == "accepted"
    for i in range(7):
        a.attest(i, d - 2, K_PART, c1)
    assert a.report_days()["days"] == [d - 8, d - 3, d - 2]
    assert a.trust(aenv.wallet(169))["trusted"] == 1


def test_trusted_false_only_with_20_report_days(deploy, clock):
    """`trusted` is 0 only when at least 20 of the last 30 days have an accepted report and none holds the wallet;
    with fewer it is -1 (unknown); a wallet in any report is 1."""
    a = setup(deploy, clock, n=3)
    d = a.today
    w = aenv.wallet(7)
    for k in range(1, 20):
        assert accept(a, d - k, [1], who=range(2)) == "accepted"
    t = a.trust(w)
    assert (t["trusted"], t["reportDays"]) == (-1, 19)
    assert accept(a, d - 20, [1], who=range(2)) == "accepted"
    assert a.trust(w) == {"wallet": cm.b58(w), "trusted": 0, "trustedDays": 0, "reportDays": 20}
    assert a.trust(aenv.wallet(1))["trusted"] == 1 and a.trust(aenv.wallet(1))["trustedDays"] == 20
    assert accept(a, d - 30, [7], who=range(2)) == "accepted"                  # the oldest day of the window
    assert a.trust(w) == {"wallet": cm.b58(w), "trusted": 1, "trustedDays": 1, "reportDays": 21}
    # a day later the oldest has left the window with no call: the view moves by itself
    clock.advance(days=1)
    assert a.trust(w)["trusted"] == 0 and a.trust(w)["reportDays"] == 20
    assert len(a.report_days()["days"]) == 20


# ---- the statuses Registry emits ---------------------------------------------------------------------------------

def test_registry_statuses_relay_into_attest_and_the_channel_matches(deploy, clock):
    """What Attest takes is what Registry emits: the RelayerStatus fields of a real Registry (three founders in Normal)
    relayed to an Attest compiled with Registry's key and its set 0 hash apply, the `statuses` target end equals the
    accumulator of the records Registry's own getter shows, and the founders then attest conditions."""
    import renv
    r = renv.Env(deploy, clock)
    founders = [renv.Relayer(f"a{i}") for i in range(3)]
    r.to_normal(founders)
    consts = {"REGISTRY_KEY": r.c.address, "SET0_HASH": r.set_hash(0)}
    c = deploy("CsUsdcAttest", consts)
    assert c.relay(r.caller, r.genesis_cert(founders)) == "applied"
    sg = r.signer_of(founders)
    records = []
    for x in founders:
        s = r.status(x)
        cert = sg.cert("RelayerStatus", [s["seq"], s["relayerId"], x.node, s["status"], certs.b58decode(s["csReturn"]),
                                         s["voteStart"], s["voteEnd"]], signers=[0, 1])
        assert c.relay(r.caller, cert) == "applied"
        records.append(r.status_record(x))
        j = aenv.parse("getConditions", c.get("getConditions", cm.L(s["relayerId"])))
        assert (j["status"], j["nodeWallet"]) == (s["status"], x.b58)
    assert c.channels()["statuses:target"] == (3, certs.acc("statuses", records)[1].hex().join(["0x", ""]))
    ids = [r.status(x)["relayerId"] for x in founders]
    day = clock.now // DAY
    for x in founders[:2]:
        assert c.ok(x.node, "attest", cm.L(day), cm.S(K_COND), cm.S(f"{ids[2]}:1111"), cm.S(renv.VERSION)) in ("pending 1", "accepted")
    j = aenv.parse("getConditions", c.get("getConditions", cm.L(ids[2])))
    assert j["today"] == "1111"


# ---- types ---------------------------------------------------------------------------------------------------------

def test_types_cover_received_and_emitted():
    """The manifest lists exactly what Attest receives (RelayerStatus, Decision) and emits (ConditionsDay, RelayerFlag,
    Participation), plus SignerSet and Genesis; the gen file carries those type strings and nulls the others."""
    manifest = json.loads((CREDITS / "manifest.json").read_text())["contracts"]["CsUsdcAttest"]
    assert sorted(manifest["types"]) == ["ConditionsDay", "Decision", "Participation", "RelayerFlag", "RelayerStatus"]
    assert manifest["wave"] == 2 and "bounds" not in manifest
    gen = (CREDITS / "gen" / "CsUsdcAttest.java").read_text()
    for name in ("VaultView", "Mint", "Burn", "ExchangeCredit", "ExchangeDebits", "Slashed", "VoteOutcome",
                 "BootstrapConditions", "Payees", "Payout", "FalseClaim", "BondClear", "BandDay", "MintOrder"):
        assert f"null, // type:{name}\n" in gen, name
    for name in ("SignerSet", "Genesis", "RelayerStatus", "Decision", "ConditionsDay", "RelayerFlag", "Participation"):
        assert f"\"{name}(" in gen and f"null, // type:{name}\n" not in gen
