"""Mint's decisions (plan Task 21; spec §5.5b, §5.9.3, §11): `param` for Mint's keys (bridgeFee, minDeposit,
conversionRate, conversionMin, conversionMax, swapFee), re-checked against the hard caps (`cap`), a raise applied 7 days
after arrival, a lowering or a no-op at once; `minDeposit` at two thirds, at once; `conflict` and `block` at once; every
other kind `state`; the `decisions.mint` target end counts each proposal once."""
import certs
import contract as cm
import menv

ALICE = menv.TO


def params(m):
    return m.c.get("getParams")


def touch(m, clock):
    """Any call runs the lazy step: a report of deposit 0 (minted first) with nobody new."""
    assert m.report(0, ALICE, 5_000_000, signers=[0, 1]) == "ok 0 0"


def test_hard_caps_refused_cap(deploy, clock):
    """§11 in the target: `cap` over the hard caps, `mismatch` for a value that is not a decimal of at most 6 decimals,
    `state` for a key Mint does not hold (Token's) and for the kinds of other contracts. Nothing changes."""
    m = menv.setup(deploy, clock)
    before = params(m)
    cases = (("bridgeFee", "1.000001", "cap"), ("bridgeFee", "5", "cap"),            # minDeposit 5 must stay above it
             ("minDeposit", "1.999999", "cap"), ("minDeposit", "1000.000001", "cap"),
             ("minDeposit", "0.04", "cap"),                                             # below bridgeFee 0.05
             ("conversionRate", "0.100001", "cap"), ("conversionMax", "100.000001", "cap"),
             ("conversionMax", "0.5", "cap"), ("conversionMin", "20.000001", "cap"),
             ("swapFee", "0.010001", "cap"),
             ("bridgeFee", "abc", "mismatch"), ("bridgeFee", "0.0000001", "mismatch"),
             ("minWithdrawal", "1", "state"), ("nothing", "1", "state"))
    for pid, (key, value, prefix) in enumerate(cases):
        m.refused_decision(m.decision(pid + 1, menv.K_PARAM, key, value), prefix)
    for pid, kind in enumerate((2, 3, 4, 6, 8, 10, 12, 13, 14), start=50):
        m.refused_decision(m.decision(pid, kind, "1", "0x" + "00" * 32), "state")
    m.refused_decision(m.decision(70, menv.K_MIN_DEPOSIT, "", "1000.000001"), "cap")
    assert params(m) == before
    assert m.decide(80, menv.K_PARAM, "swapFee", "0.01").startswith("pending ")
    assert m.decide(81, menv.K_PARAM, "bridgeFee", "1", seq=1).startswith("pending ")  # 1 < minDeposit 5
    assert m.decide(82, menv.K_PARAM, "conversionMax", "100", seq=1).startswith("pending ")


def test_raising_param_waits_7_days(deploy, clock):
    """A raise is pending 7 days from its arrival and applied by the first call after; a lowering and a no-op apply at
    once; a newer decision of the same key replaces a pending one and restarts its 7 days; getCertDone says pending."""
    m = menv.setup(deploy, clock)
    t0 = clock.now
    assert m.mint(0, ALICE, 5_000_000, signers=[0, 1]) == "applied"
    assert m.decide(1, menv.K_PARAM, "bridgeFee", "0.1") == f"pending {t0 + menv.WEEK}"
    assert m.c.get("getCertDone", cm.S("Decision"), cm.S("1")) == f"pending {t0 + menv.WEEK}"
    clock.advance(days=3)
    assert m.decide(2, menv.K_PARAM, "bridgeFee", "0.2", seq=2) == f"pending {clock.now + menv.WEEK}"
    clock.set(t0 + menv.WEEK)
    touch(m, clock)
    assert params(m).startswith("0.050000|")                                            # replaced: not due yet
    clock.set(t0 + 3 * menv.DAY + menv.WEEK - 1)
    touch(m, clock)
    assert params(m).startswith("0.050000|")
    clock.advance(ms=1)
    touch(m, clock)
    assert params(m).startswith("0.200000|")
    assert m.decide(3, menv.K_PARAM, "bridgeFee", "0.04", seq=3) == "applied"                    # a lowering: at once
    assert m.decide(4, menv.K_PARAM, "swapFee", "0.001") == "applied"                     # a no-op
    assert m.decide(5, menv.K_PARAM, "conversionRate", "0.01") == "applied"
    assert m.decide(6, menv.K_PARAM, "conversionMin", "0.5") == "applied"
    assert m.decide(7, menv.K_PARAM, "conversionMax", "10") == "applied"
    assert params(m) == "0.040000|5.000000|0.010000|0.500000|10.000000|0.001000|0.005000"
    assert m.c.get("getCertDone", cm.S("Decision"), cm.S("3")) == "applied"


