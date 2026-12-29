"""Mint.mintMany, reportMany, getMintsFrom and getCertsDone (spec §5.4 "Several certificates in one call", §5.5b,
revision 9.19): each mint applied exactly as by `mint`, each report as by reportMintSigs, one line of answer for each."""
import random

import certs
import contract as cm
import javaser
import menv

ALICE = menv.TO
KEPT_2 = ("static final int KEPT = 256;", "static final int KEPT = 2;")


def text(certs_):
    return "\n".join(f"{c.fields}#{c.sigs}" for c in certs_)


def many(m, certs_, method="mintMany"):
    return m.c.ok(m.relayer, method, cm.S(text(certs_))).split("\n")


def report_many(m, certs_):
    return many(m, certs_, "reportMany")


def refused(m, entries, prefix, method="mintMany"):
    return m.c.fails(m.relayer, method, cm.S(entries), prefix=prefix)


def unsorted(c):
    return type(c)(**{**vars(c), "sigs": c.sigs[132:264] + c.sigs[:132] + c.sigs[264:]})


def test_batch_equals_singles(deploy, clock):
    """Random valid batches, ids in any order, any T of nine: after one mintMany the state is byte for byte the one after
    the same mint calls at the same block time (records, orders, participation and both channel ends)."""
    rnd = random.Random(919)
    m = menv.setup(deploy, clock, n=9)
    ids = list(range(36))
    rnd.shuffle(ids)
    while ids:
        batch = []
        for did in ids[:rnd.randint(3, 12)]:
            to = rnd.choice([ALICE, cm.key("m-bob"), menv.GENESIS_ADDRESSES[2]])
            batch.append(m.cert(did, to, rnd.randint(5_000_000, 10 ** 10), price=rnd.choice([0, 7, 50_000]),
                                signers=rnd.sample(range(9), 5)))
        ids = ids[len(batch):]
        clock.advance(minutes=rnd.randint(1, 90))
        before = m.c.contract.state
        assert many(m, batch) == ["applied"] * len(batch)
        after = m.c.contract.state
        m.c.contract.state = before
        for c in batch:
            assert m.c.ok(m.relayer, "mint", *menv.mint_args(c)) == "applied"
        # by content: a boxed Long shared within one call is two objects across calls (javaser)
        assert javaser.content(m.c.contract.state) == javaser.content(after) != javaser.content(before)


def test_answers(deploy, clock):
    """`done`, `limit`, `blocked`, `signature` skip their entry only; an entry answered `limit` is not recorded; the same
    deposit twice is `applied done`."""
    m = menv.setup(deploy, clock)
    assert m.mint(0, ALICE, 5_000_000) == "applied"
    a, z = m.cert(1, ALICE, 5_000_000), m.cert(3, ALICE, 5_000_000)
    done = m.cert(0, ALICE, 5_000_000, signers=[0])
    far = m.cert(256 + 2, ALICE, 5_000_000)                                 # beyond mintedBelow + 256
    short = m.cert(2, ALICE, 5_000_000, signers=[0])
    assert many(m, [a, done, far, short, z, z]) == ["applied", "done", "limit", "signature", "applied", "done"]
    assert m.c.get("getCertsDone", cm.S("Mint"), cm.S("0,1,2,3,258")) == "applied\napplied\nnone\napplied\nnone"
    assert m.decide(1, menv.K_BLOCK) == "applied"
    assert m.view(withdraw_only=True, blocked_id=5, clock=clock) == "applied"
    got = many(m, [m.cert(7, ALICE, 5_000_000), m.cert(2, ALICE, 5_000_000), m.cert(5, ALICE, 5_000_000, signers=[0])])
    assert got == ["blocked", "applied", "blocked"]


