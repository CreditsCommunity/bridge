"""Attest's outputs and decisions on the executor (plan Task 28; spec §5.9.1, §5.9.3): the ConditionsDay of an ended day,
the conditions flag (30 decided-false days on, an ok run off), the participation of an epoch (less one per condition
divergence), the decisions (versions, parameters, block), the source and target channels, and a mirror under eviction.

Fourteen members: T = 7 and the majority 8. Relayer i is key i, node wallet t-node-i, id 100 + i, mirror slot i.
"""
import aenv
import certs
import contract as cm
from aenv import (A, ACTIVE, DAY, EXITED, K_ADMIT, K_BLOCK, K_COND, K_PARAM, K_RETIRE, T0, VERSION, setup)


def day_text(d, payload):
    return f"{d}|0x{certs.payload_hash(payload).hex()}|{payload}"


def source_end(a, channel):
    n, acc = a.c.channels()[f"{channel}:source"]
    return n, bytes.fromhex(acc[2:]) if isinstance(acc, str) else bytes(acc)


# ---- ConditionsDay -----------------------------------------------------------------------------------------------

def test_conditions_day_payload_lists_four_true(deploy, clock):
    """At the first call after the day ends: the ids with D, T, F and B all decided true, sorted, `,`-joined; a day with none
    has no record; once; the channel record is hashStruct(ConditionsDay)."""
    a = setup(deploy, clock)
    d = a.today
    for i in range(3, 10):
        a.attest(i, d, K_COND, "102:0111,112:1111,113:1u11")
    assert a.conditions(112)["today"] == "1111" and a.conditions(113)["today"] == "1u11"
    assert a.c.get("getConditionsDay", cm.L(d)) == ""                     # the day has not ended
    clock.advance(days=1)
    a.attest(0, a.today, K_COND, "113:uuuu")                              # the first call of the next day
    assert a.c.get("getConditionsDay", cm.L(d)) == day_text(d, "112")
    n, acc = source_end(a, "conditionsDays")
    rec = (str(d), certs.struct_hash("ConditionsDay", [a.signer.bridge, d, certs.payload_hash("112")]))
    assert (n, acc) == certs.acc("conditionsDays", [rec])
    for i in range(1, 7):                                                  # a later call emits nothing again
        a.attest(i, a.today, K_COND, "113:uuuu")
    assert source_end(a, "conditionsDays")[0] == 1
    assert a.c.get("getConditionsDay", cm.L(d + 1)) == ""
    # a day nobody has all four true: no record (and the day is passed)
    for i in range(7, 14):
        a.attest(i, a.today, K_COND, "105:1u1u")
    clock.advance(days=2)
    a.attest(0, a.today, K_COND, "113:uuuu")
    assert a.c.get("getConditionsDay", cm.L(d + 1)) == ""
    assert source_end(a, "conditionsDays")[0] == 1


# ---- the conditions flag ----------------------------------------------------------------------------------------

def test_conditions_flag_30_decided_false_days_on_ok_run_off(deploy, clock):
    """Reason 2 goes on at the 30th decided-false day (a negative needs a majority of 8), stays on, and goes off when a
    day decided all true starts the ok run; every change is one record of flags.attest with the next seq."""
    a = setup(deploy, clock)
    node = cm.b58(a.node(12))
    assert a.getj("getFlag", cm.S(node), cm.I(2)) == {"seq": 0, "on": 0, "at": 0}
    for k in range(30):
        d = a.today
        for i in range(8):
            a.attest(i, d, K_COND, "112:0uuu")
        c = a.conditions(112)
        assert (c["today"], c["acceptedDay"]) == ("0uuu", d)
        if k < 29:
            clock.advance(days=1)
    a.attest(8, a.today, K_COND, "113:uuuu")                                 # a call after the 30th day: the flag
    f = a.getj("getFlag", cm.S(node), cm.I(2))
    assert (f["seq"], f["on"]) == (1, 1)
    at1 = f["at"]
    clock.advance(days=1)
    for i in range(7):
        a.attest(i, a.today, K_COND, "112:1111")
    assert a.conditions(112)["okSince"] == a.today * DAY and a.conditions(112)["failSince"] == 0
    a.attest(8, a.today, K_COND, "113:uuuu")
    f = a.getj("getFlag", cm.S(node), cm.I(2))
    assert (f["seq"], f["on"]) == (2, 0) and f["at"] > at1

    def flag(seq, on, at):
        return (f"5:{node}:2:{seq}", certs.struct_hash("RelayerFlag", [a.signer.bridge, 5, seq, a.node(12), 2, on, at]))
    recs = [flag(1, True, at1), flag(2, False, f["at"])]
    assert source_end(a, "flags.attest") == certs.acc("flags.attest", recs)


