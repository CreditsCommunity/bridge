"""Custody's genesis (plan Task 22; spec §5.14 step 6): SET0_HASH (H6), once; before it only Genesis (relay), every other
method and type `state`. The vault's constructor argument `creditsContract` is Custody (documentation check)."""
import pathlib
import re

import certs
import cenv
import contract as cm


def fresh(deploy):
    keys, ms, h = cenv.set0(3, "c-member")
    c = deploy("CsUsdcCustody", cenv.consts_for(h))
    return c, certs.TestSigner(keys, chain_id=137, bridge=cenv.REG, vault=cenv.VAULT), ms, h


def test_wrong_set0_hash_refused(deploy, clock):
    """H6: a Custody compiled with another SET0_HASH refuses the genesis (`mismatch`); with fewer than half of set 0
    signing it is `signature`."""
    keys, ms, h = cenv.set0(3, "c-member")
    other = cenv.set0(3, "c-other")[2]
    c = deploy("CsUsdcCustody", cenv.consts_for(other))
    s = certs.TestSigner(keys, chain_id=137, bridge=cenv.REG, vault=cenv.VAULT)
    c.fails(cm.key("r"), "relay", *cenv.relay_args(cenv.genesis_cert(s, ms, h)), prefix="mismatch")
    assert c.get("getGenesis") == ""
    c2 = deploy("CsUsdcCustody", cenv.consts_for(h))
    c2.fails(cm.key("r"), "relay", *cenv.relay_args(cenv.genesis_cert(s, ms, h, signers=[0])), prefix="signature")
    assert c2.get("getGenesis") == ""


def test_genesis_once(deploy, clock):
    """A second genesis, even a valid one, is `done` and changes nothing; getCertDone answers applied."""
    c = cenv.setup(deploy, clock)
    keys, ms, h = cenv.set0(3, "c-member")
    cert = cenv.genesis_cert(c.signer, ms, h, cap=1_000_000)
    before = (c.c.get("getState"), c.c.get("getGenesis"))
    c.c.fails(c.relayer, "relay", *cenv.relay_args(cert), prefix="done")
    assert (c.c.get("getState"), c.c.get("getGenesis")) == before
    assert c.c.get("getCertDone", cm.S("Genesis"), cm.S("0")) == "applied"
    assert c.c.get("getState") == f"3|0|{cenv.T0}|0"
    assert c.c.get("getParams") == "10|200000"


def test_before_genesis_only_genesis(deploy, clock):
    """§5.12: before Normal every other type of relay is `state`; `payable` always; the getters answer."""
    c, s, ms, h = fresh(deploy)
    who = cm.key("c-user")
    for cert in (s.cert("Burn", cenv.burn_values(0, cenv.ALICE, 1_000_000)),
                 s.cert("Decision", [1, 1, 1, certs.payload_hash("creditsConfirmations"), certs.payload_hash("20"), 0],
                        "creditsConfirmations|20")):
        c.fails(who, "relay", *cenv.relay_args(cert), prefix="state")
    c.fails(who, "relay", *cenv.relay_args(s.signer_set(1, cenv.members(certs.make_keys(3, "c-next")))), prefix="state")
    assert c.pay(who, "1", "bond")["ok"] is False
    assert c.get("getState") == "0|-1|-1|0"
    assert c.get("getNextWithdrawalId") == 0
    assert c.get("getCertDone", cm.S("Burn"), cm.S("0")) == "none"
    assert c.get("getWithdrawal", cm.L(0)) == ""


def test_payable_always_refused(deploy, clock):
    """Custody holds no CS: a payment is `state` before and after the genesis."""
    c = cenv.setup(deploy, clock)
    r = c.c.pay(cm.key("c-user"), "1", "bond")
    assert not r["ok"] and cm.error_message(r["error"]).startswith("state")


def test_vault_credits_contract_is_custody(deploy, clock):
    """Documentation check (the deploy check is the multi harness of Task 34): the vault's constructor takes the
    informational `bytes32 creditsContract` and spec §5.14 step 5 passes Custody's key; Genesis names the same contract
    in its `custody` field (second after Registry's `bridge`), and the genesis Custody applied carries it."""
    sol = (pathlib.Path(__file__).resolve().parents[4] / "evm" / "src" / "UsdcVault.sol").read_text()
    assert re.search(r"bytes32 public immutable creditsContract;", sol)
    assert re.search(r"constructor\([^)]*bytes32 creditsContract_", sol, re.S)
    assert cenv.tenv.NAMES[1] == "custody"
    c = cenv.setup(deploy, clock)
    assert c.c.get("getGenesis").startswith("0x")
