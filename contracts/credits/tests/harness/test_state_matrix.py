"""The complete state matrix through the executor (Task 17; spec §5.12, both tables).

Every public state-changing method is called once in each state (Bootstrap, AwaitingVault, Normal,
Paused, Full pause, Blocked, Blocked + migration), each call on the same saved state (restored
after it). A cell the table opens must not fail with a state-matrix error (it may fail on its own
arguments or rules); a closed cell fails with exactly the state-matrix error of its prefix:
`state` (lifecycle), `blocked` (open in Normal, closed while blocked) or `paused`. The table is
written from the spec text (the same cells as unit/GateTest.java, which compares Gate itself)."""
import pytest

import bridge as bm
from bridge import B, D, I, L, S, attest_vault, b58, bootstrap, key, make_relayers, normal, participate

GATE_ERRORS = {
    "state": "state: not open in this state",
    "blocked": "blocked: not open while blocked",
    "paused": ("paused: not open while paused", "paused: not open during a full pause"),
}
EVM = "0x" + "a1" * 20
SIG = "0x" + "11" * 65
HASH = "0x" + "ab" * 32
NEW_VAULT = "0x" + "22" * 20
NEW_CONTRACT = b58(key("new-credits-contract"))
COLS = "BANPFKM"

# method label -> (§5.12 cells over B A N P F K M, caller, method, args); 'y' open, 'n' closed.
# Bootstrap table: "everything else: no". Cells marked * in DEVIATIONS are open in the contract on
# purpose (see unit/GateTest.java and the README "State matrix").
CALLS = [
    ("transfer",            "nnyyyyy", "alice", "transfer", lambda: (S(b58(key("bob"))), D("1"))),
    ("transferFrom",        "nnyyyyy", "alice", "transferFrom", lambda: (S(b58(key("bob"))), S(b58(key("carol"))), D("1"))),
    ("approve",             "nnyyyyy", "alice", "approve", lambda: (S(b58(key("bob"))), D("0"))),
    ("payable bond",        "ynynnnn", "newcomer", "payable", None),
    ("payable ask",         "nnynnnn", "seller", "payable", None),
    ("deliverCs",           "yyyyyyy", "alice", "deliverCs", lambda: (S(b58(key("alice"))),)),
    ("claimCs",             "yyyyyyy", "alice", "claimCs", lambda: ()),
    ("setReturnAddress",    "yyyyyyy", "alice", "setReturnAddress", lambda: (S(b58(key("alice-return"))),)),
    ("withdrawBondDeposit", "yyynnyy", "alice", "withdrawBondDeposit", lambda: ()),
    ("approveMint",         "nnynnyy", "R0", "approveMint",
     lambda: (L(0), S(b58(key("alice"))), D("100"), D("0"), S(HASH), S("v1"))),
    ("burnForEvm",          "nnyynyy", "alice", "burnForEvm", lambda: (D("10"), S(EVM))),
    ("migrate",             "nnnnnny", "alice", "migrate", lambda: (D("10"), S(b58(key("alice-new"))), S(EVM))),
    ("applyRelayer",        "ynynnnn", "newcomer", "applyRelayer",
     lambda: (S(EVM), S("0x" + "a2" * 20), S(b58(key("ret"))), S("https://n.test"), S("api"), S("v1"), S(SIG), S(SIG))),
    ("cancelApplication",   "yyyyyyy", "R0", "cancelApplication", lambda: ()),
    ("setSignatureUrl",     "yyyyyyy", "R0", "setSignatureUrl", lambda: (S("https://r0.relayer.test/s"),)),
    ("setRelayerReturn",    "yyyyyyy", "R0", "setRelayerReturn", lambda: (S(b58(key("ret"))), S(SIG))),
    ("rotateSigner",        "nnyyyyy", "R0", "rotateSigner", lambda: (S("0x" + "a3" * 20), S(SIG), S(SIG))),
    ("attest",              "yyyyyyy", "R0", "attest", lambda: (L(0), S("vault"), S("x"), S("v1"))),
    ("activateBootstrap",   "ynnnnnn", "R0", "activateBootstrap", lambda: ()),
    ("leave",               "nyynnyy", "R0", "leave", lambda: (S(""),)),
    ("withdrawBond",        "nyynnyy", "R0", "withdrawBond", lambda: ()),
    ("proveFalseSignature", "nnyyyyy", "alice", "proveFalseSignature",
     lambda: (L(0), I(0), S(EVM), D("1"), S(""), S(""), S(SIG), S(""))),
    ("submitDigest",        "nnyyyyy", "R0", "submitDigest", lambda: (L(0), S(HASH), S("v1"))),
    ("updateStatus",        "nnyyyyy", "alice", "updateStatus", lambda: (L(0),)),
    ("registerVoter",       "yyyyyyy", "voter", "registerVoter", lambda: ()),
    ("voteApplication",     "nnyyynn", "voter", "voteApplication", lambda: (L(9), B(True))),
    ("activate",            "nnynnnn", "R0", "activate", lambda: (L(9),)),
    ("appeal",              "nnyyyyy", "R0", "appeal", lambda: (S(HASH),)),
    ("placeBid",            "nnynnnn", "alice", "placeBid", lambda: (D("10"), D("0.02"))),
    ("buy",                 "nnynnnn", "alice", "buy", lambda: (D("10"), D("0"))),
    ("cancelAsk",           "nnyyyyy", "alice", "cancelAsk", lambda: (L(1),)),
    ("cancelBid",           "nnyyyyy", "alice", "cancelBid", lambda: (L(1),)),
    ("claimOrder",          "nnyyyyy", "alice", "claimOrder", lambda: (L(1),)),
    ("pause",               "nnyyyyy", "R2", "pause", lambda: (S("paused"),)),
    ("approveUnpause",      "nnyyyyy", "R0", "approveUnpause", lambda: (L(1), B(False))),
    ("buybackTick",         "nnynnnn", "alice", "buybackTick", lambda: ()),
    ("closeEpoch",          "nnyyyyy", "alice", "closeEpoch", lambda: ()),
    ("propose",             "nnyyyyy", "R0", "propose", lambda: (S("param"), S("swapFee"), S("0.002"))),
    ("vote",                "nnyyyyy", "R0", "vote", lambda: (L(0), B(True))),
    ("execute",             "nnyyyyy", "alice", "execute", lambda: (L(0),)),
    ("releaseExcessBond",   "nnynnyy", "alice", "releaseExcessBond", lambda: (L(0),)),
]
# open in the contract although the spec text closes them before Normal (no balance, order or
# Bootstrap bond exists there; N7 for withdrawBond): reviewed deviations, README "State matrix"
DEVIATIONS = {("transfer", "B"), ("transfer", "A"), ("transferFrom", "B"), ("transferFrom", "A"),
              ("approve", "B"), ("approve", "A"), ("cancelAsk", "B"), ("cancelAsk", "A"),
              ("cancelBid", "B"), ("cancelBid", "A"), ("claimOrder", "B"), ("claimOrder", "A"),
              ("withdrawBond", "B")}
