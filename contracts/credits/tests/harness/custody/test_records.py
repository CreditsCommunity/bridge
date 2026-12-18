"""Custody's withdrawal records (plan Task 22; spec §5.6.2, D24): `relay` of a Burn certificate at a majority, strictly
in id order, creates the record the vault will pay; the claim hash is recomputed from the record and is the vault's
`hashStruct(Claim)`; 256-511 records are kept, older ones fold into bucket roots and fold roots; `creditsConfirmations`
is the only `param` key; Custody has no pause and no block."""
import pathlib

import certs
import cenv
import contract as cm
import eip712
from eth_utils import keccak

ALICE, BOB = cenv.ALICE, cm.key("c-bob")
EVM = cenv.EVM
EVM2 = "0x" + "ab" * 20


def claim_leaf(w, kind, to, units, credits_to=bytes(32), fallback=cenv.ZERO20):
    return eip712.claim_struct(w, kind, to, units, credits_to, fallback)


def merkle(leaves):
    level = list(leaves)
    while len(level) > 1:
        level = [keccak(level[i] + level[i + 1]) for i in range(0, len(level), 2)]
    return level[0]


def test_burn_majority_strict(deploy, clock):
    """N = 14: majority 8. 7 signatures are `signature`, 8 apply; ids strictly in order: a repeat or a lower id is `done`,
    a gap is `state`; a refused call changes nothing."""
    c = cenv.setup(deploy, clock, n=14)
    c.refused(c.burn_cert(0, ALICE, 5_000_000, signers=list(range(7))), "signature")
    assert c.c.get("getNextWithdrawalId") == 0
    assert c.burn(0, ALICE, 5_000_000, signers=list(range(8))) == "applied"
    assert c.c.get("getNextWithdrawalId") == 1
    c.refused(c.burn_cert(0, ALICE, 5_000_000), "done")
    c.refused(c.burn_cert(0, BOB, 6_000_000), "done")
    c.refused(c.burn_cert(2, ALICE, 5_000_000), "state")          # a gap
    c.refused(c.burn_cert(1, ALICE, 5_000_000, signers=list(range(7))), "signature")
    assert c.burn(1, BOB, 7_000_000, signers=list(range(6, 14))) == "applied"
    assert c.c.get("getCertDone", cm.S("Burn"), cm.S("1")) == "applied"
    assert c.c.get("getCertDone", cm.S("Burn"), cm.S("2")) == "none"


def test_record_hash_equals_vault_claim(deploy, clock):
    """The record's hash, getWithdrawal's last field and claimHash(...) all equal the vault's hashStruct(Claim) for kind 0
    and kind 1 (the Solidity type string is the one the reference hashes)."""
    sol = (pathlib.Path(__file__).resolve().parents[4] / "evm" / "src" / "lib" / "VaultTypes.sol").read_text()
    assert 'keccak256("Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)")' in sol
    c = cenv.setup(deploy, clock)
    ct, fb = cm.key("c-credits-to"), "0x" + "fb" * 20
    assert c.burn(0, ALICE, 12_345_678) == "applied"
    assert c.burn(1, BOB, 9_223_372_036_854_775_807, to=EVM2, kind=1, credits_to=ct, fallback=fb) == "applied"
    r0, r1 = c.record(0), c.record(1)
    assert r0["hash"] == "0x" + claim_leaf(0, 0, EVM, 12_345_678).hex()
    assert r1["hash"] == "0x" + claim_leaf(1, 1, EVM2, 9_223_372_036_854_775_807, ct, fb).hex()
    assert (r0["kind"], r0["from"], r0["to"], r0["creditsTo"], r0["fallback"], r0["amount"], r0["time"]) == (
        "0", cm.b58(ALICE), EVM, "", "", "12.345678", str(clock.now))
    assert (r1["kind"], r1["from"], r1["to"], r1["creditsTo"], r1["fallback"], r1["amount"]) == (
        "1", cm.b58(BOB), EVM2, cm.b58(ct), fb, "9223372036854.775807")
    assert c.c.get("claimHash", cm.L(0), cm.I(0), cm.S(EVM), cm.D("12.345678"), cm.S(""), cm.S("")) == r0["hash"]
    assert c.c.get("claimHash", cm.L(1), cm.I(1), cm.S(EVM2), cm.D("9223372036854.775807"), cm.S(cm.b58(ct)),
                   cm.S(fb)) == r1["hash"]
    lines = c.c.gett("getWithdrawalsFrom", cm.L(0), cm.I(10))
    assert [x.split("|")[0] for x in lines] == ["0", "1"]


