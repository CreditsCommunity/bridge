"""Exchange.relayMany and getCertsDone (spec §5.4 "Several certificates in one call", §5.2, revision 9.19): up to 16
ExchangeCredit certificates in one call, each applied exactly as by `relay`, one line of answer for each."""
import random

import contract as cm
import javaser
import xenv

U = 10 ** 6
ZERO = b"\0" * 32


def maker(i):
    return cm.key(f"x-maker-{i}")


def who(i):
    return cm.key(f"x-buyer-{i}")


def cert(x, cid, kind, wallet, units, price=0, signers=None):
    return x.signer.cert("ExchangeCredit", [cid, kind, wallet, units, price], signers=signers)


def text(certs_):
    return "\n".join(f"{c.fields}#{c.sigs}" for c in certs_)


def many(x, certs_):
    return x.c.ok(x.relayer, "relayMany", cm.S("ExchangeCredit"), cm.S(text(certs_))).split("\n")


def refused(x, entries, prefix, type_="ExchangeCredit"):
    return x.c.fails(x.relayer, "relayMany", cm.S(type_), cm.S(entries), prefix=prefix)


def asks(x, n, cs="10", price="0.05"):
    for i in range(n):
        x.ask(maker(i // 20), cs, price)


def test_batch_equals_singles(deploy, clock):
    """Random valid batches of the three kinds, ids in any order: after one relayMany the state is byte for byte the one
    after the same relay calls at the same block time (book, claims, window, debits and their channel end)."""
    rnd = random.Random(919)
    x = xenv.setup(deploy, clock)
    asks(x, 60)
    ids = list(range(40))
    rnd.shuffle(ids)
    while ids:
        batch = []
        for cid in ids[:rnd.randint(4, 12)]:
            kind = rnd.choice([0, 1, 1, 2])
            wallet = ZERO if kind == 2 else who(rnd.randrange(4))
            price = rnd.choice([0, 50_000, 40_000])
            batch.append(cert(x, cid, kind, wallet, rnd.randint(1, 6 * U), price,
                              signers=rnd.sample(range(3), rnd.randint(2, 3))))
        ids = ids[len(batch):]
        clock.advance(minutes=rnd.randint(1, 90))
        before = x.c.contract.state
        got = many(x, batch)
        after = x.c.contract.state
        assert got == ["applied"] * len(batch)
        x.c.contract.state = before
        for c in batch:
            assert x.c.relay(x.relayer, c) == "applied"
        # by content: a boxed Long shared within one call is two objects across calls (javaser)
        assert javaser.content(x.c.contract.state) == javaser.content(after) != javaser.content(before)


def test_answers(deploy, clock):
    """`done`, `limit` and `signature` skip their entry only; an entry answered `limit` is not recorded; the same key twice
    is `applied done`."""
    x = xenv.setup(deploy, clock)
    assert x.credit(0, 1, who(0), U) == "applied"
    a, far, short = cert(x, 1, 1, who(1), U), cert(x, 258, 1, who(1), U), cert(x, 2, 1, who(2), U, signers=[0])
    z = cert(x, 3, 1, who(1), U)
    done = cert(x, 0, 1, who(0), U, signers=[0])
    assert many(x, [a, done, far, short, z, z]) == ["applied", "done", "limit", "signature", "applied", "done"]
    assert x.c.get("getCertsDone", cm.S("ExchangeCredit"), cm.S("0,1,2,3,258")) == "applied\napplied\nnone\napplied\nnone"
    # 2..257 are inside the window; 258 comes in once id 2 is applied too
    assert many(x, [cert(x, 2, 1, who(2), U), cert(x, 258, 1, who(1), U)]) == ["applied", "applied"]


def test_later_after_50_fills(deploy, clock):
    """A first credit of 49 fills and a second of 50 both apply (99 fills); the third answers `later`, and so does every
    entry after it, also one of a key already applied; sent again it applies."""
    x = xenv.setup(deploy, clock)
    asks(x, 150)                                                      # 10 CS at 0.05: 0.5 csUSDC an ask
    a, b = cert(x, 0, 1, who(1), 24_500_000), cert(x, 1, 1, who(2), 90 * U)
    c = cert(x, 2, 1, who(3), U)
    assert many(x, [a, b, c, a]) == ["applied", "applied", "later", "later"]
    spent = [x.c.get("getCreditApplied", cm.L(i)).split("|")[1] for i in (0, 1)]
    assert spent == ["24.500000", "25.000000"]                        # 49 and 50 asks of 0.5
    assert x.c.get("getCertDone", cm.S("ExchangeCredit"), cm.S("2")) == "none"
    assert many(x, [c, a]) == ["applied", "done"]


def test_nothing_half_applied_and_refusals(deploy, clock):
    x = xenv.setup(deploy, clock)
    asks(x, 3)
    good = [cert(x, i, 1, who(i), U) for i in range(4)]
    s = good[2].sigs
    unsorted = good[:2] + [type(good[2])(**{**vars(good[2]), "sigs": s[132:] + s[:132]})] + good[3:]
    refused(x, text(unsorted), "signature")
    refused(x, text(good[:3] + [cert(x, 3, 3, who(3), U)]), "mismatch")          # kind above 2: the first pass
    refused(x, "", "mismatch")
    refused(x, text(good[:1]) + "\n", "mismatch")
    refused(x, "\n".join([text(good[:1])] * 17), "limit")
    refused(x, text(good), "state", type_="BandDay")
    x.c.contract.get("getCertsDone", cm.S("BandDay"), cm.S("1"))["ok"] is False
    assert not x.c.contract.get("getCertsDone", cm.S("BandDay"), cm.S("1"))["ok"]
    fresh = deploy("CsUsdcExchange", x.consts)
    fresh.fails(x.relayer, "relayMany", cm.S("ExchangeCredit"), cm.S(text(good)), prefix="state")
    assert many(x, good) == ["applied"] * 4
