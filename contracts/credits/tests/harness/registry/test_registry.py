"""Registry's records, the Bind of every key, the status counter and the channels on the executor (plan Task 24; spec §5.8).

Before the bootstrap (Task 25) nobody is Active, so the rules of an Active relayer (rotation, leaving, the sets, the 64
records) are tested at module level (tests/unit/registry) and again through the bootstrap in Task 25."""
import certs
import contract as cm
import eip712
from renv import (APPLIED, CANCELLED, CHAIN, DAY, HOUR, REJECTED, Env, Relayer, API, URL, VERSION)


def new(deploy, clock, n=1):
    r = Env(deploy, clock)
    return r, [Relayer(f"a{i}") for i in range(n)]


def test_apply_no_bond_check_both_signatures(deploy, clock):
    """No bond is checked (the bond is Attest's B, read from Bonds); both Bind signatures are mandatory."""
    r, (a,) = new(deploy, clock)
    assert r.c.get("getApplyNonce", cm.S(a.b58)) == 0
    for bad in ({"wallet_sig": "0x" + "00" * 65}, {"signer_sig": "0x" + "00" * 65}, {"signer_sig": ""},
                {"wallet_sig": ""}):
        r.refused(a, "signature", **bad)
    # a signature of another key, and one over another nonce, another csReturn or another signer
    other = Relayer("other")
    ws, ss = r.bind_sigs(a, 0, 0)
    r.refused(a, "signature", wallet_sig=r.bind_sigs(other, 0, 0)[0])
    r.refused(a, "signature", signer_sig=r.bind_sigs(other, 0, 0)[1])
    r.refused(a, "signature", nonce=0, wallet_sig=r.bind_sigs(a, 0, 1)[0])
    r.refused(a, "signature", wallet_sig=r.bind_sigs(a, 0, 0, ret=cm.key("elsewhere"))[0])
    r.refused(a, "signature", signer_sig=r.bind_sigs(a, 1, 0)[1])
    assert r.state()["relayers"] == 0
    assert r.apply(a) == 0
    rec = r.relayer(0)
    assert rec["status"] == "Applied" and rec["nodeWallet"] == a.b58 and rec["evmWallet"] == a.evm
    assert rec["evmSigner"] == a.signer(0) and rec["csReturn"] == cm.b58(a.ret) and rec["signatureUrl"] == URL
    assert rec["nodeApi"] == API and rec["version"] == VERSION and rec["bindNonce"] == 1 and rec["keys"] == 1
    assert rec["inactiveSince"] == 0 and rec["voteStart"] == 0 and rec["voteEnd"] == 0       # Bootstrap: no vote window
    assert r.c.get("getApplyNonce", cm.S(a.b58)) == 1
    b = r.bind(0, 0)
    assert b == {"nodeWallet": a.b58, "evmWallet": a.evm, "evmSigner": a.signer(0), "csReturn": cm.b58(a.ret),
                 "nonce": 0, "walletSig": ws, "signerSig": ss, "update": None}
    assert r.bind(0, 1) == {} and r.bind(5, 0) == {}
    assert [x["id"] for x in r.relayers()] == [0]


def test_apply_rules(deploy, clock):
    r, (a, b) = new(deploy, clock, 2)
    r.refused(a, "version", version="")
    r.refused(a, "version", version="x" * 81)
    r.refused(a, "version", version="a b")
    r.refused(a, "address", url="http://relayer.example")
    r.refused(a, "address", url="https://")
    r.refused(a, "address", url="https://" + "x" * 193)
    r.refused(a, "address", url="https://a b")
    r.refused(a, "address", api="")
    r.refused(a, "address", api="x" * 129)
    r.refused(a, "address", wallet=a.evm.upper().replace("0X", "0x"))
    r.refused(a, "address", signer=a.evm)                                   # evmSigner must differ from evmWallet
    r.apply(a, version="v" * 80, url="https://" + "x" * 192, api="x" * 128)
    # the same node wallet, wallet or key again
    r.c.fails(a.node, "applyRelayer", *r.apply_args(a, key=1, nonce=1), prefix="state")
    other = Relayer("a1")
    r.refused(other, "address", wallet=a.evm)                               # an evmWallet bound to another relayer
    r.refused(other, "address", signer=a.signer(0))                         # a key registered before (M1)
    r.refused(other, "address", signer=a.evm)                               # a relayer's evmWallet as a key
    r.refused(other, "address", wallet=a.signer(0))                         # a registered key as evmWallet
    # at most 8 applications at a time
    more = [Relayer(f"m{i}") for i in range(7)]
    for m in more:
        r.apply(m)
    assert r.state()["relayers"] == 8
    r.refused(b, "limit")
    # a caller with no record
    for method, args in (("cancelApplication", ()), ("setSignatureUrl", (cm.S(URL),)),
                         ("setRelayerReturn", (cm.S(cm.b58(b.ret)), cm.S("0x" + "11" * 65)))):
        r.c.fails(b.node, method, *args, prefix="not relayer")