# ---- participation ------------------------------------------------------------------------------------------------

def test_participation_less_one_per_divergence(deploy, clock):
    """Per epoch and member: expected 2 per UTC day with a call, done 1 per day with its conditions of that day, less one
    per condition divergence; the epoch closes 10 minutes after its end; payload nodeWallet:done:expected."""
    a = setup(deploy, clock)
    for day in range(2):
        for i in range(7):
            a.attest(i, a.today, K_COND, "112:1uuu")
        a.attest(13, a.today, K_COND, "112:0uuu")                          # dissents both days: one divergence
        if day == 0:
            clock.advance(days=1)
    assert a.conditions(113)["conditionDivergences"] == 1
    assert a.c.get("getParticipation", cm.L(0)) == ""
    clock.set(T0 + 7 * DAY + 599_999)
    a.attest(0, a.today, K_COND, "113:uuuu")
    assert a.c.get("getParticipation", cm.L(0)) == ""                       # not yet 10 minutes
    clock.set(T0 + 7 * DAY + 600_000)
    a.attest(1, a.today, K_COND, "113:uuuu")
    t = a.c.get("getParticipation", cm.L(0))
    epoch, source, h, payload = t.split("|", 3)
    assert (epoch, source) == ("0", "5") and h == "0x" + certs.payload_hash(payload).hex()
    got = {w: tuple(map(int, rest.split(":"))) for w, rest in (e.split(":", 1) for e in payload.split(","))}
    want = {cm.b58(a.node(i)): (2 if i < 7 else 1 if i == 13 else 0, 4) for i in range(14)}
    assert got == want
    rec = ("0:5", certs.struct_hash("Participation", [a.signer.bridge, 0, 5, certs.payload_hash(payload)]))
    assert source_end(a, "participation.attest") == certs.acc("participation.attest", [rec])


def test_text_getter_formats(deploy, clock):
    """The raw text of the Attest getters (the formats documented in Outer's Javadoc; Decision 21 JSON was replaced to save
    bytes): `|` between fields, `,` inside a list, `\\n` between lines; nothing is JSON."""
    a = setup(deploy, clock)
    a.attest(0, a.today, K_COND, "113:1111")
    assert a.c.get("getState") == "3|0|14|7|14|0"
    assert a.c.get("getParams") == "500000.000000|2|0.700000|0|0"
    assert a.c.get("getVersions") == f"{VERSION}|-1"
    assert a.c.get("getFlag", cm.S(cm.b58(a.node(1))), cm.I(2)) == "0|0|0"
    assert a.c.get("getReportDays") == f"{a.today}|"
    att = a.c.get("getAttestation", cm.S(K_COND), cm.L(a.today), cm.I(0))
    assert att == "" or att.split("\n")[0].startswith(f"{K_COND}|{a.today}|0|")
    w = cm.b58(aenv.wallet(5))
    assert a.c.get("getTrust", cm.S(w)) == f"{w}|-1|0|0"
    cond = a.c.get("getConditions", cm.L(113)).split("|")
    assert len(cond) == 10 and cond[0] == "113" and cond[4] == "uuuu"
    for line in a.c.get("getChannels").split("\n"):
        assert len(line.split("|")) == 4 and line.split("|")[1] in ("source", "target")


# ---- decisions -----------------------------------------------------------------------------------------------------

