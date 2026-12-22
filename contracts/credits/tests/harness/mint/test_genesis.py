"""Mint's genesis (plan Task 20; spec §5.14 step 6): SET0_HASH (H6), the cap rules, the vault view on the founders'
word until the first VaultView, once; before it only Genesis."""
import certs
import contract as cm
import menv


def relay_args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def fresh(deploy):
    keys, ms, h = menv.set0()
    c = deploy("CsUsdcMint", menv.consts_for(h))
    return c, certs.TestSigner(keys, chain_id=137, bridge=menv.REG, vault=menv.VAULT), ms, h


def test_wrong_set0_hash_refused(deploy, clock):
    """H6: a Mint compiled with another SET0_HASH refuses the genesis (`mismatch`); below more than half `signature`."""
    keys, ms, h = menv.set0()
    other = menv.set0(3, "m-other")[2]
    c = deploy("CsUsdcMint", menv.consts_for(other))
    s = certs.TestSigner(keys, chain_id=137, bridge=menv.REG, vault=menv.VAULT)
    c.fails(cm.key("r"), "relay", *relay_args(menv.genesis_cert(s, ms, h)), prefix="mismatch")
    assert c.get("getGenesis") == ""
    c2 = deploy("CsUsdcMint", menv.consts_for(h))
    c2.fails(cm.key("r"), "relay", *relay_args(menv.genesis_cert(s, ms, h, signers=[0])), prefix="signature")


def test_genesis_once(deploy, clock):
    """A second genesis, even a valid one, is `done` and changes nothing; getCertDone answers applied."""
    m = menv.setup(deploy, clock)
    keys, ms, h = menv.set0()
    cert = menv.genesis_cert(m.signer, ms, h, cap=1_000_000)
    before = m.c.get("getVaultView")
    m.c.fails(m.relayer, "relay", *relay_args(cert), prefix="done")
    assert m.c.get("getVaultView") == before
    assert m.c.get("getCertDone", cm.S("Genesis"), cm.S("0")) == "applied"
    assert m.c.get("getState") == f"3|0|0|0|-1|0|{menv.T0}"


def test_cap_rules_and_vault_view_until_first_view(deploy, clock):
    """cap ≤ 20,000, dailyCap ≤ cap / 5: `cap`; then the view holds cap and dailyCap (hour -1) until a VaultView."""
    c, s, ms, h = fresh(deploy)
    for cap, daily in ((20_000_000_001, 1), (10_000_000_000, 2_000_000_001)):
        c.fails(cm.key("r"), "relay", *relay_args(menv.genesis_cert(s, ms, h, cap=cap, daily=daily)), prefix="cap")
    assert c.get("getGenesis") == ""
    assert c.relay(cm.key("r"), menv.genesis_cert(s, ms, h, cap=10_000_000_000, daily=2_000_000_000)) == "applied"
    assert c.get("getVaultView") == f"-1|0|0|10000000000|2000000000|0|0|0|{clock.now}"


def test_before_genesis_only_genesis(deploy, clock):
    """§5.12: before Normal `mint` and every other type of relay are `state`; the getters answer."""
    c, s, ms, h = fresh(deploy)
    who = cm.key("m-user")
    cert = s.cert("Mint", [0, menv.TO, 1_000_000, 0, menv.tx_hash(0)])
    c.fails(who, "mint", *menv.mint_args(cert), prefix="state")
    c.fails(who, "relay", *relay_args(cert), prefix="state")
    c.fails(who, "relay", *relay_args(s.cert("VaultView", [0, 0, 0, 1, 0, 0, False, 0])), prefix="state")
    assert c.get("getState") == "0|0|0|-1|-1|0|-1"
    assert c.get("getMintedBelow") == "0|0"
    assert c.get("getCertDone", cm.S("Mint"), cm.S("0")) == "none"