def test_apply_csreturn_bridge_address_refused(deploy, clock):
    """csReturn is a canonical Credits address that is not zero and not Registry's own (the nine addresses once the
    genesis is applied: Task 25 and tests/unit/registry)."""
    r, (a,) = new(deploy, clock)
    for bad in (r.reg, bytes(32)):
        r.refused(a, "address", ret=bad)
    ws, _ = r.bind_sigs(a, 0, 0)
    r.c.fails(a.node, "applyRelayer", cm.S(a.evm), cm.S(a.signer(0)), cm.S("not-an-address"), cm.S(URL), cm.S(API),
              cm.S(VERSION), cm.S(ws), cm.S(ws), prefix="address")
    r.apply(a)
    nonce = 1
    for bad in (r.reg, bytes(32)):
        args = r.return_args(a, bad, nonce)
        r.c.fails(a.node, "setRelayerReturn", *args, prefix="address")
    assert r.relayer(0)["csReturn"] == cm.b58(a.ret)


def test_bind_of_every_key_kept(deploy, clock):
    """getBind keeps the Bind of the key with both signatures; a csReturn change (walletSig alone, the next nonce) is kept
    beside it as `update`; both signatures of the Bind and the walletSig of the update still verify; a wrong nonce,
    csReturn or key is refused (SPEC-AMEND T38: nothing is dropped from the Bind)."""
    r, (a,) = new(deploy, clock)
    r.apply(a)
    first = r.bind(0, 0)
    assert first.pop("update") is None
    new_ret = cm.key("a-new-return")
    r.c.fails(a.node, "setRelayerReturn", *r.return_args(a, new_ret, 0), prefix="signature")   # a spent nonce
    r.c.fails(a.node, "setRelayerReturn", cm.S(cm.b58(cm.key("else"))), r.return_args(a, new_ret, 1)[1],
              prefix="signature")
    r.c.fails(a.node, "setRelayerReturn", *r.return_args(a, new_ret, 1, key=1), prefix="signature")   # another key
    r.c.ok(a.node, "setRelayerReturn", *r.return_args(a, new_ret, 1))
    b = r.bind(0, 0)
    upd = b.pop("update")
    assert b == first, "the Bind that bound the key is unchanged"
    assert upd["csReturn"] == cm.b58(new_ret) and upd["nonce"] == 1 and upd["walletSig"] != first["walletSig"]
    check_bind(r, a, b, upd)
    assert r.relayer(0)["csReturn"] == cm.b58(new_ret) and r.relayer(0)["bindNonce"] == 2
    assert r.c.get("getApplyNonce", cm.S(a.b58)) == 2
    # the next change signs nonce 2 and replaces the update
    r.c.ok(a.node, "setRelayerReturn", *r.return_args(a, a.ret, 2))
    b = r.bind(0, 0)
    upd = b.pop("update")
    assert upd["nonce"] == 2 and upd["csReturn"] == cm.b58(a.ret) and b == first
    check_bind(r, a, b, upd)


def check_bind(r, a, b, upd):
    """The Bind recovers to the wallet and the signer; the update's walletSig recovers to the wallet."""
    d = eip712.bind_digest(a.node, a.evm, b["evmSigner"], certs.b58decode(b["csReturn"]), CHAIN, r.reg, b["nonce"])
    assert certs.TestSigner.recover(d, b["walletSig"]) == a.evm
    assert certs.TestSigner.recover(d, b["signerSig"]) == b["evmSigner"]
    d = eip712.bind_digest(a.node, a.evm, b["evmSigner"], certs.b58decode(upd["csReturn"]), CHAIN, r.reg, upd["nonce"])
    assert certs.TestSigner.recover(d, upd["walletSig"]) == a.evm


