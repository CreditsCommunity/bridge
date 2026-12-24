"""Gov on the executor (plan Task 32; spec §5.9.3): the proposals, votes and executions, the decisions it emits on its eight
source ends (checked against the target end of Rewards), the refusals, and Gov's own state matrix. The rules of each part are
also tested at module level (unit/gov/GovTest)."""
import json

import certs
import contract as cm
import govenv
from govenv import DAY, HOUR, K_BLOCK, K_BOND_RELEASE, TARGETS, VOTING, setup


def source_end(g, target):
    return g.c.channels()[f"decisions.{target.lower()}:source"]


def counts(g):
    return [source_end(g, t)[0] for t in TARGETS]


def cert_of(g, pid):
    """The Decision certificate the relayers sign from getDecision (a majority of the copy signs it)."""
    d = g.decision(pid)
    assert d, f"no decision for {pid}"
    return g.signer.cert("Decision", [d["proposalId"], d["kind"], d["seq"], certs.payload_hash(d["key"]),
                                      certs.payload_hash(d["value"]), d["executedAt"]], f"{d['key']}|{d['value']}")


def record(cert):
    v = certs.parse_fields("Decision", cert.fields)
    return certs.key("Decision", v), certs.struct_hash("Decision", [govenv.REG] + v)


def pass_and_execute(g, kind, key="", value="", votes=4, who=0, wait=True):
    pid = g.propose(who, kind, key, value)
    g.vote_n(pid, votes)
    if wait:
        g.clock.advance(ms=VOTING)
    return pid, g.execute(pid)


def test_unlinked_and_genesis(deploy, clock):
    c, keys, ms, h, consts = govenv.deploy_gov(deploy)
    sg = certs.TestSigner(keys, chain_id=137, bridge=govenv.REG, vault=govenv.VAULT)
    who = cm.key("g-anyone")
    for method, args in (("propose", (cm.S("block"), cm.S(""), cm.S(""))), ("vote", (cm.L(0), cm.B(True))),
                         ("execute", (cm.L(0),)), ("attachReserveList", (cm.L(0), cm.S("x")))):
        c.fails(who, method, *args, prefix="state")
    d = sg.cert("Decision", [1, K_BLOCK, 1, certs.payload_hash(""), certs.payload_hash(""), clock.now], "|")
    c.fails(who, "relay", cm.S(d.type), cm.S(d.fields), cm.S(d.payload), cm.S(d.sigs), prefix="state")
    assert c.get("getProposal", cm.L(0)) == "" and c.get("getDecision", cm.L(0)) == ""
    assert c.relay(who, govenv.genesis_cert(sg, ms, h)) == "applied"
    st = json.loads(c.get("getState"))
    assert st["state"] == 3 and st["n"] == 7 and st["blocked"] is False and st["records"] == 0
    assert len(c.channels()) == 10


def test_decision_relayed_to_gov_refused_state(deploy, clock):
    g = setup(deploy, clock)
    g.refused_cert(g.decision_cert(1, govenv.K_PARAM, "bridgeFee", "0.1"), "state")
    assert counts(g) == [0] * 8


def test_non_member_cannot_propose_or_vote(deploy, clock):
    g = setup(deploy, clock)
    stranger = cm.key("g-stranger")
    g.c.fails(stranger, "propose", cm.S("block"), cm.S(""), cm.S(""), prefix="not relayer")
    pid = g.propose(0, "block")
    g.c.fails(stranger, "vote", cm.L(pid), cm.B(True), prefix="not relayer")
    g.c.fails(g.node(0), "propose", cm.S("nothing"), cm.S(""), cm.S(""), prefix="mismatch")


def test_param_flow_window_and_decision(deploy, clock):
    g = setup(deploy, clock)
    t0 = clock.now
    pid = g.propose(0, "param", "bridgeFee", "0.1")
    assert g.proposal(pid)["status"] == "open" and g.proposal(pid)["votingEnd"] == t0 + VOTING
    assert g.vote(0, pid) == "pending 1" and g.vote(1, pid) == "pending 2" and g.vote(2, pid) == "pending 3"
    assert g.vote(3, pid) == "passed"
    p = g.proposal(pid)
    assert p["status"] == "passed" and p["passedAt"] == t0 and p["start"] == t0 + VOTING and p["end"] == t0 + VOTING + 21 * DAY
    g.refused_execute(pid, "time")
    clock.advance(ms=VOTING - 1)
    g.refused_execute(pid, "time")
    clock.advance(ms=1)
    assert g.execute(pid, who=cm.key("g-anyone")) == "executed"
    g.refused_execute(pid, "state")
    d = g.decision(pid)
    assert d == {"proposalId": pid, "kind": 1, "seq": 1, "key": "bridgeFee", "value": "0.1", "executedAt": clock.now,
                 "targets": ["Token", "Mint"]}
    assert counts(g) == [1, 0, 0, 0, 0, 0, 1, 0]
    assert source_end(g, "Token") == (1, "0x" + certs.acc("decisions.token", [record(cert_of(g, pid))])[1].hex())
    assert source_end(g, "Mint") == (1, "0x" + certs.acc("decisions.mint", [record(cert_of(g, pid))])[1].hex())
    snaps = json.loads(g.c.get("getSnapshot"))
    words = snaps[-1]["words"]
    assert len(words) == certs.DIGEST_ZERO_WORDS["Gov"] == 21 and snaps[-1]["period"] == clock.now // HOUR and words[0] == "0"
    # a vote after the end is `state` (executed); the same fee proposed again takes seq 2
    g.c.fails(g.node(4), "vote", cm.L(pid), cm.B(True), prefix="state")
    pid2, _ = pass_and_execute(g, "param", "bridgeFee", "0.2")
    assert g.decision(pid2)["seq"] == 2