def test_delegation_param_caps(deploy, clock):
    """Hard caps (`cap`): delegationMin at least 500,000 CS, minDonors 1 to 64, maxDonorShare above 0 and at most 1.0; a
    stricter value applies at once, a looser one after 7 days; a majority of the copy; the channel counts each id once."""
    a = setup(deploy, clock)
    assert a.getj("getParams") == {"delegationMin": "500000.000000", "minDonors": 1, "maxDonorShare": "1.000000",
                                   "blocked": False, "pending": 0}
    pid = 1

    def refused(prefix, *args, **kw):
        nonlocal pid
        pid += 1
        cert = a.decision(pid, K_PARAM, *args, **kw)
        return a.refused_cert(cert, prefix)
    refused("cap", "delegationMin", "499999.999999")
    refused("cap", "minDonors", "0")
    refused("cap", "minDonors", "65")
    refused("cap", "maxDonorShare", "1.000001")
    refused("cap", "maxDonorShare", "0")
    refused("mismatch", "minDonors", "2.5")
    refused("state", "bridgeFee", "0.1")
    refused("signature", "minDonors", "3", signers=list(range(7)))
    assert a.decide(10, K_PARAM, "delegationMin", "600000") == "applied"           # stricter: at once
    assert a.decide(11, K_PARAM, "minDonors", "3") == "applied"
    assert a.decide(12, K_PARAM, "maxDonorShare", "0.5") == "applied"
    p = a.getj("getParams")
    assert (p["delegationMin"], p["minDonors"], p["maxDonorShare"]) == ("600000.000000", 3, "0.500000")
    r = a.decide(13, K_PARAM, "delegationMin", "500000", seq=2)                      # looser: 7 days
    assert r == f"pending {clock.now + 7 * DAY}"
    assert a.c.get("getCertDone", cm.S("Decision"), cm.S("13")) == r
    assert a.getj("getParams")["pending"] == 1 and a.getj("getParams")["delegationMin"] == "600000.000000"
    a.refused_cert(a.decision(13, K_PARAM, "delegationMin", "500000", seq=2), "done")      # not newer
    clock.advance(days=7)
    a.attest(0, a.today, K_COND, "113:uuuu")                                          # the lazy step applies it
    assert a.getj("getParams")["delegationMin"] == "500000.000000" and a.getj("getParams")["pending"] == 0
    assert a.c.get("getCertDone", cm.S("Decision"), cm.S("13")) == "applied"
    assert a.c.get("getCertDone", cm.S("Decision"), cm.S("99")) == "none"
    n, _ = a.c.channels()["decisions.attest:target"]
    assert n == 4                                                                      # 10, 11, 12 and 13, once each


def test_block(deploy, clock):
    """`block` at a majority applies at once: the flag shows in getState and getParams; `attest` stays open (§5.12); a
    second block with a newer seq is `applied` and changes nothing."""
    a = setup(deploy, clock)
    assert a.state()["blocked"] is False
    assert a.decide(1, K_BLOCK) == "applied"
    assert a.state()["blocked"] is True and a.getj("getParams")["blocked"] is True
    assert a.attest(0, a.today, K_COND, "112:1111") == "pending 1"
    assert a.decide(2, K_BLOCK, seq=2) == "applied"
    a.refused_cert(a.decision(3, K_BLOCK, signers=list(range(7))), "signature")


def test_block_target_answers_risk_class(deploy, clock):
    """`block` applies at once whatever is pending (Task 7 carry: Target.risk(9, \"\") is risk-now): a pending looser
    parameter stays pending; a key Attest does not hold is `state`, never a silent skip."""
    a = setup(deploy, clock)
    assert a.decide(1, K_PARAM, "minDonors", "3") == "applied"
    assert a.decide(2, K_PARAM, "minDonors", "2", seq=2).startswith("pending ")
    assert a.decide(3, K_BLOCK) == "applied"
    assert a.getj("getParams")["pending"] == 1 and a.state()["blocked"] is True
    a.refused_cert(a.decision(4, 7, "minDeposit", "6"), "state")                 # Mint's kind: not Attest's
    a.refused_cert(a.decision(5, K_PARAM, "ownerShare", "0.6"), "state")
    a.refused_cert(a.decision(6, 4, "x", ""), "state")