def test_status_counter_global_on_every_change(deploy, clock):
    """One RelayerStatus per changed record per call, with the next value of one global counter; a cancelled record is
    compacted, its last status stays readable and its nonce floor is the next application's nonce."""
    r, (a, b, c) = new(deploy, clock, 3)
    assert r.status(a) == {}
    for i, x in enumerate((a, b, c)):
        r.apply(x)
        s = r.status(x)
        assert (s["seq"], s["relayerId"], s["status"], s["nodeWallet"]) == (i + 1, i, APPLIED, x.b58)
        assert s["csReturn"] == cm.b58(x.ret) and s["voteStart"] == 0 and s["voteEnd"] == 0
    r.c.ok(b.node, "setRelayerReturn", *r.return_args(b, cm.key("b-new"), 1))
    assert r.status(b)["seq"] == 4 and r.status(b)["csReturn"] == cm.b58(cm.key("b-new"))
    r.c.ok(b.node, "setSignatureUrl", cm.S("https://other.example"))                      # not a status field: no record
    assert r.status(b)["seq"] == 4 and r.state()["statusSeq"] == 4
    r.c.fails(a.node, "cancelApplication", prefix="time")
    clock.advance(days=7)
    r.c.ok(a.node, "cancelApplication")
    s = r.status(a)
    assert (s["seq"], s["status"], s["relayerId"]) == (5, CANCELLED, 0)
    assert r.relayer(0) == {} and [x["id"] for x in r.relayers()] == [1, 2]
    assert r.state()["statusSeq"] == 5 and r.state()["relayers"] == 2
    # the floor: the old nonce is spent, the new application signs the next one
    assert r.c.get("getApplyNonce", cm.S(a.b58)) == 1
    r.refused(a, "signature", key=1, nonce=0)
    assert r.apply(a, key=1) == 3
    s = r.status(a)
    assert (s["seq"], s["status"], s["relayerId"]) == (6, APPLIED, 3)
    assert r.bind(3, 0)["nonce"] == 1 and r.bind(3, 0)["evmSigner"] == a.signer(1)
    assert r.c.get("getApplyNonce", cm.S(a.b58)) == 2
    # a cancelled application consumed no key of the 2,048 (they count when a key enters a signer set)
    assert r.state()["signerKeys"] == 0


def test_statuses_channel_source_acc(deploy, clock):
    """`statuses` (source): every published record, key nodeWallet:seq and hashStruct(RelayerStatus); `sets` (source) counts
    nothing before a set is recorded; the ten other ends are present in the table order."""
    r, (a, b) = new(deploy, clock, 2)
    names = list(r.c.channels())
    assert names == ["sets:source", "slashes:target", "statuses:source", "flags.token:target", "flags.attest:target",
                     "flags.tally:target", "flags.mint:target", "flags.rewards:target", "conditionsDays:target", "voteOutcomes:target",
                     "decisions.registry:target"]
    assert r.channel("statuses:source") == (0, bytes(32))
    r.apply(a)
    rec = [r.status_record(a)]
    r.apply(b)
    rec.append(r.status_record(b))
    r.c.ok(a.node, "setRelayerReturn", *r.return_args(a, cm.key("a-r2"), 1))
    seen = [rec[1], r.status_record(a)]                      # seq 1 of a is superseded (never readable again)
    first = rec[0]
    want = [first, rec[1], seen[1]]
    # the first record of a, seq 1, was computed before the change: re-derive it from its values
    assert r.channel("statuses:source") == certs.acc("statuses", want)
    assert r.channel("sets:source") == (0, bytes(32))
    certs.check_channel(r.c, "statuses", "source", want, resend=lambda keys: None)
    clock.advance(days=7)
    r.c.ok(b.node, "cancelApplication")
    want.append(r.status_record(b))
    assert r.channel("statuses:source") == certs.acc("statuses", want)
    assert r.channel("statuses:source")[0] == 4


