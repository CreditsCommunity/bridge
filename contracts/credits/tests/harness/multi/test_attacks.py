"""Cross-contract attacks on the ten contracts (plan Task 35; spec §3.3 items 25, 32, 38, §7.10, §5.6.4): Decision certificates that do
not carry the clock are refused by every target; a `prover` payout decided after the pooling date never leaves the reserve; a junk
reimburse proposal does not block a passed one."""
from decimal import Decimal

import certs
import contract as cm
from relay.sim import Fact
from relay.world import World

DAY = 86_400_000
HOUR = 3_600_000
ALICE = cm.key("m-alice")
PROVER = cm.key("m-prover")
EVM = "0x" + "22" * 20
EVIDENCE = "0x" + "ab" * 32
BLOCK_TARGETS = ("Token", "Registry", "Attest", "Tally", "Bonds", "Mint", "Rewards")


def decision_answer(w, target, pid, kind, key, value, executed_at, seq=1):
    f = Fact("Decision", [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value), executed_at], f"{key}|{value}",
             (target,), 3, (pid,))
    return w.sim.t.relay(target, w.sim.cert(f, target))


def emitted(r):
    return [(cm.b58(t) if isinstance(t, (bytes, bytearray)) else t, Decimal(i) + Decimal(f) / Decimal(10 ** 18))
            for _, t, i, f in r.get("emitted") or []]


def test_decision_with_future_executed_at_is_refused_by_every_target(deploy, clock):
    w = World(deploy, clock)
    w.settle()
    now = clock.now
    for i, t in enumerate(BLOCK_TARGETS):
        ans = decision_answer(w, t, 700 + i, 9, "", "", now + HOUR + 1)
        assert ans.startswith("error: time"), (t, ans)
    # nothing was recorded: no target is blocked, and a block with the clock still applies afterwards
    assert json_blocked(w) is False
    assert decision_answer(w, "Registry", 800, 9, "", "", now + HOUR) == "applied"


def test_stale_first_decision_answers_done(deploy, clock):
    """A first decision (an absent subject) whose executedAt is 14 days old or older is a replay of an evicted subject: `done`.
    Registry exempts `block` (one subject, never evicted, so a late block must still apply); its version subjects are judged
    like every other target's."""
    w = World(deploy, clock)
    w.settle()
    now = clock.now
    kinds = {"Token": (9, ""), "Bonds": (9, ""), "Mint": (9, ""), "Registry": (2, "2.0.0"), "Attest": (2, "2.0.0"),
             "Tally": (2, "2.0.0"), "Rewards": (2, "2.0.0")}
    for i, (t, (kind, key)) in enumerate(kinds.items()):
        ans = decision_answer(w, t, 710 + i, kind, key, "", now - 14 * DAY)
        assert ans.startswith("error: done"), (t, ans)
    assert json_blocked(w) is False
    assert decision_answer(w, "Registry", 719, 9, "", "", now - 20 * DAY) == "applied"          # the block exemption
    assert decision_answer(w, "Attest", 720, 2, "2.0.0", "", now - 14 * DAY + 1) == "applied"   # just inside the window
    w.check(settled=False)


def json_blocked(w):
    import json
    return json.loads(w["Registry"].get("getState"))["blocked"]


# ---- the reserve --------------------------------------------------------------------------------------------------

def slashed_world(deploy, clock):
    """Relayer 4's key signed a false claim and was proved; the slash is in Bonds (reserve 100,000 CS, the prover's 10,000 earmarked)."""
    import cenv
    w = World(deploy, clock)
    w.vault.deposit(ALICE, 200)
    w.settle()
    wid = w["Token"].ok(ALICE, "burnForEvm", cm.D("50"), cm.S(EVM))
    w.settle()
    clock.advance(seconds=200)
    r = w.b.relayers[4]
    sig = cenv.claim_sig(r.keys[0], wid, 0, EVM, 500 * 10 ** 6)
    w["Custody"].ok(PROVER, "proveFalseSignature", *cenv.prove_args(wid, 0, EVM, 500 * 10 ** 6, sig))
    log = w.settle()
    assert "Slashed 0 -> Gov: applied" in log
    assert w["Bonds"].get("getReserve").startswith("100000.000000|10000.000000")
    return w


def test_prover_payout_after_the_pooling_date_is_refused_and_the_cs_stays_in_the_reserve(deploy, clock):
    """Gov refuses a `0:p` it would execute on day 90 (the slash is pooled); a decision with executedAt on day 90 that a stale
    relayer still delivers is dropped by Bonds when applied: the reserve keeps the prover's share (for a reimburse)."""
    w = slashed_world(deploy, clock)
    t0 = clock.now
    nodes = [r.node for r in w.b.relayers]
    prv = w["Gov"].ok(nodes[1], "propose", cm.S("reserve"), cm.S("0:p"), cm.S("prover"))
    for i in range(4):
        w["Gov"].ok(nodes[i], "vote", cm.L(prv), cm.B(True))
    clock.set(t0 + 90 * DAY)
    w["Gov"].fails(w.b.submitter, "execute", cm.L(prv), prefix="state")            # Gov: pooled
    w["Gov"].fails(nodes[2], "propose", cm.S("reserve"), cm.S("0:r"), cm.S("return"), prefix="state")
    ans = decision_answer(w, "Bonds", 77, 12, "0:p", "prover", clock.now)
    assert ans.startswith("pending"), ans
    clock.advance(days=7)
    w["Bonds"].fails(w.b.submitter, "payReserve", cm.L(77), cm.I(0), prefix="state")
    assert w["Bonds"].get("getReserve").startswith("100000.000000|10000.000000")


def test_junk_reimburse_proposal_does_not_block_a_passed_one(deploy, clock):
    """Past the pooling date: an unvoted junk reimburse for `pool` sits beside the real one; the real one passes, executes, reaches Bonds
    through the relayers and pays its payee from the reserve."""
    w = slashed_world(deploy, clock)
    clock.advance(days=90)
    nodes = [r.node for r in w.b.relayers]
    w1 = cm.key("m-payee-1")
    real = f"{cm.b58(w1)}:30000.000000"
    junk = f"{cm.b58(cm.key('m-payee-junk'))}:99999.000000"

    def listing(text):
        return "reimburse|0x" + certs.payload_hash(text).hex()

    j = w["Gov"].ok(nodes[2], "propose", cm.S("reserve"), cm.S("pool"), cm.S(listing(junk)))
    pid = w.govern("reserve", "pool", listing(real), attach=real, proposer=0)
    assert pid != j
    log = w.sim.pump()
    assert any(x.startswith(f"Decision {pid} -> Bonds: pending") for x in log), log
    w.advance(days=7)
    res = w["Bonds"].call(w.b.submitter, "payReserve", cm.L(pid), cm.I(0))
    assert res["ok"] and emitted(res) == [(cm.b58(w1), Decimal(30000))], res.get("error")
    w["Bonds"].fails(w.b.submitter, "payReserve", cm.L(j), cm.I(0), prefix="state")        # the junk one never paid
