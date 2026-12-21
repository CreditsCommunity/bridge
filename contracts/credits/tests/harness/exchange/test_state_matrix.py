"""Exchange's columns of the state matrix (plan Task 11; spec §5.12): Unlinked until the genesis (`relay` of Genesis
only; `deliverCs`/`claimCs` and the getters open), then Normal with every method open. Exchange has no pause and no
block of its own: the Paused and Full pause columns are "—" (no such method), and the Blocked column is Token's flag,
which Exchange never sees (asks, cancels, deliveries and applied certificates stay open, spec §5.7.3)."""
import contract as cm
import xenv
from test_asks import S1, BUYER

DAY = 86_400_000


def test_unlinked_relay_genesis_only(deploy, clock):
    keys, ms, h = xenv.set0()
    c = deploy("CsUsdcExchange", xenv.consts_for(h))
    import certs
    signer = certs.TestSigner(keys, chain_id=137, bridge=xenv.REG, vault=xenv.VAULT)
    c.fails(S1, "payable", cm.D("10"), cm.h.v_bytes(b"ask|0.05"), prefix="state")
    c.fails(S1, "cancelAsk", cm.L(1), prefix="state")
    c.fails(S1, "claimCs", prefix="amount")                         # open: nothing to deliver
    c.fails(S1, "deliverCs", cm.S(cm.b58(S1)), prefix="amount")
    g = clock.now // DAY
    for t, v, p in (("ExchangeCredit", [0, 0, BUYER, 1, 0], ""), ("BandDay", [g + 1, 50_000, 47_500, 60_000], ""),
                    ("Payout", [0, 0, None], f"{cm.b58(BUYER)}:1")):
        cert = signer.cert(t, v, p)
        c.fails(S1, "relay", cm.v_str(cert.type), cm.v_str(cert.fields), cm.v_str(cert.payload), cm.v_str(cert.sigs),
                prefix="state")
    for getter, args in (("getState", ()), ("getBounds", ()), ("getAccounts", ()), ("getMarket", ()),
                         ("getCreditWindow", ()), ("getPot", (cm.L(0),)), ("getEpoch", ())):
        c.get(getter, *args)
    assert c.get("getState").startswith("0|-1|")
    assert c.relay(cm.key("x-relayer"), xenv.genesis_cert(signer, ms, h)) == "applied"
    assert c.get("getState").startswith("3|0|")         # Core.ST_NORMAL, copy nonce 0


def test_normal_every_method_open_no_pause_no_block(deploy, clock):
    x = xenv.audit(xenv.setup(deploy, clock))
    assert x.ask(S1, "100", "0.05") == "ask 1"
    assert x.credit(0, 0, BUYER, 1_000_000) == "applied"
    x.c.ok(BUYER, "claimCs")
    x.c.ok(S1, "cancelAsk", cm.L(1))                                # emitted to the maker, no claim
    x.c.fails(BUYER, "deliverCs", cm.S(cm.b58(S1)), prefix="amount")
    for m in ("pause", "approveUnpause", "block"):
        assert not x.c.call(S1, m)["ok"], f"Exchange has no {m}"
    x.i4()
