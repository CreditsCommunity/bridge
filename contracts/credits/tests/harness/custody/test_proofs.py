"""Custody's proveFalseSignature (plan Task 23; spec §5.6.4, review L-6): a vault-domain signature on Claim data is false
when it names an id at least 64 beyond nextWithdrawalId, or differs from the record (kept: after proofDepth, empty path;
compacted: the path proves another leaf). The signer must be a key of the signer history (every key of every set since
set 0), once; the prover is never that key's node wallet; open in every state once linked."""
import certs
import cenv
import contract as cm
from cenv import ALICE, EVM, claim_leaf, merkle_path, path_hex, prove, prove_refused

PROVER = cm.key("c-prover")
BOB = cm.key("c-bob")
UNITS = 5_000_000


def node_of(i):
    return cm.key(f"t-node-{i}")             # tenv.members: the node wallet of key i


def burns(c, n, base=1_000_000):
    for w in range(n):
        assert c.burn(w, ALICE, base + w) == "applied"


def test_false_cases(deploy, clock):
    """Kept record (proofDepth 200 s), id beyond the margin, kind 1 included; a claim inside the margin or too young is
    `proof`; the record: falseId, getFalseClaim, the mark."""
    c = cenv.setup(deploy, clock)
    burns(c, 3)
    k = c.signer.keys
    t0 = clock.now
    # too young: 199.999 s after the record
    clock.set(t0 + 199_999)
    prove_refused(c, PROVER, k[0], 1, 7_000_000, "proof")
    clock.set(t0 + 200_000)
    assert prove(c, PROVER, k[0], 1, 7_000_000) == 0                         # a kept record, another amount
    # kind 1 included: a kind-1 claim for an id of kind-0 record
    ct, fb = cm.key("c-ct"), "0x" + "fb" * 20
    assert prove(c, PROVER, k[1], 2, 5_000_000, kind=1, to=EVM, credits_to=ct, fallback=fb) == 1
    # beyond the margin: 3 records, next = 3: id 66 is inside (3 + 63), 67 is false
    prove_refused(c, PROVER, k[2], 66, UNITS, "proof")
    assert prove(c, PROVER, k[2], 67, UNITS) == 2
    assert c.c.get("getFalseClaimOf", cm.S("0x" + c.members[0].signer[2:])) == "0"
    assert c.c.get("getSignerHistory", cm.I(0), cm.I(10)).count("|1") == 3


def test_false_cases_by_path(deploy, clock):
    """Compacted records (bucket 4): a path to the bucket root, and to a fold root (folds of 2 buckets by a text patch)."""
    c = cenv.setup(deploy, clock, WITHDRAWAL_BUCKET="4")
    burns(c, 8)                                                              # ids 0-3 compacted into bucket root 0
    leaves = [claim_leaf(w, 0, EVM, 1_000_000 + w) for w in range(4)]
    good = path_hex(leaves[1], merkle_path(leaves, 1))
    k = c.signer.keys
    prove_refused(c, PROVER, k[0], 1, 1_000_001, "proof", path=good)          # the signature is the true claim: not false
    prove_refused(c, PROVER, k[0], 1, 9_000_000, "proof", path="")            # compacted: no path
    prove_refused(c, PROVER, k[0], 2, 9_000_000, "proof", path=good)          # the path is for id 1
    assert prove(c, PROVER, k[0], 1, 9_000_000, path=good) == 0
    prove_refused(c, PROVER, k[1], 5, 9_000_000, "proof", path=good)          # id 5 is kept: a path is refused
    both = ("static final int ROOT_FOLD = 1024;\n        static final int MAX_FOLDS = 256;",
            "static final int ROOT_FOLD = 2;\n        static final int MAX_FOLDS = 2;")
    f = cenv.setup(deploy, clock, WITHDRAWAL_BUCKET="4", patch=both)
    burns(f, 16)                                                             # folds 0 and 1 done, no bucket roots left
    leaves = [claim_leaf(w, 0, EVM, 1_000_000 + w) for w in range(16)]
    fold0 = leaves[0:8]
    for wid in (3, 6):
        sib = merkle_path(fold0, wid)
        assert len(sib) == 3
        p = path_hex(leaves[wid], sib)
        prove_refused(f, PROVER, f.signer.keys[2], wid, 1_000_000 + wid, "proof", path=p)    # true claim
        if wid == 3:
            assert prove(f, PROVER, f.signer.keys[0], wid, 9_000_000, path=p) == 0
        else:
            assert prove(f, PROVER, f.signer.keys[1], wid, 9_000_000, path=p) == 1
    sib = merkle_path(leaves[8:16], 2)
    assert prove(f, PROVER, f.signer.keys[2], 10, 9_000_000, path=path_hex(leaves[10], sib)) == 2


