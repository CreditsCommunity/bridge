"""Rewards' columns of the state matrix (spec §5.12): Unlinked (before the genesis: `closeAccounting` and every certificate but
Genesis are `state`) and Normal; Blocked changes nothing for them (a block closes nothing here, see
test_accounting.test_block_leaves_the_accounting_open). Rewards has no pause and no `mismatch` column. Each cell is one call on a
fresh state; the certificates are those of the last ended epoch (epoch 0 at its end)."""
import certs
import contract as cm
import rwenv
from rwenv import K_BLOCK, SRC_MINT, setup


def cells(y):
    """The outcome of each method now: True accepted or the refusal prefix."""
    out = {}

    def run(name, who, method, *args):
        r = y.c.call(who, method, *args)
        out[name] = True if r["ok"] else cm.error_message(r["error"]).split(":")[0]

    def relay(name, cert):
        run(name, y.relayer, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs))
    y.epoch_end(0)
    relay("participation", y.part_cert(0, SRC_MINT, {i: (10, 10) for i in range(y.n)}))
    relay("payees", y.payees_cert(0, 0, [(cm.key("w-matrix-payee"), 5)]))
    relay("decision", y.decision(80, rwenv.K_PARAM, "ownerShare", "0.5"))
    run("close", y.relayer, "closeAccounting", cm.L(0))
    return out


def test_unlinked(deploy, clock):
    c, keys, ms, h, consts = rwenv.deploy_rewards(deploy)
    sg = certs.TestSigner(keys, chain_id=137, bridge=rwenv.REG, vault=rwenv.VAULT)
    who = cm.key("w-matrix")
    c.fails(who, "closeAccounting", cm.L(0), prefix="state")
    for t, f, p in (("Participation", [0, SRC_MINT, certs.payload_hash("")], ""), ("Payees", [0, cm.key("w-n"), certs.payload_hash("")], ""),
                    ("Decision", [1, K_BLOCK, 1, certs.payload_hash(""), certs.payload_hash(""), 0], "|")):
        d = sg.cert(t, f, p)
        c.fails(who, "relay", cm.S(d.type), cm.S(d.fields), cm.S(d.payload), cm.S(d.sigs), prefix="state")
    assert c.get("getAccounting", cm.L(0)) and c.get("getPayout", cm.L(0), cm.I(0)) == ""
    assert c.relay(who, rwenv.genesis_cert(sg, ms, h)) == "applied"


def test_normal(deploy, clock):
    y = setup(deploy, clock)
    assert cells(y) == {"participation": True, "payees": True, "decision": True, "close": "time"}


def test_blocked(deploy, clock):
    y = setup(deploy, clock)
    assert y.decide(1, K_BLOCK) == "applied"
    assert cells(y) == {"participation": True, "payees": True, "decision": True, "close": "time"}