def test_get_relayer_inactive_since(deploy, clock):
    """getRelayer and getRelayers carry `inactiveSince` (0 unless Inactive), required by the relayer CLI."""
    r, (a,) = new(deploy, clock)
    r.apply(a)
    for rec in (r.relayer(0), r.relayers()[0]):
        assert list(rec).index("inactiveSince") > list(rec).index("exitNonce") and rec["inactiveSince"] == 0
    assert list(r.relayer(0)) == ["id", "nodeWallet", "evmWallet", "evmSigner", "csReturn", "signatureUrl", "nodeApi",
                                  "status", "appliedAt", "bindNonce", "inactiveReasons", "version", "exitAt",
                                  "exitNonce", "voteStart", "voteEnd", "inactiveSince", "keys", "slashId", "listed"]
    assert r.relayer(0)["appliedAt"] == clock.now and r.relayer(0)["exitNonce"] == -1


def test_closed_columns_in_bootstrap(deploy, clock):
    """Bootstrap (spec §5.12): applyRelayer, cancelApplication, setRelayerReturn and setSignatureUrl are open; rotateSigner
    and leave are `state`; Registry holds no CS (payable throws); the getters answer."""
    r, (a,) = new(deploy, clock)
    r.apply(a)
    ws, ss = r.bind_sigs(a, 1, 1)
    r.c.fails(a.node, "rotateSigner", cm.S(a.signer(1)), cm.S(ws), cm.S(ss), prefix="state")
    r.c.fails(a.node, "leave", cm.S(r.leave_sig(a, 1)), prefix="state")
    assert r.c.fails(a.node, "payable", cm.D("1"), cm.h.v_bytes(b"x"), prefix="state") == "state: payable"
    assert r.state() == {"state": 1, "blocked": False, "statusSeq": 1, "setNonce": -1, "relayers": 1, "active": 0,
                         "signerKeys": 0}
    assert r.c.get("getSignerSet", cm.L(-1)) == "" and r.c.get("getSignerSet", cm.L(0)) == ""
    assert r.c.get("getVersions") == "[]"
    assert r.c.get("getRelayerStatus", cm.S("nonsense")) == ""
    assert r.c.get("getTime") >= clock.now - 1


def test_snapshot_hourly(deploy, clock):
    """The first call of each hour takes a snapshot of (signer-set nonce, Active count) and the channel words; the last
    two are kept."""
    r, (a, b) = new(deploy, clock, 2)
    assert r.c.get("getSnapshot") == "[]"
    r.apply(a)
    snap = __import__("json").loads(r.c.get("getSnapshot"))
    assert len(snap) == 1 and snap[0]["period"] == clock.now // HOUR
    w = snap[0]["words"]
    assert w[:2] == ["-1", "0"] and len(w) == 2 + 2 * 11 and w[2:4] == ["0", "0x" + "00" * 32]   # taken before the call
    clock.advance(hours=1)
    r.apply(b)
    snap = __import__("json").loads(r.c.get("getSnapshot"))
    assert [s["period"] for s in snap] == [clock.now // HOUR - 1, clock.now // HOUR]
    assert snap[1]["words"][6:8] == ["1", certs_acc_one(r, a)]


def certs_acc_one(r, a):
    return "0x" + certs.acc("statuses", [(r.status_record(a)[0], r.status_record(a)[1])])[1].hex()


def test_applications_lapse_and_free_their_slot(deploy, clock):
    """In Bootstrap an Applied record lives 30 days (no vote window); then it is Rejected lazily (the spec's `activate`
    wording) and its slot is free. One open application per node wallet. SPEC-AMEND T38."""
    r, ms = new(deploy, clock, 9)
    for m in ms[:8]:
        r.apply(m)
    r.c.fails(ms[0].node, "applyRelayer", *r.apply_args(ms[0], key=1, nonce=1), prefix="state")
    r.refused(ms[8], "limit")
    clock.advance(days=30, minutes=-1)
    r.refused(ms[8], "limit")
    clock.advance(minutes=1)
    assert r.apply(ms[8]) == 8
    assert r.state()["relayers"] == 9                                       # Rejected records stay until evicted
    assert r.status(ms[0])["status"] == REJECTED
    assert r.relayer(0)["status"] == "Rejected" and r.relayer(8)["status"] == "Applied"
    # a rejected applicant applies again 7 days after the rejection (its record is compacted, the nonce floor kept)
    r.refused(ms[0], "state", key=1, nonce=1)
    clock.advance(days=7)
    r.refused(ms[1], "signature", key=1, nonce=0)
    assert r.apply(ms[1], key=1, nonce=1) == 9
    assert r.bind(9, 0)["nonce"] == 1 and r.relayer(1) == {}