def test_honest_signature_not_provable(deploy, clock):
    """A signature on the record's own claim hash is never false, kept or not, however old; so is an id inside the margin."""
    c = cenv.setup(deploy, clock)
    burns(c, 2)
    clock.advance(days=30)
    k = c.signer.keys
    prove_refused(c, PROVER, k[0], 0, 1_000_000, "proof")
    prove_refused(c, PROVER, k[0], 1, 1_000_001, "proof")
    prove_refused(c, PROVER, k[0], 2, UNITS, "proof")                       # the next id
    ct, fb = cm.key("c-ct"), "0x" + "fb" * 20
    assert c.burn(2, BOB, 3_000_000, kind=1, to=EVM, credits_to=ct, fallback=fb) == "applied"
    clock.advance(days=1)
    prove_refused(c, PROVER, k[0], 2, 3_000_000, "proof", kind=1, to=EVM, credits_to=ct, fallback=fb)
    assert c.c.get("getFalseClaim", cm.L(0)) == ""
    assert c.c.get("getFalseClaimOf", cm.S("0x" + c.members[0].signer[2:])) == ""


def test_signer_must_be_in_history(deploy, clock):
    """A key that never was in the copy is `proof`; a key rotated out by a later set stays provable; a key of the new set
    is provable at once; a garbled signature is `proof`."""
    c = cenv.setup(deploy, clock)
    burns(c, 1)
    clock.advance(minutes=10)
    stranger = certs.make_keys(1, "c-stranger")[0]
    prove_refused(c, PROVER, stranger, 0, 9_000_000, "proof")
    nk = certs.make_keys(3, "c-next")
    nxt = c.signer.signer_set(1, cenv.members(nk))
    assert c.c.relay(c.relayer, nxt) == "applied"
    old = c.signer.keys[0]                                                   # rotated out (not in the new set)
    assert old.address.lower() not in [m.signer for m in cenv.members(nk)]
    assert c.c.get("getHistoryInfo") == "6|0"
    assert prove(c, PROVER, old, 0, 9_000_000) == 0
    assert prove(c, PROVER, nk[0], 0, 9_000_000) == 1
    prove_refused(c, PROVER, stranger, 0, 9_000_000, "proof")
    sig = cenv.claim_sig(old, 0, 0, EVM, 9_000_000)
    for bad in ("0x" + sig[2:-2] + "00", sig[:-2], "0x" + "00" * 65, "zz"):
        c.c.fails(PROVER, "proveFalseSignature", *cenv.prove_args(0, 0, EVM, 9_000_000, bad), prefix="proof")


def test_one_false_claim_per_key_done(deploy, clock):
    """A key with a false claim recorded is `done` for any further false claim; another key is not affected."""
    c = cenv.setup(deploy, clock)
    burns(c, 2)
    clock.advance(minutes=10)
    k = c.signer.keys
    assert prove(c, PROVER, k[0], 0, 9_000_000) == 0
    prove_refused(c, PROVER, k[0], 0, 9_000_000, "done")
    prove_refused(c, PROVER, k[0], 1, 8_000_000, "done")
    prove_refused(c, cm.key("c-other-prover"), k[0], 90, UNITS, "done")
    assert prove(c, PROVER, k[1], 0, 9_000_000) == 1
    assert c.c.get("getFalseClaimOf", cm.S(c.members[1].signer)) == "1"


