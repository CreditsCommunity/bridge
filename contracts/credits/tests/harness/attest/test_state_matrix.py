"""Attest's columns of the state matrix (plan Task 28; spec §5.12): Unlinked (before the genesis: `attest` and every
certificate but Genesis are `state`) and Normal; Blocked changes nothing (`attest` stays open, spec §5.12). Attest has no
pause and no `mismatch`: the other columns are "—". Each cell is one call on a fresh state."""
import aenv
import certs
import contract as cm
from aenv import K_BLOCK, K_COND, K_PARAM, setup


def cells(a):
    """The outcome of each method now: True accepted or the refusal prefix."""
    out = {}

    def run(name, who, method, *args):
        r = a.c.call(who, method, *args)
        out[name] = True if r["ok"] else cm.error_message(r["error"]).split(":")[0]
    run("attest", a.node(0), "attest", *a.args(a.today, K_COND, "113:1111"))
    s = a.status_cert(60, 100, a.node(0), aenv.ACTIVE, signers=a.maj())
    run("status", a.relayer, "relay", cm.S(s.type), cm.S(s.fields), cm.S(s.payload), cm.S(s.sigs))
    d = a.decision(90, K_PARAM, "minDonors", "3")
    run("decision", a.relayer, "relay", cm.S(d.type), cm.S(d.fields), cm.S(d.payload), cm.S(d.sigs))
    return out


def test_unlinked(deploy, clock):
    keys, ms, h = aenv.set0(3)
    c = deploy("CsUsdcAttest", aenv.consts_for(h))
    sg = certs.TestSigner(keys, chain_id=137, bridge=aenv.REG, vault=aenv.VAULT)
    who = cm.key("a-matrix")
    c.fails(who, "attest", cm.L(1), cm.S(K_COND), cm.S("113:1111"), cm.S(aenv.VERSION), prefix="state")
    d = sg.cert("Decision", [1, K_BLOCK, 1, certs.payload_hash(""), certs.payload_hash(""), 0], "|")
    c.fails(who, "relay", cm.S(d.type), cm.S(d.fields), cm.S(d.payload), cm.S(d.sigs), prefix="state")
    assert c.get("getConditionsDay", cm.L(0)) == "" and c.get("getParticipation", cm.L(0)) == ""
    c.get("getFlag", cm.S(cm.b58(cm.key("a-x"))), cm.I(2))
    assert c.relay(who, aenv.genesis_cert(sg, ms, h)) == "applied"


def test_normal(deploy, clock):
    a = setup(deploy, clock)
    assert cells(a) == {"attest": True, "status": True, "decision": True}


def test_blocked(deploy, clock):
    a = setup(deploy, clock)
    assert a.decide(1, K_BLOCK) == "applied"
    assert cells(a) == {"attest": True, "status": True, "decision": True}
