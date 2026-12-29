"""Bonds slashing (plan Task 13; spec 9.8 §5.6.4, §5.6.3 item 2, §5.4 FalseClaim and Slashed, M7, N5, P1, review
M-1, N-3, H-1): FalseClaim at a majority with its 2,048-bit done-set, slashUnbound, the slash records and the
`falseClaims` (target) and `slashes` (source) channel ends."""
from decimal import Decimal

import certs
import contract as cm
from benv import Env, Relayer, emitted, RS_CANCELLED, RS_ACTIVE

CS = 100_000_000_000                                   # bondCs in 10^-6 units
PROVER = cm.key("b-prover")
SLASH = "slashId nodeWallet signer slashedAt prover reserveCs reserveLeft proverShare proverPaid falseId appealAt " \
        "evidenceHash upheld".split()


def linked(deploy, clock, n=3, signers=None):
    b = Env(deploy, clock)
    f = b.founders(n)
    b.genesis(f, signers=signers)
    return b, f


def fc(b, signer, fid=0, prover=PROVER, signers=None):
    """A FalseClaim for key signer, falseId fid, by prover, signed by the copy (indexes signers)."""
    return b.signer.cert("FalseClaim", [fid, signer, 3, b"\x11" * 32, prover, b.clock.now], signers=signers)


def slash_rec(b, sid):
    t = b.c.get("getSlash", cm.L(sid))
    return dict(zip(SLASH, t.split("|"))) if t else {}


def accounts(b):
    return b.c.get("getAccounts")


def done(b, fid):
    return b.c.get("getCertDone", cm.S("FalseClaim"), cm.S(str(fid)))


def bounds(b):
    return b.c.get("getBounds").split("|")


def fc_record(b, cert):
    v = certs.parse_fields("FalseClaim", cert.fields)
    return str(v[0]), certs.struct_hash("FalseClaim", [b.signer.bridge] + v)


def slashed_record(b, sid):
    s = slash_rec(b, sid)
    v = [int(s["slashId"]), certs.b58decode(s["nodeWallet"]), s["signer"], int(s["slashedAt"]),
         certs.b58decode(s["prover"]), int(Decimal(s["reserveCs"]) * 10 ** 6)]
    return s["slashId"], certs.struct_hash("Slashed", [b.signer.bridge] + v)


def relock_applicant(b, label, nkeys=20):
    a = b.bonded(Relayer(label, nkeys))
    b.c.ok(a.node, "lockBond")
    return a


# ---- FalseClaim ------------------------------------------------------------------------------------------

def test_false_claim_majority_n14(deploy, clock):
    """Majority of 14 is 8 (T is 7: the N = 14 gap of §3.3 item 25): 7 signatures `signature`, 8 slash."""
    b, f = linked(deploy, clock, 14)
    cert = fc(b, f[0].signer(), 0)
    assert b.refused(b.signer.resign(cert, list(range(7))), "signature") == "signature: below the threshold"
    assert done(b, 0) == "none"
    assert b.c.relay(b.relayer, b.signer.resign(cert, list(range(8)))) == "applied"
    assert b.bond(f[0])["slashId"] == "0"


def test_slash_at_once_bond_to_reserve_10_percent_earmarked(deploy, clock):
    b, f = linked(deploy, clock)
    assert accounts(b) == "300000.000000|0.000000|0.000000"
    assert b.c.relay(b.relayer, fc(b, f[0].signer(), 9)) == "applied"
    bond = b.bond(f[0])
    assert (bond["bondCs"], bond["slashId"]) == ("0.000000", "0")
    assert accounts(b) == "200000.000000|0.000000|100000.000000"
    s = slash_rec(b, 0)
    assert s == {"slashId": "0", "nodeWallet": f[0].b58, "signer": f[0].signer(), "slashedAt": str(clock.now),
                 "prover": cm.b58(PROVER), "reserveCs": "100000.000000", "reserveLeft": "100000.000000",
                 "proverShare": "10000.000000", "proverPaid": "0", "falseId": "9", "appealAt": "0",
                 "evidenceHash": "", "upheld": "0"}
    assert b.c.get("getReserve") == "100000.000000|10000.000000|"
    assert bounds(b)[4] == "1/256"
    b.c.fails(f[0].node, "withdrawBond", prefix="state")           # a slashed bond never leaves by withdrawBond


