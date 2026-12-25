"""relayMany of MintOrder on the executor (spec §5.4 "Several certificates in one call", revision 9.19): a batch equals the
same relays one by one, each line of the answer, nothing half applied, and getCertsDone."""
import random

import certs
import contract as cm
import tenv

WHALE = cm.key("y-whale")
ONE = 10 ** 6


def who(i):
    return cm.key(f"y-{i}")


def entry(c):
    return f"{c.fields}#{c.sigs}"


def many(t, certs_, kind="MintOrder"):
    return t.c.ok(t.relayer, "relayMany", cm.S(kind), cm.S("\n".join(map(entry, certs_)))).split("\n")


def refused(t, text, prefix, kind="MintOrder"):
    t.c.fails(t.relayer, "relayMany", cm.S(kind), cm.S(text), prefix=prefix)


def orders(t, ids, **kw):
    return [t.order_cert(i, who(i % 5), ONE + i, 50_000, ONE if i % 3 == 0 else 0, 70_000, **kw) for i in ids]


def test_a_batch_equals_the_same_relays(deploy, clock):
    rng = random.Random(7)
    a, b = tenv.setup(deploy, clock), tenv.setup(deploy, clock)
    nxt = 0
    for size in (1, 16, 5, 9):
        clock.advance(hours=1)                           # a snapshot and a buyback slot are due: once a call
        ids = list(range(nxt, nxt + size))
        rng.shuffle(ids)
        nxt += size
        cs = orders(a, ids)
        assert many(a, cs) == ["applied"] * size
        for c in cs:
            assert b.c.relay(b.relayer, c) == "applied"
        assert a.c.contract.state == b.c.contract.state, size
    assert a.c.channels() == b.c.channels()


def test_each_line_of_the_answer_with_its_neighbours_applied(deploy, clock):
    t = tenv.setup(deploy, clock)
    one = orders(t, [1])[0]
    assert t.c.relay(t.relayer, one) == "applied"
    few = t.order_cert(3, who(3), ONE, signers=[0])      # below T = 2
    batch = [t.order_cert(0, who(0), ONE), one, t.order_cert(258, who(2), ONE), few, t.order_cert(4, who(4), ONE),
             t.order_cert(4, who(4), ONE), t.order_cert(2, who(2), ONE)]
    assert many(t, batch) == ["applied", "done", "limit", "signature", "applied", "done", "applied"]
    assert [str(t.balance(who(i))) for i in (0, 3, 4, 2)] == ["1.000000", "0.000000", "1.000000", "1.000000"]
    # what was skipped is not recorded: the same ids later
    assert many(t, [t.order_cert(3, who(3), ONE), t.order_cert(258, who(2), ONE)]) == ["applied", "applied"]
    keys = "0,1,2,3,4,258,257,5"
    got = t.c.get("getCertsDone", cm.S("MintOrder"), cm.S(keys)).split("\n")
    assert got == [t.c.get("getCertDone", cm.S("MintOrder"), cm.S(k)) for k in keys.split(",")]
    assert got == ["applied"] * 6 + ["none", "none"]


def test_nothing_is_half_applied(deploy, clock):
    t = tenv.setup(deploy, clock)
    good = [entry(t.order_cert(i, who(i), ONE)) for i in range(4)]
    third = t.order_cert(2, who(2), ONE)
    swapped = "0x" + third.sigs[2:][130:260] + third.sigs[2:][:130]
    for bad, prefix in (
            (f"{third.fields}#{swapped}", "signature"),                                    # unsorted signatures
            (entry(t.order_cert(2, bytes(32), ONE)), "address"),                           # to EXCHANGE
            (entry(t.order_cert(2, who(2), 10 ** 13)), "cap"),
            (f"{third.fields}|1#{third.sigs}", "mismatch"),
            (third.fields, "mismatch"),                                                    # no '#'
            (f"{third.fields}#{third.sigs[:-2]}", "signature")):
        refused(t, "\n".join(good[:2] + [bad] + good[3:]), prefix)
    refused(t, "\n".join(good) + "\n", "mismatch")
    refused(t, "", "mismatch")
    refused(t, "\n".join(good[:1] * 17), "limit")
    refused(t, "\n".join([entry(t.order_cert(9, who(9), ONE))] * 16) + "#", "mismatch")        # two '#' in an entry
    for kind in ("Mint", "ExchangeDebits", "Burn", "Decision", "SignerSet", "Genesis", "VaultView", "x"):
        refused(t, "\n".join(good), "state", kind=kind)
    assert t.c.ok(t.members[0].node, "pause", cm.S("test")) == "paused"
    refused(t, "\n".join(good), "paused")


def test_nothing_before_the_genesis(deploy, clock):
    c = deploy("CsUsdcToken", tenv.consts_for("0x" + "00" * 32))
    c.fails(cm.key("y-relayer"), "relayMany", cm.S("MintOrder"), cm.S("x#"), prefix="state")


def test_sixty_four_signatures_in_the_whole_call(deploy, clock):
    t = tenv.setup(deploy, clock, n=22)
    cs = [t.order_cert(i, who(i), ONE) for i in range(3)]                                  # 66 signatures
    refused(t, "\n".join(map(entry, cs)), "limit")
    cs = [t.order_cert(0, who(0), ONE), t.order_cert(1, who(1), ONE), t.order_cert(2, who(2), ONE, signers=list(range(20)))]
    assert many(t, cs) == ["applied"] * 3                                                  # 22 + 22 + 20 = 64


def test_a_batch_while_blocked_is_credited_in_full(deploy, clock):
    a, b = tenv.setup(deploy, clock), tenv.setup(deploy, clock)
    for t in (a, b):
        assert t.decide(1, tenv.K_BLOCK) == "applied"
    cs = orders(a, range(6))
    assert many(a, cs) == ["applied"] * 6
    for c in cs:
        assert b.c.relay(b.relayer, c) == "applied"
    assert a.c.contract.state == b.c.contract.state
    assert str(a.balance(who(3))) == tenv.dec(ONE + 3 + 50_000 + ONE)