def test_nothing_half_applied_and_refusals(deploy, clock):
    m = menv.setup(deploy, clock)
    good = [m.cert(i, ALICE, 5_000_000) for i in range(4)]
    refused(m, text(good[:2] + [unsorted(good[2])] + good[3:]), "signature")
    for units, price, prefix in ((10 ** 12 + 1, 0, "cap"), (0, 0, "amount"), (5_000_000, 10 ** 12 + 1, "amount")):
        refused(m, text(good[:3] + [m.cert(3, ALICE, units, price=price, signers=[0])]), prefix)
        refused(m, text(good[:3] + [m.cert(3, ALICE, units, price=price)]), prefix, method="reportMany")
    refused(m, "", "mismatch")
    refused(m, text(good[:1]) + "\n", "mismatch")
    refused(m, "\n".join([text(good[:1])] * 17), "limit")
    assert m.c.get("getCertsDone", cm.S("Mint"), cm.S("0,1,2,3")) == "none\nnone\nnone\nnone"
    fresh = deploy("CsUsdcMint", m.consts)
    fresh.fails(m.relayer, "mintMany", cm.S(text(good)), prefix="state")
    fresh.fails(m.relayer, "reportMany", cm.S(text(good)), prefix="state")
    assert many(m, good) == ["applied"] * 4


def test_participation_counts_every_entry(deploy, clock):
    """Seven signatures on each of nine entries: each member counts nine times; reportMany later joins nobody."""
    m = menv.setup(deploy, clock, n=7)
    batch = [m.cert(i, ALICE, 5_000_000, signers=list(range(7))) for i in range(9)]
    assert many(m, batch) == ["applied"] * 9
    assert report_many(m, batch) == ["ok 0 0"] * 9
    clock.set(menv.T0 + menv.WEEK + 600_000)
    assert m.view(clock=clock) == "applied"
    payload = m.c.get("getParticipation", cm.L(0)).split("|", 3)[3]
    assert payload == ",".join(f"{n}:9:9" for n in m.nodes())


def test_report_many_answers(deploy, clock):
    """`state` not minted, `done` record gone (KEPT patched to 2), `signature` no member, `ok` and `mismatch` as
    reportMintSigs; after a `mismatch` the next entries go on, and mintMany is then `paused`."""
    m = menv.setup(deploy, clock, patch=KEPT_2)
    assert many(m, [m.cert(i, ALICE, 5_000_000, signers=[0, 1]) for i in range(3)]) == ["applied"] * 3
    stranger = certs.TestSigner(certs.make_keys(1, "m-stranger"), chain_id=137, bridge=menv.REG, vault=menv.VAULT)
    nobody = stranger.cert("Mint", [1, ALICE, 5_000_000, 0, menv.tx_hash(1)])
    other = m.cert(1, ALICE, 5_000_000, tx=certs.keccak(text="m-other"), signers=[0, 1])
    before = m.c.contract.state
    batch = [m.cert(9, ALICE, 5_000_000), m.cert(0, ALICE, 5_000_000), nobody, m.cert(1, ALICE, 5_000_000, signers=[2]),
             other, m.cert(2, ALICE, 5_000_000, signers=[2])]
    got = report_many(m, batch)
    assert got == ["state", "done", "signature", "ok 1 0", "mismatch", "ok 1 0"]
    after = m.c.contract.state
    m.c.contract.state = before
    assert [m.c.ok(m.relayer, "reportMintSigs", *menv.mint_args(c)) for c in batch[3:]] == got[3:]
    assert m.c.contract.state == after
    refused(m, text([m.cert(3, ALICE, 5_000_000)]), "paused")
    refused(m, "", "paused")


def test_mints_from(deploy, clock):
    m = menv.setup(deploy, clock)
    assert many(m, [m.cert(i, ALICE, 5_000_000) for i in (0, 2)]) == ["applied"] * 2
    lines = [m.c.get("getMint", cm.L(i)) for i in range(3)]
    assert m.c.get("getMintsFrom", cm.L(0), cm.I(100)).split("\n") == lines
    assert m.c.get("getMintsFrom", cm.L(1), cm.I(1)) == lines[1]
    assert m.c.get("getMintsFrom", cm.L(3), cm.I(100)) == ""
    assert lines[1].split("|")[1] == "0"
