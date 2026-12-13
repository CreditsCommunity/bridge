"""Token's genesis (plan Task 15; spec §5.14 step 6): SET0_HASH (H6), the cap rules of revision 8's link, the vault
view on the founders' word until the first VaultView, once."""
import certs
import contract as cm
import tenv


def relay_args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def fresh(deploy):
    keys, ms, h = tenv.set0()
    c = deploy("CsUsdcToken", tenv.consts_for(h))
    return c, certs.TestSigner(keys, chain_id=137, bridge=tenv.REG, vault=tenv.VAULT), ms, h


def test_cap_rules(deploy, clock):
    """cap ≤ 20,000 (founders reach T in every set 0, so MAX_CAP is never reached), dailyCap ≤ cap / 5: `cap`."""
    c, s, ms, h = fresh(deploy)
    for cap, daily in ((20_000_000_001, 1), (1_000_000_000_001, 1), (10_000_000_000, 2_000_000_001)):
        cert = tenv.genesis_cert(s, ms, h, cap=cap, daily=daily)
        c.fails(cm.key("r"), "relay", *relay_args(cert), prefix="cap")
    assert c.get("getGenesis") == "" and c.get("getState").startswith("0|")
    assert c.relay(cm.key("r"), tenv.genesis_cert(s, ms, h, cap=10_000_000_000, daily=2_000_000_000)) == "applied"
    assert c.get("getVaultView").split("|")[3:5] == ["10000000000", "2000000000"]


def test_wrong_set0_hash_refused(deploy, clock):
    """H6: a Token compiled with another SET0_HASH refuses the genesis (`mismatch`); below more than half `signature`."""
    keys, ms, h = tenv.set0()
    other = tenv.set0(3, "t-other")[2]
    c = deploy("CsUsdcToken", tenv.consts_for(other))
    s = certs.TestSigner(keys, chain_id=137, bridge=tenv.REG, vault=tenv.VAULT)
    c.fails(cm.key("r"), "relay", *relay_args(tenv.genesis_cert(s, ms, h)), prefix="mismatch")
    assert c.get("getGenesis") == ""
    c2 = deploy("CsUsdcToken", tenv.consts_for(h))
    c2.fails(cm.key("r"), "relay", *relay_args(tenv.genesis_cert(s, ms, h, signers=[0])), prefix="signature")


def test_takes_cap_and_t0_until_first_vault_view(deploy, clock):
    """L7: cap and dailyCap on the founders' word (hour -1) until the first VaultView replaces them; t0 stays."""
    t = tenv.setup(deploy, clock)
    v = t.c.get("getVaultView").split("|")
    assert v[0] == "-1" and v[3:5] == [str(tenv.CAP), str(tenv.DAILY)] and v[8] == str(clock.now)
    st = t.c.get("getState").split("|")
    assert st[0] == "3" and st[5] == str(tenv.T0)
    hour = clock.now // 3_600_000
    view = t.signer.cert("VaultView", [hour, 7_000_000, 12, 30_000_000_000, 6_000_000_000, 0, False, 0])
    assert t.c.relay(t.relayer, view) == "applied"
    assert t.c.get("getVaultView") == f"{hour}|7000000|12|30000000000|6000000000|0|0|0|{clock.now}"
    assert t.c.get("getState").split("|")[5] == str(tenv.T0)
    assert t.c.get("getCertDone", cm.S("VaultView"), cm.S(str(hour))) == "applied"
    t.refused(view, "done")                                     # the same hour again
    t.refused(t.signer.cert("VaultView", [hour + 2, 0, 0, 0, 0, 0, False, 0]), "time")
    t.refused(t.signer.cert("VaultView", [hour, 0, 0, 0, 0, 0, False, 0], signers=[0]), "signature")


def test_genesis_once(deploy, clock):
    """Task 7 carry: a second genesis, even a valid one, is `done` and changes nothing."""
    t = tenv.setup(deploy, clock)
    keys, ms, h = tenv.set0()
    cert = tenv.genesis_cert(t.signer, ms, h, cap=1_000_000)
    t.refused(cert, "done")
    assert t.c.get("getVaultView").split("|")[3] == str(tenv.CAP)
    assert t.c.get("getCertDone", cm.S("Genesis"), cm.S("0")) == "applied"


def test_before_genesis_only_genesis(deploy, clock):
    """§5.12: before Normal only relay of Genesis; every other type `state`."""
    c, s, ms, h = fresh(deploy)
    who = cm.key("t-user")
    c.fails(who, "transfer", cm.S(cm.b58(cm.key("t-bob"))), cm.D("1"), prefix="state")
    c.fails(who, "approve", cm.S(cm.b58(cm.key("t-bob"))), cm.D("0"), prefix="state")
    order = s.cert("MintOrder", [0, cm.key("t-bob"), 1_000_000, 0, 0, 0])
    c.fails(who, "relay", *relay_args(order), prefix="state")
    assert c.get("getState") == "0|0|0|-1|0|-1|0"
