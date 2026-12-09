"""Relayer registry and binding (§4.1, §5.3, §5.4 Relayers: applyRelayer, cancelApplication,
setSignatureUrl, setReturnAddress, setRelayerReturn; Decisions 8 and 14)."""
from decimal import Decimal

import pytest
from eth_account import Account
from eth_utils import keccak

from bridge import L, S, b58, bind_sigs, make_relayers

DAY_MS = 86_400_000


@pytest.fixture
def r1():
    return make_relayers(2)[0]


@pytest.fixture
def r2():
    return make_relayers(2)[1]


def other_key(label):
    return Account.from_key(keccak(text=label))


def apply_args(rel, nonce=0, *, evm_wallet=None, evm_signer=None, sigs=None, version="v1"):
    w, s = sigs or bind_sigs(rel, nonce, evm_signer=evm_signer)
    return (S((evm_wallet or rel.evm_wallet.address).lower()), S((evm_signer or rel.evm_signer).address.lower()),
            S(b58(rel.csreturn)), S(rel.url), S(rel.api), S(version), S(w), S(s))


def bond(bridge, rel, amount="100000"):
    r = bridge.pay(rel.node, amount, "bond")
    assert r["ok"], r["error"]


def apply(bridge, rel, **kw):
    bond(bridge, rel)
    return bridge.ok(rel.node, "applyRelayer", *apply_args(rel, **kw))


def claimable(bridge, who):
    return Decimal(bridge.get("getCsClaimable", S(b58(who))))


def test_apply_requires_full_bond(bridge, r1):
    bond(bridge, r1, "99999")
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1), prefix="bond")
    bridge.fails(r1.csreturn, "applyRelayer", *apply_args(r1), prefix="bond")     # no deposit at all
    assert bridge.getj("getRelayers") == []


def test_apply_with_valid_bind(bridge, r1):
    apply(bridge, r1)
    rec = bridge.getj("getRelayer", L(0))
    assert rec == {"id": 0, "nodeWallet": b58(r1.node), "evmWallet": r1.evm_wallet.address.lower(),
                   "evmSigner": r1.evm_signer.address.lower(), "csReturn": b58(r1.csreturn),
                   "signatureUrl": r1.url, "nodeApi": r1.api, "status": "Applied", "founder": False, "slot": 0,
                   "appliedAt": rec["appliedAt"], "bondCs": "100000.000000", "bindNonce": 1, "orphans": 0,
                   "divergences": 0, "inactiveReasons": 0, "version": "v1",
                   "participation": {"done": 0, "expected": 0}, "exitAt": 0, "removedFromVaultAt": 0,
                   "excessReleaseAt": 0, "inactiveSince": 0}
    assert bridge.getj("getRelayers") == [rec]
    assert bridge.get("getRelayer", L(1)) == ""
    a = bridge.accounts()
    assert Decimal(a["bonds"]) == 100000 and Decimal(a["bondDeposits"]) == 0
    assert bridge.get("getSignerSet", L(-1)) == ""                  # no set before activation
    assert bridge.getj("getThresholds") == {"n": 0, "t": 2, "u": 2, "twoThirds": 0}
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1, 1), prefix="state")      # already a relayer
    bridge.pay_fails(r1.node, "10000", "bond", "state")             # a relayer pays no bond deposit


def test_apply_bad_signer_sig_refused(bridge, r1):
    bond(bridge, r1)
    w, _ = bind_sigs(r1, 0)
    _, s = bind_sigs(r1, 0, evm_signer=other_key("not-the-signer"))
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1, sigs=(w, s)), prefix="signature")
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1, sigs=(s, s)), prefix="signature")
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1, 1), prefix="signature")  # nonce 1 for a new node wallet
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1, sigs=(w, "0x12")), prefix="signature")
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1, sigs=(w, "")), prefix="signature")       # no signer proof
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1, sigs=(w, "0x")), prefix="signature")
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1, sigs=(w, w)), prefix="signature")


def test_apply_wrong_node_wallet_refused(bridge, r1, r2):
    bond(bridge, r2)
    bridge.fails(r2.node, "applyRelayer", *apply_args(r1), prefix="signature")


def test_apply_address_rules(bridge, r1):
    bond(bridge, r1)
    # evmSigner == evmWallet
    w, s = bind_sigs(r1, 0, evm_signer=r1.evm_wallet)
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1, evm_signer=r1.evm_wallet, sigs=(w, s)), prefix="address")
    # csReturn = the contract itself
    args = list(apply_args(r1))
    args[2] = S(bridge.address)
    bridge.fails(r1.node, "applyRelayer", *args, prefix="address")
    args = list(apply_args(r1))
    args[0] = S(r1.evm_wallet.address)                               # checksummed, not lowercase
    bridge.fails(r1.node, "applyRelayer", *args, prefix="address")
    args = list(apply_args(r1))
    args[3] = S("http://insecure.test")
    bridge.fails(r1.node, "applyRelayer", *args, prefix="address")
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1, version=""), prefix="version")


def test_evm_wallet_reuse_refused(bridge, r1, r2):
    apply(bridge, r1)
    bond(bridge, r2)
    r2.evm_wallet = r1.evm_wallet                                    # r1's Polygon wallet signs r2's Bind
    bridge.fails(r2.node, "applyRelayer", *apply_args(r2), prefix="address")


