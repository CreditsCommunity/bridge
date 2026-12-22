"""Exchange's genesis (plan Task 9; spec §5.14 step 6, §5.7.3): SET0_HASH, the band at the conservative price, once."""
import contract as cm
import xenv


def test_wrong_set0_hash_refused(deploy, clock):
    keys, ms, h = xenv.set0()
    other = xenv.set0(3, "x-other")[2]
    c = deploy("CsUsdcExchange", xenv.consts_for(other))
    signer = xenv.certs.TestSigner(keys, chain_id=137, bridge=xenv.REG, vault=xenv.VAULT)
    cert = xenv.genesis_cert(signer, ms, h)
    c.fails(cm.key("r"), "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs),
            prefix="mismatch")
    assert c.get("getGenesis") == ""
    # below more than half of set 0: signature
    c2 = deploy("CsUsdcExchange", xenv.consts_for(h))
    one = xenv.genesis_cert(signer, ms, h, signers=[0])
    c2.fails(cm.key("r"), "relay", cm.S(one.type), cm.S(one.fields), cm.S(one.payload), cm.S(one.sigs),
             prefix="signature")


def test_band_opens_at_conservative_price(deploy, clock):
    x = xenv.setup(deploy, clock, price=33_333)
    day = clock.now // 86_400_000
    assert x.c.get("getMarket") == f"0.033333|0.031667|0.039999|{day}|0.000000|0.000000"
    assert x.c.get("getState") == f"3|0|0|0|0|{day}"
    assert x.c.get("getGenesis").startswith("0x") and len(x.c.get("getGenesis")) == 66
    assert x.c.get("getSignerSet", cm.L(-1)).startswith("0|")


def test_genesis_once(deploy, clock):
    """Task 7 carry: a second genesis, even a valid one, is `done` and changes nothing."""
    x = xenv.setup(deploy, clock)
    keys, ms, h = xenv.set0()
    cert = xenv.genesis_cert(x.signer, ms, h, price=99_999)
    x.c.fails(cm.key("r"), "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs),
              prefix="done")
    assert x.c.get("getMarket").startswith("0.050000|")
    assert x.c.get("getCertDone", cm.S("Genesis"), cm.S("0")) == "applied"


def test_before_genesis_only_genesis(deploy, clock):
    keys, ms, h = xenv.set0()
    c = deploy("CsUsdcExchange", xenv.consts_for(h))
    who = cm.key("seller")
    c.fails(who, "payable", cm.D("10"), cm.h.v_bytes(b"ask|0.05"), prefix="state")
    c.fails(who, "cancelAsk", cm.L(1), prefix="state")
    assert c.get("getState").startswith("0|-1|")
