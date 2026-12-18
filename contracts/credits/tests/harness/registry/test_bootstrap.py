"""Registry's Bootstrap by certificate, AwaitingVault and the genesis (plan Task 25; spec §5.14 steps 3-6 and 9)."""
import json

import certs
import contract as cm
from renv import (ACTIVE, APPLIED, DAY, EXITING, Env, Relayer, VERSION, tenv)


def new(deploy, clock, n, applied=True):
    r = Env(deploy, clock)
    rs = [Relayer(f"b{i}") for i in range(n)]
    if applied:
        for x in rs:
            r.apply(x)
    return r, rs


def boot(r, day=None):
    return {x["id"]: x["D"] + x["T"] + x["F"] + x["B"] for x in json.loads(r.c.get("getBootstrap", cm.L(r.day() if day is None else day)))}


def test_value_counts_with_3_applicants_2_signers_more_than_half_of_others(deploy, clock):
    """A value counts when at least 3 applicants exist, 2 signers carry it and more than half of the other applicants do
    (SPEC-AMEND Task 7), for both outcomes; the rows of the subject itself never count."""
    r, rs = new(deploy, clock, 3)
    a, b, c = rs
    r.relay(r.cond_cert(b, {0: "1111"}))
    assert boot(r)[0] == "uuuu"                                            # one signer is not enough
    r.relay(r.cond_cert(a, {0: "1111", 1: "1111"}))                        # a about itself: ignored
    assert boot(r)[0] == "uuuu"
    r.relay(r.cond_cert(c, {0: "1011"}))
    assert boot(r)[0] == "1u11"                                            # T: b says 1, c says 0, neither has 2 signers
    # five applicants: 2 yes of 4 others is not more than half; 3 are
    r5, rs5 = new(deploy, clock, 5)
    for who in rs5[1:3]:
        r5.relay(r5.cond_cert(who, {0: "1111"}))
    assert boot(r5)[0] == "uuuu"
    r5.relay(r5.cond_cert(rs5[3], {0: "1111"}))
    assert boot(r5)[0] == "1111"
    # false counts the same way
    r3, rs3 = new(deploy, clock, 3)
    for who in rs3[1:]:
        r3.relay(r3.cond_cert(who, {0: "0u10"}))
    assert boot(r3)[0] == "0u10"


def test_today_or_yesterday_only(deploy, clock):
    r, rs = new(deploy, clock, 3)
    today = r.day()
    for day in (today - 2, today + 1):
        r.relay_refused(r.cond_cert(rs[1], {0: "1111"}, day=day), "time")
    r.relay(r.cond_cert(rs[1], {0: "1111"}, day=today - 1))
    r.relay(r.cond_cert(rs[2], {0: "1111"}, day=today - 1))
    assert boot(r, today - 1)[0] == "1111" and boot(r)[0] == "uuuu"
    assert r.c.get("getCertDone", cm.S("BootstrapConditions"), cm.S(str(today - 1))) == "applied"
    assert r.c.get("getCertDone", cm.S("BootstrapConditions"), cm.S(str(today))) == "none"
    # yesterday's values qualify today
    r2, ts = new(deploy, clock, 3)
    for who in ts:
        r2.relay(r2.cond_cert(who, {0: "1111", 1: "1111", 2: "1111"}, day=today - 1))
    r2.c.ok(ts[0].node, "activateBootstrap")
    # a day that is two days old no longer does
    r3, us = new(deploy, clock, 3)
    for who in us:
        r3.relay(r3.cond_cert(who, {0: "1111", 1: "1111", 2: "1111"}, day=today - 1))
    clock.advance(days=2)
    r3.c.fails(us[0].node, "activateBootstrap", prefix="state")


def test_signers_must_be_applied_applicants(deploy, clock):
    """Only Applied applicants of now count: a stranger's signature is ignored (`signature`, nothing recorded), a record
    that is no longer Applied does not count; fewer than 2 applicants is `state`."""
    r, rs = new(deploy, clock, 1, applied=False)
    r.apply(rs[0])
    stranger = Relayer("stranger")
    r.relay_refused(r.cond_cert(rs[0], {0: "1111"}), "state")             # one applicant: no members to count
    r.apply(Relayer("b1"))
    r.relay_refused(r.cond_cert(stranger, {0: "1111"}), "signature")
    assert r.c.get("getCertDone", cm.S("BootstrapConditions"), cm.S(str(r.day()))) == "none"
    # a signed row is recorded once per signer and day: the first stays, another is `done`, the same one is idempotent
    x = Relayer("b1")
    cert = r.cond_cert(rs[0], {1: "1111"})
    assert r.relay(cert) == "applied" and r.relay(cert) == "applied"
    r.relay_refused(r.cond_cert(rs[0], {1: "0000"}), "done")
    assert r.c.get("getCertDone", cm.S("BootstrapConditions"), cm.S(str(r.day()))) == "applied"
    # a payload that is not canonical
    for bad in ("1:111", "1:1111,0:1111", "x:1111", ""):
        c = r.signer_of([rs[0]]).cert("BootstrapConditions", [r.day(), None], bad)
        r.relay_refused(c, "mismatch")
    del x