def test_signer_key_never_reused(bridge, clock, r1, r2):
    apply(bridge, r1)
    apply(bridge, r2)
    clock.advance(days=7)
    bridge.ok(r1.node, "cancelApplication")
    assert bridge.get("getRelayer", L(0)) == ""                     # Cancelled: compacted, slot 0 free
    bond(bridge, r1)
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1), prefix="address")       # same signer (M1)
    fresh = other_key("r0-second-signer")
    # the compacted record left its nonce (1) as the node wallet's floor: nonce 0 never passes again
    bridge.fails(r1.node, "applyRelayer", *apply_args(r1, 0, evm_signer=fresh), prefix="signature")
    bridge.ok(r1.node, "applyRelayer", *apply_args(r1, 1, evm_signer=fresh))
    rec = bridge.getj("getRelayer", L(2))
    assert rec["slot"] == 0 and rec["evmSigner"] == fresh.address.lower() and rec["status"] == "Applied"
    assert rec["bindNonce"] == 2
    assert [r["id"] for r in bridge.getj("getRelayers")] == [1, 2]


def test_cancel_before_7_days_refused(bridge, clock, r1):
    bridge.fails(r1.node, "cancelApplication", prefix="not relayer")
    apply(bridge, r1)
    clock.advance(days=7, ms=-1)
    bridge.fails(r1.node, "cancelApplication", prefix="time")
    clock.advance(ms=1)
    bridge.ok(r1.node, "cancelApplication")
    assert claimable(bridge, r1.csreturn) == 100000
    assert claimable(bridge, r1.node) == 0
    a = bridge.accounts()
    assert Decimal(a["bonds"]) == 0 and Decimal(a["csClaimable"]) == 100000
    bridge.fails(r1.node, "cancelApplication", prefix="not relayer")


def test_set_relayer_return_needs_wallet_sig(bridge, r1):
    apply(bridge, r1)
    new_return = b"\x42" * 32
    w, s = bind_sigs(r1, 1, cs_return=new_return)
    bridge.fails(r1.node, "setRelayerReturn", S(b58(new_return)), S(s), prefix="signature")    # signed by the signer key
    w0, _ = bind_sigs(r1, 0, cs_return=new_return)
    bridge.fails(r1.node, "setRelayerReturn", S(b58(new_return)), S(w0), prefix="signature")   # used nonce 0
    w2, _ = bind_sigs(r1, 2, cs_return=new_return)
    bridge.fails(r1.node, "setRelayerReturn", S(b58(new_return)), S(w2), prefix="signature")   # a nonce ahead
    bridge.fails(r1.csreturn, "setRelayerReturn", S(b58(new_return)), S(w), prefix="not relayer")
    bridge.fails(r1.node, "setRelayerReturn", S(bridge.address), S(w), prefix="address")
    bridge.ok(r1.node, "setRelayerReturn", S(b58(new_return)), S(w))
    rec = bridge.getj("getRelayer", L(0))
    assert rec["csReturn"] == b58(new_return) and rec["bindNonce"] == 2
    bridge.fails(r1.node, "setRelayerReturn", S(b58(new_return)), S(w), prefix="signature")    # replay of nonce 1


def test_set_signature_url(bridge, r1):
    bridge.fails(r1.node, "setSignatureUrl", S("https://new.test"), prefix="not relayer")
    apply(bridge, r1)
    bridge.ok(r1.node, "setSignatureUrl", S("https://new.test/sigs"))
    assert bridge.getj("getRelayer", L(0))["signatureUrl"] == "https://new.test/sigs"
    bridge.fails(r1.node, "setSignatureUrl", S("https://" + "x" * 300), prefix="address")


def test_set_return_address_refused_for_node_wallet(bridge, r1):
    apply(bridge, r1)
    bridge.fails(r1.node, "setReturnAddress", S(b58(r1.csreturn)), prefix="state")


def test_rotate_signer_closed_in_bootstrap(bridge, r1):
    apply(bridge, r1)
    fresh = other_key("r0-rotated")
    w, s = bind_sigs(r1, 1, evm_signer=fresh)
    bridge.fails(r1.node, "rotateSigner", S(fresh.address.lower()), S(w), S(s), prefix="state")


def test_get_apply_nonce(bridge, clock, r1, r2):
    """getApplyNonce: what a node wallet signs to apply (the floor of its compacted records, else 0),
    or the live record's bindNonce (what its next Bind or Leave signs)."""
    assert bridge.get("getApplyNonce", S(b58(r1.node))) == 0
    apply(bridge, r1)
    apply(bridge, r2)
    assert bridge.get("getApplyNonce", S(b58(r1.node))) == 1      # the live record's bindNonce
    w, _ = bind_sigs(r1, 1, cs_return=b"\x42" * 32)
    bridge.ok(r1.node, "setRelayerReturn", S(b58(b"\x42" * 32)), S(w))
    assert bridge.get("getApplyNonce", S(b58(r1.node))) == 2
    clock.advance(days=7)
    bridge.ok(r1.node, "cancelApplication")
    assert bridge.get("getApplyNonce", S(b58(r1.node))) == 2      # the floor left by the compacted record
    assert bridge.get("getApplyNonce", S(b58(r2.node))) == 1
    fresh = other_key("r0-third-signer")
    bond(bridge, r1)
    bridge.ok(r1.node, "applyRelayer", *apply_args(r1, 2, evm_signer=fresh))
    assert bridge.get("getApplyNonce", S(b58(r1.node))) == 3
    r = bridge.contract.get("getApplyNonce", S("not-an-address"))
    assert not r["ok"] and "address" in r["error"]
