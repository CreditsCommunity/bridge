"""Bootstrap, AwaitingVault and link (§5.14, §5.4 activateBootstrap/leave/withdrawBond, §5.8 link;
plan Decisions 14, 15, 23); conditions in Normal (§5.8 findings 1b and 8)."""
from decimal import Decimal

import eip712
from bridge import (DEFAULT_VAULT, D, I, L, S, apply_relayer, attest, b58, bootstrap, conditions_payload, day_of,
                    key, leave_sig, link, link_payload, make_relayers, normal)

ZERO32 = "0x" + "00" * 32


def state(bridge):
    return bridge.getj("getState")["state"]


def set_struct(bridge, rels, nonce=0, freeze=False):
    """hashStruct(SignerSet) of rels as eth-account computes it, sorted by signer."""
    rs = sorted(rels, key=lambda r: r.evm_signer.address.lower())
    return "0x" + eip712.signer_set_struct(nonce, [r.evm_signer.address.lower() for r in rs], [r.node for r in rs],
                                           [r.evm_wallet.address.lower() for r in rs], [], freeze).hex()


def test_three_founders_activate(bridge, clock):
    rels = make_relayers(3)
    bootstrap(bridge, clock, rels, activate=False)
    assert state(bridge) == "Bootstrap"
    assert bridge.get("getSignerSet", L(-1)) == ""
    bridge.ok(rels[1].node, "activateBootstrap")
    assert state(bridge) == "AwaitingVault"
    s0 = bridge.getj("getSignerSet", L(0))
    rs = sorted(rels, key=lambda r: r.evm_signer.address.lower())
    assert s0["nonce"] == 0 and s0["freezeFounders"] is False and s0["foundersToAdd"] == []
    assert s0["signers"] == [r.evm_signer.address.lower() for r in rs]
    assert s0["nodeWallets"] == [b58(r.node) for r in rs]
    assert s0["evmWallets"] == [r.evm_wallet.address.lower() for r in rs]
    assert s0["hash"] == set_struct(bridge, rels)
    assert bridge.getj("getSignerSet", L(-1)) == s0
    for r in rels:
        rec = bridge.getj("getRelayer", L(r.id))
        assert rec["status"] == "Active" and rec["founder"] is True
    assert bridge.getj("getVersions") == [{"version": "v1", "retiresAt": -1}]
    th = bridge.getj("getThresholds")
    assert th["n"] == 3 and th["t"] == 2
    # AwaitingVault: only link is attested, nothing is minted, activation is over
    today = day_of(clock.now)
    ids = [r.id for r in rels]
    bridge.fails(rels[0].node, "attest", L(today), S("conditions"),
                 S(conditions_payload(ids, {i: "111" for i in ids}, rels[0].id)), S("v1"), prefix="state")
    bridge.fails(rels[0].node, "activateBootstrap", prefix="state")
    bridge.fails(rels[0].node, "approveMint", L(0), S(b58(key("alice"))), D("100"), D("0"), S("0x" + "ab" * 32),
                 S("v1"), prefix="state")
    # Decision 15: from now on only the admitted version
    bridge.fails(rels[0].node, "attest", L(0), S("link"), S(link_payload(bridge)), S("v2"), prefix="version")


def test_activate_by_stranger_refused(bridge, clock, alice):
    rels = make_relayers(3)
    bootstrap(bridge, clock, rels, activate=False)
    bridge.fails(alice, "activateBootstrap", prefix="not relayer")
    assert state(bridge) == "Bootstrap"


def test_activate_needs_three_qualified(bridge, clock):
    rels = make_relayers(3)
    for r in rels:
        apply_relayer(bridge, r)
    today = day_of(clock.now)
    ids = [r.id for r in rels]
    # only R0 and R1 attest: R2 has one vote of two
    for r in rels[:2]:
        attest(bridge, r, today, "conditions", conditions_payload(ids, {i: "111" for i in ids}, r.id))
    bridge.fails(rels[0].node, "activateBootstrap", prefix="state")
    attest(bridge, rels[2], today, "conditions", conditions_payload(ids, {i: "111" for i in ids}, rels[2].id))
    bridge.ok(rels[2].node, "activateBootstrap")
    assert state(bridge) == "AwaitingVault"


