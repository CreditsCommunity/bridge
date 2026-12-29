"""The rules of an Active relayer on the executor (plan Task 25 ruling: Task 24 could test them at module level only):
rotation, leaving, the signer sets and their `sets` channel, with relayers made Active by the real bootstrap."""
import json

import certs
import contract as cm
from renv import (ACTIVE, APPLIED, DAY, EXITED, EXITING, Env, Relayer)


def normal(deploy, clock, n=3):
    r = Env(deploy, clock)
    fs = [Relayer(f"f{i}") for i in range(n)]
    r.to_normal(fs)
    return r, fs


def rotate(r, a, i, expect=None, nonce=None):
    n = r.relayer(0)["bindNonce"] if nonce is None else nonce
    ws, ss = r.bind_sigs(a, i, n)
    args = (cm.S(a.signer(i)), cm.S(ws), cm.S(ss))
    if expect:
        return r.c.fails(a.node, "rotateSigner", *args, prefix=expect)
    r.c.ok(a.node, "rotateSigner", *args)
    a.cur = i


def set_record(r, nonce, ms, freeze=True):
    return str(nonce), certs.struct_hash("SignerSet", certs.signer_set_values(nonce, [m.member() for m in ms], freeze))


def test_rotate_active_member_records_a_set_with_the_new_key(deploy, clock):
    """A member's rotation records a new set carrying the key (forced even though the membership is the same); the key
    enters the history; the old key and any key seen before are `address`; the Bind of the new key is kept (getBind)."""
    r, fs = normal(deploy, clock)
    a = fs[0]
    assert r.state()["setNonce"] == 0 and r.state()["signerKeys"] == 3
    rotate(r, a, 1)
    st = r.state()
    assert st["setNonce"] == 1 and st["signerKeys"] == 4
    s1 = json.loads(r.c.get("getSignerSet", cm.L(1)))
    assert a.signer(1) in s1["signers"] and a.signer(0) not in s1["signers"] and s1["freezeFounders"] is True
    b1 = r.bind(0, 1)
    assert b1["evmSigner"] == a.signer(1) and b1["nonce"] == 1 and b1["signerSig"].startswith("0x")
    assert r.bind(0, 0)["evmSigner"] == a.signer(0)
    assert r.relayer(0)["keys"] == 2 and r.relayer(0)["evmSigner"] == a.signer(1) and r.relayer(0)["bindNonce"] == 2
    # the `sets` channel carries nonce 1 (set 0 is not emitted)
    ms = [x for x in fs]
    ms[0].cur = 1
    certs.check_channel(r.c, "sets", "source", [set_record(r, 1, ms)], resend=lambda k: None)
    # an old key, a key of another relayer and the wallet are `address`; a refusal changes nothing
    rotate(r, a, 0, expect="address", nonce=2)
    other = fs[1]
    ws, ss = r.bind_sigs(a, 2, 2)
    r.c.fails(a.node, "rotateSigner", cm.S(other.signer(0)), cm.S(ws), cm.S(ss), prefix="address")
    r.c.fails(a.node, "rotateSigner", cm.S(a.evm), cm.S(ws), cm.S(ss), prefix="address")
    r.c.fails(a.node, "rotateSigner", cm.S(a.signer(2)), cm.S(ws), cm.S("0x" + "00" * 65), prefix="signature")
    r.c.fails(a.node, "rotateSigner", cm.S(a.signer(2)), cm.S(ws), cm.S(r.bind_sigs(a, 3, 2)[1]), prefix="signature")
    assert r.state()["setNonce"] == 1


def test_rotate_at_most_16_keys(deploy, clock):
    r, fs = normal(deploy, clock)
    a = fs[0]
    for i in range(1, 16):
        rotate(r, a, i)
    assert r.relayer(0)["keys"] == 16 and r.state()["setNonce"] == 15
    rotate(r, a, 16, expect="limit")
    assert r.bind(0, 15)["evmSigner"] == a.signer(15) and r.bind(0, 16) == {}