def test_prover_not_node_wallet_of_key(deploy, clock):
    """The prover is never the node wallet the history holds for the signing key (`proof`); the node wallet of another
    key, or anybody else, may prove."""
    c = cenv.setup(deploy, clock)
    burns(c, 1)
    clock.advance(minutes=10)
    k = c.signer.keys
    prove_refused(c, node_of(0), k[0], 0, 9_000_000, "proof")
    assert prove(c, node_of(1), k[0], 0, 9_000_000) == 0
    prove_refused(c, node_of(1), k[1], 0, 9_000_000, "proof")
    assert prove(c, node_of(0), k[1], 0, 9_000_000) == 1
    assert c.c.get("getFalseClaim", cm.L(0)).split("|")[4] == "0x" + node_of(1).hex()


def test_proof_open_in_every_state_and_blocked(deploy, clock):
    """Open once linked in every state (C1): before the genesis `state`; with a decision pending, after a refused block
    (Custody has none) and after the signer set changed, it is accepted. The getters answer in every state."""
    keys, ms, h = cenv.set0(3, "c-member")
    c0 = deploy("CsUsdcCustody", cenv.consts_for(h))
    sig = cenv.claim_sig(keys[0], 0, 0, EVM, 9_000_000)
    c0.fails(PROVER, "proveFalseSignature", *cenv.prove_args(0, 0, EVM, 9_000_000, sig), prefix="state")
    assert c0.get("getFalseClaim", cm.L(0)) == "" and c0.get("getSignerHistory", cm.I(0), cm.I(5)) == ""
    assert c0.get("getFalseClaimOf", cm.S("0x" + "11" * 20)) == ""
    c = cenv.setup(deploy, clock)
    burns(c, 3)
    assert c.decide(1, cenv.K_PARAM, "creditsConfirmations", "5000").startswith("applied")
    assert c.decide(2, cenv.K_PARAM, "creditsConfirmations", "30", seq=2).startswith("pending ")
    c.refused(c.decision(3, cenv.K_BLOCK), "state")
    clock.advance(seconds=20_000)                                           # depth is now 5000 x 10 blocks
    prove_refused(c, PROVER, c.signer.keys[0], 1, 9_000_000, "proof")        # too young under the new depth
    clock.advance(days=8)                                                   # the pending lowering applies in this call
    assert prove(c, PROVER, c.signer.keys[0], 1, 9_000_000) == 0
    assert c.params()[0] == 30


def test_history_bound_2048_set_still_applies(deploy, clock):
    """Review L-6: Registry registers at most 2,048 keys. 3 + 31 x 64 = 1,987 keys are held after 31 sets; the 32nd set
    fills the history (61 of its 64 keys), the 33rd none; the sets are applied all the same (members count from the copy): the 3 keys are not
    recorded (counted in getHistoryInfo) and can never be proved; every recorded key, early or last, still can."""
    c = cenv.setup(deploy, clock)
    burns(c, 1)
    clock.advance(minutes=10)
    first = c.signer.keys
    signer, nonce = c.signer, 0
    allkeys = list(first)
    for s in range(33):
        n = 64
        ks = certs.make_keys(n, f"c-bulk-{s}")
        signers = list(range(2)) if len(signer.keys) == 3 else list(range(33))
        cert = signer.signer_set(nonce + 1, cenv.members(ks), signers=signers)
        assert c.c.relay(c.relayer, cert) == "applied"
        nonce += 1
        signer = certs.TestSigner(ks, chain_id=137, bridge=cenv.REG, vault=cenv.VAULT)
        allkeys += ks
        if s == 31:
            set32 = ks
        if s == 30:
            assert c.c.get("getHistoryInfo") == "1987|0"
        if s == 31:
            assert c.c.get("getHistoryInfo") == "2048|3"                    # 61 of its 64 keys fit
    assert c.c.get("getHistoryInfo") == "2048|67"       # the 33rd set: all 64 keys are new and none fits
    assert c.c.get("getState").startswith("3|33|")      # applied: the copy follows the vault regardless
    recorded = set()
    for off in range(0, 2100, 100):
        recorded |= {x.split("|")[0] for x in c.c.gett("getSignerHistory", cm.I(off), cm.I(100))}
    assert len(recorded) == 2048
    keys = {k.address.lower(): k for k in allkeys}
    dropped = [k for a, k in keys.items() if a not in recorded]
    assert len(dropped) == len(allkeys) - 2048 == 67
    assert prove(c, PROVER, first[0], 0, 9_000_000) == 0                    # an early key
    last = keys[sorted(recorded & {k.address.lower() for k in set32})[-1]]       # a recorded key of the 32nd set
    assert prove(c, PROVER, last, 0, 9_000_000) == 1
    prove_refused(c, PROVER, dropped[0], 0, 9_000_000, "proof")             # a key that did not fit is never provable
    prove_refused(c, PROVER, dropped[-1], 0, 9_000_000, "proof")


