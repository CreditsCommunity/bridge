"""Gov's inputs (plan Task 33; spec §5.9.3): the Slashed of Bonds, the automatic pay-prover proposal, getSlash and getApproved,
block, migration and bondRelease while blocked, and the `slashes` target end."""
import json

import certs
import contract as cm
import govenv
from govenv import DAY, K_BLOCK, VOTING, approved, setup, slash_json, slashed, slashed_cert
from test_gov import pass_and_execute, source_end

NODE = cm.key("g-slashed-node")


def proposals(g):
    return [g.proposal(i) for i in range(json.loads(g.c.get("getState"))["nextId"]) if g.proposal(i)]


def test_slashed_majority_creates_reserve_record(deploy, clock):
    g = setup(deploy, clock)
    t0 = clock.now
    assert slashed(g, 7, NODE, cs=12_345_000) == "applied"
    s = slash_json(g, 7)
    assert s == {"slashId": 7, "nodeWallet": cm.b58(NODE), "signer": g.members[0].signer, "slashedAt": t0,
                 "prover": cm.b58(cm.key("g-prover-7")), "reserveCs": "12.345000", "arrivedAt": t0, "pooled": False}
    g.refused_cert(slashed_cert(g, 7, NODE), "done")                                   # once per slashId
    g.refused_cert(slashed_cert(g, 8, NODE, signers=[0, 1, 2]), "signature")           # not a majority (4 of 7)
    assert slash_json(g, 8) == {} and slash_json(g, 99) == {}
    assert g.c.get("getCertDone", cm.S("Slashed"), cm.S("7")) == "applied"
    assert g.c.get("getCertDone", cm.S("Slashed"), cm.S("8")) == "none"


def test_slashes_channel_target_acc(deploy, clock):
    g = setup(deploy, clock)
    cs = [slashed_cert(g, i, cm.key(f"g-sn-{i}")) for i in (3, 1, 2)]
    for c in cs:
        assert g.c.relay(g.relayer, c) == "applied"

    def rec(c):
        v = certs.parse_fields("Slashed", c.fields)
        return certs.key("Slashed", v), certs.struct_hash("Slashed", [govenv.REG] + v)
    n, acc = g.c.channels()["slashes:target"]
    assert (n, bytes.fromhex(acc[2:])) == certs.acc("slashes", [rec(c) for c in cs])
    g.refused_cert(cs[0], "done")
    assert g.c.channels()["slashes:target"][0] == 3


def test_auto_prover_proposal_30_days_after_arrival(deploy, clock):
    g = setup(deploy, clock)
    t0 = clock.now
    assert slashed(g, 1, NODE) == "applied"
    clock.set(t0 + 30 * DAY - 1)
    g.propose(0, "param", "bridgeFee", "0.1")                      # any call runs the lazy step
    assert [p for p in proposals(g) if p["kind"] == "reserve"] == []
    clock.set(t0 + 30 * DAY)
    g.propose(1, "param", "swapFee", "0.001")
    auto = [p for p in proposals(g) if p["kind"] == "reserve"]
    assert len(auto) == 1 and auto[0]["key"] == "1:p" and auto[0]["value"] == "prover" and auto[0]["twoThirds"] is True
    assert auto[0]["creator"] == cm.b58(bytes(32)) and auto[0]["status"] == "open"
    g.propose(2, "param", "swapFee", "0.002")
    assert len([p for p in proposals(g) if p["kind"] == "reserve"]) == 1                   # once
    pid = auto[0]["id"]
    g.vote_n(pid, 6)  # a recent victim still counts in N: 8, two thirds 6
    clock.advance(ms=VOTING)
    assert g.execute(pid) == "executed"
    d = g.decision(pid)
    assert d["targets"] == ["Bonds"] and d["key"] == "1:p" and d["value"] == "prover"


