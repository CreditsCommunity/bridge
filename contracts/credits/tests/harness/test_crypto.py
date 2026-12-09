"""Encodings and crypto of CsUsdcBridge (Task 2): EIP-712 getters against eth-account, secp256k1
recovery, and the vault's shared vectors (testvectors/eip712.json, read only).

Every input is deterministic: the official and community runs must produce the same trace."""
import json
import os
import time
from decimal import Decimal

import eip712
from bridge import D, I, L, S, b58, key
from eth_account import Account
from eth_utils import keccak

BOB_EVM = "0x0000000000000000000000000000000000000b0b"
ZERO_ADDR = eip712.ZERO_ADDR
HALF_N = 0x7FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF5D576E7357A4501DDFE92F46681B20A0
N = 0xFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141


def hx(b):
    return "0x" + bytes(b).hex()


def usdc(units):
    return D(str(Decimal(int(units)).scaleb(-6)))


def bind_args(r, nonce):
    return (S(b58(r.node)), S(r.evm_wallet.address.lower()), S(r.evm_signer.address.lower()), S(b58(r.csreturn)),
            L(nonce))


def test_claim_hash_matches_eth_account(bridge):          # §16.1 step 9: Claim(0, 0, 0xBob, 199950000, 0, 0)
    ref = eip712.claim_struct(0, 0, BOB_EVM, 199_950_000, b"\0" * 32, ZERO_ADDR)
    assert bridge.get("claimHash", L(0), I(0), S(BOB_EVM), D("199.95"), S(""), S("")) == "0x" + ref.hex()


def test_claim_hash_kind1(bridge):                         # creditsTo and fallback filled
    to32 = key("claim-kind1-credits-to")
    fallback = "0x000000000000000000000000000000000000fa11"
    ref = eip712.claim_struct(7, 1, BOB_EVM, 5_000_000, to32, fallback)
    assert bridge.get("claimHash", L(7), I(1), S(BOB_EVM), D("5"), S(b58(to32)), S(fallback)) == hx(ref)
    r = bridge.contract.get("claimHash", L(7), I(0), S(BOB_EVM), D("5"), S(b58(to32)), S(""))
    assert not r["ok"] and "address" in r["error"]          # kind 0 takes "" for creditsTo and fallback
    r = bridge.contract.get("claimHash", L(7), I(1), S(BOB_EVM), D("5"), S(b58(to32)), S(ZERO_ADDR))
    assert not r["ok"] and "address" in r["error"]


def test_bind_digest_matches_and_recovers(bridge, rel):   # full digest equals eth-account's; Secp recovers evm_wallet
    contract = bridge.contract.address
    ref = eip712.bind_digest(rel.node, rel.evm_wallet.address, rel.evm_signer.address, rel.csreturn, 137, contract, 0)
    got = bridge.get("bindDigest", *bind_args(rel, 0))
    assert got == hx(ref)
    msg = eip712.bind_message(rel.node, rel.evm_wallet.address, rel.evm_signer.address, rel.csreturn, 137, contract, 0)
    for acct in (rel.evm_wallet, rel.evm_signer):
        sig = eip712.sign(acct.key, "Bind", msg, eip712.bind_domain(137))
        assert bridge.get("recover", S(got), S(hx(sig))) == acct.address.lower()
    r = bridge.contract.get("bindDigest", S(b58(rel.node)), S(rel.evm_wallet.address), S(rel.evm_signer.address.lower()),
                            S(b58(rel.csreturn)), L(0))
    assert not r["ok"] and "address" in r["error"]          # checksummed (mixed case) address refused


def test_bind_digest_live_80002(rel, deploy_variant):     # the getters at the live harness address, chainId 80002
    b = deploy_variant({"EVM_CHAIN_ID": "80002L"})
    contract = b.contract.address
    for nonce, arg in ((0, 0), (1, 1), (2 ** 64 - 1, -1)):
        ref = eip712.bind_digest(rel.node, rel.evm_wallet.address, rel.evm_signer.address, rel.csreturn, 80002,
                                 contract, nonce)
        assert b.get("bindDigest", *bind_args(rel, arg)) == hx(ref)
        assert b.get("leaveDigest", S(b58(rel.node)), L(arg)) == hx(eip712.leave_digest(rel.node, 80002, contract, nonce))


