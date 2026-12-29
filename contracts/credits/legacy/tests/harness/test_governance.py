"""Governance (Task 16; §8.7, §5.10, §8.8 D4, §11, §16.2C; D20, D21, D22; Decisions 16, 22, 26, 27).
Seven relayers (rels7: N = 7, majority 4, two thirds 5) unless stated. Every time step goes
through at(): the relayers do what is expected of them in the new hour and day (participate), so
the participation rule (§8.6) never interferes with tests that jump weeks."""
from decimal import Decimal

import bridge as bm
import eip712
from bridge import B, D, DAY_MS, L, S, b58, bind_sigs, key, make_relayers, normal, participate

BOB_EVM = "0x" + "b0" * 20
ZERO_ADDR = "0x" + "00" * 20
TX = "0x" + "a0" * 32


def at(b, clock, ms, rels=None):
    """The block time ms, then the relayers' expected work there."""
    clock.set(ms)
    participate(b, clock, rels)


def prop(b, pid) -> dict:
    return b.getj("getProposal", L(pid))


def propose(b, rel, kind, k, v) -> int:
    return b.ok(rel.node, "propose", S(kind), S(k), S(v))


def votes(b, rels, pid, yes=True):
    return [b.ok(r.node, "vote", L(pid), B(yes)) for r in rels]


def slash(b, rel, prover):
    """rel's signer signs Claim(next + 64, ...): false at once (§8.8); prover proves it."""
    wid = int(b.get("getNextWithdrawalId")) + 64
    to = rel.evm_wallet.address.lower()
    msg = eip712.claim_message(wid, 0, to, 900_000_000, bytes(32), ZERO_ADDR)
    sig = "0x" + eip712.sign(rel.evm_signer.key, "Claim", msg, eip712.vault_domain(137, bm.DEFAULT_VAULT)).hex()
    r = b.call(prover, "proveFalseSignature", L(wid), bm.I(0), S(to), D("900"), S(""), S(""), S(sig), S(""))
    assert r["ok"], r["error"]


def claim(b, w) -> Decimal:
    return Decimal(b.get("getCsClaimable", S(b58(w))))


def test_param_change_after_7_days(bridge, clock, rels7):
    """§8.7: swapFee 0.002 passes at the 4th yes of 7 and applies only inside its window
    [votingEnd + 7 d, + 21 d]; a non-relayer cannot propose."""
    bridge.fails(key("alice"), "propose", S("param"), S("swapFee"), S("0.002"), prefix="not relayer")
    bridge.fails(rels7[0].node, "propose", S("param"), S("swapFee"), S("0.011"), prefix="cap")
    pid = propose(bridge, rels7[0], "param", "swapFee", "0.002")
    assert votes(bridge, rels7[:4], pid) == ["pending 1", "pending 2", "pending 3", "passed"]
    p = prop(bridge, pid)
    assert p["status"] == "passed" and p["need"] == 4 and p["twoThirds"] is False
    assert p["windowStart"] == p["votingEnd"] + 7 * DAY_MS and p["windowEnd"] == p["windowStart"] + 21 * DAY_MS
    at(bridge, clock, p["windowStart"] - 1)
    bridge.fails(key("alice"), "execute", L(pid), prefix="time")
    assert bridge.getj("getParams")["swapFee"] == "0.001"
    at(bridge, clock, p["windowStart"])
    assert bridge.ok(key("alice"), "execute", L(pid)) == "executed"
    assert bridge.getj("getParams")["swapFee"] == "0.002"
    assert prop(bridge, pid)["status"] == "executed"
    bridge.fails(key("alice"), "execute", L(pid), prefix="state")