PAYABLE = {"payable bond": ("10000", "bond"), "payable ask": ("100", "ask|0.02")}


def expected(label, cells, col):
    """None (open) or the prefix of the refusal, from the table alone."""
    if cells[COLS.index(col)] == "y" or (label, col) in DEVIATIONS:
        return None
    normal_open = cells[COLS.index("N")] == "y"
    if col in "BAN":
        return "state"
    if col in "PF":
        return "paused" if normal_open else "state"
    return "blocked" if normal_open else "state"


def decide(b, rels, kind, k="", v=""):
    pid = b.ok(rels[0].node, "propose", S(kind), S(k), S(v))
    for rel in rels[:len(rels) // 2 + 1]:
        b.ok(rel.node, "vote", L(pid), B(True))
    return pid


def build(b, clock, col):
    """The contract in column col; returns the relayers by name."""
    rels = make_relayers(3)
    if col == "B":
        bootstrap(b, clock, rels, activate=False)
    elif col == "A":
        bootstrap(b, clock, rels)
    else:
        rels = normal(b, clock, 3)
        attest_vault(b, rels, user_usdc="600", next_deposit=2)
        if col in "PF":
            b.ok(rels[0].node, "pause", S("paused"))
            if col == "F":
                b.ok(rels[1].node, "pause", S("paused"))
                assert b.getj("getState")["pause"]["full"] is True
        if col in "KM":
            b.ok(key("anyone"), "execute", L(decide(b, rels, "block")))
        if col == "M":
            clock.advance(hours=1)
            attest_vault(b, rels, user_usdc="600", next_deposit=2, wo=1, blocked=2)
            mid = decide(b, rels, "migration", NEW_CONTRACT, NEW_VAULT)
            clock.set(b.getj("getProposal", L(mid))["windowStart"])
            participate(b, clock, rels)
            b.ok(key("anyone"), "execute", L(mid))
            clock.advance(days=7)                   # migrate effective: only the matrix decides now
            participate(b, clock, rels)
    return {r.name: r.node for r in rels}


@pytest.mark.parametrize("col", list(COLS))
def test_state_matrix(bridge, clock, col):
    names = build(bridge, clock, col)
    state = bridge.getj("getState")
    assert state["blocked"] is (col in "KM")
    assert state["pause"]["on"] is (col in "PF")
    saved = bridge.contract.state
    bad = []
    for label, cells, who, method, args in CALLS:
        caller = names.get(who) or key(who)
        if method == "payable":
            amount, text = PAYABLE[label]
            r = bridge.pay(caller, amount, text)
        else:
            r = bridge.call(caller, method, *args())
        message = bm.error_message(r["error"]) if not r["ok"] else ""
        want = expected(label, cells, col)
        gate = [m for p in GATE_ERRORS.values() for m in ((p,) if isinstance(p, str) else p) if message.startswith(m)]
        if want is None and gate:
            bad.append(f"{label} in {col}: open by §5.12, refused '{message}'")
        if want is not None:
            ok = GATE_ERRORS[want]
            if not message.startswith(ok if isinstance(ok, str) else ok):
                bad.append(f"{label} in {col}: closed by §5.12 ({want}), got {'ok' if r['ok'] else repr(message)}")
        bridge.contract.state = saved                   # every call on the same state
    assert not bad, "\n".join(bad)
