"""Bonds' columns of the state matrix (plan Task 14; spec §5.12): Unlinked until the genesis (`payable bond`, `bindBond`,
`bindUpdate`, `withdrawBondDeposit`, `withdrawBond` and `relay` of Genesis open; everything else `state`), then Normal
with every method open. Bonds has no pause (the Paused and Full pause columns are "—": no such method). Blocked:
`payable bond` and `bindBond` closed (`blocked`); `bindUpdate`, `lockBond`, `leaveBond`, `slashUnbound`, `appeal`,
`returnSlash`, applied `FalseClaim` and `BondClear` open; `withdrawBond`, `withdrawBondDeposit`, `releaseExcessBond`
and `payReserve` open under the end-of-life rule."""
from decimal import Decimal

import contract as cm
from benv import Env, Relayer, emitted, linked, DAY, K_BLOCK, K_BOND, K_RESERVE, RS_CANCELLED

EVIDENCE = "0x" + "ab" * 32


def test_unlinked_columns(deploy, clock):
    b = Env(deploy, clock)
    f = b.founders(3)
    x = b.bonded(Relayer("x0"))
    assert b.update(x, 1, 1) == "applied"
    d = Relayer("d0")
    b.pay(d, "10000")
    b.c.ok(d.node, "withdrawBondDeposit")
    assert b.c.call(x.node, "withdrawBond")["ok"]
    for who, m, args in ((f[0].node, "lockBond", ()), (b.relayer, "leaveBond", (cm.S(f[0].b58), cm.L(1),
                                                                                cm.S(f[0].leave_sig(1)))),
                         (b.relayer, "slashUnbound", (cm.S(f[0].b58),)), (f[0].node, "appeal", (cm.L(0), cm.S(EVIDENCE))),
                         (b.relayer, "returnSlash", (cm.L(0),)), (b.relayer, "releaseExcessBond", (cm.S(f[0].b58),)),
                         (b.relayer, "payReserve", (cm.L(1), cm.I(0)))):
        assert b.c.fails(who, m, *args, prefix="state") == "state: closed", m
    s, _ = b.genesis_cert(f)
    b.signer = s
    for cert in (b.view_cert(0), b.clear_cert(f[0], 1, clock.now), b.decision_cert(1, K_BLOCK, "", ""),
                 b.false_claim(f[0].signer(), 0), b.status_cert(f[0], 1, 1)):
        assert b.refused(cert, "state") == "state: no genesis"
    for g, a in (("getState", ()), ("getBounds", ()), ("getAccounts", ()), ("getParams", ()), ("getReserve", ()),
                 ("getVaultView", ()), ("getRelease", (cm.S("final"),)), ("getSlash", (cm.L(0),))):
        b.c.get(g, *a)
    b.genesis(f)
    assert b.state()["state"] == 3


def test_normal_every_method_open_no_pause(deploy, clock):
    b, f = linked(deploy, clock, 5)
    for m in ("pause", "approveUnpause", "unpause", "block"):
        assert not b.c.call(f[0].node, m)["ok"], f"Bonds has no {m}"
    a = b.bonded(Relayer("a0"))
    b.c.ok(a.node, "lockBond")
    b.leave(a)
    assert b.update(a, 1, 2) == "applied"
    assert b.slash(f[0], 0) == "applied"
    b.c.ok(f[0].node, "appeal", cm.L(0), cm.S(EVIDENCE))
    assert b.decide(1, K_BOND, "", "60000.000000") == "applied"
    assert b.decide(2, K_RESERVE, "0", "uphold") == "applied"
    assert b.decide(3, K_RESERVE, f[0].b58, "prover").startswith("pending")
    clock.advance(days=30)
    b.c.ok(b.relayer, "releaseExcessBond", cm.S(f[1].b58))
    b.c.ok(b.relayer, "payReserve", cm.L(3), cm.I(0))
    b.c.ok(a.node, "withdrawBond")


def test_blocked_columns(deploy, clock):
    b, f = linked(deploy, clock, 12)
    a = b.bonded(Relayer("a0"))
    b.c.ok(a.node, "lockBond")
    late = b.bonded(Relayer("a1"))
    d = Relayer("d0")
    b.pay(d, "10000")
    n = Relayer("n0")
    b.pay(n)
    assert b.decide(1, K_BOND, "", "60000.000000") == "applied"
    assert b.slash(f[11], 0) == "applied"
    b.c.ok(f[11].node, "appeal", cm.L(0), cm.S(EVIDENCE))
    assert b.slash(f[10], 1) == "applied"
    assert b.decide(3, K_RESERVE, f[10].b58, "prover").startswith("pending")
    assert b.decide(4, K_BLOCK, "", "") == "applied"
    # closed while blocked
    assert b.c.fails(d.node, "payable", cm.D("10000"), cm.h.v_bytes(b"bond"), prefix="blocked") == "blocked: closed"
    assert b.c.fails(n.node, "bindBond", *b.bind_args(n), prefix="blocked") == "blocked: closed"
    # open while blocked
    assert b.update(a, 1, 1) == "applied"
    b.c.ok(late.node, "lockBond")
    b.leave(a, 2)
    assert b.slash(f[9], 2) == "applied"                           # applied FalseClaim
    b.c.ok(f[9].node, "appeal", cm.L(2), cm.S(EVIDENCE))
    rest = b.exit(f, [f[0]])
    clock.advance(days=31)
    assert b.clear(f[0]) == "applied"                              # BondClear
    b.signer_set(2, [f[1].member(2)] + [r.member() for r in rest[1:]], [f[1].keys[2]] + [r.keys[0] for r in rest[1:]])
    clock.advance(days=7)
    assert b.c.ok(b.relayer, "slashUnbound", cm.S(f[1].b58)) == 3
    clock.advance(days=30)
    res = b.c.call(b.relayer, "returnSlash", cm.L(0))
    assert res["ok"] and emitted(res) == [(cm.b58(f[11].ret), Decimal(100000))]
    res = b.c.call(b.relayer, "payReserve", cm.L(3), cm.I(0))
    assert res["ok"] and Decimal(str(res["ret"])) == Decimal(10000)
    # bond-out paths under the end-of-life rule: open for non-members at the block, held for members
    b.c.ok(d.node, "withdrawBondDeposit")
    b.c.ok(n.node, "withdrawBondDeposit")
    b.status(a, 1, RS_CANCELLED)
    clock.advance(days=7)
    b.c.ok(a.node, "withdrawBond")
    assert b.c.fails(f[0].node, "withdrawBond", prefix="blocked") == "blocked: end of life"
    assert b.c.fails(b.relayer, "releaseExcessBond", cm.S(f[2].b58), prefix="blocked") == "blocked: end of life"