def test_self_proof_still_slashes_no_share(deploy, clock):
    """The prover is the node wallet or its csReturn: the slash applies, the whole bond stays in the reserve."""
    b, f = linked(deploy, clock, 4)
    assert b.c.relay(b.relayer, fc(b, f[0].signer(), 0, prover=f[0].node)) == "applied"
    assert b.c.relay(b.relayer, fc(b, f[1].signer(), 1, prover=f[1].ret)) == "applied"
    for sid in (0, 1):
        s = slash_rec(b, sid)
        assert (s["reserveCs"], s["proverShare"]) == ("100000.000000", "0.000000")
    assert b.c.get("getReserve") == "200000.000000|0.000000|"


def test_false_claim_unbound_or_inert_refused_state(deploy, clock):
    """Review M-1: a key Bonds never bound, or an inert bond, `state`, not recorded (no bit, not counted); after the
    key's Bind, or the owner's lockBond, the same certificate slashes."""
    b, f = linked(deploy, clock)
    unbound = fc(b, f[0].signer(3), 4)
    assert b.refused(unbound, "state") == "state: unbound"
    a = b.bonded(Relayer("a0"))                                    # inert: bound, never locked
    inert = fc(b, a.signer(), 5)
    assert b.refused(inert, "state") == "state: inert"
    assert done(b, 4) == done(b, 5) == "none"
    assert b.c.channels()["falseClaims:target"][0] == 0
    assert accounts(b) == "400000.000000|0.000000|0.000000"
    assert b.update(f[0], 3, 3, who=b.relayer) == "applied"         # any relayer relays the missing Bind
    assert b.c.relay(b.relayer, unbound) == "applied"
    assert b.bond(f[0])["slashId"] == "0"
    b.c.ok(a.node, "lockBond")
    assert b.c.relay(b.relayer, inert) == "applied"
    assert b.bond(a)["slashId"] == "1"
    assert done(b, 4) == done(b, 5) == "applied"


def released_member(b, f, k):
    """f[k] leaves the copy (a SignerSet and its Leave), 30 days and an hour pass, its BondClear applies and it withdraws:
    a listed bond, so its keys stay in the table (M1)."""
    b.exit(f, [f[k]])
    clock = b.clock
    clock.advance(days=30, hours=1)
    assert b.clear(f[k]) == "applied"
    res = b.c.call(f[k].node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(f[k].ret), Decimal(100000))]


def test_released_bond_received(deploy, clock):
    b, f = linked(deploy, clock, 5)
    released_member(b, f, 4)
    cert = fc(b, f[4].signer(), 3)
    assert b.c.relay(b.relayer, cert) == "received"                # counted: Custody's record stays as evidence
    assert accounts(b) == "400000.000000|0.000000|0.000000"
    assert done(b, 3) == "received"                                # counted only (Task 13 minor 2)
    assert b.c.channels()["falseClaims:target"][0] == 1
    assert b.refused(cert, "done") == "done: falseId"


def test_withdrawn_never_listed_locked_bond_key_is_unbound(deploy, clock):
    """Final review I-1: the keys of a locked bond that was never listed and never slashed are freed at its withdrawal,
    so a FalseClaim for one is refused `state: unbound` and recorded nowhere (no real FalseClaim can name it: Custody
    never held a key that was in no applied copy)."""
    b, f = linked(deploy, clock)
    a = relock_applicant(b, "a0")
    b.status(a, 1, RS_CANCELLED)
    clock.advance(days=7)
    res = b.c.call(a.node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(a.ret), Decimal(100000))]
    cert = fc(b, a.signer(), 3)
    assert b.refused(cert, "state") == "state: unbound"
    assert done(b, 3) == "none"
    assert b.c.channels()["falseClaims:target"][0] == 0


def test_second_false_claim_same_wallet_received(deploy, clock):
    b, f = linked(deploy, clock, 4)
    b.update(f[0], 1, 1)
    assert b.c.relay(b.relayer, fc(b, f[0].signer(0), 0)) == "applied"
    for fid, key in ((1, 0), (2, 1)):                               # the same key, or another key of the wallet
        assert b.c.relay(b.relayer, fc(b, f[0].signer(key), fid)) == "received"
    assert accounts(b) == "300000.000000|0.000000|100000.000000"
    assert bounds(b)[4] == "1/256" and slash_rec(b, 1) == {}