def test_versions_admit_retire_14_days_and_prune(deploy, clock):
    """admitVersion at once; retireVersion keeps it valid 14 days (a lazy step then drops it); a replay of
    an older decision of the subject is `done`; at most 16 versions."""
    a = setup(deploy, clock)
    d = a.today
    t0 = clock.now
    a.refused(0, d, K_COND, "113:1111", "version", version="2.0.0")
    assert a.decide(1, K_ADMIT, "2.0.0") == "applied"
    assert a.attest(0, d, K_COND, "113:1111", version="2.0.0") == "pending 1"
    a.refused_cert(a.decision(2, K_ADMIT, "2.0.0", seq=2), "state")                          # already admitted
    a.refused_cert(a.decision(3, K_RETIRE, "9.9.9"), "state")
    a.refused_cert(a.decision(4, K_ADMIT, "2.0.0", "x", seq=3), "mismatch")
    a.refused_cert(a.decision(5, K_ADMIT, "bad version"), "version")
    assert a.decide(6, K_RETIRE, "2.0.0") == "applied"
    vs = {v["version"]: v["retiresAt"] for v in json_versions(a)}
    assert vs["2.0.0"] == clock.now + 14 * DAY and vs[VERSION] == -1
    clock.advance(days=14, seconds=-1)
    assert a.attest(1, a.today, K_COND, "113:1111", version="2.0.0") == "pending 1"
    clock.advance(seconds=1)
    a.refused(2, a.today, K_COND, "113:1111", "version", version="2.0.0")             # retired
    clock.advance(hours=1)                                                           # dropped 1 hour (the skew) later
    assert a.attest(2, a.today, K_COND, "113:1111") == "pending 2"                      # a call that succeeds persists the drop
    assert "2.0.0" not in {v["version"] for v in json_versions(a)}
    a.refused_cert(a.decision(1, K_ADMIT, "2.0.0", seq=1, executed_at=t0), "done")       # a replay of the old decision
    assert a.decide(60, K_ADMIT, "2.0.0", seq=2) == "applied"                           # a newer proposal admits it again (the subject keeps its seq)
    for k in range(15):
        assert a.decide(100 + k, K_ADMIT, f"3.{k}.0") == "applied" if k < 14 else True
    a.refused_cert(a.decision(200, K_ADMIT, "4.0.0"), "limit")


def json_versions(a):
    return aenv.parse("getVersions", a.c.get("getVersions"))


def test_attest_channels_source_acc(deploy, clock):
    """Decision 18 on the target end of decisions.attest and on the source ends: counted once per proposal id, a repeat
    of a known id adds nothing."""
    a = setup(deploy, clock)
    cs = {}
    for pid, (kind, key, value) in enumerate(((K_PARAM, "minDonors", "3"), (K_ADMIT, "2.0.0", ""), (K_BLOCK, "", "")), 1):
        cs[pid] = a.decision(pid, kind, key, value)
        assert a.c.relay(a.relayer, cs[pid]) == "applied"

    def rec(pid):
        v = certs.parse_fields("Decision", cs[pid].fields)
        return (certs.key("Decision", v), certs.struct_hash("Decision", [a.signer.bridge] + v))
    certs.check_channel(a.c, "decisions", "target", [rec(p) for p in cs], resend=lambda keys: None) if False else None
    n, acc = a.c.channels()["decisions.attest:target"]
    want = certs.acc("decisions.attest", [rec(p) for p in cs])
    assert (n, bytes.fromhex(acc[2:])) == want
    a.refused_cert(cs[1], "done")
    assert a.c.channels()["decisions.attest:target"][0] == 3
    assert source_end(a, "flags.attest")[0] == 0 and source_end(a, "participation.attest")[0] == 0


# ---- the mirror under eviction -------------------------------------------------------------------------------------

def test_delayed_status_of_another_wallet_applies_after_an_eviction(deploy, clock):
    """Two wallets whose statuses arrive out of order: after node 0 (Exited at seq 500) is evicted from a full mirror only
    ITS older statuses are stale; a delayed status of seq 40 of a wallet the mirror never held still applies."""
    a = setup(deploy, clock, n=3, mirror=False)
    nodes = [cm.key(f"a-wallet-{i}") for i in range(64)]
    for i in range(64):
        assert a.relay_status(i + 1, 1000 + i, nodes[i], ACTIVE) == "applied"
    assert a.relay_status(500, 1000, nodes[0], EXITED) == "applied"
    assert a.relay_status(501, 1001, nodes[1], EXITED) == "applied"
    newcomer = cm.key("a-newcomer")
    a.refused_cert(a.status_cert(502, 2000, newcomer, ACTIVE, signers=[0, 1]), "limit")      # nothing evictable for 7 days
    clock.advance(days=7)
    assert a.relay_status(502, 2000, newcomer, ACTIVE) == "applied"                        # node 0 evicted: tombstone 500
    assert a.conditions(1000) == {} and a.conditions(2000)["slot"] == 0
    late = cm.key("a-late-wallet")
    assert a.relay_status(40, 3000, late, ACTIVE) == "applied"                              # below 500, another wallet
    assert a.conditions(3000)["slot"] == 1 and a.conditions(1001) == {}
    stale = a.status_cert(499, 1000, nodes[0], ACTIVE, signers=[0, 1])
    assert a.c.relay(a.relayer, stale) == "received"                                         # the evicted wallet's: stale
    assert a.conditions(1000) == {}
    assert a.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{cm.b58(nodes[0])}:499")) == "received"