def test_activate_bootstrap_3_with_dtfb_true(deploy, clock):
    """Three qualified applicants become Active founders (their current key is their set-0 key), set 0 is recorded
    (sorted by signer, freezeFounders false), the versions they declared are admitted, AwaitingVault; the fourth stays
    Applied. Only an applicant calls it."""
    r, rs = new(deploy, clock, 4)
    stranger = Relayer("stranger")
    r.c.fails(stranger.node, "activateBootstrap", prefix="not relayer")
    r.c.fails(rs[0].node, "activateBootstrap", prefix="state")             # nobody attested yet
    r.conditions(rs[:3], ids=[0, 1, 2])                                    # nobody says anything about 3
    assert boot(r)[3] == "uuuu" and boot(r)[0] == "1111"
    founders = rs[:3]
    r.c.ok(rs[3].node, "activateBootstrap")                                # any applicant may call
    st = r.state()
    assert st["state"] == 2 and st["active"] == 3 and st["setNonce"] == 0 and st["signerKeys"] == 3
    assert [r.relayer(i)["status"] for i in range(4)] == ["Active", "Active", "Active", "Applied"]
    s0 = json.loads(r.c.get("getSignerSet", cm.L(0)))
    assert s0["signers"] == sorted(x.signer(0) for x in founders) and s0["freezeFounders"] is False
    assert s0["nodeWallets"] == [x.b58 for x in sorted(founders, key=lambda y: y.signer(0))]
    assert r.c.get("getSignerSet", cm.L(-1)) == r.c.get("getSignerSet", cm.L(0))
    assert json.loads(r.c.get("getVersions")) == [{"version": VERSION, "retiresAt": -1}]
    assert r.status(founders[0])["status"] == ACTIVE and r.status(rs[3])["status"] == APPLIED
    assert r.channel("sets:source") == (0, bytes(32))                      # set 0 is not emitted on `sets` (nonce 1 on)
    # closed in AwaitingVault: apply, rotate, activateBootstrap again
    r.c.fails(rs[3].node, "activateBootstrap", prefix="state")
    other = Relayer("late")
    r.c.fails(other.node, "applyRelayer", *r.apply_args(other), prefix="state")
    # the bootstrap counted: `getBootstrap` was cleared
    assert r.c.get("getCertDone", cm.S("BootstrapConditions"), cm.S(str(r.day()))) == "none"


def test_activation_counts_conditions_by_rule_from_tallies(deploy, clock):
    """Activation is decided from the tallies of now: with 4 applicants a subject needs 2 signers and more than half of
    the 3 others; a false value (T false) from two signers keeps that applicant out; two applicants are not enough."""
    r, rs = new(deploy, clock, 4)
    for who in rs:
        r.relay(r.cond_cert(who, {0: "1111", 1: "1111", 2: "1111", 3: "1011"}))
    assert boot(r) == {0: "1111", 1: "1111", 2: "1111", 3: "1011"}
    r.c.ok(rs[0].node, "activateBootstrap")
    assert [r.relayer(i)["status"] for i in range(4)] == ["Active", "Active", "Active", "Applied"]
    r2, ts = new(deploy, clock, 4)
    for who in ts[:2]:
        r2.relay(r2.cond_cert(who, {0: "1111", 1: "1111", 2: "1111", 3: "1111"}))
    r2.c.fails(ts[0].node, "activateBootstrap", prefix="state")            # 2 signers: subject 0 has 1 other signer
    assert boot(r2) == {0: "uuuu", 1: "uuuu", 2: "1111", 3: "1111"}
    r2.relay(r2.cond_cert(ts[2], {0: "1111", 1: "1111", 3: "1111"}))
    r2.c.ok(ts[0].node, "activateBootstrap")


def test_versions_limit_deterministic(deploy, clock):
    """The admitted versions are the founders' declared ones, distinct and sorted; from then on only an admitted one
    applies (`version`)."""
    r = Env(deploy, clock)
    rs = [Relayer(f"v{i}") for i in range(4)]
    versions = ["2.0.0", "1.0.0", "2.0.0", "1.5.0"]
    for x, v in zip(rs, versions):
        r.apply(x, version=v)
    r.conditions(rs)
    r.c.ok(rs[0].node, "activateBootstrap")
    assert [v["version"] for v in json.loads(r.c.get("getVersions"))] == ["1.0.0", "1.5.0", "2.0.0"]
    r.relay(r.genesis_cert(rs, versions="1.0.0,1.5.0,2.0.0"))
    other = Relayer("later")
    r.c.fails(other.node, "applyRelayer", *r.apply_args(other, version="3.0.0"), prefix="version")
    assert r.apply(other, version="1.5.0") == 4


