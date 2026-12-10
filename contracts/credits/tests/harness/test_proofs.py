"""Slashing by proof of a false withdrawal signature, the slash reserve and the appeal (§8.8, §16.2C,
D4; Task 11). Claims are signed with eth-account in the vault's EIP-712 domain of the link
(chain 137, bm.DEFAULT_VAULT); Merkle paths are built here, independently of the contract."""
import re
from decimal import Decimal

import pytest

import bridge as bm
import eip712
from bridge import D, I, L, S, b58, key, make_relayers, normal

BOB_EVM = "0x" + "b0" * 20
ZERO_ADDR = "0x" + "00" * 20
TX = "0x" + "a0" * 32


def bucket_size(src: str) -> int:
    return int(re.search(r"static final long WITHDRAWAL_BUCKET = (\d+)L;", src).group(1))


SECP_N = 0xFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141
ROOT_FOLD = 1024                                  # CsUsdcBridge.ROOT_FOLD (an int, not a variant)


def vault_domain():
    return eip712.vault_domain(137, bm.DEFAULT_VAULT)


def sign_claim(account, wid, amount_units, to=BOB_EVM, kind=0) -> str:
    msg = eip712.claim_message(wid, kind, to, amount_units, bytes(32), ZERO_ADDR)
    return "0x" + eip712.sign(account.key, "Claim", msg, vault_domain()).hex()


def leaf(wid, amount_units, to=BOB_EVM) -> bytes:
    return eip712.claim_struct(wid, 0, to, amount_units, bytes(32), ZERO_ADDR)


def k2(a: bytes, b: bytes) -> bytes:
    return eip712.keccak(a + b)


def root_and_path(leaves, index):
    """Root and siblings (bottom first) of a full tree, keccak(left ‖ right)."""
    level, idx, sib = list(leaves), index, []
    while len(level) > 1:
        sib.append(level[idx ^ 1])
        level = [k2(level[i], level[i + 1]) for i in range(0, len(level), 2)]
        idx >>= 1
    return level[0], sib


def path_hex(parts) -> str:
    return "0x" + b"".join(parts).hex()


def prove(b, who, wid, amount, sig, path="", to=BOB_EVM, kind=0):
    return b.call(who, "proveFalseSignature", L(wid), I(kind), S(to), D(amount), S(""), S(""), S(sig), S(path))


def prove_ok(b, who, wid, amount, sig, path="", to=BOB_EVM):
    r = prove(b, who, wid, amount, sig, path, to)
    assert r["ok"], r["error"]
    return r["ret"]


def prove_fails(b, who, wid, amount, sig, path="", to=BOB_EVM, prefix="proof"):
    return b.fails(who, "proveFalseSignature", L(wid), I(0), S(to), D(amount), S(""), S(""), S(sig), S(path),
                   prefix=prefix)


def approve(b, rel, dep_id, to, amount, tx=TX):
    return b.ok(rel.node, "approveMint", L(dep_id), S(b58(to)), D(amount), D("0"), S(tx), S("v1"))


def mint(b, rels, dep_id, to, amount, tx=TX):
    t = b.getj("getThresholds")["t"]
    for i, rel in enumerate(rels[:t]):
        assert approve(b, rel, dep_id, to, amount, tx) == ("minted" if i == t - 1 else f"pending {i + 1}")


def relayer(b, rel):
    return b.getj("getRelayer", L(rel.id))


def beyond(b, rel):
    """(id, signature): rel's signer signs Claim(next + 64, 0, rel's evmWallet, 900 USDC): false at once."""
    wid = int(b.get("getNextWithdrawalId")) + 64
    return wid, sign_claim(rel.evm_signer, wid, 900_000_000, to=rel.evm_wallet.address.lower())


def test_domain_is_the_links(bridge, rels3):
    assert bridge.getj("getLink")["domainSeparator"] == "0x" + eip712.separator(vault_domain()).hex()