def test_leave_digest_matches(bridge, rel):
    contract = bridge.contract.address
    got = bridge.get("leaveDigest", S(b58(rel.node)), L(3))
    assert got == hx(eip712.leave_digest(rel.node, 137, contract, 3))
    sig = eip712.sign(rel.evm_wallet.key, "Leave", eip712.leave_message(rel.node, 137, contract, 3),
                      eip712.bind_domain(137))
    assert bridge.get("recover", S(got), S(hx(sig))) == rel.evm_wallet.address.lower()


def test_pause_hash_matches(bridge):
    assert bridge.get("pauseHash", L(10), L(1_800_000_000)) == hx(eip712.pause_struct(10, 1_800_000_000))
    assert bridge.get("pauseHash", L(-1), L(-1)) == hx(eip712.pause_struct(2 ** 64 - 1, 2 ** 64 - 1))


def test_secp_50_random_signatures(bridge):                # like probes/executor/sig_probe.py: all recovered, high-s → ""
    for i in range(50):                                    # deterministic "random" keys and digests
        acct = Account.from_key(keccak(text=f"secp-probe-key-{i}"))
        digest = keccak(text=f"secp-probe-digest-{i}")
        sig = bytes(Account.unsafe_sign_hash(digest, acct.key).signature)
        assert bridge.get("recover", S(hx(digest)), S(hx(sig))) == acct.address.lower(), i
        if i % 10 == 0:
            s = int.from_bytes(sig[32:64], "big")
            assert s <= HALF_N
            high = sig[:32] + (N - s).to_bytes(32, "big") + bytes([55 - sig[64]])
            assert bridge.get("recover", S(hx(digest)), S(hx(high))) == ""
    r = bridge.contract.get("recover", S("0x1234"), S("0x" + "00" * 65))
    assert not r["ok"] and "signature" in r["error"]


def test_vault_vectors_match(bridge):
    with open(eip712.VAULT_VECTORS) as f:
        data = json.load(f)
    claims = pauses = sigs = high = 0
    for v in data["vectors"]:
        m = v["message"]
        if v["primaryType"] == "Claim":
            wid = int(m["withdrawalId"])
            wid_arg = wid if wid < 2 ** 63 else wid - 2 ** 64     # 2^64-1 as L(-1), Decision 29
            kind = int(m["kind"])
            credits_to = "" if kind == 0 else b58(bytes.fromhex(m["creditsTo"][2:]))
            fallback = "" if kind == 0 else m["fallback"]
            got = bridge.get("claimHash", L(wid_arg), I(kind), S(m["to"]), usdc(m["amount"]), S(credits_to), S(fallback))
            assert got == v["structHash"], v["name"]
            claims += 1
        elif v["primaryType"] == "Pause":
            assert bridge.get("pauseHash", L(int(m["nonce"])), L(int(m["deadline"]))) == v["structHash"]
            pauses += 1
        for sg in v["signatures"]:
            got = bridge.get("recover", S(v["digest"]), S(sg["sig"]))
            if sg["valid"]:
                assert got == sg["signer"], (v["name"], sg["key"])
                sigs += 1
            else:
                assert got == "", (v["name"], sg["key"])
                high += 1
    assert claims == 3 and pauses == 1 and high == 1 and sigs > 0


T_MAX = 7                      # the largest threshold T = max(2, min(floor(N/2)+1, 7))
RECOVER_CALL_BOUND_MS = 500    # half of the §5.11 per-call bound of 1 s


def test_secp_t_signatures_one_call_timed(bridge, request):
    """T = 7 recoveries inside ONE executor call (what a threshold proof costs), timed per call."""
    digest = keccak(text="secp-timing-digest")
    accts = [Account.from_key(keccak(text=f"secp-timing-key-{i}")) for i in range(T_MAX)]
    sigs = b"".join(bytes(Account.unsafe_sign_hash(digest, a.key).signature) for a in accts)
    expected = ",".join(a.address.lower() for a in accts)
    times = []
    for _ in range(5):                                     # the first call is the coldest
        t0 = time.perf_counter()
        got = bridge.get("recoverMany", S(hx(digest)), S(hx(sigs)))
        times.append((time.perf_counter() - t0) * 1000)
        assert got == expected
    report = f"recoverMany x{T_MAX} per call (ms): " + ", ".join(f"{t:.1f}" for t in times)
    print(report)
    trace_dir = request.config.getoption("--trace-dir")
    if trace_dir:
        os.makedirs(os.path.join(trace_dir, "timings"), exist_ok=True)
        with open(os.path.join(trace_dir, "timings", "secp.txt"), "w") as f:
            f.write(report + "\n")
    assert max(times) < RECOVER_CALL_BOUND_MS, report
    r = bridge.contract.get("recoverMany", S(hx(digest)), S(hx(sigs * 3)))      # 21 > 16
    assert not r["ok"] and "signature" in r["error"]