def test_slash_keeps_false_id(deploy, clock):
    """Review H-1: the watchdog's reverse check reads the falseId of each slash (-1 for slashUnbound)."""
    b, f = linked(deploy, clock)
    b.c.relay(b.relayer, fc(b, f[1].signer(), 1234))
    s = slash_rec(b, 0)
    assert (s["falseId"], s["nodeWallet"], s["signer"]) == ("1234", f[1].b58, f[1].signer())


def test_false_claim_once_done_set_any_order(deploy, clock):
    """Spec 9.8, review N-3: ids 0 and 2,047 apply in any order; a repeat `done`; 2,048 `cap`."""
    b, f = linked(deploy, clock, 5)
    assert b.c.relay(b.relayer, fc(b, f[0].signer(), 2047)) == "applied"
    assert b.c.relay(b.relayer, fc(b, f[1].signer(), 0)) == "applied"
    assert b.refused(fc(b, f[2].signer(), 2047), "done") == "done: falseId"
    assert b.refused(fc(b, f[2].signer(), 0), "done") == "done: falseId"
    assert b.refused(fc(b, f[2].signer(), 2048), "cap") == "cap: falseId"
    assert [done(b, i) for i in (0, 1, 2047, 2048)] == ["applied", "none", "applied", "none"]
    assert b.bond(f[2])["slashId"] == "-1"


def test_refused_false_id_blocks_nothing(deploy, clock):
    """Review N-3 and the Task 13 carry: a former member re-bonds and leaves the new bond inert; its old key's
    FalseClaim throws `state` and sets no bit; 300 padding FalseClaims with keys of released bonds answer
    `received`; a later real FalseClaim still slashes. Once the new life is locked, the old key's FalseClaim answers
    `received`: a key of an earlier life never reaches a later, locked life."""
    b, f = linked(deploy, clock, 5, signers=[0, 1, 2])             # f[3] and f[4] did not sign: their set-0 bonds stay inert
    b.signer_set(1, [r.member() for r in f[:3]], [r.keys[0] for r in f[:3]])
    res = b.c.call(f[3].node, "withdrawBond")                       # inert: at any time; listed, so keys stay
    assert res["ok"]
    assert b.c.get("getKey", cm.S(f[3].signer(0))).startswith(f[3].b58 + "|")
    b.bonded(f[3], 1, 1)                                            # life 1, inert
    old = fc(b, f[3].signer(0), 5)
    assert b.refused(old, "state") == "state: inert"
    assert done(b, 5) == "none"
    assert b.c.call(f[4].node, "withdrawBond")["ok"]                 # listed and released: its key stays
    for i in range(300):
        assert b.c.relay(b.relayer, fc(b, f[4].signer(0), 6 + i)) == "received"
    assert b.c.relay(b.relayer, fc(b, f[0].signer(), 2000)) == "applied"
    assert done(b, 5) == "none"
    b.c.ok(f[3].node, "lockBond")
    assert b.c.relay(b.relayer, old) == "received"                 # the old life's key: never the new bond
    assert b.bond(f[3])["bondCs"] == "100000.000000" and b.bond(f[3])["slashId"] == "-1"
    assert b.c.channels()["falseClaims:target"][0] == 302


def test_slash_stops_every_key_at_once_copy_still_applies(deploy, clock):
    """M7: the slashed wallet's keys never count again for any type but SignerSet; a set listing them still
    applies, counting every member."""
    b, f = linked(deploy, clock, 4)
    b.c.relay(b.relayer, fc(b, f[0].signer(), 0))
    # majority of 4 is 3: f0 with two others no longer reaches it, the three others do
    b.refused(b.status_cert(f[1], 1, RS_ACTIVE, signers=[0, 1, 2]), "signature")
    assert b.c.relay(b.relayer, b.status_cert(f[1], 1, RS_ACTIVE, signers=[1, 2, 3])) == "applied"
    # a set listing f0 with a new key applies, f0's signature counting (T = 3 of 4)
    cert = b.signer.signer_set(1, [f[0].member(1)] + [r.member() for r in f[1:]], signers=[0, 1, 2])
    assert b.c.relay(b.relayer, cert) == "applied"
    b.signer = certs.TestSigner([f[0].keys[1]] + [r.keys[0] for r in f[1:]], chain_id=b.signer.chain_id,
                                bridge=b.signer.bridge, vault=b.signer.vault)
    b.refused(b.status_cert(f[2], 2, RS_ACTIVE, signers=[0, 1, 2]), "signature")   # its new key does not count
    assert b.c.relay(b.relayer, b.status_cert(f[2], 2, RS_ACTIVE, signers=[1, 2, 3])) == "applied"
    nxt = b.signer.signer_set(2, [r.member() for r in f[1:]], signers=[0, 1, 2])
    assert b.c.relay(b.relayer, nxt) == "applied"