def test_execute_before_enough_votes_and_after_the_window(deploy, clock):
    g = setup(deploy, clock)
    pid = g.propose(0, "param", "swapFee", "0.001")
    g.vote_n(pid, 3)
    clock.advance(ms=VOTING)
    g.refused_execute(pid, "vote")                      # 3 of 7 is no majority, and the vote is over
    assert g.proposal(pid)["status"] == "failed"
    g.c.fails(g.node(3), "vote", cm.L(pid), cm.B(True), prefix="time")
    pid2 = g.propose(1, "param", "swapFee", "0.002")
    g.vote_n(pid2, 4)
    clock.advance(ms=VOTING + 21 * DAY + 1)
    g.refused_execute(pid2, "time")
    assert g.proposal(pid2)["status"] == "expired"


def test_immediate_kinds_execute_at_passed_at_and_reach_their_targets(deploy, clock):
    g = setup(deploy, clock)
    pid, r = pass_and_execute(g, "admitVersion", "2.0.0", wait=False)
    assert r == "executed" and g.decision(pid)["targets"] == ["Registry", "Attest", "Tally", "Rewards"]
    pid, r = pass_and_execute(g, "block", wait=False)
    assert r == "executed" and g.decision(pid)["targets"] == ["Token", "Registry", "Attest", "Tally", "Bonds", "Mint", "Rewards"]
    assert g.state()["blocked"] is True
    assert counts(g) == [1, 0, 2, 2, 2, 1, 1, 2]


def test_bond_release_only_while_blocked_majority_bonds_only(deploy, clock):
    g = setup(deploy, clock)
    g.refused_propose(0, "bondRelease", "final", "", "state")
    pass_and_execute(g, "block", wait=False)
    pid = g.propose(0, "bondRelease", "final")
    assert g.proposal(pid)["twoThirds"] is False
    g.vote_n(pid, 4)
    clock.advance(ms=VOTING)
    assert g.execute(pid) == "executed"
    d = g.decision(pid)
    assert d["kind"] == K_BOND_RELEASE and d["targets"] == ["Bonds"] and d["key"] == "final" and d["value"] == ""
    assert source_end(g, "Bonds")[0] == 2


def test_two_thirds_kinds_need_five_of_seven(deploy, clock):
    g = setup(deploy, clock)
    pid = g.propose(0, "bond", "", "60000.000000")
    assert g.proposal(pid)["twoThirds"] is True
    assert g.vote_n(pid, 4) == "pending 4"
    assert g.vote(4, pid) == "passed"
    assert g.execute(pid) == "executed"                 # immediate


def test_reimburse_list_attached_by_hash(deploy, clock):
    g = setup(deploy, clock)
    wallets = sorted(cm.b58(cm.key(f"g-payee-{i}")) for i in range(2))
    keyed = sorted((cm.key(f"g-payee-{i}"), a) for i, a in enumerate(("1.500000", "0.001000")))
    listing = ",".join(f"{cm.b58(k)}:{a}" for k, a in keyed)
    h = "0x" + certs.payload_hash(listing).hex()
    pid = g.propose(0, "reserve", cm.b58(cm.key("g-payee-owner")), "reimburse|" + h)
    g.c.fails(g.node(1), "vote", cm.L(pid), cm.B(True), prefix="state")
    g.c.fails(g.relayer, "attachReserveList", cm.L(pid), cm.S(listing + ",x"), prefix="mismatch")
    g.attach(pid, listing)
    g.c.fails(g.relayer, "attachReserveList", cm.L(pid), cm.S(listing), prefix="state")
    g.vote_n(pid, 5)
    clock.advance(ms=VOTING)
    assert g.execute(pid) == "executed"
    d = g.decision(pid)
    assert d["value"] == "reimburse|" + h + "|" + listing and d["targets"] == ["Bonds"]
    assert wallets


def test_decision_reaches_rewards_and_the_ends_agree(deploy, clock):
    """Gov's decisions.rewards source end equals Rewards' target end once the relayers' signed Decision is relayed."""
    g = setup(deploy, clock)
    keys, ms, h = govenv.set0(7)
    y = deploy("CsUsdcRewards", govenv.consts_for(h))
    assert y.relay(g.relayer, govenv.genesis_cert(g.signer, ms, h)) == "applied"
    pid, _ = pass_and_execute(g, "param", "ownerShare", "0.6")
    assert g.decision(pid)["targets"] == ["Rewards"]
    cert = cert_of(g, pid)
    assert y.relay(g.relayer, cert) in ("applied", f"pending {clock.now + 7 * DAY}")
    assert source_end(g, "Rewards") == y.channels()["decisions.rewards:target"]
    assert source_end(g, "Rewards")[1] == "0x" + certs.acc("decisions.rewards", [record(cert)])[1].hex()


def test_state_matrix_unlinked_only_relay(deploy, clock):
    c, keys, ms, h, consts = govenv.deploy_gov(deploy)
    who = cm.key("g-anyone")
    c.fails(who, "propose", cm.S("block"), cm.S(""), cm.S(""), prefix="state")
    assert json.loads(c.get("getState"))["state"] == 0
    sg = certs.TestSigner(keys, chain_id=137, bridge=govenv.REG, vault=govenv.VAULT)
    assert c.relay(who, govenv.genesis_cert(sg, ms, h)) == "applied"
