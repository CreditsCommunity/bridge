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
    c.ok(S1, "register")                                            # open: the lazy work only
    g = clock.now // DAY
    for t, v, p in (("ExchangeCredit", [0, 0, BUYER, 1, 0], ""), ("BandDay", [g + 1, 50_000, 47_500, 60_000], ""),
                    ("Payout", [0, 0, None], f"{cm.b58(BUYER)}:1")):
        cert = signer.cert(t, v, p)
        c.fails(S1, "relay", cm.v_str(cert.type), cm.v_str(cert.fields), cm.v_str(cert.payload), cm.v_str(cert.sigs),
                prefix="state")
    for getter, args in (("getState", ()), ("getBounds", ()), ("getAccounts", ()), ("getMarket", ()),
                         ("getCreditWindow", ()), ("getPot", (cm.L(0),)), ("getEpoch", ())):
        c.get(getter, *args)
    assert c.get("getBand") == "-1|0.000000|0.000000|0.000000"      # before the first reference: what is held
    assert c.get("getState").startswith("0|-1|")
    assert c.relay(cm.key("x-relayer"), xenv.genesis_cert(signer, ms, h)) == "applied"
    assert c.get("getState").startswith("3|0|")         # Core.ST_NORMAL, copy nonce 0


def test_normal_every_method_open_no_pause_no_block(deploy, clock):
    x = xenv.audit(xenv.setup(deploy, clock))
    assert x.ask(S1, "100", "0.05") == "ask 1"
    assert x.c.get("getBand") == f"{clock.now // DAY}|0.050000|0.047500|0.060000"
    assert x.credit(0, 0, BUYER, 1_000_000) == "applied"
    x.c.ok(BUYER, "claimCs")
    x.c.ok(S1, "cancelAsk", cm.L(1))                                # emitted to the maker, no claim
    x.c.fails(BUYER, "deliverCs", cm.S(cm.b58(S1)), prefix="amount")
    for m in ("pause", "approveUnpause", "block"):
        assert not x.c.call(S1, m)["ok"], f"Exchange has no {m}"
    x.i4()


def test_register_runs_the_lazy_work_and_nothing_else(deploy, clock):
    """`register()` by anyone takes the hourly snapshot of an hour nobody called Exchange in (the call a relayer makes
    when a replay of the debits waits for a later snapshot), once an hour however often it is called, by a wallet that
    holds nothing, and changes nothing else."""
    x = xenv.audit(xenv.setup(deploy, clock))
    assert x.ask(S1, "100", "0.05") == "ask 1"
    stranger = cm.key("x-stranger")
    last = lambda: x.c.get("getSnapshot").split("\n")[-1].split("|")[0]
    clock.advance(hours=1)
    hour = str(clock.now // 3_600_000)
    assert last() != hour
    x.c.ok(stranger, "register")
    assert last() == hour
    snap, accounts, market = x.c.get("getSnapshot"), x.c.get("getAccounts"), x.c.get("getMarket")
    state = x.c.contract.state
    for _ in range(3):                                              # as often as he likes: nothing more
        x.c.ok(stranger, "register")
    assert (x.c.get("getSnapshot"), x.c.get("getAccounts"), x.c.get("getMarket")) == (snap, accounts, market)
    assert x.c.contract.state == state
    clock.advance(hours=1)
    x.c.ok(stranger, "register")
    assert last() == str(clock.now // 3_600_000) != hour
    x.i4()