def test_min_deposit_two_thirds_at_once(deploy, clock):
    """minDeposit needs two thirds (3 of 3 here is ceil(2*3/3) = 2; with 5 members 4) and applies at once, raised or
    lowered, as the kind 7 and as the `param` key; the new value governs the next mint."""
    m = menv.setup(deploy, clock, n=5)
    assert m.mint(0, ALICE, 5_000_000, signers=[0, 1, 2]) == "applied"
    m.refused_decision(m.decision(1, menv.K_MIN_DEPOSIT, "", "10", signers=[0, 1, 2]), "signature")   # 3 of 5: not 4
    assert m.decide(1, menv.K_MIN_DEPOSIT, "", "10", signers=[0, 1, 2, 3]) == "applied"
    assert params(m).split("|")[1] == "10.000000"
    assert m.decide(2, menv.K_PARAM, "minDeposit", "6", seq=2, signers=[0, 1, 2, 3]) == "applied"
    assert params(m).split("|")[1] == "6.000000"
    m.refused_decision(m.decision(3, menv.K_PARAM, "bridgeFee", "0.1", signers=[0, 1]), "signature")  # 2 of 5


def test_conflict_ends_mismatch_at_once(deploy, clock):
    """`conflict` (majority) names the deposit id and one of the two hashes of the open mismatch (`state` when there is
    none or another id, `mismatch` for another hash); it clears the mismatch at once and `mint` works again."""
    m = menv.setup(deploy, clock)
    assert m.view(next_deposit=10, clock=clock) == "applied"
    assert m.mint(0, ALICE, 5_000_000) == "applied"
    m.refused_decision(m.decision(1, menv.K_CONFLICT, "0", "0x" + "00" * 32), "state")        # none open
    assert m.other(0, ALICE, 5_000_000, [0, 1]) == "mismatch"
    a, b = m.c.get("getMismatch").split("|")[1:3]
    m.refused_decision(m.decision(2, menv.K_CONFLICT, "1", a), "state")
    m.refused_decision(m.decision(3, menv.K_CONFLICT, "0", "0x" + "00" * 32), "mismatch")
    assert m.c.get("getMismatch") != ""
    assert m.decide(4, menv.K_CONFLICT, "0", b) == "applied"
    assert m.c.get("getMismatch") == "" and m.c.get("getState").split("|")[5] == "0"
    assert m.mint(1, ALICE, 5_000_000) == "applied"


def test_block_target_answers_risk_class(deploy, clock):
    """`block` applies at once whatever is pending, a second block keeps blockedAt; while blocked and with a withdrawOnly
    view the block limit is the view's blockedDepositId; a view first, then the block, sets it too."""
    m = menv.setup(deploy, clock)
    assert m.decide(1, menv.K_PARAM, "bridgeFee", "0.5").startswith("pending ")
    assert m.decide(2, menv.K_BLOCK, executed_at=clock.now - 5) == "applied"
    assert m.c.get("getState").split("|")[1:3] == ["1", str(clock.now - 5)]
    assert m.decide(3, menv.K_BLOCK, seq=2, executed_at=clock.now) == "applied"
    assert m.c.get("getState").split("|")[1:3] == ["1", str(clock.now - 5)]
    n = menv.setup(deploy, clock)
    assert n.view(withdraw_only=True, blocked_id=4, next_deposit=9, clock=clock) == "applied"
    assert n.c.get("getState").split("|")[4] == "-1"
    assert n.decide(1, menv.K_BLOCK, executed_at=clock.now) == "applied"
    assert n.c.get("getState").split("|")[4] == "4"
    assert n.mint(3, ALICE, 5_000_000) == "applied"
    n.refused(n.cert(4, ALICE, 5_000_000), "blocked")


def test_decisions_channel_seqwin(deploy, clock):
    """Each proposalId counts once on the `decisions.mint` target end; a proposalId again answers `done` without a
    second count; the window never refuses an id by age (counting only)."""
    m = menv.setup(deploy, clock)
    c0 = m.c.channels()["decisions.mint:target"]
    assert c0[0] == 0
    cert = m.decision(1, menv.K_PARAM, "swapFee", "0.0005")
    assert m.c.relay(m.relayer, cert) == "applied"
    n1, acc1 = m.c.channels()["decisions.mint:target"]
    assert n1 == 1
    rec = [("1", certs.struct_hash("Decision", [menv.REG, 1, menv.K_PARAM, 1, certs.payload_hash("swapFee"),
                                                          certs.payload_hash("0.0005"), clock.now]))]
    assert acc1 == "0x" + certs.acc("decisions.mint", rec)[1].hex()
    m.refused_decision(cert, "done")
    assert m.c.channels()["decisions.mint:target"] == (1, acc1)
    assert m.decide(2, menv.K_PARAM, "swapFee", "0.0004", seq=2) == "applied"
    assert m.c.channels()["decisions.mint:target"][0] == 2
    assert m.decide(0, menv.K_PARAM, "swapFee", "0.0003", seq=3) == "applied"          # an id below the others
    assert m.c.channels()["decisions.mint:target"][0] == 3
