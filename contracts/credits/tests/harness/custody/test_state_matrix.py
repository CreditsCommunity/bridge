"""Custody's columns of the state matrix (plan Task 23; spec §5.12): Unlinked (before the genesis: relay accepts only
Genesis, `proveFalseSignature` is `state`), Normal, Normal with a pending decision, and Full (history of 2,048 keys, 256+
false claims): every method stays open. Custody has no pause and no block, so those columns are "—" (a block decision is
`state`). Each cell is one call on a fresh state; the getters answer in every column."""
import certs
import cenv
import contract as cm
from cenv import ALICE, EVM, claim_sig, prove_args

PROVER = cm.key("c-prover")
UNITS = 9_000_000


def cells(c, clock, key_i):
    """The outcome of each method now: True accepted or the refusal prefix."""
    out = {}

    def run(name, method, *args, who=None):
        r = c.c.call(who or c.relayer, method, *args)
        out[name] = True if r["ok"] else cm.error_message(r["error"]).split(":")[0]

    nid = int(c.c.get("getNextWithdrawalId"))
    run("burn", "relay", *cenv.relay_args(c.burn_cert(nid, ALICE, 5_000_000)))
    sig = claim_sig(c.signer.keys[key_i], 0, 0, EVM, UNITS)
    run("prove", "proveFalseSignature", *prove_args(0, 0, EVM, UNITS, sig), who=PROVER)
    d = c.decision(70 + key_i, cenv.K_PARAM, "creditsConfirmations", "40", seq=10 + key_i)
    run("decision", "relay", *cenv.relay_args(d))
    return out


def column(**kw):
    base = {"burn": True, "decision": True, "prove": True}
    base.update(kw)
    return base


def test_unlinked(deploy, clock):
    keys, ms, h = cenv.set0(3, "c-member")
    c = deploy("CsUsdcCustody", cenv.consts_for(h))
    s = certs.TestSigner(keys, chain_id=137, bridge=cenv.REG, vault=cenv.VAULT)
    cc = cenv.C(c, s, ms, {}, clock=clock)
    assert cells(cc, clock, 0) == column(burn="state", decision="state", prove="state")


def test_normal(deploy, clock):
    c = cenv.setup(deploy, clock)
    assert c.burn(0, ALICE, 1_000_000) == "applied"
    clock.advance(minutes=10)
    assert cells(c, clock, 0) == column()


def test_normal_with_a_pending_decision(deploy, clock):
    c = cenv.setup(deploy, clock)
    assert c.burn(0, ALICE, 1_000_000) == "applied"
    assert c.decide(1, cenv.K_PARAM, "creditsConfirmations", "20").startswith("applied")
    assert c.decide(2, cenv.K_PARAM, "creditsConfirmations", "12", seq=2).startswith("pending ")
    clock.advance(minutes=10)
    assert cells(c, clock, 1) == column()                        # depth 20 x 10 blocks = 400 s < 600 s: provable


def test_no_block_column(deploy, clock):
    """Custody is no `block` target: the block decision is `state` and nothing changes, so the column does not exist."""
    c = cenv.setup(deploy, clock)
    c.refused(c.decision(1, cenv.K_BLOCK), "state")
    assert c.burn(0, ALICE, 1_000_000) == "applied"
    clock.advance(minutes=10)
    assert cells(c, clock, 2) == column()


def test_full_history_and_claims(deploy, clock):
    """History of 2,048 keys (32 sets of 64) and false claims by 3 early keys: every method stays open."""
    c = cenv.setup(deploy, clock)
    assert c.burn(0, ALICE, 1_000_000) == "applied"
    clock.advance(minutes=10)
    first = c.signer.keys
    signer, nonce = c.signer, 0
    for s in range(32):
        ks = certs.make_keys(64, f"c-full-{s}")
        cert = signer.signer_set(nonce + 1, cenv.members(ks), signers=list(range(2)) if nonce == 0 else list(range(33)))
        assert c.c.relay(c.relayer, cert) == "applied"
        nonce += 1
        signer = certs.TestSigner(ks, chain_id=137, bridge=cenv.REG, vault=cenv.VAULT)
    assert c.c.get("getHistoryInfo") == "2048|3"
    for i in range(3):
        assert cenv.prove(c, PROVER, first[i], 0, UNITS + i) == i
    r = c.c.call(PROVER, "proveFalseSignature", *prove_args(0, 0, EVM, UNITS, claim_sig(ks[0], 0, 0, EVM, UNITS)))
    assert r["ok"] or cm.error_message(r["error"]).startswith("proof")        # open (ks[0] may be one of the 3 that did not fit)
    nid = int(c.c.get("getNextWithdrawalId"))
    assert c.c.relay(c.relayer, signer.cert("Burn", cenv.burn_values(nid, ALICE, 5_000_000), signers=list(range(33)))) == "applied"
