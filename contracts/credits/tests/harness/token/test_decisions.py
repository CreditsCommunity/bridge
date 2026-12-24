"""Token's decisions (plan Task 18; spec §5.4 "Delays and caps in the target", §5.9.3, §11, §3.3 items 19 and 28, Q9,
L4): `param` for Token's keys (bridgeFee, minWithdrawal at two thirds, swapFee), re-checked against the hard caps
(`cap`), a raise applied 7 days after arrival, a lowering or a no-op at once; `migration` and `block` at once;
`voidShortfall` at two thirds, 7 days after arrival, only for the named debit ids (≤ 64); every other kind `state`."""
from decimal import Decimal

import contract as cm
import tenv

ALICE = cm.key("t-alice")
BOB = cm.key("t-bob")
CAROL = cm.key("t-carol")
EVM = "0x" + "11" * 20
NEW_TOKEN = cm.b58(cm.key("t-new-token"))
NEW_VAULT = "0x" + "9e" * 20


def params(t):
    return t.c.get("getParams")


def touch(t):
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))


def test_hard_caps_refused_cap(deploy, clock):
    """§11 in the target: bridgeFee ≤ 1 and minWithdrawal ≥ bridgeFee + 1, swapFee ≤ 1 % (`cap`); a value that is not a
    decimal of at most 6 decimals `mismatch`; a key Token does not hold `state` (L4). Nothing changes."""
    t = tenv.setup(deploy, clock)
    before = params(t)
    for pid, (key, value, prefix) in enumerate((("bridgeFee", "1.000001", "cap"),
                                                 ("bridgeFee", "4.000001", "cap"),     # minWithdrawal 5 < fee + 1
                                                 ("swapFee", "0.010001", "cap"),
                                                 ("bridgeFeeRate", "0.010001", "cap"),
                                                 ("minWithdrawal", "1.049999", "cap"),
                                                 ("bridgeFee", "abc", "mismatch"),
                                                 ("bridgeFee", "0.0000001", "mismatch"),
                                                 ("minDeposit", "5", "state"),        # Mint's key
                                                 ("conversionRate", "0.02", "state"))):
        t.refused(t.decision(pid + 1, tenv.K_PARAM, key, value), prefix)
    assert params(t) == before
    assert t.decide(20, tenv.K_PARAM, "swapFee", "0.01").startswith("pending ")
    assert t.decide(21, tenv.K_PARAM, "minWithdrawal", "1.05") == "applied"
    assert params(t) == "0.050000|1.050000|0.001000|1000.000000|0.005000"