def test_rotate_refused_while_applied_or_exiting(deploy, clock):
    r, fs = normal(deploy, clock)
    x = Relayer("x")
    r.apply(x)
    ws, ss = r.bind_sigs(x, 1, 1)
    r.c.fails(x.node, "rotateSigner", cm.S(x.signer(1)), cm.S(ws), cm.S(ss), prefix="state")        # Applied
    r.c.fails(Relayer("nobody").node, "rotateSigner", cm.S(x.signer(1)), cm.S(ws), cm.S(ss), prefix="not relayer")
    r.c.ok(fs[0].node, "leave", cm.S(r.leave_sig(fs[0], 1)))
    ws, ss = r.bind_sigs(fs[0], 1, 2)
    r.c.fails(fs[0].node, "rotateSigner", cm.S(fs[0].signer(1)), cm.S(ws), cm.S(ss), prefix="state")  # Exiting


def test_leave_active_new_set_exit_nonce_and_floor_of_two(deploy, clock):
    """`leave` takes the record's Bind nonce (a Leave signature of the evmWallet), makes the relayer Exiting with exitAt
    and the new set's nonce as exitNonce; the set never falls below 2 members (`state`); 30 days later it is Exited and
    compacted, its last status and its nonce floor kept."""
    r, fs = normal(deploy, clock)
    a, b, c = fs
    r.c.fails(a.node, "leave", cm.S(r.leave_sig(a, 0)), prefix="signature")                         # a spent nonce
    r.c.fails(a.node, "leave", cm.S("0x" + "00" * 65), prefix="signature")
    r.c.fails(a.node, "leave", cm.S(""), prefix="signature")                                          # empty: only after 180 days Inactive
    r.c.ok(a.node, "leave", cm.S(r.leave_sig(a, 1)))
    rec = r.relayer(0)
    assert rec["status"] == "Exiting" and rec["exitAt"] == clock.now and rec["exitNonce"] == 1 and rec["bindNonce"] == 2
    s1 = json.loads(r.c.get("getSignerSet", cm.L(1)))
    assert s1["signers"] == sorted([b.signer(0), c.signer(0)]) and r.state()["active"] == 2
    assert r.status(a)["status"] == EXITING
    # the set would fall below 2 members: refused, nothing changes
    r.c.fails(b.node, "leave", cm.S(r.leave_sig(b, 1)), prefix="state")
    r.c.fails(a.node, "leave", cm.S(r.leave_sig(a, 2)), prefix="state")                               # not Active any more
    assert r.state()["setNonce"] == 1
    # 30 days after exitAt it is Exited (lazily, on the next call), compacted; its floor is kept
    clock.advance(days=30, minutes=-1)
    r.c.ok(b.node, "setSignatureUrl", cm.S("https://b.example"))
    assert r.relayer(0)["status"] == "Exiting"
    clock.advance(minutes=1)
    r.c.ok(b.node, "setSignatureUrl", cm.S("https://b.example/2"))
    assert r.relayer(0) == {} and r.status(a)["status"] == EXITED and r.state()["relayers"] == 2
    assert r.c.get("getApplyNonce", cm.S(a.b58)) == 2
    r.refused(a, "signature", key=1, nonce=0)


def test_new_set_once_per_call_membership_changes(deploy, clock):
    """Two activations in two calls make two sets; the sets channel counts them with hashStruct(SignerSet); freeze
    from nonce 1."""
    r, fs = normal(deploy, clock)
    xs = [Relayer("x"), Relayer("y")]
    rids = [r.apply(x) for x in xs]
    for rid in rids:
        r.relay(r.outcome_cert(fs, rid, r.relayer(rid)["voteStart"], True, None, signers=[0, 1]))
    r.relay(r.day_cert(fs, rids, signers=[0, 1]))
    members = list(fs)
    recs = []
    for n, (x, rid) in enumerate(zip(xs, rids), start=1):
        assert r.c.ok(Relayer("any").node, "activate", cm.L(rid)) == "Active"
        members.append(x)
        recs.append(set_record(r, n, members))
    assert r.state()["setNonce"] == 2
    certs.check_channel(r.c, "sets", "source", recs, resend=lambda k: None)
    h2 = json.loads(r.c.get("getSignerSet", cm.L(2)))["hash"]
    assert "0x" + recs[1][1].hex() == h2
    assert r.c.get("getSignerSet", cm.L(0)) != r.c.get("getSignerSet", cm.L(2))