def test_awaiting_vault_leave_rerecords_or_back_to_bootstrap(deploy, clock):
    """N7: a founder leaves in AwaitingVault (Leave signature, nonce): set 0 is recorded again with the rest, and below 3
    founders the state returns to Bootstrap with no set and the others Applied again."""
    r, rs = new(deploy, clock, 4)
    r.conditions(rs)
    r.c.ok(rs[0].node, "activateBootstrap")
    h0 = json.loads(r.c.get("getSignerSet", cm.L(0)))["hash"]
    r.c.fails(rs[0].node, "leave", cm.S(r.leave_sig(rs[0], 0)), prefix="signature")        # nonce 1 is the record's
    r.c.ok(rs[0].node, "leave", cm.S(r.leave_sig(rs[0], 1)))
    assert r.relayer(0)["status"] == "Exiting" and r.relayer(0)["exitAt"] == clock.now and r.state()["state"] == 2
    s0 = json.loads(r.c.get("getSignerSet", cm.L(0)))
    assert len(s0["signers"]) == 3 and s0["hash"] != h0 and r.state()["setNonce"] == 0
    assert r.status(rs[0])["status"] == EXITING
    r.c.fails(rs[0].node, "leave", cm.S(r.leave_sig(rs[0], 2)), prefix="state")            # no longer Active
    r.c.ok(rs[1].node, "leave", cm.S(r.leave_sig(rs[1], 1)))
    st = r.state()
    assert st["state"] == 1 and st["setNonce"] == -1 and st["active"] == 0
    assert [r.relayer(i)["status"] for i in range(4)] == ["Exiting", "Exiting", "Applied", "Applied"]
    assert r.c.get("getSignerSet", cm.L(0)) == "" and r.c.get("getVersions") == "[]"
    # a new set 0 from the applicants left: they attest again and activate
    r.conditions(rs[2:], ids=[2, 3])
    r.c.fails(rs[2].node, "activateBootstrap", prefix="state")                              # 2 applicants: not enough


def test_genesis_set0_equal_normal_applicants_vote_start_now(deploy, clock):
    """The Genesis must carry Registry's recorded set 0 (hash and members) and its versions, signed by more than half of
    set 0; then Normal, the vault is stored, and the applicants left Applied get voteStart = now (published)."""
    r, rs = new(deploy, clock, 4)
    r.conditions(rs[:3], ids=[0, 1, 2])
    r.c.ok(rs[0].node, "activateBootstrap")
    f = rs[:3]
    r.relay_refused(r.genesis_cert(f, set_hash="0x" + "11" * 32), "mismatch")
    r.relay_refused(r.genesis_cert(f, signers=[0]), "signature")
    r.relay_refused(r.genesis_cert(f, versions="1.0.0,2.0.0"), "mismatch")                  # versions are not Registry's
    r.relay_refused(r.genesis_cert(rs[:2]), "mismatch")                                     # another set 0
    r.relay_refused(r.signer_of(f).cert("BootstrapConditions", [r.day(), None], "0:1111"), "state")
    assert r.c.get("getGenesis") == "" and r.state()["state"] == 2
    seq = r.state()["statusSeq"]
    assert r.relay(r.genesis_cert(f)) == "applied"
    st = r.state()
    assert st["state"] == 3 and st["setNonce"] == 0 and r.c.get("getGenesis").startswith("0x")
    late = r.relayer(3)
    assert late["voteStart"] == clock.now and late["voteEnd"] == clock.now + 14 * DAY
    assert r.status(rs[3])["voteStart"] == clock.now and r.status(rs[3])["seq"] == seq + 1
    assert r.relayer(0)["voteStart"] == 0                                                   # founders have no vote
    assert r.c.get("getCertDone", cm.S("Genesis"), cm.S("0")) == "applied"


def test_genesis_nine_addresses(deploy, clock):
    """Once linked, a csReturn equal to any of the nine genesis addresses (or Registry's own) is `address`."""
    r, rs = new(deploy, clock, 3)
    r.conditions(rs)
    r.c.ok(rs[0].node, "activateBootstrap")
    r.relay(r.genesis_cert(rs))
    nine = [tenv.addr(n) for n in tenv.NAMES] + [r.reg]
    late = Relayer("late")
    for ret in nine:
        r.refused(late, "address", ret=ret)
    nonce = r.relayer(0)["bindNonce"]
    for ret in nine:
        r.c.fails(rs[0].node, "setRelayerReturn", *r.return_args(rs[0], ret, nonce), prefix="address")
    assert r.apply(late) == 3


def test_genesis_once(deploy, clock):
    """Task 7 carry: a second Genesis, even a valid one, is `done` and changes nothing; before AwaitingVault it is `state`."""
    r, rs = new(deploy, clock, 3)
    r.conditions(rs)
    cert = None
    r.relay_refused(r.signer_of(rs, vault=tenv.VAULT).cert("Genesis", tenv.genesis_values("0x" + "00" * 32),
                                                          certs.members_text([x.member() for x in rs]) + "|" + VERSION),
                    "state")
    r.c.ok(rs[0].node, "activateBootstrap")
    cert = r.genesis_cert(rs)
    r.relay(cert)
    before = r.c.contract.state
    r.relay_refused(cert, "done")
    r.relay_refused(r.genesis_cert(rs, cap=1), "done")
    assert r.c.contract.state == before