def test_raising_param_waits_7_days_lowering_at_once(deploy, clock):
    """A raise is pending 7 days from its arrival, applied by the first call after; a lowering and a no-op apply at
    once; a newer decision of the same key replaces a pending one and restarts its 7 days."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    t0 = clock.now
    assert t.decide(1, tenv.K_PARAM, "bridgeFee", "0.1") == f"pending {t0 + tenv.WEEK}"
    assert t.c.get("getCertDone", cm.S("Decision"), cm.S("1")) == f"pending {t0 + tenv.WEEK}"
    clock.advance(days=3)
    assert t.decide(2, tenv.K_PARAM, "bridgeFee", "0.2", seq=2) == f"pending {clock.now + tenv.WEEK}"
    clock.set(t0 + tenv.WEEK)
    touch(t)
    assert params(t).startswith("0.050000|")                              # replaced: not due yet
    clock.set(t0 + 3 * 86_400_000 + tenv.WEEK - 1)
    touch(t)
    assert params(t).startswith("0.050000|")
    clock.advance(ms=1)
    touch(t)
    assert params(t).startswith("0.200000|")
    assert t.decide(3, tenv.K_PARAM, "bridgeFee", "0.01", seq=3) == "applied"   # lowering: at once
    assert t.decide(4, tenv.K_PARAM, "swapFee", "0.001") == "applied"        # no-op: at once
    assert params(t) == "0.010000|5.000000|0.001000|1000.000000|0.005000"
    t.c.ok(ALICE, "burnForEvm", cm.D("5"), cm.S(EVM))
    assert t.accounts()["fund"] == Decimal("0.025")                     # 0.5 % of 5, above the new minimum


def test_min_withdrawal_needs_two_thirds(deploy, clock):
    """minWithdrawal at ceil(2N/3) (5 members: 4), the other keys at a majority (3)."""
    t = tenv.setup(deploy, clock, n=5)
    t.refused(t.decision(1, tenv.K_PARAM, "minWithdrawal", "4", signers=[0, 1, 2]), "signature")
    assert t.decide(1, tenv.K_PARAM, "minWithdrawal", "4", signers=[0, 1, 2, 3]) == "applied"
    t.refused(t.decision(2, tenv.K_PARAM, "bridgeFee", "0.01", signers=[0, 1]), "signature")
    assert t.decide(2, tenv.K_PARAM, "bridgeFee", "0.01", signers=[0, 1, 2]) == "applied"
    assert params(t) == "0.010000|4.000000|0.001000|1000.000000|0.005000"


def test_bridge_fee_and_swap_fee_param_also_targets_mint(deploy, clock):
    """bridgeFee and swapFee are held by Token (burnForEvm, toExchange) and by Mint (the mint order's fee, R2): Gov's
    targets list for these keys names both, and the same certificate is relayed to each (Mint: Task 20). In Token
    they change burnForEvm's fee and toExchange's swap fee."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "1000")
    assert t.decide(1, tenv.K_PARAM, "bridgeFee", "0.02") == "applied"
    assert t.decide(3, tenv.K_PARAM, "bridgeFeeRate", "0") == "applied"          # the minimum alone
    assert t.decide(2, tenv.K_PARAM, "swapFee", "0.005") == "pending " + str(clock.now + tenv.WEEK)
    clock.advance(ms=tenv.WEEK)
    t.c.ok(ALICE, "burnForEvm", cm.D("10"), cm.S(EVM))
    assert t.accounts()["fund"] == Decimal("0.02")
    t.c.ok(ALICE, "toExchange", cm.D("100"), cm.D("0"))
    assert t.accounts()["fund"] == Decimal("0.52")                      # 0.5 % of 100
    assert params(t) == "0.020000|5.000000|0.005000|1000.000000|0.000000"


def test_void_shortfall_two_thirds_7_days_named_ids_only(deploy, clock):
    """voidShortfall at ceil(2N/3), applied 7 days after its arrival (Gov executes it from votingEnd: at least 21 days
    after the proposal, README); it voids only the debit ids it names: another id leaves the range short."""
    t = tenv.setup(deploy, clock, n=5, patch=tenv.SHORT_BUG)
    assert t.order(t.next_id, BOB, 1_000_000, 0, 1_000_000, 0) == "applied"
    t.next_id += 1
    rows = [(0, 0, 0, BOB, 500_000), (1, 0, 0, BOB, 500_000)]
    assert t.debits(rows) == "limit: shortfall 1"
    t.refused(t.decision(1, tenv.K_VOID_SHORTFALL, "", "7", signers=[0, 1, 2]), "signature")
    assert t.decide(1, tenv.K_VOID_SHORTFALL, "", "7", signers=[0, 1, 2, 3]) == f"pending {clock.now + tenv.WEEK}"
    clock.advance(ms=tenv.WEEK)
    assert t.debits(rows) == "limit: shortfall 1"                       # id 7 named: the range is still short
    assert t.c.get("getShortfalls") == "1|0|1|7|0.000000"
    assert t.decide(2, tenv.K_VOID_SHORTFALL, "", "1", seq=2, signers=[0, 1, 2, 3]).startswith("pending ")
    clock.advance(ms=tenv.WEEK - 1)
    assert t.debits(rows) == "limit: shortfall 1"
    clock.advance(ms=1)
    assert t.debits(rows) == "applied"
    assert t.balance(BOB) == Decimal("1.999999") and t.c.get("getShortfalls") == "1|0|1||0.000001"   # partial write-off


def test_void_shortfall_64_and_65_ids(deploy, clock):
    """At most 64 ids (`limit` beyond), all in the refused range 0..63 (fix round 1). 64 ids of 19 digits are 1,279
    characters: Decisions.MAX_VALUE is 1,280 since Task 18 (it was 1,200), so the longest list passes the value bound
    (here outside the refused range: `state`); 65 of them are 1,299 (`mismatch`)."""
    t, rows = tenv.short(deploy, clock)
    big = [str(2 ** 63 - 1 - i) for i in range(65)]
    assert len(",".join(big[:64])) == 1279
    ids = [str(i) for i in range(64)]
    t.refused(t.decision(1, tenv.K_VOID_SHORTFALL, "", ",".join(ids + ["0"])), "limit")
    t.refused(t.decision(1, tenv.K_VOID_SHORTFALL, "", ",".join(big)), "mismatch")   # 1,299 > MAX_VALUE
    t.refused(t.decision(1, tenv.K_VOID_SHORTFALL, "", ",".join(big[:64])), "state")
    assert t.decide(1, tenv.K_VOID_SHORTFALL, "", ",".join(ids)).startswith("pending ")
    clock.advance(ms=tenv.WEEK)
    touch(t)
    assert t.c.get("getShortfalls") == "1|0|1|" + ",".join(ids) + "|0.000000"
    for pid, bad in enumerate(("", "1,", "01", "a,1")):
        t.refused(t.decision(pid + 2, tenv.K_VOID_SHORTFALL, "", bad, seq=pid + 2), "mismatch")
    assert t.debits(rows) == "applied"
    assert t.c.get("getShortfalls") == "1|0|1||0.000001"    # the named ids end with the refused range


def test_forged_decision_still_capped_and_delayed(deploy, clock):
    """§3.3 item 19: a majority that signs a Decision Gov never executed (any proposalId and executedAt) still meets
    the target's hard caps and its 7-day delay: users keep their exit window."""
    t = tenv.setup(deploy, clock)
    t.refused(t.decision(999_999, tenv.K_PARAM, "bridgeFee", "2", executed_at=clock.now), "cap")
    t.refused(t.decision(999_999, tenv.K_PARAM, "swapFee", "0.5", executed_at=clock.now + 3_600_000), "cap")     # at most 1 h ahead (more is `time`)
    assert t.decide(999_999, tenv.K_PARAM, "bridgeFee", "1", executed_at=clock.now) == f"pending {clock.now + tenv.WEEK}"
    t.refused(t.decision(999_998, tenv.K_VOID_SHORTFALL, "", "0"), "state")   # bugs only: no refused range
    assert params(t).startswith("0.050000|")


def test_block_target_answers_risk_class(deploy, clock):
    """block and migration apply at once (risk class now), whatever is pending; a second block keeps blockedAt; a
    migration while not blocked blocks too (§5.5.5), once."""
    t = tenv.setup(deploy, clock)
    assert t.decide(1, tenv.K_PARAM, "bridgeFee", "0.5").startswith("pending ")
    assert t.decide(2, tenv.K_BLOCK, executed_at=clock.now - 5) == "applied"
    assert t.c.get("getState").split("|")[1:3] == ["1", str(clock.now - 5)]
    assert t.decide(3, tenv.K_BLOCK, seq=2, executed_at=clock.now) == "applied"
    assert t.c.get("getState").split("|")[1:3] == ["1", str(clock.now - 5)]
    u = tenv.setup(deploy, clock)
    u.withdraw_only(clock)
    assert u.decide(1, tenv.K_MIGRATION, NEW_TOKEN, NEW_VAULT, executed_at=clock.now - 7) == "applied"
    assert u.c.get("getState").split("|")[1:3] == ["1", str(clock.now - 7)]
    assert u.c.get("getState").split("|")[6] == str(clock.now)
    u.refused(u.decision(2, tenv.K_MIGRATION, NEW_TOKEN, NEW_VAULT, seq=2), "state")


def test_migration_needs_withdraw_only(deploy, clock):
    """Defence in depth (fix round 1): a migration decision is refused `state` at arrival unless the held vault view
    has withdrawOnly; nothing changes. With it, the migration applies."""
    t = tenv.setup(deploy, clock)
    before = (t.c.get("getState"), t.c.channels()["decisions.token:target"])
    t.refused(t.decision(1, tenv.K_MIGRATION, NEW_TOKEN, NEW_VAULT), "state")
    assert (t.c.get("getState"), t.c.channels()["decisions.token:target"]) == before
    cert = t.signer.cert("VaultView", [clock.now // 3_600_000, 0, 0, tenv.CAP, tenv.DAILY, 0, False, 0])
    assert t.c.relay(t.relayer, cert) == "applied"
    t.refused(t.decision(1, tenv.K_MIGRATION, NEW_TOKEN, NEW_VAULT), "state")
    clock.advance(hours=1)
    t.withdraw_only(clock)
    assert t.decide(1, tenv.K_MIGRATION, NEW_TOKEN, NEW_VAULT) == "applied"
    assert t.c.get("getState").split("|")[1] == "1"


def test_conflict_kind_refused_state(deploy, clock):
    """conflict targets Mint, bond and reserve Bonds, admitVersion Registry: `state` (L4), nothing recorded."""
    t = tenv.setup(deploy, clock)
    for pid, kind in enumerate((tenv.K_CONFLICT, 8, 12, 2, 14)):
        t.refused(t.decision(pid + 1, kind, "1", "0x" + "00" * 32), "state")
    assert t.c.channels()["decisions.token:target"][0] == 0