def test_set_framing_false_claim_slashes_stranger_only_slash_unbound_frames_member_appeal_returns(deploy, clock):
    """A set naming an honest node wallet with a stranger's key: that key is not bound in Bonds, so its FalseClaim
    is refused `state` and slashes nobody; bound to the stranger's own locked bond it slashes the stranger only.
    slashUnbound, though, slashes the framed member 7 days later: its key in the set is not bound to it (Task 13 minor
    1, the accepted cost of §5.6.3 for Task 38: it needs T colluders signing the vault's set, and the appeal returns
    the whole bond unless two thirds uphold)."""
    b, f = linked(deploy, clock)
    x = Relayer("x0")
    framed = certs.Member(x.signer(), f[1].node, f[1].evm)
    b.signer_set(1, [f[0].member(), framed, f[2].member()], [f[0].keys[0], x.keys[0], f[2].keys[0]])
    cert = fc(b, x.signer(), 7)
    assert b.refused(cert, "state") == "state: unbound"
    assert accounts(b) == "300000.000000|0.000000|0.000000"
    b.bonded(x)
    b.c.ok(x.node, "lockBond")
    assert b.c.relay(b.relayer, cert) == "applied"
    assert slash_rec(b, 0)["nodeWallet"] == x.b58
    assert b.bond(f[1])["bondCs"] == "100000.000000" and b.bond(f[1])["slashId"] == "-1"
    clock.advance(days=7)
    assert b.c.ok(b.relayer, "slashUnbound", cm.S(f[1].b58)) == 1
    assert (slash_rec(b, 1)["nodeWallet"], slash_rec(b, 1)["signer"]) == (f[1].b58, x.signer())
    b.c.ok(f[1].node, "appeal", cm.L(1), cm.S("0x" + "ab" * 32))
    clock.advance(days=60)
    res = b.c.call(b.relayer, "returnSlash", cm.L(1))
    assert res["ok"] and emitted(res) == [(cm.b58(f[1].ret), Decimal(100000))]


# ---- slashUnbound ----------------------------------------------------------------------------------------

def unbound_set(b, f, key=1, nonce=1):
    """SignerSet nonce listing f[0] with its key `key`, never bound in Bonds."""
    b.signer_set(nonce, [f[0].member(key)] + [r.member() for r in f[1:]], [f[0].keys[key]] + [r.keys[0] for r in f[1:]])


def test_slash_unbound_after_7_days(deploy, clock):
    b, f = linked(deploy, clock)
    b.c.fails(b.relayer, "slashUnbound", cm.S(f[0].b58), prefix="state")     # its key is bound
    unbound_set(b, f)
    assert b.state()["unboundKeys"] == [f[0].b58]
    b.c.fails(b.relayer, "slashUnbound", cm.S(f[1].b58), prefix="state")
    clock.advance(days=7, ms=-1)
    assert b.c.fails(b.relayer, "slashUnbound", cm.S(f[0].b58), prefix="time") == "time: unbound"
    clock.advance(ms=1)
    assert b.c.ok(b.relayer, "slashUnbound", cm.S(f[0].b58)) == 0
    s = slash_rec(b, 0)
    assert (s["signer"], s["prover"], s["falseId"], s["proverShare"]) == (f[0].signer(1), cm.b58(b.relayer), "-1",
                                                                          "10000.000000")
    assert accounts(b) == "200000.000000|0.000000|100000.000000"
    b.c.fails(b.relayer, "slashUnbound", cm.S(f[0].b58), prefix="state")     # once


def test_locked_withdrawn_lives_do_not_fill_signer_keys(deploy, clock):
    """Final review I-1 (it was P1: a full signerKeys made slashUnbound throw `limit`): 61 locked, never-listed bonds of 16
    keys at a time leave and withdraw, 2,000 keys in all, and the key table is where it was, so slashUnbound still works."""
    b, f = linked(deploy, clock)
    unbound_set(b, f)
    live, made, n = [], 0, 3
    while n < 2048:
        k = min(16, 2048 - n)
        a = b.bonded(Relayer(f"p{made}", k))
        made += 1
        for i in range(1, k):
            b.update(a, i, i)
        b.c.ok(a.node, "lockBond")
        n += k
        live.append(a)
        if len(live) == 61 or n == 2048:
            for a in live:
                b.c.ok(b.relayer, "leaveBond", cm.S(a.b58), cm.L(16), cm.S(a.leave_sig(16)))
            clock.advance(days=30)
            for a in live:
                b.c.ok(a.node, "withdrawBond")
            live = []
    assert bounds(b)[2] == "3/2048"
    clock.advance(days=7)
    assert b.c.ok(b.relayer, "slashUnbound", cm.S(f[0].b58)) == 0
    assert b.bond(f[0])["slashId"] == "0"