def test_record_hash_recomputed_net_le_0_refused(deploy, clock):
    """The leaf is recomputed from the record's own fields: a Burn of net 0 is `amount`, a kind-0 Burn with creditsTo or a
    fallback and a kind-1 Burn without them are `mismatch`; nothing is recorded."""
    c = cenv.setup(deploy, clock)
    c.refused(c.burn_cert(0, ALICE, 0), "amount")
    c.refused(c.burn_cert(0, ALICE, 5_000_000, credits_to=cm.key("x")), "mismatch")
    c.refused(c.burn_cert(0, ALICE, 5_000_000, fallback="0x" + "fb" * 20), "mismatch")
    c.refused(c.burn_cert(0, ALICE, 5_000_000, kind=1), "mismatch")
    c.refused(c.burn_cert(0, ALICE, 5_000_000, kind=1, credits_to=cm.key("x")), "mismatch")
    c.refused(c.burn_cert(0, ALICE, 5_000_000, kind=2), "mismatch")
    assert c.c.get("getNextWithdrawalId") == 0
    assert c.record(0) is None
    assert c.burn(0, ALICE, 1) == "applied"                         # the smallest unit
    assert c.record(0)["amount"] == "0.000001"
    assert c.c.get("claimHash", cm.L(0), cm.I(0), cm.S(EVM), cm.D("0.000001"), cm.S(""), cm.S("")) == c.record(0)["hash"]


def test_compaction_buckets_folds_and_limit(deploy, clock):
    """Variant WITHDRAWAL_BUCKET = 4: a bucket root exists when its last record is created, the oldest 4 records are
    compacted when 8 are kept (4-7 kept in full at any time), and a fold is 1,024 buckets (none yet). The folds and the
    `limit` are in test_folds_and_limit_by_patch."""
    c = cenv.setup(deploy, clock, WITHDRAWAL_BUCKET="4")
    for w in range(7):
        assert c.burn(w, ALICE, 1_000_000 + w) == "applied"
    assert c.record(0) is not None                                    # 7 records: all kept, one complete bucket
    assert c.c.get("getWithdrawalRoot", cm.L(0)) == "0x" + merkle(
        [claim_leaf(w, 0, EVM, 1_000_000 + w) for w in range(4)]).hex()
    assert c.c.get("getWithdrawalRoot", cm.L(1)) == ""                # bucket 1 not complete
    assert c.burn(7, ALICE, 1_000_007) == "applied"                   # 8 records: the oldest 4 are compacted
    assert [c.record(w) is None for w in range(8)] == [True] * 4 + [False] * 4
    assert c.c.get("getWithdrawalRoot", cm.L(1)) == "0x" + merkle(
        [claim_leaf(w, 0, EVM, 1_000_000 + w) for w in range(4, 8)]).hex()
    assert c.c.get("getWithdrawalFoldRoot", cm.L(0)) == ""            # a fold is 1,024 buckets by default
    assert c.c.gett("getWithdrawalsFrom", cm.L(0), cm.I(100))[0].split("|")[0] == "4"
    for w in range(8, 4 * 8):
        c.burn(w, ALICE, 1_000_000 + w)
    assert c.c.get("getNextWithdrawalId") == 32
    kept = [int(x.split("|")[0]) for x in c.c.gett("getWithdrawalsFrom", cm.L(0), cm.I(100))]
    assert 4 <= len(kept) < 8 and kept[-1] == 31                      # 4-7 kept in full at any time