def test_manual_prover_when_slashed_withheld(deploy, clock):
    g = setup(deploy, clock)
    pid = g.propose(0, "reserve", "7:p", "prover")                              # Gov holds no Slashed of slash 7
    g.vote_n(pid, 5)
    clock.advance(ms=VOTING)
    assert g.execute(pid) == "executed"
    assert g.decision(pid)["targets"] == ["Bonds"]


def test_get_approved_cap_gas_min_deposit_block_migration_seq(deploy, clock):
    g = setup(deploy, clock)
    assert approved(g) == []
    p1, _ = pass_and_execute(g, "cap", "", "100.000000|10.000000", votes=5)
    clock.advance(ms=1)
    p2, _ = pass_and_execute(g, "gasParams", "", "1000|2000|3000|4000|5000")
    clock.advance(ms=1)
    p3, _ = pass_and_execute(g, "cap", "", "90.000000|9.000000", votes=5)
    clock.advance(ms=1)
    p4, _ = pass_and_execute(g, "minDeposit", "", "6", votes=5, wait=False)
    a = approved(g)
    assert [(x["proposalId"], x["kind"], x["seq"]) for x in a] == [(p1, "cap", 1), (p2, "gasParams", 1), (p3, "cap", 2),
                                                                    (p4, "minDeposit", 1)]
    assert a[2]["cap"] == "90.000000" and a[2]["dailyCap"] == "9.000000" and a[1]["maxRefundPerHour"] == "5000"
    assert a[3]["minDeposit"] == "6000000" and a[0]["executedAt"] < a[1]["executedAt"] < a[2]["executedAt"]
    # none of them reaches a target: price, cap and gasParams have no Credits target; only minDeposit goes to Mint
    assert g.decision(p1) == {} and g.decision(p2) == {} and g.decision(p4)["targets"] == ["Mint"]


def test_migration_only_while_blocked(deploy, clock):
    g = setup(deploy, clock)
    key, value = cm.b58(cm.key("g-new-token")), "0x" + "12" * 20
    g.refused_propose(0, "migration", key, value, "state")
    pass_and_execute(g, "block", wait=False)
    mg, _ = pass_and_execute(g, "migration", key, value)
    d = g.decision(mg)
    assert d["targets"] == ["Token"] and d["key"] == key
    assert [x["kind"] for x in approved(g)] == ["block", "migration"] and approved(g)[1]["target"] == value
    g.refused_propose(1, "migration", cm.b58(cm.key("g-other")), "0x" + "13" * 20, "state")           # once


def test_bond_release_only_while_blocked_majority_bonds_only(deploy, clock):
    g = setup(deploy, clock)
    g.refused_propose(0, "bondRelease", "final", "", "state")
    g.refused_propose(0, "bondRelease", cm.b58(NODE), "", "state")
    pass_and_execute(g, "block", wait=False)
    pid = g.propose(0, "bondRelease", cm.b58(NODE))
    assert g.proposal(pid)["twoThirds"] is False
    assert g.vote_n(pid, 4) == "passed"
    g.refused_execute(pid, "time")                                                      # delayed window
    clock.advance(ms=VOTING)
    assert g.execute(pid) == "executed"
    assert g.decision(pid)["targets"] == ["Bonds"] and g.decision(pid)["kind"] == 14
    assert source_end(g, "Bonds")[0] == 2 and sum(source_end(g, t)[0] for t in ("Token", "Mint")) == 2


def test_old_never_applied_slash_id_is_accepted_and_its_replay_refused(deploy, clock):
    g = setup(deploy, clock)
    assert slashed(g, 900, NODE) == "applied"
    assert g.c.get("getCertDone", cm.S("Slashed"), cm.S("3")) == "none"
    assert slashed(g, 3, cm.key("g-old-node")) == "applied"                 # far below 900, never applied
    assert g.c.get("getCertDone", cm.S("Slashed"), cm.S("3")) == "applied"
    g.refused_cert(slashed_cert(g, 3, cm.key("g-old-node")), "done")
