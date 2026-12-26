"""getApplied of Exchange (spec §5.7.2, §7.11): the record hash of the last 256 applied credits,
hashStruct(ExchangeCredit) as given to the `credits` target end, written by relay and relayMany; "-" for an id its slot
does not hold."""
import certs
import contract as cm
import xenv

U = 10 ** 6
ZERO = b"\0" * 32
ALICE = cm.key("x-alice")
# above CONVERSION_MAX_HARD: applied, and nothing is bought (skipped)
SKIPPED = 100 * U + 1


def leaf(cid, kind, wallet, units, price=0):
    return "0x" + certs.struct_hash("ExchangeCredit", [xenv.REG, cid, kind, wallet, units, price]).hex()


def got(x, first, n):
    return x.c.get("getApplied", cm.L(first), cm.I(n)).split("\n")


def cert(x, cid, kind, wallet, units, price=0, signers=None):
    return x.signer.cert("ExchangeCredit", [cid, kind, wallet, units, price], signers=signers)


def many(x, certs_):
    text = "\n".join(f"{c.fields}#{c.sigs}" for c in certs_)
    return x.c.ok(x.relayer, "relayMany", cm.S("ExchangeCredit"), cm.S(text)).split("\n")


def test_each_applied_credit_by_relay_and_relay_many(deploy, clock):
    x = xenv.setup(deploy, clock)
    x.ask(cm.key("x-maker-0"), 100, "0.05")
    assert got(x, 0, 3) == ["-"] * 3
    assert x.credit(0, 0, ALICE, 1 * U, 60_000) == "applied"
    others = [(2, 2, ZERO, 1 * U, 0), (1, 1, ALICE, SKIPPED, 0)]
    assert many(x, [cert(x, *o) for o in others]) == ["applied", "applied"]
    assert x.c.get("getCreditApplied", cm.L(1)).split("|")[1] == "0.000000"         # skipped, and still kept
    want = {0: leaf(0, 0, ALICE, 1 * U, 60_000), 2: leaf(*others[0]), 1: leaf(*others[1])}
    assert got(x, 0, 4) == [want[0], want[1], want[2], "-"]
    assert x.c.channels()["credits:target"] == (3, "0x" + certs.acc(
        "credits", [(str(i), bytes.fromhex(h[2:])) for i, h in want.items()])[1].hex())


def test_window_edges_slot_reuse_and_ids_never_applied(deploy, clock):
    x = xenv.setup(deploy, clock)
    assert x.credit(255, 1, ALICE, 1 * U) == "applied"
    batch = [cert(x, 256, 1, ALICE, 1 * U), cert(x, 255, 1, ALICE, 2 * U), cert(x, 3, 1, ALICE, 1 * U, signers=[0])]
    assert many(x, batch) == ["limit", "done", "signature"]
    assert got(x, 254, 3) == ["-", leaf(255, 1, ALICE, 1 * U), "-"]
    assert got(x, 3, 1) == ["-"]
    assert x.credit(0, 1, ALICE, 2 * U) == "applied"
    assert x.credit(256, 1, ALICE, 3 * U) == "applied"                              # the slot of id 0
    assert got(x, 0, 1) == ["-"]
    assert got(x, 255, 2) == [leaf(255, 1, ALICE, 1 * U), leaf(256, 1, ALICE, 3 * U)]
    assert got(x, 512, 1) == ["-"]
    assert len(got(x, 0, 1000)) == 256
