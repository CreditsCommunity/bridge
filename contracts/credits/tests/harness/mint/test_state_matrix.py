"""Mint's columns of the state matrix (plan Task 21; spec §5.12): Unlinked (before the genesis: every method `state`),
Normal, `mismatch` (`mint` `paused`, everything else open) and Blocked (`mint` for ids below the block limit once the
withdrawOnly view is attested, `blocked` above it and before it is attested; `reportMintSigs`, VaultView and Decision
open). Mint has no pause: the Paused and Full pause columns are "—". Each cell is one call on a fresh state."""
import certs
import contract as cm
import menv

ALICE = menv.TO


def ready(deploy, clock):
    """Linked Mint with deposits 0 (minted) and ids 1.. free; the window is open to id 19."""
    m = menv.setup(deploy, clock)
    assert m.view(next_deposit=20, clock=clock) == "applied"
    assert m.mint(0, ALICE, 5_000_000) == "applied"
    return m


def cells(m, clock):
    """The outcome of each method now, run in a fixed order: True accepted or the refusal prefix. A `mint` of id 2 is
    one that reaches the gate; the vault view and the decision are fresh each time."""
    out = {}

    def run(name, method, *args):
        r = m.c.call(m.relayer, method, *args)
        out[name] = True if r["ok"] else cm.error_message(r["error"]).split(":")[0]

    run("mint", "mint", *menv.mint_args(m.cert(2, ALICE, 5_000_000)))
    run("report", "reportMintSigs", *menv.mint_args(m.cert(0, ALICE, 5_000_000, signers=[2])))
    clock.advance(hours=1)
    v = m.signer.cert("VaultView", [clock.now // 3_600_000, 0, 20, 10 ** 12, 10 ** 12, 0, False, 0])
    run("view", "relay", cm.S(v.type), cm.S(v.fields), cm.S(v.payload), cm.S(v.sigs))
    d = m.decision(90, menv.K_PARAM, "swapFee", "0.0005")
    run("decision", "relay", cm.S(d.type), cm.S(d.fields), cm.S(d.payload), cm.S(d.sigs))
    return out


def column(**kw):
    base = {"mint": True, "report": True, "view": True, "decision": True}
    base.update(kw)
    return base


def test_unlinked(deploy, clock):
    keys, ms, h = menv.set0(3)
    c = deploy("CsUsdcMint", menv.consts_for(h))
    signer = certs.TestSigner(keys, chain_id=137, bridge=menv.REG, vault=menv.VAULT)
    cert = signer.cert("Mint", [0, ALICE, 5_000_000, 0, menv.tx_hash(0)])
    c.fails(cm.key("m-r"), "mint", *menv.mint_args(cert), prefix="state")
    c.fails(cm.key("m-r"), "reportMintSigs", *menv.mint_args(cert), prefix="state")
    d = signer.cert("Decision", [1, menv.K_BLOCK, 1, certs.payload_hash(""), certs.payload_hash(""), 0], "|")
    c.fails(cm.key("m-r"), "relay", cm.S(d.type), cm.S(d.fields), cm.S(d.payload), cm.S(d.sigs), prefix="state")
    assert c.get("getMismatch") == ""
    assert c.get("getParticipation", cm.L(0)) == ""
    c.get("getFlag", cm.S(cm.b58(cm.key("m-x"))), cm.I(8))
    assert c.relay(cm.key("m-relayer"), menv.genesis_cert(signer, ms, h)) == "applied"


def test_normal(deploy, clock):
    m = ready(deploy, clock)
    assert cells(m, clock) == column()


def test_mismatch(deploy, clock):
    m = ready(deploy, clock)
    assert m.other(0, ALICE, 5_000_000, [0, 1]) == "mismatch"
    got = cells(m, clock)
    assert got == column(mint="paused"), got


def test_blocked(deploy, clock):
    """Blocked, no withdrawOnly view attested yet: every method open (the limit is not known). Once the view is
    attested `mint` works for ids below its blockedDepositId (id 2 below 4) and is `blocked` at or above it."""
    m = ready(deploy, clock)
    assert m.decide(1, menv.K_BLOCK, executed_at=clock.now) == "applied"
    got = cells(m, clock)
    assert got == column(), got
    m = ready(deploy, clock)
    assert m.decide(1, menv.K_BLOCK, executed_at=clock.now) == "applied"
    clock.advance(hours=1)
    assert m.view(withdraw_only=True, blocked_id=4, next_deposit=20, clock=clock) == "applied"
    clock.advance(hours=1)
    got = cells(m, clock)
    assert got == column(), got
    m.refused(m.cert(5, ALICE, 5_000_000), "blocked")
    assert m.c.get("getState").split("|")[4] == "4"