def test_folds_and_limit_by_patch(deploy, clock):
    """Folds of 2 bucket roots, at most 2 folds (a text patch of the two constants on the bucket-4 build): the fold root
    is keccak(left ‖ right) of its two bucket roots, the bucket roots drop, the 17th record is `limit` and changes nothing."""
    both = ("static final int ROOT_FOLD = 1024;\n        static final int MAX_FOLDS = 256;",
            "static final int ROOT_FOLD = 2;\n        static final int MAX_FOLDS = 2;")
    c = cenv.setup(deploy, clock, WITHDRAWAL_BUCKET="4", patch=both)
    for w in range(16):
        assert c.burn(w, ALICE, 1_000_000 + w) == "applied"
    leaves = [claim_leaf(w, 0, EVM, 1_000_000 + w) for w in range(16)]
    broots = [merkle(leaves[4 * b:4 * b + 4]) for b in range(4)]
    assert c.c.get("getWithdrawalFoldRoot", cm.L(0)) == "0x" + merkle(broots[0:2]).hex()
    assert c.c.get("getWithdrawalFoldRoot", cm.L(1)) == "0x" + merkle(broots[2:4]).hex()
    assert c.c.get("getWithdrawalFoldRoot", cm.L(2)) == ""
    for b in range(4):
        assert c.c.get("getWithdrawalRoot", cm.L(b)) == ""             # folded: only the fold root remains
    c.refused(c.burn_cert(16, ALICE, 1_000_016), "limit")
    assert c.c.get("getNextWithdrawalId") == 16


def test_default_bucket_256_keeps_256_to_511(deploy, clock):
    """The deployed bucket: after 512 records ids 0-255 are the first bucket root and 256-511 are kept (256 in full)."""
    c = cenv.setup(deploy, clock)
    for w in range(512):
        assert c.burn(w, ALICE, 1_000_000 + w, signers=[0, 1]) == "applied"
    assert c.record(255) is None and c.record(256) is not None and c.record(511) is not None
    leaves = [claim_leaf(w, 0, EVM, 1_000_000 + w) for w in range(256)]
    assert c.c.get("getWithdrawalRoot", cm.L(0)) == "0x" + merkle(leaves).hex()
    assert c.c.get("getWithdrawalRoot", cm.L(1)) == "0x" + merkle(
        [claim_leaf(w, 0, EVM, 1_000_000 + w) for w in range(256, 512)]).hex()
    assert len(c.c.gett("getWithdrawalsFrom", cm.L(0), cm.I(100))) == 100


def test_burn_applies_in_every_state(deploy, clock):
    """Custody has no pause and is no block target: a Burn applies with a decision pending, after a refused block, after a
    creditsConfirmations change; before the genesis it is `state`; the getters answer in every state."""
    keys, ms, h = cenv.set0(3, "c-member")
    c0 = deploy("CsUsdcCustody", cenv.consts_for(h))
    s = certs.TestSigner(keys, chain_id=137, bridge=cenv.REG, vault=cenv.VAULT)
    c0.fails(cm.key("r"), "relay", *cenv.relay_args(s.cert("Burn", cenv.burn_values(0, ALICE, 5_000_000))), prefix="state")
    assert c0.get("getState") == "0|-1|-1|0"
    c = cenv.setup(deploy, clock)
    assert c.decide(1, cenv.K_PARAM, "creditsConfirmations", "5000") .startswith("applied")
    assert c.decide(2, cenv.K_PARAM, "creditsConfirmations", "30", seq=2).startswith("pending ")
    c.refused(c.decision(3, cenv.K_BLOCK), "state")
    assert c.burn(0, ALICE, 5_000_000) == "applied"
    assert c.burn(1, BOB, 5_000_000) == "applied"
    clock.advance(days=8)
    assert c.burn(2, ALICE, 5_000_000) == "applied"                  # the pending one applied by this call's lazy step
    assert c.params()[0] == 30


