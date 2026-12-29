"""Token's columns of the state matrix (plan Task 19; spec §5.12): Unlinked (before the genesis), Normal, Paused
(single level), Full pause and Blocked, for every method of the table: transfer, transferFrom, approve, an applied
MintOrder, burnForEvm (small and large), migrate, toExchange, an applied ExchangeDebits, pause and approveUnpause."""
from decimal import Decimal

import certs
import contract as cm
import tenv

ALICE = cm.key("t-alice")
BOB = cm.key("t-bob")
CAROL = cm.key("t-carol")
EVM = "0x" + "11" * 20
NEW_TOKEN = cm.key("t-new-token")
NEW_VAULT = "0x" + "9e" * 20
ME = cm.b58(cm.key("t-new-me"))


def node(t, i):
    return t.members[i].node


def ready(deploy, clock):
    """Token with ALICE at 5,000, an allowance to BOB, and credit 0 open (a debit to apply later)."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "5000")
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("100"))
    assert t.c.ok(ALICE, "toExchange", cm.D("10"), cm.D("0")) == 0
    return t


def cells(t, clock, order_id):
    """The outcome of each method now: True accepted, or the refusal prefix. Mutating, so each runs once."""
    out = {}

    def call(who, method, *args):
        r = t.c.call(who, method, *args)
        out[method + str(len(out))] = True if r["ok"] else cm.error_message(r["error"]).split(":")[0]
        return r

    call(ALICE, "transfer", cm.S(cm.b58(CAROL)), cm.D("5"))
    call(BOB, "transferFrom", cm.S(cm.b58(ALICE)), cm.S(cm.b58(CAROL)), cm.D("5"))
    call(ALICE, "approve", cm.S(cm.b58(CAROL)), cm.D("7"))
    cert = t.order_cert(order_id, BOB, 3_000_000)
    r = t.c.call(t.relayer, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs))
    out["mintOrder"] = True if r["ok"] else cm.error_message(r["error"]).split(":")[0]
    call(ALICE, "burnForEvm", cm.D("100"), cm.S(EVM))
    call(ALICE, "burnForEvm", cm.D("2000"), cm.S(EVM))
    call(ALICE, "migrate", cm.D("10"), cm.S(ME), cm.S(EVM))
    call(ALICE, "toExchange", cm.D("10"), cm.D("0"))
    r = t.c.call(t.relayer, "relay", *(lambda c: (cm.S(c.type), cm.S(c.fields), cm.S(c.payload), cm.S(c.sigs)))(
        t.debits_cert([(0, 0, 1, CAROL, 1_000_000)])))
    out["debits"] = True if r["ok"] and r["ret"] == "applied" else cm.error_message(r["error"]).split(":")[0] \
        if not r["ok"] else r["ret"]
    return out


def column(**kw):
    base = {"transfer0": True, "transferFrom1": True, "approve2": True, "mintOrder": True, "burnForEvm4": True,
            "burnForEvm5": True, "migrate6": "state", "toExchange7": True, "debits": True}
    base.update(kw)
    return base


def test_unlinked(deploy, clock):
    keys, ms, h = tenv.set0()
    c = deploy("CsUsdcToken", tenv.consts_for(h))
    for method, args in (("transfer", (cm.S(cm.b58(BOB)), cm.D("1"))), ("approve", (cm.S(cm.b58(BOB)), cm.D("1"))),
                         ("burnForEvm", (cm.D("10"), cm.S(EVM))), ("toExchange", (cm.D("10"), cm.D("0"))),
                         ("migrate", (cm.D("10"), cm.S(ME), cm.S(EVM))), ("pause", (cm.S("x"),)),
                         ("approveUnpause", (cm.L(1), cm.B(False)))):
        c.fails(ALICE, method, *args, prefix="state")
    signer = certs.TestSigner(keys, chain_id=137, bridge=tenv.REG, vault=tenv.VAULT)
    cert = signer.cert("MintOrder", [0, BOB, 1_000_000, 0, 0, 0])
    c.fails(ALICE, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs), prefix="state")
    c.ok(ALICE, "register")                                                       # open in every state
    assert c.get("getPause") == "0|0|-1|-1|-1|-1"
    c.get("getFlag", cm.S(cm.b58(BOB)), cm.I(16))
    assert c.relay(cm.key("t-relayer"), tenv.genesis_cert(signer, ms, h)) == "applied"


def test_normal(deploy, clock):
    t = ready(deploy, clock)
    assert cells(t, clock, 5) == column()
    assert t.c.ok(node(t, 0), "pause", cm.S("x")) == "paused"                     # pause and approveUnpause: open


def test_paused(deploy, clock):
    t = ready(deploy, clock)
    t.c.ok(node(t, 0), "pause", cm.S("x"))
    got = cells(t, clock, 5)
    assert got == column(mintOrder="paused", burnForEvm5="paused", migrate6="paused", toExchange7="paused"), got
    t.c.ok(CAROL, "register")
    assert t.c.ok(node(t, 1), "approveUnpause", cm.L(1), cm.B(False)) == "pending 1"


def test_full_pause(deploy, clock):
    t = ready(deploy, clock)
    t.c.ok(node(t, 0), "pause", cm.S("x"))
    assert t.c.ok(node(t, 1), "pause", cm.S("y")) == "full"
    got = cells(t, clock, 5)
    assert got == column(mintOrder="paused", burnForEvm4="paused", burnForEvm5="paused", migrate6="paused", toExchange7="paused",
                         debits="paused"), got
    t.c.ok(CAROL, "register")
    assert t.c.ok(node(t, 2), "approveUnpause", cm.L(1), cm.B(False)) == "pending 1"


def test_blocked(deploy, clock):
    t = ready(deploy, clock)
    t.withdraw_only(clock)
    assert t.decide(1, tenv.K_MIGRATION, cm.b58(NEW_TOKEN), NEW_VAULT, executed_at=clock.now) == "applied"
    got = cells(t, clock, 5)                                                         # migrate waits 7 days
    assert got == column(migrate6="time", toExchange7="blocked"), got
    t.c.ok(CAROL, "register")
    assert t.balance(BOB) == Decimal("3")                                            # credited in full, no fee, no conversion
    clock.advance(ms=tenv.WEEK)
    t.c.ok(ALICE, "migrate", cm.D("10"), cm.S(ME), cm.S(EVM))
    assert t.c.ok(node(t, 0), "pause", cm.S("x")) == "paused"
    t.c.fails(ALICE, "migrate", cm.D("10"), cm.S(ME), cm.S(EVM), prefix="paused")