def test_false_claim_getter_matches_cert(deploy, clock):
    """getFalseClaim(falseId) is the FalseClaim fields in catalogue order (the relay text of the certificate Bonds
    receives); getFalseClaimOf(signer) the falseId; an unknown id or signer is ''."""
    c = cenv.setup(deploy, clock)
    burns(c, 1)
    clock.advance(minutes=10)
    k = c.signer.keys
    assert prove(c, PROVER, k[1], 0, 9_000_000) == 0
    sig_addr = c.members[1].signer
    leaf = claim_leaf(0, 0, EVM, 9_000_000)
    want = certs.fields_text("FalseClaim", [0, sig_addr, 0, leaf, PROVER, clock.now])
    assert c.c.get("getFalseClaim", cm.L(0)) == want
    assert c.c.get("getFalseClaimOf", cm.S(sig_addr)) == "0"
    assert c.c.get("getFalseClaim", cm.L(1)) == "" and c.c.get("getFalseClaim", cm.L(-1)) == ""
    assert c.c.get("getFalseClaimOf", cm.S("0x" + "22" * 20)) == ""
    assert c.c.get("getFalseClaimOf", cm.S("not an address")) == ""
    hist = c.c.gett("getSignerHistory", cm.I(0), cm.I(10))
    order = sorted(m.signer for m in c.members)                              # the history is in member (signer) order
    assert [x.split("|")[2] for x in hist] == ["1" if s == sig_addr else "0" for s in order]
    assert hist[order.index(sig_addr)].split("|")[1] == cm.b58(node_of(1))
    assert len(hist) == 3 and c.c.get("getSignerHistory", cm.I(3), cm.I(10)) == ""


def test_false_claims_channel_source_acc(deploy, clock):
    """The `falseClaims` source end counts each claim as created with hashStruct(FalseClaim), keyed by falseId; a refused
    proof counts nothing."""
    c = cenv.setup(deploy, clock)
    burns(c, 1)
    clock.advance(minutes=10)
    k = c.signer.keys
    prove_refused(c, PROVER, k[0], 0, 1_000_000, "proof")
    assert c.c.channels()["falseClaims:source"][0] == 0
    recs = []
    for i in range(3):
        assert prove(c, PROVER, k[i], 0, 9_000_000 + i) == i
        leaf = claim_leaf(0, 0, EVM, 9_000_000 + i)
        recs.append((str(i), certs.struct_hash("FalseClaim", [cenv.REG, i, c.members[i].signer, 0, leaf, PROVER,
                                                               clock.now])))
    certs.check_channel(c.c, "falseClaims", "source", recs, resend=lambda keys: None)
    assert c.c.channels()["falseClaims:source"][0] == 3


def test_false_claim_with_id_above_2_63(deploy, clock):
    """The vault takes any uint64 withdrawalId: a false claim on 2^63 or 2^64-1 is provable (review I-1), the id is
    printed unsigned by getFalseClaim and the certificate, and counted by the falseClaims source end."""
    c = cenv.setup(deploy, clock)
    burns(c, 1)
    clock.advance(minutes=10)
    k = c.signer.keys
    recs = []
    for i, wid in enumerate([1 << 63, (1 << 64) - 1]):
        assert prove(c, PROVER, k[i], wid, 9_000_000) == i
        leaf = claim_leaf(wid, 0, EVM, 9_000_000)
        sig_addr = c.members[i].signer
        want = certs.fields_text("FalseClaim", [i, sig_addr, wid, leaf, PROVER, clock.now])
        assert c.c.get("getFalseClaim", cm.L(i)) == want
        assert want.split("|")[2] == str(wid)
        recs.append((str(i), certs.struct_hash("FalseClaim", [cenv.REG, i, sig_addr, wid, leaf, PROVER, clock.now])))
    certs.check_channel(c.c, "falseClaims", "source", recs, resend=lambda keys: None)
    assert c.c.channels()["falseClaims:source"][0] == 2