def test_bond_amount_two_thirds_and_new_applicants_only(bridge, clock, rels7):
    """D20: the bond amount needs ceil(2N/3) = 5 of 7; it applies to later applications only."""
    pid = propose(bridge, rels7[0], "bond", "", "120000")
    assert votes(bridge, rels7[:4], pid)[-1] == "pending 4"
    assert votes(bridge, rels7[4:5], pid) == ["passed"]
    at(bridge, clock, prop(bridge, pid)["windowStart"])
    bridge.ok(key("alice"), "execute", L(pid))
    assert bridge.getj("getParams")["bondAmount"] == "120000.000000"
    assert all(r["bondCs"] == "100000.000000" for r in bridge.getj("getRelayers") if r["status"] == "Active")
    new = make_relayers(8)[7]
    assert bridge.pay(new.node, "100000", "bond")["ok"]
    w, s = bind_sigs(new, 0)
    args = (S(new.evm_wallet.address.lower()), S(new.evm_signer.address.lower()), S(b58(new.csreturn)),
            S(new.url), S(new.api), S("v1"), S(w), S(s))
    bridge.fails(new.node, "applyRelayer", *args, prefix="bond")
    assert bridge.pay(new.node, "20000", "bond")["ok"]
    assert bridge.ok(new.node, "applyRelayer", *args) >= 0
    assert bridge.getj("getRelayer", L(7))["bondCs"] == "120000.000000"


def test_bond_decrease_excess_after_30_days(bridge, clock, rels7, alice):
    """D21: a decrease returns the excess 30 days after the execution (releaseExcessBond by anyone,
    or lazily at the relayer's own next call), never to a relayer slashed meanwhile."""
    pid = propose(bridge, rels7[0], "bond", "", "60000")
    votes(bridge, rels7[:5], pid)
    t = prop(bridge, pid)["windowStart"]
    at(bridge, clock, t)
    bridge.ok(alice, "execute", L(pid))
    r1 = bridge.getj("getRelayer", L(rels7[1].id))
    assert r1["excessReleaseAt"] == t + 30 * DAY_MS and r1["bondCs"] == "100000.000000"
    slash(bridge, rels7[6], alice)
    live = rels7[:6]
    at(bridge, clock, t + 30 * DAY_MS - 1, live)
    bridge.fails(alice, "releaseExcessBond", L(rels7[1].id), prefix="time")
    at(bridge, clock, t + 30 * DAY_MS, live)       # participate: every live relayer's call releases its own
    assert bridge.getj("getRelayer", L(rels7[2].id))["bondCs"] == "60000.000000"
    assert claim(bridge, rels7[2].csreturn) == Decimal("40000")
    bridge.fails(alice, "releaseExcessBond", L(rels7[1].id), prefix="state")         # released already
    bridge.fails(alice, "releaseExcessBond", L(rels7[6].id), prefix="state")         # void: slashed
    assert bridge.getj("getRelayer", L(rels7[6].id))["excessReleaseAt"] == 0
    a = bridge.accounts()
    assert Decimal(a["bonds"]) == 6 * Decimal("60000")


def test_bond_release_by_anyone(bridge, clock, rels3, alice):
    """D21: releaseExcessBond(id) by anyone, after the free-slot check; refused while paused."""
    pid = propose(bridge, rels3[0], "bond", "", "60000")
    votes(bridge, rels3, pid)
    t = prop(bridge, pid)["windowStart"]
    clock.set(t)
    bridge.ok(alice, "execute", L(pid))
    clock.set(t + 29 * DAY_MS)
    bridge.ok(rels3[2].node, "pause", S("watch"))
    clock.set(t + 30 * DAY_MS)
    bridge.fails(alice, "releaseExcessBond", L(rels3[1].id), prefix="paused")
    bridge.ok(rels3[0].node, "approveUnpause", L(1), B(False))
    bridge.ok(rels3[1].node, "approveUnpause", L(1), B(False))     # R2's pausesMs: one day
    bridge.fails(alice, "releaseExcessBond", L(rels3[2].id), prefix="time")         # + the pause it started
    assert Decimal(bridge.ok(alice, "releaseExcessBond", L(rels3[1].id))) == Decimal("40000")
    assert claim(bridge, rels3[1].csreturn) == Decimal("40000")