def test_slash_unbound_not_when_bound_in_time(deploy, clock):
    b, f = linked(deploy, clock)
    unbound_set(b, f)
    clock.advance(days=6)
    assert b.update(f[0], 1, 1, who=b.relayer) == "applied"         # any relayer relays the Bind
    assert b.state()["unboundKeys"] == []
    clock.advance(days=2)
    assert b.c.fails(b.relayer, "slashUnbound", cm.S(f[0].b58), prefix="state") == "state: bound"


def test_double_rotation_neither_bound_set_chain_moves(deploy, clock):
    """N5: two rotations of f[0] reach Bonds' copy with neither key bound: both sets apply (Bonds never refuses a
    set); the Binds then arrive in reverse order and the member is bound; slashUnbound stays refused."""
    b, f = linked(deploy, clock)
    unbound_set(b, f, 1, 1)
    unbound_set(b, f, 2, 2)
    assert b.state()["nonce"] == 2
    assert b.state()["unboundKeys"] == [f[0].b58]
    assert b.update(f[0], 2, 2, who=b.relayer) == "applied"
    assert b.update(f[0], 1, 1, who=b.relayer) == "applied"
    assert b.state()["unboundKeys"] == []
    clock.advance(days=8)
    b.c.fails(b.relayer, "slashUnbound", cm.S(f[0].b58), prefix="state")
    unbound_set(b, f, 3, 3)                                         # and the chain moves on
    assert b.state()["nonce"] == 3


# ---- getter and channels ---------------------------------------------------------------------------------

def test_slash_getter_matches_slashed_cert(deploy, clock):
    """getSlash's first six fields are the Slashed certificate's, whose struct hash is the `slashes` record."""
    b, f = linked(deploy, clock)
    b.c.relay(b.relayer, fc(b, f[2].signer(), 11))
    certs.check_channel(b.c, "slashes", "source", [slashed_record(b, 0)], resend=lambda keys: None)
    s = slash_rec(b, 0)
    relay_values = [0, certs.b58decode(s["nodeWallet"]), s["signer"], int(s["slashedAt"]), PROVER, CS]
    slashed = b.signer.cert("Slashed", relay_values)                # what relayers carry to Registry and Gov
    assert certs.parse_fields("Slashed", slashed.fields) == relay_values


def test_false_claims_channel_target_acc(deploy, clock):
    """Decision 18 on `falseClaims` (target): every first receipt counts (applied or received), refusals never."""
    b, f = linked(deploy, clock, 6)   # a released member leaves 5; two slashed ones leave 3 of 5, the majority
    released_member(b, f, 5)
    sent = [fc(b, f[0].signer(), 3), fc(b, f[5].signer(), 1), fc(b, f[1].signer(), 700)]
    held = fc(b, f[0].signer(), 2)                                  # withheld at first: received when re-sent
    b.refused(fc(b, f[0].signer(9), 50), "state")
    for c in sent:
        b.c.relay(b.relayer, c)
    by_key = {fc_record(b, c)[0]: c for c in sent + [held]}
    certs.check_channel(b.c, "falseClaims", "target", [fc_record(b, c) for c in sent + [held]],
                        resend=lambda keys: [b.c.relay(b.relayer, by_key[k]) for k in keys])
    assert done(b, 3) == "applied" and done(b, 2) == done(b, 1) == "received" and done(b, 50) == "none"


def test_slashes_channel_source_acc(deploy, clock):
    """Decision 18 on `slashes` (source): one record per slash, FalseClaim or slashUnbound."""
    b, f = linked(deploy, clock, 4)
    b.c.relay(b.relayer, fc(b, f[1].signer(), 0))
    unbound_set(b, f)
    clock.advance(days=7)
    assert b.c.ok(b.relayer, "slashUnbound", cm.S(f[0].b58)) == 1
    certs.check_channel(b.c, "slashes", "source", [slashed_record(b, 0), slashed_record(b, 1)],
                        resend=lambda keys: None)
