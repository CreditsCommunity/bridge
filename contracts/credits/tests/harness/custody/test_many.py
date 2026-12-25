"""Custody.relayMany and getCertsDone (spec §5.4 "Several certificates in one call", §5.2, revision 9.19): up to 16 Burn
certificates in one call, each applied exactly as by `relay`, one line of answer for each; a refusal that is not in the
table throws and nothing of the call stays."""
import random

import pytest

import cenv
import contract as cm
import test_proofs
from cenv import ALICE, EVM

BOB = cm.key("c-bob")


def text(certs_):
    return "\n".join(f"{x.fields}#{x.sigs}" for x in certs_)


def many_args(certs_, type_="Burn"):
    return cm.S(type_), cm.S(text(certs_))


def many(c, certs_):
    return c.c.ok(c.relayer, "relayMany", *many_args(certs_)).split("\n")


def many_refused(c, certs_, prefix, type_="Burn"):
    return c.c.fails(c.relayer, "relayMany", *many_args(certs_, type_), prefix=prefix)


def test_batch_equals_singles(deploy, clock):
    """Random valid batches (both kinds, any majority of five): after one relayMany the state is byte for byte the one
    after the same relay calls at the same block time, channel end and records' folds included."""
    rnd = random.Random(919)
    c = cenv.setup(deploy, clock, n=5, WITHDRAWAL_BUCKET="4")
    nid = 0
    for _ in range(4):
        batch = []
        for _ in range(rnd.randint(5, 16 if nid else 12)):
            kind = rnd.randint(0, 1)
            extra = dict(kind=1, credits_to=cm.key("c-ct"), fallback="0x" + "fb" * 20) if kind else {}
            signers = rnd.sample(range(5), 3 if len(batch) else rnd.randint(3, 4))
            if sum(x.sigs.count("0x") for x in batch) + len(signers) > 64:
                break
            batch.append(c.burn_cert(nid, rnd.choice([ALICE, BOB]), rnd.randint(1, 10 ** 9), signers=signers, **extra))
            nid += 1
        clock.advance(minutes=rnd.randint(1, 90))
        before = c.c.contract.state
        assert many(c, batch) == ["applied"] * len(batch)
        after = c.c.contract.state
        c.c.contract.state = before
        for x in batch:
            assert c.c.relay(c.relayer, x) == "applied"
        assert c.c.contract.state == after


def test_strict_order_and_answers(deploy, clock):
    """Burn stays strict: after an entry that is not applied the later ids answer `order`; sent again, the applied ones
    answer `done` and the rest apply. `done` and `order` come before the signatures are looked at."""
    c = cenv.setup(deploy, clock, n=5)

    def five(short):
        return [c.burn_cert(i, ALICE, 1_000_000 + i, signers=[0, 1] if i == short else [0, 1, 2]) for i in range(5)]

    assert many(c, five(2)) == ["applied", "applied", "signature", "order", "order"]
    assert c.c.get("getNextWithdrawalId") == 2
    assert many(c, five(None)) == ["done", "done", "applied", "applied", "applied"]
    assert c.c.get("getNextWithdrawalId") == 5
    bad = c.burn_cert(4, ALICE, 9, signers=[0])
    gap = c.burn_cert(9, ALICE, 9, signers=[0])
    new = c.burn_cert(5, ALICE, 9)
    assert many(c, [bad, gap, new, new]) == ["done", "order", "applied", "done"]
    assert c.c.get("getCertsDone", cm.S("Burn"), cm.S("0,5,6")) == "applied\napplied\nnone"


def test_nothing_half_applied(deploy, clock):
    """An entry that throws in the middle (unsorted signatures in the third of four, a kind the record refuses in the
    last) and every refusal of the format or of the whole contract: the call fails and the state is unchanged."""
    c = cenv.setup(deploy, clock, n=3)
    good = [c.burn_cert(i, ALICE, 1_000_000 + i) for i in range(4)]
    s = good[2].sigs
    unsorted = good[:2] + [type(good[2])(**{**vars(good[2]), "sigs": s[132:] + s[:132]})] + good[3:]
    many_refused(c, unsorted, "signature")
    many_refused(c, good[:3] + [c.burn_cert(3, ALICE, 5, kind=2)], "")
    c.c.fails(c.relayer, "relayMany", cm.S("Burn"), cm.S(""), prefix="mismatch")
    c.c.fails(c.relayer, "relayMany", cm.S("Burn"), cm.S(text(good) + "\n"), prefix="mismatch")
    c.c.fails(c.relayer, "relayMany", cm.S("Burn"), cm.S("\n".join([text(good[:1])] * 17)), prefix="limit")
    many_refused(c, good, "state", type_="Decision")
    assert c.c.get("getNextWithdrawalId") == 0
    assert many(c, good) == ["applied"] * 4


def test_before_the_genesis(deploy, clock):
    c = cenv.setup(deploy, clock)
    fresh = deploy("CsUsdcCustody", c.consts)
    fresh.fails(c.relayer, "relayMany", *many_args([c.burn_cert(0, ALICE, 1)]), prefix="state")


@pytest.mark.parametrize("proof_test", ["test_false_cases", "test_false_cases_by_path",
                                        "test_honest_signature_not_provable"])
def test_proofs_on_records_of_relay_many(deploy, clock, monkeypatch, proof_test):
    """The proofs of a false signature, unchanged, on records made by relayMany."""

    def burns(c, n, base=1_000_000):
        for first in range(0, n, 16):
            batch = [c.burn_cert(w, ALICE, base + w) for w in range(first, min(n, first + 16))]
            assert many(c, batch) == ["applied"] * len(batch)

    def burn(c, w, frm, net, **kw):
        return "\n".join(many(c, [c.burn_cert(w, frm, net, **kw)]))

    monkeypatch.setattr(test_proofs, "burns", burns)
    monkeypatch.setattr(cenv.C, "burn", burn)
    getattr(test_proofs, proof_test)(deploy, clock)