def test_false_signature_beyond_margin_slashes(bridge, rels7, alice):
    """§16.2C: R6 (the 7th relayer) signs Claim(next + 64, 0, its own address, 900 USDC); anyone proves it."""
    r6 = rels7[6]
    to = r6.evm_wallet.address.lower()
    nxt = int(bridge.get("getNextWithdrawalId"))
    inside = sign_claim(r6.evm_signer, nxt + 63, 900_000_000, to=to)
    prove_fails(bridge, alice, nxt + 63, "900", inside, to=to)                 # inside the margin (M2)
    wid, sig = beyond(bridge, r6)
    prove_fails(bridge, alice, wid, "900.000001", sig, to=to)                  # other data: another signer
    nonce = bridge.getj("getState")["signerNonce"]
    assert int(prove_ok(bridge, alice, wid, "900", sig, to=to)) == r6.id
    rec = relayer(bridge, r6)
    assert rec["status"] == "Slashed" and rec["bondCs"] == "0.000000"
    res = bridge.getj("getReserve", L(r6.id))
    assert res == {"relayerId": r6.id, "amount": "100000.000000", "proverShare": "10000.000000",
                   "prover": b58(alice), "slashedAt": bridge.get("getTime"), "appealHash": "",
                   "proverProposal": False}
    assert bridge.getj("getThresholds") == {"n": 6, "t": 4, "u": 4, "twoThirds": 4}
    a = bridge.accounts()                                                      # I4 with the reserve
    assert a["reserve"] == "100000.000000" and a["bonds"] == "600000.000000"
    s = bridge.getj("getSignerSet", L(-1))                                     # out of the vault set
    assert s["nonce"] == nonce + 1 and len(s["signers"]) == 6 and r6.evm_signer.address.lower() not in s["signers"]
    prove_fails(bridge, key("carol"), wid, "900", sig, to=to)                  # slashed once
    bridge.fails(r6.node, "approveMint", L(0), S(b58(alice)), D("1"), D("0"), S(TX), S("v1"), prefix="not relayer")


def test_proof_recent_record_mismatch(bridge, clock, rels7, alice):
    """A burn signed with another amount: refused before proofDepth (Decision 11), accepted at it."""
    mint(bridge, rels7, 0, alice, "1000")
    wid = int(bridge.ok(alice, "burnForEvm", D("100"), S(BOB_EVM)))
    depth_ms = bridge.getj("getState")["proofDepth"] * 2000
    r1 = rels7[1]
    honest = sign_claim(r1.evm_signer, wid, 99_950_000)
    false = sign_claim(r1.evm_signer, wid, 50_000_000)
    prove_fails(bridge, alice, wid, "50", false)                               # too recent
    clock.advance(ms=depth_ms - 1)
    prove_fails(bridge, alice, wid, "50", false)
    prove_fails(bridge, alice, wid, "50", false, path="0x" + "00" * 32)        # no path for a recent id
    clock.advance(ms=1)
    prove_fails(bridge, alice, wid, "99.95", honest)                           # the honest signature, never
    assert int(prove_ok(bridge, alice, wid, "50", false)) == r1.id
    assert relayer(bridge, r1)["status"] == "Slashed"