def test_sybil_majority_can_activate(bridge, clock):
    """§5.14 step 7, §12.1: 3 Sybil applicants of 5 attest the 2 honest ones false; the honest ones
    attest everybody true (the Sybils have real nodes and delegations). The Sybils become the
    founders and the honest applicants stay Applied: the spec accepts this (N6, the defence is
    operational: the address is published only after the link)."""
    honest = make_relayers(2, "H")
    sybils = make_relayers(3, "S")
    everyone = honest + sybils
    for r in everyone:
        apply_relayer(bridge, r)
    today = day_of(clock.now)
    ids = [r.id for r in everyone]
    for r in honest:
        attest(bridge, r, today, "conditions", conditions_payload(ids, {i: "111" for i in ids}, r.id))
    for r in sybils:
        values = {x.id: ("111" if x in sybils else "000") for x in everyone}
        attest(bridge, r, today, "conditions", conditions_payload(ids, values, r.id))
    for r in honest:
        assert bridge.getj("getConditions", L(r.id))["today"] == "000"
    bridge.ok(sybils[0].node, "activateBootstrap")
    assert state(bridge) == "AwaitingVault"
    for r in sybils:
        rec = bridge.getj("getRelayer", L(r.id))
        assert rec["status"] == "Active" and rec["founder"] is True
    for r in honest:
        rec = bridge.getj("getRelayer", L(r.id))
        assert rec["status"] == "Applied" and rec["founder"] is False
    assert bridge.getj("getSignerSet", L(0))["hash"] == set_struct(bridge, sybils)


def test_link_by_majority_of_founders(bridge, clock):
    rels = make_relayers(3)
    bootstrap(bridge, clock, rels)
    assert bridge.get("getLink") == "" and bridge.get("getVaultView") == ""
    payload = link_payload(bridge)
    # refused: another chain id, another set hash, a period other than 0
    bad_chain = link_payload(bridge, chain_id=80002)
    bridge.fails(rels[0].node, "attest", L(0), S("link"), S(bad_chain), S("v1"), prefix="mismatch")
    bridge.fails(rels[0].node, "attest", L(0), S("link"), S(link_payload(bridge, set_hash=ZERO32)), S("v1"),
                 prefix="mismatch")
    bridge.fails(rels[0].node, "attest", L(1), S("link"), S(payload), S("v1"), prefix="time")
    bridge.fails(rels[0].node, "attest", L(0), S("link"), S(link_payload(bridge, cap="20001")), S("v1"),
                 prefix="cap")
    assert attest(bridge, rels[0], 0, "link", payload) == "pending 1"
    assert state(bridge) == "AwaitingVault"
    t = clock.advance(minutes=5)
    assert attest(bridge, rels[1], 0, "link", payload) == "accepted"
    st = bridge.getj("getState")
    assert st["state"] == "Normal"
    lk = bridge.getj("getLink")
    dom = "0x" + eip712.separator(eip712.vault_domain(137, DEFAULT_VAULT)).hex()
    assert lk == {"vault": DEFAULT_VAULT, "chainId": 137, "domainSeparator": dom,
                  "initialSetHash": bridge.getj("getSignerSet", L(0))["hash"]}
    vv = bridge.getj("getVaultView")
    assert vv == {"userUsdc": "0.000000", "nextDepositId": 0, "cap": "10000.000000", "dailyCap": "2000.000000",
                  "signerNonce": 0, "withdrawOnly": 0, "blockedDepositId": 0, "period": -1, "at": t}
    assert st["link"] == lk and st["vaultView"] == vv
    assert st["signerNonce"] == 0 and st["n"] == 3 and st["t"] == 2
    bridge.fails(rels[2].node, "attest", L(0), S("link"), S(payload), S("v1"), prefix="state")


def test_awaiting_leave_and_withdraw_after_7_days(bridge, clock):
    """N7: no vault ever linked. A founder leaves with its Leave signature (Exiting); with 2 founders
    left the state returns to Bootstrap and they are Applied again; 7 days later the leaver takes
    its bond back without any vault condition."""
    rels = make_relayers(3)
    bootstrap(bridge, clock, rels)
    leaver = rels[2]
    nonce = bridge.getj("getRelayer", L(leaver.id))["bindNonce"]
    bridge.fails(leaver.node, "leave", S(leave_sig(leaver, nonce + 1)), prefix="signature")
    bridge.fails(leaver.node, "leave", S(""), prefix="signature")
    bridge.fails(leaver.node, "withdrawBond", prefix="state")                 # Active: nothing to withdraw
    t_leave = clock.now
    bridge.ok(leaver.node, "leave", S(leave_sig(leaver, nonce)))
    rec = bridge.getj("getRelayer", L(leaver.id))
    assert rec["status"] == "Exiting" and rec["bindNonce"] == nonce + 1
    assert state(bridge) == "Bootstrap"
    for r in rels[:2]:
        rec = bridge.getj("getRelayer", L(r.id))
        assert rec["status"] == "Applied" and rec["founder"] is False
    assert bridge.get("getSignerSet", L(-1)) == ""
    assert bridge.getj("getVersions") == []
    bridge.fails(rels[0].node, "leave", S(leave_sig(rels[0], 1)), prefix="state")   # Bootstrap: no leave
    clock.advance(days=7, ms=-1)
    bridge.fails(leaver.node, "withdrawBond", prefix="time")
    clock.advance(ms=1)
    assert clock.now == t_leave + 7 * 86_400_000
    bridge.ok(leaver.node, "withdrawBond")
    assert Decimal(bridge.get("getCsClaimable", S(b58(leaver.csreturn)))) == Decimal("100000")
    assert bridge.get("getRelayer", L(leaver.id)) == ""                   # Exited, compacted
    a = bridge.accounts()
    assert a["bonds"] == "200000.000000" and a["csClaimable"] == "100000.000000"
    bridge.fails(leaver.node, "withdrawBond", prefix="not relayer")