def test_param_credits_confirmations_proof_depth(deploy, clock):
    """`param` creditsConfirmations: 10 initially, proofDepth = max(100, 10 x it) blocks of 2 s (200 s); a higher value
    applies at once, a lower one after 7 days; 10 to 10,000 (`cap`); a whole number (`mismatch`); no other key (`state`)."""
    c = cenv.setup(deploy, clock)
    assert c.params() == (10, 200_000)
    assert c.decide(1, cenv.K_PARAM, "creditsConfirmations", "30") == "applied"
    assert c.params() == (30, 600_000)
    t0 = clock.now
    assert c.decide(2, cenv.K_PARAM, "creditsConfirmations", "12", seq=2) == f"pending {t0 + cenv.WEEK}"
    assert c.params() == (30, 600_000)
    assert c.c.get("getCertDone", cm.S("Decision"), cm.S("2")) == f"pending {t0 + cenv.WEEK}"
    clock.set(t0 + cenv.WEEK - 1)
    assert c.burn(0, ALICE, 5_000_000) == "applied"
    assert c.params() == (30, 600_000)
    clock.set(t0 + cenv.WEEK)
    assert c.burn(1, ALICE, 5_000_000) == "applied"
    assert c.params() == (12, 240_000)                                # max(100, 120) blocks of 2 s
    assert c.c.get("getCertDone", cm.S("Decision"), cm.S("2")) == "applied"
    for pid, (key, value, prefix) in enumerate((("creditsConfirmations", "9", "cap"),
                                                ("creditsConfirmations", "10001", "cap"),
                                                ("creditsConfirmations", "0", "cap"),
                                                ("creditsConfirmations", "1.5", "mismatch"),
                                                ("creditsConfirmations", "-10", "mismatch"),
                                                ("creditsConfirmations", "", "mismatch"),
                                                ("creditsConfirmations", "123456", "mismatch"),
                                                ("creditsConfirmations", "00010", "mismatch"),
                                                ("creditsConfirmations", "010", "mismatch"),
                                                ("bridgeFee", "0.1", "state"),
                                                ("bondAmount", "1", "state")), start=10):
        c.refused(c.decision(pid, cenv.K_PARAM, key, value, seq=3), prefix)
    assert c.params() == (12, 240_000)
    assert c.decide(30, cenv.K_PARAM, "creditsConfirmations", "10000", seq=3) == "applied"
    assert c.params() == (10_000, 200_000_000)
    assert c.decide(31, cenv.K_PARAM, "creditsConfirmations", "10", seq=4).startswith("pending ")


def test_block_kind_refused_state(deploy, clock):
    """Custody is no `block` target: the block (kind 9) and the kinds of other contracts are `state`; below the majority
    still `signature`."""
    c = cenv.setup(deploy, clock, n=4)
    c.refused(c.decision(1, cenv.K_BLOCK), "state")
    c.refused(c.decision(2, cenv.K_BLOCK, signers=[0]), "signature")
    for pid, kind in enumerate((2, 3, 4, 6, 7, 8, 10, 11, 12, 13, 14), start=10):
        c.refused(c.decision(pid, kind, "1", "0x" + "00" * 32), "state")
    assert c.c.get("getState") == f"3|0|{cenv.T0}|0"


def test_burns_channel_target_acc(deploy, clock):
    """The `burns` target end counts each Burn once with hashStruct(Burn); `sets` and `decisions.custody` too; a Burn
    refused counts nothing; getChannels lists the four ends in table order, falseClaims a source with 0."""
    c = cenv.setup(deploy, clock)
    vals = [cenv.burn_values(w, ALICE, 1_000_000 + w) for w in range(3)]
    for v in vals:
        assert c.burn(*[v[0], v[2], v[4]]) == "applied"
    c.refused(c.burn_cert(1, ALICE, 1_000_001), "done")
    records = [(str(v[0]), certs.struct_hash("Burn", [cenv.REG] + v)) for v in vals]
    ch = c.c.channels()
    assert list(ch) == ["burns:target", "sets:target", "falseClaims:source", "decisions.custody:target"]
    assert ch["falseClaims:source"][0] == 0
    assert ch["burns:target"][0] == 3

    def resend(keys):
        for k in keys:
            raise AssertionError("a Burn cannot be re-sent: a repeat is `done` and not counted")
    certs.check_channel(c.c, "burns", "target", records, resend=resend)
    d = c.decision(5, cenv.K_PARAM, "creditsConfirmations", "20")
    assert c.c.relay(c.relayer, d).startswith("applied")
    assert c.c.channels()["decisions.custody:target"][0] == 1


def test_types_cover_received_and_emitted(deploy, clock):
    """Custody receives Genesis, SignerSet, Burn and Decision; every other certificate type is `state`."""
    c = cenv.setup(deploy, clock)
    s = c.signer
    others = {
        "VaultView": [0, 0, 0, cenv.tenv.CAP, cenv.tenv.DAILY, 0, False, 0],
        "Mint": [0, ALICE, 1_000_000, 0, certs.keccak(text="x")],
        "MintOrder": [0, ALICE, 1_000_000, 0, 0, 0],
    }
    for name, v in others.items():
        c.refused(s.cert(name, v), "state")
    # a SignerSet applies and counts on `sets`
    nxt = s.signer_set(1, cenv.members(certs.make_keys(3, "c-member-next")))
    assert c.c.relay(c.relayer, nxt) == "applied"
    assert c.c.channels()["sets:target"][0] == 1
