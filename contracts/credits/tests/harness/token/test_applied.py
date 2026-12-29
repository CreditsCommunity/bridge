"""getApplied of Token (spec §5.5.3, §7.11): the record hash of the last 256 applied mint orders, hashStruct(MintOrder)
as given to the `mintOrders` target end, written by relay and relayMany; "-" for an id its slot does not hold."""
import certs
import contract as cm
import tenv

ALICE = cm.key("t-alice")
BOB = cm.key("t-bob")


def leaf(did, to, net, fee=0, conv=0, price=0):
    return "0x" + certs.struct_hash("MintOrder", [tenv.REG, did, to, net, fee, conv, price]).hex()


def got(t, first, n):
    return t.c.get("getApplied", cm.L(first), cm.I(n)).split("\n")


def many(t, certs_):
    text = "\n".join(f"{c.fields}#{c.sigs}" for c in certs_)
    return t.c.ok(t.relayer, "relayMany", cm.S("MintOrder"), cm.S(text)).split("\n")


def test_each_applied_order_by_relay_and_relay_many(deploy, clock):
    t = tenv.setup(deploy, clock)
    assert got(t, 0, 3) == ["-"] * 3
    one = (0, ALICE, 97_750_000, 251_000, 1_999_000, 70_000)
    assert t.order(*one) == "applied"
    others = [(2, BOB, 2_000_000, 10_000, 0, 0), (1, ALICE, 3_000_000, 0, 20_000, 9)]
    assert many(t, [t.order_cert(*o) for o in others]) == ["applied", "applied"]
    want = {o[0]: leaf(*o) for o in [one] + others}
    assert got(t, 0, 4) == [want[0], want[1], want[2], "-"]
    # the same record the `mintOrders` end took
    assert t.c.channels()["mintOrders:target"] == (3, "0x" + certs.acc(
        "mintOrders", [(str(i), bytes.fromhex(h[2:])) for i, h in want.items()])[1].hex())


def test_window_edges_slot_reuse_and_ids_never_applied(deploy, clock):
    t = tenv.setup(deploy, clock)
    assert t.order(255, ALICE, 1_000_000) == "applied"
    t.refused(t.order_cert(256, ALICE, 1_000_000), "limit")
    t.refused(t.order_cert(1, ALICE, 0), "cap")
    assert got(t, 254, 3) == ["-", leaf(255, ALICE, 1_000_000), "-"]
    assert got(t, 1, 1) == ["-"]
    assert t.order(0, ALICE, 2_000_000) == "applied"
    assert t.order(256, BOB, 3_000_000) == "applied"                # the slot of id 0
    assert got(t, 0, 1) == ["-"]
    assert got(t, 255, 2) == [leaf(255, ALICE, 1_000_000), leaf(256, BOB, 3_000_000)]
    assert got(t, 512, 1) == ["-"]
    assert len(got(t, 0, 1000)) == 256


def test_skipped_lines_of_relay_many_write_nothing(deploy, clock):
    t = tenv.setup(deploy, clock)
    assert t.order(1, ALICE, 1_000_000) == "applied"
    batch = [t.order_cert(0, ALICE, 1_000_000), t.order_cert(1, BOB, 5_000_000), t.order_cert(258, BOB, 1_000_000),
             t.order_cert(2, BOB, 1_000_000, signers=[0])]
    assert many(t, batch) == ["applied", "done", "limit", "signature"]
    assert got(t, 0, 3) == [leaf(0, ALICE, 1_000_000), leaf(1, ALICE, 1_000_000), "-"]
    assert got(t, 258, 1) == ["-"]


def test_blocked_token_keeps_the_certificate_hash(deploy, clock):
    """The hash is of the certificate, not of what was paid: blocked, the whole amount goes to `to`."""
    t = tenv.setup(deploy, clock)
    assert t.decide(1, tenv.K_BLOCK, executed_at=clock.now) == "applied"
    o = (0, ALICE, 97_750_000, 251_000, 1_999_000, 70_000)
    assert t.order(*o) == "applied"
    assert got(t, 0, 1) == [leaf(*o)]
    assert many(t, [t.order_cert(1, BOB, 1_000_000)]) == ["applied"]
    assert got(t, 1, 1) == [leaf(1, BOB, 1_000_000)]