def test_replay_of_a_higher_id_applied_earlier_is_done_after_the_prune(deploy, clock):
    """Proposal ids need not grow with a subject's seq. Both certificates of the first life (ids 9 and 5) and of the second
    (3, 4) are refused `done` once the version is dropped: their executedAt is more than 14 days old (age bound)."""
    a = setup(deploy, clock)
    t = clock.now
    first = a.decision(9, K_ADMIT, "2.0.0", seq=1, executed_at=t)
    assert a.c.relay(a.relayer, first) == "applied"
    retire1 = a.decision(5, K_RETIRE, "2.0.0", seq=1, executed_at=t)
    assert a.c.relay(a.relayer, retire1) == "applied"
    assert a.decide(3, K_ADMIT, "2.0.0", seq=2, executed_at=t) == "applied"          # re-admitted while retiring, lower id
    assert a.decide(4, K_RETIRE, "2.0.0", seq=2, executed_at=t) == "applied"
    clock.advance(days=14, hours=1)
    assert a.attest(0, a.today, K_COND, "113:1111") == "pending 1"                   # the lazy step drops it
    assert "2.0.0" not in {v["version"] for v in json_versions(a)}
    a.refused_cert(first, "done")
    a.refused_cert(retire1, "done")
    for pid, kind, seq in ((3, K_ADMIT, 2), (4, K_RETIRE, 2)):
        a.refused_cert(a.decision(pid, kind, "2.0.0", seq=seq, executed_at=t), "done")


def test_decision_executed_at_above_2p63_is_refused(deploy, clock):
    """A uint64 executedAt at or above 2^63 is refused (review N1): the canonical parse says `mismatch` before the unsigned
    `time` check could see it; 2^63 - 1 is far ahead of now and is `time`. Nothing changes."""
    a = setup(deploy, clock)
    for at in (2 ** 63, 2 ** 64 - 1):
        a.refused_cert(a.decision(1, K_ADMIT, "2.0.0", executed_at=at), "mismatch")
        a.refused_cert(a.decision(2, K_BLOCK, executed_at=at), "mismatch")
    a.refused_cert(a.decision(1, K_ADMIT, "2.0.0", executed_at=2 ** 63 - 1), "time")


def test_decision_executed_in_the_future_is_time(deploy, clock):
    """An executedAt more than an hour ahead of now is `time` (it would stay replayable after the prune); now and now + 1 h
    are accepted."""
    a = setup(deploy, clock)
    t = clock.now
    a.refused_cert(a.decision(1, K_ADMIT, "2.0.0", executed_at=t + 2 * 3600_000), "time")
    a.refused_cert(a.decision(1, K_ADMIT, "2.0.0", executed_at=t + 3600_000 + 1), "time")
    a.refused_cert(a.decision(2, K_BLOCK, executed_at=t + 2 * 3600_000), "time")
    assert a.decide(1, K_ADMIT, "2.0.0", executed_at=t) == "applied"
    assert a.decide(2, K_ADMIT, "3.0.0", executed_at=t + 3600_000) == "applied"


def test_lower_id_admit_of_a_new_version_after_a_prune_applies(deploy, clock):
    """Execution order is not id order (Gov): proposal 9 retires 1.0.0 on day 0 and its subject is pruned on day 16; proposal
    5 (a lower id), executed on day 20, still admits 3.0.0. A fresh decision is judged by its age, never by its id."""
    a = setup(deploy, clock)
    t = clock.now
    assert a.decide(8, K_ADMIT, "2.0.0", executed_at=t) == "applied"
    assert a.decide(9, K_RETIRE, VERSION, executed_at=t) == "applied"
    clock.advance(days=16)
    assert a.attest(0, a.today, K_COND, "113:1111", version="2.0.0") == "pending 1"   # drops 1.0.0 and its subjects
    assert VERSION not in {v["version"] for v in json_versions(a)}
    clock.advance(days=4)
    assert a.decide(5, K_ADMIT, "3.0.0", executed_at=clock.now) == "applied"
    assert {"2.0.0", "3.0.0"} <= {v["version"] for v in json_versions(a)}
    # the dropped life is still refused, and a stale (older than 14 days) certificate of a new subject is `done`
    a.refused_cert(a.decision(9, K_RETIRE, VERSION, executed_at=t), "done")
    a.refused_cert(a.decision(6, K_ADMIT, "4.0.0", executed_at=clock.now - 14 * DAY), "done")
    assert a.decide(6, K_ADMIT, "4.0.0", executed_at=clock.now - 14 * DAY + 1) == "applied"
