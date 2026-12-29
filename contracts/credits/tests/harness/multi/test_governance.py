"""Governance across the ten contracts (plan Task 34; spec §5.10, §7.10, §7.11): a decision reaches only its targets (the
`decisions.<target>` ends of Gov and each target's own end stay aligned); a risk-raising parameter takes effect in its target after 7
days, which end to end changes the fee Mint's next mint order charges; a Decision's executedAt must be the clock (a signed
decision older than 14 days answers `done`, one more than an hour ahead answers `time`)."""
import json
from decimal import Decimal

import certs
import contract as cm
from relay.sim import Fact
from relay.world import World

DAY = 86_400_000
ALICE = cm.key("m-alice")
BOB = cm.key("m-bob")


def decided(log, pid):
    return sorted(x.split("-> ")[1].split(":")[0] for x in log if x.startswith(f"Decision {pid} ->"))


def test_decision_reaches_only_its_targets(deploy, clock):
    w = World(deploy, clock)
    w.settle()
    pid = w.govern("admitVersion", "2.0.0", wait=False)
    d = json.loads(w["Gov"].get("getDecision", cm.L(pid)))
    assert d["targets"] == ["Registry", "Attest", "Tally", "Rewards"]
    log = w.settle()
    assert decided(log, pid) == ["Attest", "Registry", "Rewards", "Tally"]
    assert all(x.endswith(": applied") for x in log if x.startswith(f"Decision {pid} ->"))
    assert "2.0.0" in [v["version"] for v in json.loads(w["Registry"].get("getVersions"))]
    for name in ("Token", "Mint", "Bonds"):                                           # not targets: the id is unknown there
        assert w[name].get("getCertDone", cm.S("Decision"), cm.S(str(pid))) == "none"
    for name in ("Registry", "Attest", "Tally", "Rewards"):
        assert w[name].get("getCertDone", cm.S("Decision"), cm.S(str(pid))) == "applied"


def test_risk_raising_param_takes_effect_in_the_target_after_7_days_and_changes_mints_fee(deploy, clock):
    w = World(deploy, clock)
    w.vault.deposit(ALICE, 100)
    w.settle()
    n1 = w.balance(ALICE)
    pid = w.govern("param", "bridgeFeeRate", "0.01")
    d = json.loads(w["Gov"].get("getDecision", cm.L(pid)))
    assert sorted(d["targets"]) == ["Mint", "Token"] and d["key"] == "bridgeFeeRate"
    t_exec = clock.now
    log = w.settle()
    assert [x for x in log if x.startswith(f"Decision {pid} -> Token: pending")] and [x for x in log if x.startswith(f"Decision {pid} -> Mint: pending")]
    w.vault.deposit(BOB, 100)                                       # still 7 days away: the old fee
    w.settle()
    assert w.balance(BOB) == n1
    w.advance(days=7)
    assert clock.now >= t_exec + 7 * DAY
    w.vault.deposit(cm.key("m-carol"), 100)                         # Mint's lazy step applies the fee before this order
    w.settle()
    n2 = w.balance(cm.key("m-carol"))
    assert Decimal("0.48") < n1 - n2 < Decimal("0.5"), (n1, n2)          # the rate went from 0.5 % to 1 %


def test_signed_decision_must_carry_the_clock(deploy, clock):
    w = World(deploy, clock)
    w.settle()

    def answer(pid, executed_at):
        f = Fact("Decision", [pid, 1, 1, certs.payload_hash("bridgeFee"), certs.payload_hash("0.01"), executed_at], "bridgeFee|0.01",
                 ("Token",), 3, (pid,))
        return w.sim.t.relay("Token", w.sim.cert(f, "Token"))

    now = clock.now
    assert "done" in answer(900, now - 14 * DAY)
    assert "done" in answer(901, now - 20 * DAY)
    assert "time" in answer(902, now + 3_600_000 + 1)
    assert "time" in answer(903, now + 10 * DAY)
    assert answer(904, now - 14 * DAY + 1) == "applied"            # a lowering: at once; inside the window