def compacted_flow(b, clock, rels, alice, bucket, burns):
    """burns withdrawals of 5 csUSDC (net 4.95) to BOB_EVM; returns the leaves of every id."""
    per = 1000
    for dep in range((burns * 5) // per + 1):
        mint(b, rels, dep, alice, str(per), tx="0x" + f"{dep:064x}")
    for i in range(burns):
        assert int(b.ok(alice, "burnForEvm", D("5"), S(BOB_EVM))) == i
    return [leaf(i, 4_950_000) for i in range(burns)]


def test_proof_on_compacted_bucket(bridge, clock, rels3, alice):
    """2 x WITHDRAWAL_BUCKET burns compact bucket 0 (its fold still open): R2 signs id 10 with a
    wrong amount; the proof is leaf → bucket root (log2(WITHDRAWAL_BUCKET) siblings)."""
    bucket = bucket_size(bm.source())
    leaves = compacted_flow(bridge, clock, rels3, alice, bucket, 2 * bucket)
    assert bridge.get("getWithdrawal", L(10)) == ""
    root, sib = root_and_path(leaves[:bucket], 10)
    assert bridge.get("getWithdrawalRoot", L(0)) == "0x" + root.hex()
    path = path_hex([leaves[10]] + sib)
    r2 = rels3[2]
    false = sign_claim(r2.evm_signer, 10, 5_000_000)
    honest = sign_claim(r2.evm_signer, 10, 4_950_000)
    prove_fails(bridge, alice, 10, "5", false)                                 # no path
    bad = path_hex([leaves[10]] + sib[:-1] + [leaves[3]])
    prove_fails(bridge, alice, 10, "5", false, path=bad)                       # does not verify
    forged = path_hex([leaf(10, 5_000_000)] + sib)
    prove_fails(bridge, alice, 10, "4.95", honest, path=forged)                # griefing: a forged true leaf
    prove_fails(bridge, alice, 10, "4.95", honest, path=path)                  # the honest signature, never
    prove_fails(bridge, alice, 10, "5", false, path=path_hex([leaves[10]] + sib + sib[:1]))   # wrong length
    assert int(prove_ok(bridge, alice, 10, "5", false, path=path)) == r2.id
    assert relayer(bridge, r2)["status"] == "Slashed"
    s = bridge.getj("getSignerSet", L(-1))
    assert s["nonce"] == 1 and len(s["signers"]) == 2


def test_proof_on_folded_bucket(deploy_variant, clock, alice):
    """D24 with WITHDRAWAL_BUCKET = 2: 2 x 1,024 + 2 burns fold the first 1,024 bucket roots; the
    proof of id 10 is leaf → bucket root (1 sibling) → fold root (10 siblings)."""
    b = deploy_variant({"WITHDRAWAL_BUCKET": "2L"})
    rels = normal(b, clock, 3)
    bucket = 2
    burns = 2 * ROOT_FOLD + 2
    leaves = compacted_flow(b, clock, rels, alice, bucket, burns)
    roots = [root_and_path(leaves[2 * j:2 * j + 2], 0)[0] for j in range(ROOT_FOLD)]
    fold_root, top = root_and_path(roots, 10 // bucket)
    assert b.get("getWithdrawalFoldRoot", L(0)) == "0x" + fold_root.hex()
    assert b.get("getWithdrawalRoot", L(5)) == ""                              # folded: the fold root only
    _, up = root_and_path(leaves[10:12], 0)
    r1 = rels[1]
    false = sign_claim(r1.evm_signer, 10, 5_000_000)
    prove_fails(b, alice, 10, "5", false, path=path_hex([leaves[10]] + up))    # the unfolded format
    assert int(prove_ok(b, alice, 10, "5", false, path=path_hex([leaves[10]] + up + top))) == r1.id


def test_proof_while_paused_and_blocked(bridge, clock, alice):
    """C1: a proof is accepted in every state once linked. A mint-mismatch (full) pause: deposit 0
    is minted by R0, R1 (N = 3, T = 2); after four admissions (N = 7, T = 4) R2-R5 approve other
    data. (The blocked state comes with Task 17: its Gate row is in ProofTest.testGateRows.)"""
    rels = normal(bridge, clock, 3)
    mint(bridge, rels, 0, alice, "100")
    for rel in make_relayers(7)[3:]:
        bm.admit(bridge, clock, rel)
    other = bridge.rels
    answers = [approve(bridge, rel, 0, alice, "101") for rel in other[2:6]]
    assert answers[-1] == "mismatch"
    p = bridge.getj("getState")["pause"]
    assert p["on"] and p["full"]
    r6 = other[6]
    wid, sig = beyond(bridge, r6)
    assert int(prove_ok(bridge, alice, wid, "900", sig, to=r6.evm_wallet.address.lower())) == r6.id
    bridge.ok(r6.node, "appeal", S("0x" + "ab" * 32))                          # appeal while paused too
    assert bridge.getj("getReserve", L(r6.id))["appealHash"] == "0x" + "ab" * 32


def test_rotated_old_key_still_provable(bridge, rels3, alice):
    """M1: a signature of a rotated key is proven while the relayer holds its bond."""
    r0 = rels3[0]
    old = r0.evm_signer
    new = bm.Account.from_key(eip712.keccak(text="R0:rotated"))
    nonce = relayer(bridge, r0)["bindNonce"]
    w, s = bm.bind_sigs(r0, nonce, evm_signer=new)
    bridge.ok(r0.node, "rotateSigner", S(new.address.lower()), S(w), S(s))
    assert relayer(bridge, r0)["evmSigner"] == new.address.lower()
    wid, _ = beyond(bridge, r0)
    sig = sign_claim(old, wid, 900_000_000, to=r0.evm_wallet.address.lower())
    assert int(prove_ok(bridge, alice, wid, "900", sig, to=r0.evm_wallet.address.lower())) == r0.id
    assert relayer(bridge, r0)["status"] == "Slashed"
    nobody = bm.Account.from_key(eip712.keccak(text="not a relayer"))
    prove_fails(bridge, alice, wid, "900", sign_claim(nobody, wid, 900_000_000))   # not in signerHistory


def test_prover_cannot_be_slashed_relayer(bridge, rels7):
    r5 = rels7[5]
    to = r5.evm_wallet.address.lower()
    wid, sig = beyond(bridge, r5)
    prove_fails(bridge, r5.node, wid, "900", sig, to=to)                       # its node wallet
    prove_fails(bridge, r5.csreturn, wid, "900", sig, to=to)                   # its csReturn
    high_s = sig[:66] + hex(SECP_N - int(sig[66:130], 16))[2:].rjust(64, "0") + (
        "1b" if sig[130:] == "1c" else "1c")
    prove_fails(bridge, key("carol"), wid, "900", high_s, to=to)               # high s: no signer
    prove_fails(bridge, key("carol"), wid, "900", "0x12", to=to)               # malformed
    assert int(prove_ok(bridge, rels7[0].node, wid, "900", sig, to=to)) == r5.id   # another relayer may
    assert bridge.getj("getReserve", L(r5.id))["prover"] == b58(rels7[0].node)


def test_appeal_within_30_days(bridge, clock, rels7, alice):
    r5, r6 = rels7[5], rels7[6]
    bridge.fails(r5.node, "appeal", S("0x" + "ab" * 32), prefix="state")      # not slashed
    for r in (r5, r6):
        wid, sig = beyond(bridge, r)
        prove_ok(bridge, alice, wid, "900", sig, to=r.evm_wallet.address.lower())
    clock.advance(days=29)
    bridge.fails(r5.node, "appeal", S("0x12"), prefix="mismatch")
    bridge.ok(r5.node, "appeal", S("0x" + "ab" * 32))
    bridge.fails(r5.node, "appeal", S("0x" + "cd" * 32), prefix="state")      # once
    assert bridge.getj("getReserve", L(r5.id))["appealHash"] == "0x" + "ab" * 32
    clock.advance(days=2)
    bridge.fails(r6.node, "appeal", S("0x" + "ab" * 32), prefix="time")
    # N10: the automatic pay-prover proposal (Task 16 stub) 30 days after a slash without appeal
    assert bridge.ok(alice, "updateStatus", L(r6.id)) == "Slashed"
    assert bridge.getj("getReserve", L(r6.id))["proverProposal"] is True
    # Task 18 (N10): r5 appealed and no reserve proposal concerns it: compacted 30 days after the slash
    # by the same lazy update (r6 is kept: its pay-prover proposal is open); the reserve stays in the total
    bridge.fails(alice, "updateStatus", L(r5.id), prefix="state")
    assert bridge.get("getReserve", L(r5.id)) == ""
    assert bridge.get("getRelayer", L(r5.id)) == ""
    a = bridge.accounts()
    assert a["reserve"] == "200000.000000"


NEW_VAULT = "0x" + "22" * 20
FALLBACK = "0x" + "33" * 20


def sign_claim1(account, wid, amount_units, credits_to: bytes, to=NEW_VAULT, fallback=FALLBACK) -> str:
    msg = eip712.claim_message(wid, 1, to, amount_units, credits_to, fallback)
    return "0x" + eip712.sign(account.key, "Claim", msg, vault_domain()).hex()


def prove1(b, who, wid, amount, credits_to: bytes, sig, to=NEW_VAULT, fallback=FALLBACK, path=""):
    return b.call(who, "proveFalseSignature", L(wid), I(1), S(to), D(amount), S(b58(credits_to)), S(fallback),
                  S(sig), S(path))


def test_kind1_proofs(bridge, clock, rels7, alice):
    """Kind 1 (migration) claims, signed with eth-account: a false-amount kind-1 claim is proven; an
    honest kind-1 signature (one that names the recorded data, or an id inside the margin) is never.
    Recorded kind-1 withdrawals need migrate (Task 17): ProofTest.testKind1RecordHonestAndFalse
    covers the honest kind-1 record kept and compacted."""
    mint(bridge, rels7, 0, alice, "1000")
    wid = int(bridge.ok(alice, "burnForEvm", D("100"), S(BOB_EVM)))           # a kind-0 record 99.95
    clock.advance(ms=bridge.getj("getState")["proofDepth"] * 2000)
    r2, r3 = rels7[2], rels7[3]
    nxt = int(bridge.get("getNextWithdrawalId"))
    inside = sign_claim1(r2.evm_signer, nxt + 10, 99_950_000, alice)
    r = prove1(bridge, key("carol"), nxt + 10, "99.95", alice, inside)          # inside the margin: honest
    assert not r["ok"] and bm.error_message(r["error"]).startswith("proof")
    # kind 1 with another amount for the recorded id: false (the record is kind 0, 99.95)
    false = sign_claim1(r3.evm_signer, wid, 500_000_000, alice)
    r = prove1(bridge, key("carol"), wid, "500", alice, false, path="0x" + "00" * 32)   # no path when kept
    assert not r["ok"] and bm.error_message(r["error"]).startswith("proof")
    r = prove1(bridge, key("carol"), wid, "500", alice, false)
    assert r["ok"], r["error"]
    assert int(r["ret"]) == r3.id and relayer(bridge, r3)["status"] == "Slashed"
    # kind 1 beyond the margin, signed with a high amount: false at once
    far = nxt + 64
    sig = sign_claim1(r2.evm_signer, far, 900_000_000, alice)
    bad = prove1(bridge, key("carol"), far, "900", key("bob"), sig)             # other creditsTo: another signer
    assert not bad["ok"] and bm.error_message(bad["error"]).startswith("proof")
    r = prove1(bridge, key("carol"), far, "900", alice, sig)
    assert r["ok"], r["error"]
    assert int(r["ret"]) == r2.id
    assert bridge.accounts()["reserve"] == "200000.000000"


def test_huge_amount_refused_fast(bridge, rels3, alice):
    """Fix round 1: an amount whose rescaling would cost seconds is refused from its magnitude."""
    r0 = rels3[0]
    sig = sign_claim(r0.evm_signer, 100, 1)
    for amount in ("1e5000000", "1e-5000000", "1E+2147483647"):
        prove_fails(bridge, alice, 100, amount, sig, prefix="amount")
        bridge.fails(alice, "transfer", S(b58(key("bob"))), D(amount), prefix="amount")
        bridge.fails(alice, "burnForEvm", D(amount), S(BOB_EVM), prefix="amount")
