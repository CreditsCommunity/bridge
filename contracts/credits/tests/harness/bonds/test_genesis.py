"""Bonds' wave-1 genesis (plan Task 12; spec 9.8 §5.14 step 6, §5.6.3 item 3; reviews C-1 and N-1): every set-0 bond
bound with its set-0 key; only the bonds of the set-0 members whose key signed are locked; every other bond stays
inert; once."""
from decimal import Decimal

import contract as cm
from benv import Env, Relayer, emitted, RS_ACTIVE


def test_genesis_requires_every_set0_bond_with_set0_key(deploy, clock):
    b = Env(deploy, clock)
    f = b.founders(2)
    third = Relayer("f2")
    s, cert = b.genesis_cert(f + [third])
    b.refused(cert, "bond")                                      # the third has no bond
    b.pay(third)
    b.bind(third, key=1)                                         # bound, but with another key than its set-0 key
    b.refused(cert, "bond")
    assert b.c.get("getGenesis") == ""
    b.update(third, 0, 1)                                        # its set-0 key bound by a later Bind
    assert b.c.get("getKey", cm.S(third.signer(0))).split("|")[0] == third.b58
    assert b.c.relay(b.relayer, cert) == "applied"
    assert b.state()["state"] == 3


def test_genesis_locks_only_set0(deploy, clock):
    b = Env(deploy, clock)
    f = b.founders(3)
    applicant = b.bonded(Relayer("a0"))
    b.genesis(f)
    assert [b.bond(r)["locked"] for r in f] == ["1", "1", "1"]
    assert b.bond(applicant)["locked"] == "0"
    assert b.state()["unbonded"] == []


def test_genesis_locks_only_signers_bonds(deploy, clock):
    """Spec 9.8, review N-1: 2 of 3 founders sign; the third's bond stays inert and is listed unbonded; after its
    lockBond() it is locked and listed no more. On another deploy the third withdraws its inert bond at once."""
    for withdraw in (False, True):
        b = Env(deploy, clock)
        f = b.founders(3)
        b.genesis(f, signers=[0, 1])
        assert all(b.bond(r)["locked"] == "1" for r in f[:2])
        assert b.bond(f[2])["locked"] == "0"
        assert b.state()["unbonded"] == [f[2].b58]
        if withdraw:
            r = b.c.call(f[2].node, "withdrawBond")
            assert r["ok"] and emitted(r) == [(cm.b58(f[2].ret), Decimal(100000))]
            assert b.bond(f[2]) == {}
        else:
            b.c.ok(f[2].node, "lockBond")
            assert b.bond(f[2])["locked"] == "1"
            assert b.state()["unbonded"] == []


def test_stranger_genesis_naming_founder_does_not_lock_founder_bond(deploy, clock):
    """Review N-1: a stranger's set 0 is its two keys plus a founder's real set-0 key and wallets, signed by the
    stranger's two keys: Bonds applies it and locks only the stranger's two bonds; the founder's bond is inert, a
    FalseClaim for the founder's key throws `state`, the founder withdraws at once."""
    b = Env(deploy, clock)
    founder = b.bonded(Relayer("f0"))
    s = [b.bonded(Relayer(f"s{i}")) for i in range(2)]
    ms = [r.member() for r in s] + [founder.member()]
    accts = [r.keys[0] for r in s] + [founder.keys[0]]
    b.genesis(ms, signers=[0, 1], accounts=accts)
    assert [b.bond(r)["locked"] for r in s] == ["1", "1"]
    assert b.bond(founder)["locked"] == "0"
    msg = b.refused(b.false_claim(founder.signer(0)), "state")
    assert msg == "state: inert"
    r = b.c.call(founder.node, "withdrawBond")
    assert r["ok"] and emitted(r) == [(cm.b58(founder.ret), Decimal(100000))]


def test_lock_bond_after_genesis(deploy, clock):
    b = Env(deploy, clock)
    f = b.founders(3)
    a = b.bonded(Relayer("a0"))
    b.c.fails(a.node, "lockBond", prefix="state")                # nothing is locked before the genesis
    b.genesis(f)
    b.c.ok(a.node, "lockBond")
    assert b.bond(a)["locked"] == "1"
    b.c.fails(a.node, "lockBond", prefix="state")                # once
    b.c.fails(cm.key("nobody"), "lockBond", prefix="state")      # no bond


def test_stranger_genesis_needs_own_bonds(deploy, clock):
    b = Env(deploy, clock)
    b.founders(3)
    strangers = [Relayer(f"s{i}") for i in range(2)]
    _, cert = b.genesis_cert(strangers)
    b.refused(cert, "bond")
    assert b.c.get("getGenesis") == ""


def test_hijacked_genesis_reaches_only_its_own_bonds(deploy, clock):
    """Review C-1: a stranger's genesis, then its FalseClaim for a founder's key and a SignerSet adding honest node
    wallets: refused or without effect; the founders withdraw."""
    b = Env(deploy, clock)
    f = b.founders(3)
    s = [b.bonded(Relayer(f"s{i}")) for i in range(2)]
    b.genesis(s)
    for r in f:
        b.refused(b.false_claim(r.signer(0)), "state")
    ms = [r.member() for r in s + f]
    res, _ = b.signer_set(1, ms, [r.keys[0] for r in s + f])
    assert res == "applied"
    assert [b.bond(r)["locked"] for r in f] == ["0", "0", "0"]
    assert sorted(b.state()["unbonded"]) == sorted(r.b58 for r in f)
    assert b.status(f[0], 1, RS_ACTIVE) == "applied"             # a status of an inert bond: statusSeq only
    assert b.bond(f[0])["status"] == "-1" and b.bond(f[0])["statusSeq"] == "1"
    for r in f:
        res = b.c.call(r.node, "withdrawBond")
        assert res["ok"] and emitted(res) == [(cm.b58(r.ret), Decimal(100000))]


def test_genesis_once(deploy, clock):
    """Task 7 carry: a second genesis answers `done` and locks nothing (the Bonds hook is not called)."""
    b = Env(deploy, clock)
    f = b.founders(3)
    a = b.bonded(Relayer("a0"))
    b.genesis(f)
    _, again = b.genesis_cert(f[:2] + [a])
    b.refused(again, "done")
    assert b.bond(a)["locked"] == "0"
    assert b.c.get("getCertDone", cm.S("Genesis"), cm.S("0")) == "applied"