def test_cap_proposal_records_approved_values(bridge, clock, rels7):
    """F14, D22: executed vault actions appear in getApproved with csUSDC caps at 6 decimals and
    minDeposit in 10^-6 units; a lower cap executes at once (risk-lowering)."""
    cap = propose(bridge, rels7[0], "cap", "", "15000|3000")
    md = propose(bridge, rels7[0], "minDeposit", "", "20")
    bridge.fails(rels7[0].node, "propose", S("minDeposit"), S(""), S("1.99"), prefix="cap")
    for pid in (cap, md):
        votes(bridge, rels7[:5], pid)
    t = prop(bridge, cap)["windowStart"]
    at(bridge, clock, t)
    bridge.ok(key("alice"), "execute", L(cap))
    bridge.ok(key("alice"), "execute", L(md))
    assert bridge.getj("getParams")["minDeposit"] == "20.000000"
    empty = {k: "" for k in ("target", "gasFee", "gasPoolTarget", "maxRefundPerTx", "maxRefundGasPrice",
                             "maxRefundPerHour")}
    assert bridge.getj("getApproved") == [
        {"proposalId": cap, "kind": "cap", "seq": 1, "cap": "15000.000000", "dailyCap": "3000.000000", **empty,
         "minDeposit": "", "executedAt": t},
        {"proposalId": md, "kind": "minDeposit", "seq": 1, "cap": "", "dailyCap": "", **empty, "minDeposit": "20000000",
         "executedAt": t}]
    low = propose(bridge, rels7[0], "cap", "", "5000|1000")
    assert prop(bridge, low)["riskLowering"] is True
    votes(bridge, rels7[:5], low)
    bridge.ok(key("alice"), "execute", L(low))                  # at passedAt
    assert bridge.getj("getApproved")[-1]["cap"] == "5000.000000"
    assert bridge.getj("getVaultView")["cap"] == "10000.000000"  # the attested view is the vault's


def test_reserve_use_needs_two_thirds(bridge, clock, rels7, alice):
    """§16.2C: R6 slashed (N = 6); a reimbursement from its reserve carries a reservePayees list
    accepted at T and passes with 4 of 6 (ceil(2N/3)), not 3."""
    slash(bridge, rels7[6], alice)
    live = rels7[:6]
    payee = key("victim")
    payload = f"{rels7[6].id}|reimburse|{b58(payee)}:50000.000000"
    other = f"{rels7[6].id}|reimburse|{b58(key('thief'))}:50000.000000"
    pid = propose(bridge, live[0], "reserve", str(rels7[6].id), "reimburse|0x" + eip712.keccak(payload.encode()).hex())
    bridge.fails(live[1].node, "vote", L(pid), B(True), prefix="state")         # no list attached yet
    bridge.fails(live[1].node, "attest", L(pid), S("reservePayees"), S(other), S("v1"), prefix="mismatch")
    t = bridge.getj("getThresholds")["t"]
    answers = [bm.attest(bridge, r, pid, "reservePayees", payload) for r in live[:t]]
    assert answers[-1] == "accepted"
    assert prop(bridge, pid)["payees"] == [{"wallet": b58(payee), "amount": "50000.000000"}]
    assert votes(bridge, live[:3], pid)[-1] == "pending 3"
    assert votes(bridge, live[3:4], pid) == ["passed"]
    at(bridge, clock, prop(bridge, pid)["windowStart"], live)
    bridge.ok(alice, "execute", L(pid))
    assert claim(bridge, payee) == Decimal("50000")
    assert bridge.getj("getReserve", L(rels7[6].id))["amount"] == "50000.000000"
    assert bridge.accounts()["reserve"] == "50000.000000"