def test_recover_v_must_be_27_or_28(bridge):
    """Like the vault (OpenZeppelin tryRecover, ecrecover): v 0/1 or any other value recovers nothing."""
    acct = Account.from_key(keccak(text="secp-v-key"))
    digest = keccak(text="secp-v-digest")
    sig = bytes(Account.unsafe_sign_hash(digest, acct.key).signature)
    assert sig[64] in (27, 28)
    assert bridge.get("recover", S(hx(digest)), S(hx(sig))) == acct.address.lower()
    for v in (sig[64] - 27, 29, 0, 1, 255):
        assert bridge.get("recover", S(hx(digest)), S(hx(sig[:64] + bytes([v])))) == "", v


# Root of withdrawal bucket 0 when withdrawal i (0..1023) is Claim(i, 0, BOB, (i + 1) csUSDC, 0, 0): the same
# constant is pinned in tests/unit/WithdrawalsTest.ROOT_REF_1024, which compacts 2,048 records in Withdrawals.
WITHDRAWAL_ROOT_REF_1024 = "0x685d1a55615c17c7e2fc4db8ddd8eb2901750837ad7c885cc9cfc7d19ea242e0"
# The same for the first 256 withdrawals: WITHDRAWAL_BUCKET = 256 (D24), WithdrawalsTest.ROOT_REF_256.
WITHDRAWAL_ROOT_REF_256 = "0xf4176087e195986e4f479d1b3b37b95e052e6d2b646c2e42b3a6217abe0446f1"


def merkle_root(leaves):
    """Reference Merkle root (§5.11, Decision 13): keccak(left ‖ right), odd last node promoted."""
    level = [bytes(x) for x in leaves]
    while len(level) > 1:
        level = [keccak(level[i] + level[i + 1]) if i + 1 < len(level) else level[i] for i in range(0, len(level), 2)]
    return level[0]


def test_withdrawal_root_reference(bridge):
    """The contract's claim hashes are eth-account's, and the bucket root of those 1,024 hashes, computed by
    an independent Python Merkle, is the root the Java Withdrawals compaction produces (unit test pin)."""
    leaves = [eip712.claim_struct(i, 0, BOB_EVM, (i + 1) * 10 ** 6, b"\0" * 32, ZERO_ADDR) for i in range(1024)]
    for i in (0, 1, 511, 1023):
        assert bridge.get("claimHash", L(i), I(0), S(BOB_EVM), usdc((i + 1) * 10 ** 6), S(""), S("")) == hx(leaves[i])
    assert hx(merkle_root(leaves)) == WITHDRAWAL_ROOT_REF_1024
    assert hx(merkle_root(leaves[:256])) == WITHDRAWAL_ROOT_REF_256
    # the reference also agrees with CryptoTest's pinned small trees (leaf(i) = keccak(byte i))
    small = [keccak(bytes([i])) for i in range(4)]
    assert hx(merkle_root(small)) == "0xdd5115b5dcca3db0bffa31064a0d21f21362cd02e1263e47d69e38bbeec1d359"
    assert hx(merkle_root(small[:3])) == "0x16b3b61bbefc0f3ab09b396055fb28c3993e2deea748b4f4721866e1a2ed05eb"


def test_withdrawal_getters_before_any_burn(bridge, alice):
    """Fresh contract: no record, no root; burnForEvm is closed until Normal (Task 8 links the vault)."""
    assert bridge.get("getNextWithdrawalId") == 0
    assert bridge.get("getWithdrawal", L(0)) == ""
    assert bridge.get("getWithdrawalsFrom", L(0), I(100)) == "[]"
    assert bridge.get("getWithdrawalRoot", L(0)) == ""
    bridge.fails(alice, "burnForEvm", D("10"), S(BOB_EVM), prefix="state")
