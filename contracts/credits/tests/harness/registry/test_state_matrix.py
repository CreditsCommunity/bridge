"""Registry's columns of the state matrix (plan Task 26; spec §5.12): Bootstrap, AwaitingVault, Normal and Normal blocked
(no pause: the Paused and Full pause columns are "-"). Each cell is one call: closed is `state: closed` (or `blocked:
closed` for the two methods a `block` closes), open is any other outcome (the gate runs first, the call may then fail on
its own arguments). `relay` and `post` are open everywhere; `payable` always throws; the getters answer in every column."""
import certs
import contract as cm
from renv import Env, Relayer

OPEN = {  # method: (Bootstrap, AwaitingVault, Normal, Normal blocked)
    "applyRelayer": (True, False, True, "blocked"),
    "cancelApplication": (True, True, True, True),
    "setSignatureUrl": (True, True, True, True),
    "setRelayerReturn": (True, True, True, True),
    "rotateSigner": (False, False, True, True),
    "leave": (False, True, True, True),
    "relay": (True, True, True, True),
    "activateBootstrap": (True, False, False, False),
    "activate": (False, False, True, "blocked"),
    "updateStatus": (False, False, True, True),
    "post": (True, True, True, True),
}


def args(r, who):
    z = "0x" + "00" * 65
    return {
        "applyRelayer": (cm.S(who.evm), cm.S(who.signer(1)), cm.S(cm.b58(who.ret)), cm.S("https://r.example/s"), cm.S("a"),
                         cm.S("1.0.0"), cm.S(z), cm.S(z)),
        "cancelApplication": (),
        "setSignatureUrl": (cm.S("https://r.example/s"),),
        "setRelayerReturn": (cm.S(cm.b58(who.ret)), cm.S(z)),
        "rotateSigner": (cm.S(who.signer(2)), cm.S(z), cm.S(z)),
        "leave": (cm.S(z),),
        "relay": (cm.S("Nope"), cm.S(""), cm.S(""), cm.S("")),
        "activateBootstrap": (),
        "activate": (cm.L(99),),
        "updateStatus": (cm.L(0),),
        "post": (cm.S("RelayerStatus"), cm.S("x"), cm.S("0x")),
    }


def cell(r, who, method):
    res = r.c.call(who.node, method, *args(r, who)[method])
    if res["ok"]:
        return True
    msg = cm.error_message(res["error"])
    return "blocked" if msg.startswith("blocked: closed") else False if msg.startswith("state: closed") else True


def check(r, who, column):
    for method, cols in OPEN.items():
        want = cols[column]
        got = cell(r, who, method)
        assert got == want, f"{method} in column {column}: {got} != {want}"


def test_bootstrap_awaiting_normal_blocked_columns(deploy, clock):
    r = Env(deploy, clock)
    fs = [Relayer(f"f{i}") for i in range(3)]
    for x in fs:
        r.apply(x)
    check(r, fs[1], 0)
    r.conditions(fs)
    r.c.ok(fs[0].node, "activateBootstrap")
    check(r, fs[1], 1)
    r.relay(r.genesis_cert(fs))
    check(r, fs[1], 2)
    sg = r.signer_of(fs)
    c = sg.cert("Decision", [1, 9, 1, certs.payload_hash(""), certs.payload_hash(""), 0], "|", signers=[0, 1])
    assert r.relay(c) == "applied"
    check(r, fs[1], 3)
    for g in ("getState", "getChannels", "getRelayers", "getGenesis", "getVersions", "getSnapshot"):
        r.c.get(g)
    r.c.fails(fs[0].node, "payable", cm.D("1"), cm.h.v_bytes(b"x"), prefix="state")