def test_auto_pay_prover_after_30_days(bridge, clock, rels7, alice):
    """N10: 30 days after a slash without an appeal the lazy update of any call creates the pay-prover
    proposal; it still needs two thirds; the prover gets its 10 %."""
    slash(bridge, rels7[6], alice)
    live = rels7[:6]
    t0 = bridge.getj("getReserve", L(rels7[6].id))["slashedAt"]
    at(bridge, clock, t0 + 30 * DAY_MS - 1, live)
    assert bridge.getj("getReserve", L(rels7[6].id))["proverProposal"] is False
    at(bridge, clock, t0 + 30 * DAY_MS, live)
    assert bridge.getj("getReserve", L(rels7[6].id))["proverProposal"] is True
    p = prop(bridge, 0)
    assert (p["kind"], p["key"], p["value"], p["auto"], p["creator"], p["twoThirds"]) == (
        "reserve", str(rels7[6].id), "prover", True, -1, True)
    votes(bridge, live[:4], 0)
    at(bridge, clock, prop(bridge, 0)["windowStart"], live)
    bridge.ok(alice, "execute", L(0))
    assert claim(bridge, alice) == Decimal("10000")
    assert bridge.accounts()["reserve"] == "90000.000000"


def test_conflict_resolution_lifts_mismatch_pause(bridge, clock, alice):
    """Decision 22: the mint-mismatch full pause ends only through a conflict proposal whose value is
    one of the data hashes approved by T relayers for that id; it executes during the pause."""
    rels = normal(bridge, clock, 3)
    for i, rel in enumerate(rels[:2]):
        bridge.ok(rel.node, "approveMint", L(0), S(b58(alice)), D("100"), D("0"), S(TX), S("v1"))
    for rel in make_relayers(7)[3:]:
        bm.admit(bridge, clock, rel)
    for rel in bridge.rels[2:6]:
        bridge.call(rel.node, "approveMint", L(0), S(b58(alice)), D("101"), D("0"), S(TX), S("v1"))
    assert bridge.getj("getState")["pause"]["mismatch"] is True
    hashes = [h["hash"] for h in bridge.getj("getMint", L(0))["hashes"]]
    rels7 = bridge.rels
    bridge.fails(rels7[0].node, "propose", S("conflict"), S("0"), S("0x" + "33" * 32), prefix="mismatch")
    bridge.fails(rels7[0].node, "propose", S("conflict"), S("1"), S(hashes[0]), prefix="state")
    pid = propose(bridge, rels7[0], "conflict", "0", hashes[0])
    votes(bridge, rels7[:4], pid)
    p = prop(bridge, pid)
    at(bridge, clock, p["windowStart"] - 1)
    bridge.fails(alice, "execute", L(pid), prefix="time")
    at(bridge, clock, p["windowStart"])
    assert bridge.getj("getState")["pause"]["full"] is True
    bridge.ok(alice, "execute", L(pid))
    st = bridge.getj("getState")["pause"]
    assert st["on"] is False and st["mismatch"] is False
    assert bridge.getj("getMint", L(0))["status"] == "mismatch"        # the conflict record is kept


def test_block_and_migration(bridge, clock, rels7):
    """§8.10, Decision 27: block executes at once (risk-lowering) and stops orders; a migration is
    refused (state) until the vault view shows withdrawOnly."""
    pid = propose(bridge, rels7[0], "block", "", "")
    votes(bridge, rels7[:4], pid)
    bridge.ok(key("alice"), "execute", L(pid))
    assert bridge.getj("getState")["blocked"] is True
    bridge.fails(key("alice"), "placeBid", D("1"), D("0.02"), prefix="blocked")
    newc, newv = b58(key("new-contract")), "0x" + "22" * 20
    bridge.fails(rels7[0].node, "propose", S("migration"), S(newc), S(newv), prefix="state")
    bm.attest_vault(bridge, rels7, user_usdc="0", next_deposit=0, nonce=0, wo=1, blocked=0)
    mid = propose(bridge, rels7[0], "migration", newc, newv)
    votes(bridge, rels7[:4], mid)
    at(bridge, clock, prop(bridge, mid)["windowStart"])
    bridge.ok(key("alice"), "execute", L(mid))
    assert bridge.getj("getApproved")[-1]["target"] == newv
