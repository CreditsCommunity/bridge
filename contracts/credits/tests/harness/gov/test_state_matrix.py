"""Gov's columns of the state matrix (spec §5.12): Unlinked (before the genesis only `relay` of the Genesis is open: Slashed,
SignerSet, propose, vote, execute and attachReserveList are `state`), Normal and Blocked (everything open: a block closes nothing
in Gov, and Gov has no pause). Each cell is one call on a fresh state."""
import certs
import contract as cm
import govenv
from govenv import setup


def cells(g):
    out = {}

    def run(name, who, method, *args):
        r = g.c.call(who, method, *args)
        out[name] = True if r["ok"] else cm.error_message(r["error"]).split(":")[0]
    node = cm.key("g-matrix-node")
    cert = govenv.slashed_cert(g, 90, node)
    run("slashed", g.relayer, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs))
    run("propose", g.node(0), "propose", cm.S("param"), cm.S("swapFee"), cm.S("0.001"))
    run("vote", g.node(0), "vote", cm.L(0), cm.B(True))
    run("execute", g.relayer, "execute", cm.L(0))
    run("attach", g.relayer, "attachReserveList", cm.L(0), cm.S("x"))
    ss = g.signer.signer_set(1, govenv.members(certs.make_keys(3, "g-member-next")))      # last: it changes the copy
    run("signerSet", g.relayer, "relay", cm.S(ss.type), cm.S(ss.fields), cm.S(ss.payload), cm.S(ss.sigs))
    return out


def test_unlinked(deploy, clock):
    c, keys, ms, h, consts = govenv.deploy_gov(deploy)
    sg = certs.TestSigner(keys, chain_id=137, bridge=govenv.REG, vault=govenv.VAULT)
    g = govenv.G(c, sg, ms, consts, clock)
    assert cells(g) == {k: "state" for k in ("slashed", "propose", "vote", "execute", "attach", "signerSet")}
    assert c.relay(g.relayer, govenv.genesis_cert(sg, ms, h)) == "applied"


def test_normal(deploy, clock):
    g = setup(deploy, clock)
    # the proposal the cells create (id 0) has one vote: it cannot execute (`vote`) and holds no reserve list (`state`)
    assert cells(g) == {"slashed": True, "propose": True, "vote": True, "execute": "vote", "attach": "state", "signerSet": True}


def test_blocked(deploy, clock):
    g = setup(deploy, clock)
    pass_and_execute_block(g)
    assert cells(g) == {"slashed": True, "propose": True, "vote": "state", "execute": "state", "attach": "state", "signerSet": True}


def pass_and_execute_block(g):
    pid = g.propose(0, "block")
    g.vote_n(pid, 4)
    assert g.execute(pid) == "executed"