def test_awaiting_leave_with_four_founders_keeps_awaiting(bridge, clock):
    rels = make_relayers(4)
    bootstrap(bridge, clock, rels)
    nonce = bridge.getj("getRelayer", L(rels[3].id))["bindNonce"]
    bridge.ok(rels[3].node, "leave", S(leave_sig(rels[3], nonce)))
    assert state(bridge) == "AwaitingVault"
    s0 = bridge.getj("getSignerSet", L(0))
    assert s0["nonce"] == 0 and s0["hash"] == set_struct(bridge, rels[:3])     # set 0 = the founders now
    link(bridge, clock, rels[:3])
    assert state(bridge) == "Normal"
    clock.advance(days=7)
    bridge.ok(rels[3].node, "withdrawBond")                                 # left in AwaitingVault: 7 days
    assert Decimal(bridge.get("getCsClaimable", S(b58(rels[3].csreturn)))) == Decimal("100000")


def test_cancel_application_in_bootstrap_after_7_days(bridge, clock):
    r = make_relayers(1)[0]
    apply_relayer(bridge, r)
    bridge.fails(r.node, "cancelApplication", prefix="time")
    clock.advance(days=7)
    bridge.ok(r.node, "cancelApplication")
    assert Decimal(bridge.get("getCsClaimable", S(b58(r.csreturn)))) == Decimal("100000")
    assert bridge.get("getRelayer", L(r.id)) == ""
    assert state(bridge) == "Bootstrap"


def test_prove_refused_before_link(bridge, clock):
    rels = make_relayers(3)
    args = (L(0), I(0), S("0x" + "22" * 20), D("1"), S(""), S(""), S("0x" + "00" * 65), S(""))
    bridge.fails(key("alice"), "proveFalseSignature", *args, prefix="state")          # Bootstrap
    bootstrap(bridge, clock, rels)
    bridge.fails(key("alice"), "proveFalseSignature", *args, prefix="state")          # AwaitingVault


def test_normal_conditions_accepted_at_t_and_divergence(bridge, clock):
    """Requirement f: in Normal (N = 5, T = 3) a condition is accepted at T; R4 attests R0's
    delegations false while the others accept them true, on two consecutive days: one condition
    divergence (rewards only), no divergence bit, R4 stays Active."""
    rels = normal(bridge, clock, 5)
    ids = [r.id for r in rels]
    r0, r4 = rels[0], rels[4]
    for day_no in (1, 2):
        clock.advance(days=1)
        today = day_of(clock.now)
        dissent = {i: "111" for i in ids}
        dissent[r0.id] = "011"
        attest(bridge, r4, today, "conditions", conditions_payload(ids, dissent, r4.id))
        for r in rels[1:3]:
            attest(bridge, r, today, "conditions", conditions_payload(ids, {i: "111" for i in ids}, r.id))
        assert bridge.getj("getConditions", L(r0.id))["today"] == "u11"     # delegations: 2 yes < T = 3
        attest(bridge, rels[3], today, "conditions", conditions_payload(ids, {i: "111" for i in ids}, rels[3].id))
        c0 = bridge.getj("getConditions", L(r0.id))
        assert c0["today"] == "111" and c0["acceptedDay"] == today
        c4 = bridge.getj("getConditions", L(r4.id))
        assert c4["conditionDivergences"] == day_no - 1                      # a pair of consecutive days
        rec = bridge.getj("getRelayer", L(r4.id))
        assert rec["divergences"] == 0 and rec["status"] == "Active"
    for r in rels[:4]:
        assert bridge.getj("getConditions", L(r.id))["conditionDivergences"] == 0
