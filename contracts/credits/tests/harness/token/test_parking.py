"""Parking of small balances on the executor (spec §5.5.2 "Parking", revision 9.19): which calls park, `unpark` and its
caller rules, parking against a mint order, a range of debits and a user's transfer, the dearest call, and the replay of the
attack that only debits can make. What is parked, the root and the sum: unit/token/ParkTest.

The executor runs with the heap of a node (-Xmx768m)."""
import os
import pathlib
import statistics
import sys
import time

import certs
import contract as cm
import pytest
import tenv

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "multi" / "stress"))
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent.parent))
from relay import invariants  # noqa: E402
from splice import splice, table  # noqa: E402

WHALE = cm.key("p-whale")
STRANGER = cm.key("p-stranger")
ONE = 10 ** 6
CENT = 10_000
PARK = 256
CAP = 22_000
ZERO = b"\0" * 32


@pytest.fixture(scope="module")
def ex(request):
    import executor_harness as h
    trace_dir = request.config.getoption("--trace-dir")
    work = request.config.getoption("--work") or os.path.join(os.path.abspath(trace_dir or "."), "harness-run")
    e = h.Executor(request.config.getoption("--jar"), request.config.getoption("--jdk"), os.path.join(work, "executor-768"),
                   java_opts=("-Xmx768m",))
    e.start()
    yield e
    e.stop()


def new(deploy, clock, cap=300, amount="3000", **kw):
    """Token with a small HOLDER_CAP (parking from cap - 256 rows on) and WHALE funded."""
    t = tenv.setup(deploy, clock, HOLDER_CAP=str(cap), **kw)
    t.fund(WHALE, amount)
    t.wallets = {}
    return t


def maker(t, name):
    k = cm.key(name)
    t.wallets[cm.b58(k)] = k
    return k


def small_rows(t, n, units=CENT, label="m"):
    """n new rows of `units` through ranges of at most 64 debits (each range a relay, which parks first)."""
    credit = t.c.ok(WHALE, "toExchange", cm.D(tenv.dec(n * units + 2 * ONE)), cm.D("0"))
    ks = [maker(t, f"p-{label}-{i}") for i in range(n)]
    nxt = t.counters()[0]
    for at in range(0, n, 64):
        rows = [(nxt + at + i, credit, 1, k, units) for i, k in enumerate(ks[at:at + 64])]
        assert t.debits(rows) == "applied"
    return ks


def info(t):
    """getParkedInfo as (buckets, max, firstKept, parked units)."""
    b, m, f, p = t.c.get("getParkedInfo").split("|")
    return int(b), int(m), int(f), int(p.replace(".", ""))


def holders(t):
    return int(t.c.get("getState").split("|")[4])


def leaf(k, units):
    return certs.keccak(k + units.to_bytes(8, "big"))


def listed(t, bucket):
    """(root, the 256 leaves) of a kept bucket, from getParked."""
    lines = t.c.get("getParked", cm.L(bucket)).split("\n")
    assert len(lines) == PARK + 1
    leaves = []
    for line in lines[1:]:
        if line == "-":
            leaves.append(ZERO)
        else:
            wallet, amount = line.split("|")
            leaves.append(leaf(t.wallets[wallet], int(amount.replace(".", ""))))
    return lines[0], leaves


def path_of(leaves, index):
    """The 8 siblings of leaf `index`, bottom first, as unpark's path."""
    level, path = leaves, b""
    for d in range(8):
        path += level[(index >> d) ^ 1]
        level = [certs.keccak(level[i] + level[i + 1]) for i in range(0, len(level), 2)]
    return "0x" + path.hex()


def proof(t, k, bucket=0):
    """(index, units, path) of k's parked row."""
    lines = t.c.get("getParked", cm.L(bucket)).split("\n")[1:]
    index = next(i for i, line in enumerate(lines) if line.startswith(cm.b58(k) + "|"))
    units = int(lines[index].split("|")[1].replace(".", ""))
    return index, units, path_of(listed(t, bucket)[1], index)


class Kept:
    """A bucket as a relayer keeps it from the list Token showed: it gives proofs after the list is gone."""

    def __init__(self, t, bucket):
        self.t, self.bucket = t, bucket
        self.lines = t.c.get("getParked", cm.L(bucket)).split("\n")[1:]
        self.leaves = listed(t, bucket)[1]
        self.keys = [t.wallets[line.split("|")[0]] for line in self.lines]

    def take(self, who, index):
        """unpark of leaf `index` for its owner, sent by `who`."""
        units = int(self.lines[index].split("|")[1].replace(".", ""))
        self.t.c.ok(who, "unpark", *args(self.keys[index], self.bucket, index, units, path_of(self.leaves, index)))
        self.leaves[index] = ZERO
        return self.keys[index], units


def args(owner, bucket, index, units, path, to=""):
    return (cm.S(cm.b58(owner) if isinstance(owner, bytes) else owner), cm.L(bucket), cm.I(index), cm.D(tenv.dec(units)),
            cm.S(path), cm.S(cm.b58(to) if isinstance(to, bytes) else to))


def unpark(t, who, owner, to="", bucket=0):
    index, units, path = proof(t, owner, bucket)
    t.c.ok(who, "unpark", *args(owner, bucket, index, units, path, to))
    return units


def parked_token(deploy, clock, **kw):
    t = new(deploy, clock, **kw)
    ks = small_rows(t, PARK)
    t.c.ok(STRANGER, "register")
    assert info(t) == (1, 8192, 0, PARK * CENT)
    return t, ks


# ---- which calls park ---------------------------------------------------------------------------------------------

def test_only_relay_register_and_unpark_park(deploy, clock):
    t = new(deploy, clock)
    ks = small_rows(t, PARK)
    n2 = maker(t, "p-n2")                                # parked below: its key is needed for the proofs
    assert info(t) == (0, 8192, 0, 0)
    t.transfer(WHALE, cm.key("p-other"), "1")
    t.transfer(ks[0], ks[1], "0.000001")                 # a rest below 0.01 goes to the dust: 255 candidates
    t.transfer(WHALE, ks[0], "1")                        # a new holder of 1 csUSDC, never parked
    small_rows(t, 0, label="none")
    t.c.ok(WHALE, "approve", cm.S(cm.b58(cm.key("p-sp"))), cm.D("1"))
    t.c.ok(cm.key("p-sp"), "transferFrom", cm.S(cm.b58(WHALE)), cm.S(cm.b58(ks[2])), cm.D("0.5"))
    t.c.ok(WHALE, "burnForEvm", cm.D("5"), cm.S("0x" + "11" * 20))
    t.transfer(WHALE, cm.key("p-n1"), "1")
    t.c.ok(cm.key("p-n1"), "transfer", cm.S(cm.b58(n2)), cm.D("1"))
    t.transfer(n2, WHALE, "0.99")            # a candidate again
    assert info(t) == (0, 8192, 0, 0)                    # no user call parked
    before = t.accounts()
    t.c.ok(STRANGER, "register")
    assert info(t)[0] == 1
    after = t.accounts()
    assert after["supply"] == before["supply"] and str(after["parked"]) != "0.000000"
    t.c.ok(STRANGER, "register")
    assert info(t)[0] == 1                               # fewer than 256 candidates are left
    small_rows(t, PARK, label="again")                   # its ranges park nothing: 256 candidates only at the end
    assert info(t)[0] == 1
    unpark(t, STRANGER, ks[5])
    assert info(t)[0] == 2                               # unpark opens a row, so it parks first


def many(t, cs):
    return t.c.ok(t.relayer, "relayMany", cm.S("MintOrder"), cm.S("\n".join(f"{c.fields}#{c.sigs}" for c in cs))).split("\n")


def test_relay_many_parks_once(deploy, clock):
    t = new(deploy, clock)
    small_rows(t, PARK)
    cs = [t.order_cert(t.next_id + i, cm.key(f"p-many-{i}"), CENT) for i in range(16)]      # 16 more rows of 0.01
    assert many(t, cs) == ["applied"] * 16
    assert info(t) == (1, 8192, 0, PARK * CENT) and holders(t) == 17


def test_a_wallet_of_half_a_csusdc_spends_in_the_call_at_which_token_is_full(deploy, clock):
    """Brief test 8: the user's own call does not park, so what it spends is still there."""
    t = new(deploy, clock)
    half = maker(t, "p-half")
    t.transfer(WHALE, half, "1")
    t.transfer(half, WHALE, "0.5")
    small_rows(t, PARK)                                  # the next relay would park it with the others
    t.transfer(half, cm.key("p-m-7"), "0.3")
    assert str(t.balance(half)) == "0.200000" and info(t)[0] == 0


def test_every_state_register_parks_and_unpark_works(deploy, clock):
    t, ks = parked_token(deploy, clock)
    n1, n2 = t.members[0].node, t.members[1].node

    def round_(owner, label):
        unpark(t, STRANGER, owner)
        assert str(t.balance(owner)) == "0.010000", label

    assert t.decide(1, tenv.K_BLOCK) == "applied"
    round_(ks[0], "blocked")
    t.withdraw_only(clock)
    assert t.decide(2, tenv.K_MIGRATION, cm.b58(cm.key("p-new-token")), "0x" + "22" * 20, executed_at=clock.now - 1000) == "applied"
    round_(ks[1], "migration set")
    t.c.ok(n1, "pause", cm.S("test"))
    round_(ks[2], "paused")
    t.c.ok(n2, "pause", cm.S("test"))
    assert t.c.get("getPause").startswith("2|")
    round_(ks[3], "full pause")
    assert t.accounts()["parked"] == tenv.Decimal(tenv.dec((PARK - 4) * CENT))


def test_register_parks_while_paused_and_blocked(deploy, clock):
    t = new(deploy, clock)
    small_rows(t, PARK)
    t.c.ok(t.members[0].node, "pause", cm.S("test"))
    t.c.ok(t.members[1].node, "pause", cm.S("test"))
    assert t.decide(1, tenv.K_BLOCK) == "applied"        # this relay parks, at a full pause
    assert info(t)[0] == 1


def test_nothing_before_the_genesis(deploy, clock):
    c = deploy("CsUsdcToken", tenv.consts_for("0x" + "00" * 32))
    c.ok(STRANGER, "register")
    assert c.get("getParkedInfo") == "0|8192|0|0.000000"
    c.fails(STRANGER, "unpark", *args(STRANGER, 0, 0, CENT, "0x" + "00" * 256), prefix="state")


# ---- unpark -------------------------------------------------------------------------------------------------------

def test_who_may_take_a_balance_back_and_where_to(deploy, clock):
    t, ks = parked_token(deploy, clock)
    supply = t.accounts()["supply"]
    root = listed(t, 0)[0]
    assert t.balance(ks[0]) == 0 and t.accounts()["supply"] == supply
    o = ks[0]
    index, units, path = proof(t, o)
    assert units == CENT and t.c.get("getParked", cm.L(1)) == ""

    def no(who, prefix, *a):
        t.c.fails(who, "unpark", *args(*a), prefix=prefix)

    no(STRANGER, "address", o, 0, index, units, path, STRANGER)
    no(STRANGER, "address", o, 0, index, units, path, ks[1])
    for bad in (tenv.EXCHANGE, t.c.address, cm.b58(tenv.addr("custody")), "not a key"):
        no(o, "address", o, 0, index, units, path, bad)
    no(STRANGER, "address", "not a key", 0, index, units, path)
    no(STRANGER, "amount", o, 0, index, 0, path)
    no(STRANGER, "amount", o, 0, index, -CENT, path)
    no(STRANGER, "proof", ks[1], 0, index, units, path)
    no(STRANGER, "proof", o, 0, index, units + 1, path)
    no(STRANGER, "proof", o, 0, (index + 1) % PARK, units, path)
    no(STRANGER, "proof", o, 1, index, units, path)
    no(STRANGER, "proof", o, -1, index, units, path)
    no(STRANGER, "proof", o, 0, index + PARK, units, path)
    no(STRANGER, "proof", o, 0, -1, units, path)
    for bad in (path[:-64], path + "00" * 32, path[2:], "", "0x" + "00" * 256):
        no(STRANGER, "proof", o, 0, index, units, bad)
    assert listed(t, 0)[0] == root
    # a stranger pays the fee, the owner gets it
    t.c.ok(STRANGER, "unpark", *args(o, 0, index, units, path))
    assert str(t.balance(o)) == "0.010000" and t.balance(STRANGER) == 0
    no(STRANGER, "proof", o, 0, index, units, path)
    no(o, "proof", o, 0, index, units, path)
    assert t.c.get("getParked", cm.L(0)).split("\n")[index + 1] == "-"
    # the others' proofs are made again; a stranger may name the owner
    unpark(t, STRANGER, ks[1], to=ks[1])
    assert str(t.balance(ks[1])) == "0.010000"
    # the owner may name another wallet, a new one below 1 csUSDC
    other = cm.key("p-elsewhere")
    unpark(t, ks[2], ks[2], to=other)
    assert str(t.balance(other)) == "0.010000" and t.balance(ks[2]) == 0
    a = t.accounts()
    assert a["supply"] == supply and a["parked"] == tenv.Decimal(tenv.dec((PARK - 3) * CENT))
    assert info(t) == (1, 8192, 0, (PARK - 3) * CENT)


def test_the_scenarios_ledger_sum_counts_what_is_parked(deploy, clock):
    """I5 as tests/relay/invariants.py checks it after every pump of a scenario: with a bucket made, the balances of the
    wallets alone no longer make up the supply."""
    t, _ = parked_token(deploy, clock)
    bridge = scenario(t)
    a = invariants.accounts(bridge)
    total = sum(invariants.dec(t.c.get("balanceOf", cm.S(w))) for w in sorted(invariants.holders(bridge, None)))
    assert a["parked"] == PARK * CENT and total + a["exchange"] + a["fund"] + a["dust"] == a["supply"] - a["parked"]
    invariants.check_i5(bridge, None)


def scenario(t):
    """t as tests/relay/invariants.py reads a bridge, over the wallets this file made."""
    class NoDebits:
        def get(self, method, *a):
            return 0

    class Bridge(dict):
        wallets = list(t.wallets) + [cm.b58(WHALE)]

    return Bridge(Token=t.c, Exchange=NoDebits())


# ---- unpark parks too (§5.5.2 "When") -------------------------------------------------------------------------------

def test_many_unparks_in_a_row_keep_the_rows_at_the_cap(deploy, clock):
    """Every parked balance of two buckets taken back with no relay between: unpark opens rows, so it parks too, and the
    ledger stays at or below HOLDER_CAP - 256 rows and the one it pays into."""
    cap = 600
    t = new(deploy, clock, cap=cap)
    small_rows(t, 3 * PARK, label="a")                   # the ranges park twice
    small_rows(t, 64, label="b")
    assert info(t)[0] == 2 and holders(t) == 321
    buckets = [Kept(t, 0), Kept(t, 1)]
    most = 0
    for b in buckets:
        for index in range(PARK):
            owner, units = b.take(STRANGER, index)
            most = max(most, holders(t))
            assert most <= cap - PARK + 1, f"{most} rows after leaf {index} of bucket {b.bucket}"
    assert info(t)[0] > 2 and most == cap - PARK                  # at the threshold a call parks before it pays
    invariants.check_i5(scenario(t), None)


def test_an_unpark_whose_own_call_parks(deploy, clock):
    """The parking of the call runs first: the proof stays good, though the bucket it takes from stops being one of the
    last 4 kept ones, and the receiver's own row, parked in this call, is opened again by the balance it gets."""
    t = new(deploy, clock)
    for i in range(4):
        small_rows(t, PARK, label=f"k{i}")
        t.c.ok(STRANGER, "register")
    assert info(t) == (4, 8192, 0, 4 * PARK * CENT)
    first = Kept(t, 0)
    owner = first.keys[7]
    t.fund(owner, "0.02")
    small_rows(t, PARK - 1, label="last")                # with the owner's row 256 candidates, and no call has parked yet
    assert info(t)[0] == 4 and str(t.balance(owner)) == "0.020000"
    supply = t.accounts()["supply"]
    first.take(STRANGER, 7)
    assert info(t) == (5, 8192, 1, (4 * PARK - 1 + PARK - 1) * CENT + 2 * CENT)
    assert str(t.balance(owner)) == "0.010000"           # the 0.02 it had is in bucket 4
    assert "\n" not in t.c.get("getParked", cm.L(0))     # only the root: the list is no longer kept
    assert f"{cm.b58(owner)}|0.020000" in t.c.get("getParked", cm.L(4)).split("\n")
    assert t.accounts()["supply"] == supply
    invariants.check_i5(scenario(t), None)
    unpark(t, STRANGER, owner, bucket=4)
    assert str(t.balance(owner)) == "0.030000"
    invariants.check_i5(scenario(t), None)


@pytest.mark.parametrize("why", ["255 candidates", "no bucket left"])
def test_unpark_pays_when_nothing_can_be_parked(deploy, clock, why):
    t, ks = parked_token(deploy, clock)
    b = Kept(t, 0)
    if why == "no bucket left":
        root = bytes.fromhex(listed(t, 0)[0][2:])
        t.c.contract.state = splice(t.c.contract.state, root,
                                    root + b"".join(cm.key(f"p-full-{i}") for i in range(8191)))
    n = PARK if why == "no bucket left" else PARK - 1
    small_rows(t, n, label="z")
    made, rows = info(t)[0], holders(t)
    assert made == (8192 if why == "no bucket left" else 1) and rows > 300 - PARK
    owner, units = b.take(STRANGER, 3)
    assert info(t)[0] == made and holders(t) == rows + 1 and str(t.balance(owner)) == "0.010000"


def test_a_small_transfer_to_a_parked_wallet_is_refused_a_mint_order_and_a_debit_are_not(deploy, clock):
    """What parking changes for others (spec 3.3 item 43): a parked wallet has no row, so a transfer of less than
    1 csUSDC to it is a new holder's. A mint order and a debit open its row whatever the amount."""
    t, ks = parked_token(deploy, clock)
    for k in (ks[0], ks[1], ks[2]):
        assert t.balance(k) == 0
    t.c.fails(WHALE, "transfer", cm.S(cm.b58(ks[0])), cm.D("0.999999"), prefix="amount: new holder")
    t.transfer(WHALE, ks[0], "1")
    t.fund(ks[1], "0.02")
    nxt = t.counters()[0]
    assert t.debits([(nxt, 0, 1, ks[2], 30_000)]) == "applied"
    assert [str(t.balance(k)) for k in ks[:3]] == ["1.000000", "0.020000", "0.030000"]
    # and what was parked is still there to take back, on top
    unpark(t, STRANGER, ks[1])
    assert str(t.balance(ks[1])) == "0.030000"


# ---- parking never refuses ----------------------------------------------------------------------------------------

def test_a_mint_order_and_64_debits_go_through_in_the_call_that_parks(deploy, clock):
    t = new(deploy, clock)
    small_rows(t, PARK, label="a")
    assert info(t)[0] == 0
    t.fund(cm.key("p-depositor"), "5")                   # the mint order's call parks
    assert info(t)[0] == 1 and str(t.balance(cm.key("p-depositor"))) == "5.000000"
    credit = t.c.ok(WHALE, "toExchange", cm.D("500"), cm.D("0"))
    small_rows(t, PARK, label="b")
    assert info(t)[0] == 1
    nxt = t.counters()[0]
    rows = [(nxt + i, credit, 1, cm.key(f"p-paid-{i}"), ONE) for i in range(64)]
    assert t.debits(rows) == "applied"
    assert info(t)[0] == 2 and str(t.balance(cm.key("p-paid-63"))) == "1.000000"


def test_full_of_rows_of_one_csusdc_nothing_is_parked_or_refused(deploy, clock):
    t = new(deploy, clock)
    for i in range(299):
        t.transfer(WHALE, cm.key(f"p-big-{i}"), "1")
    assert holders(t) == 300
    t.c.fails(WHALE, "transfer", cm.S(cm.b58(cm.key("p-new"))), cm.D("1"), prefix="limit")
    t.fund(cm.key("p-depositor"), "5")
    small_rows(t, 64, units=ONE, label="c")
    assert holders(t) == 365 and info(t) == (0, 8192, 0, 0)


def test_with_8192_buckets_nothing_more_is_parked_or_refused(deploy, clock):
    t, _ = parked_token(deploy, clock)
    root = bytes.fromhex(listed(t, 0)[0][2:])
    index, units, path = proof(t, cm.key("p-m-0"))       # its list is no longer kept among 8,192 buckets
    t.c.contract.state = splice(t.c.contract.state, root, root + b"\x11" * 32 * 8191)
    small_rows(t, PARK, label="z")
    t.fund(cm.key("p-depositor"), "5")
    t.c.ok(STRANGER, "register")
    assert info(t)[0] == 8192 and str(t.balance(cm.key("p-depositor"))) == "5.000000"
    assert str(t.balance(cm.key("p-z-0"))) == "0.010000"
    t.c.ok(STRANGER, "unpark", *args(cm.key("p-m-0"), 0, index, units, path))      # a full table of roots does not stop it
    assert str(t.balance(cm.key("p-m-0"))) == "0.010000"


# ---- the dearest call (brief test 11) -----------------------------------------------------------------------------

def bal(k, units):
    return k + units.to_bytes(8, "big")


def full_token(deploy, clock):
    """Token as full as a call can find it: 64 members, 22,000 holders of which 256 may be parked, 512 allowances, the
    burn ring full, 1,023 open credits, 8,191 roots and 4 lists."""
    t = tenv.setup(deploy, clock)
    keys = certs.make_keys(64, "p-64")
    members = tenv.members(keys)
    assert t.c.relay(t.relayer, t.signer.signer_set(1, members, signers=[0, 1])) == "applied"
    t.signer = certs.TestSigner(keys, chain_id=137, bridge=tenv.REG, vault=tenv.VAULT)
    t.members = members
    t.wallets = {}
    t.fund(WHALE, "900000")
    firsts = small_rows(t, PARK, label="first")
    # fill the table to the cap with holders of 1 csUSDC around the 256 cents: a register then parks the cents
    have = int(t.balance(WHALE) * ONE)
    ex_units = int(t.accounts()["exchange"] * ONE)
    hs = [cm.key(f"p-h-{i}") for i in range(CAP - 1)]
    others, refill = hs[PARK:], hs[:PARK]
    whale = bal(WHALE, have - len(hs) * ONE)
    base = [bal(ZERO, ex_units)] + [bal(k, ONE) for k in others]
    cents = [bal(k, CENT) for k in firsts]
    t.c.contract.state = splice(t.c.contract.state, table([bal(ZERO, ex_units), bal(WHALE, have)] + cents),
                                table(base + [whale] + cents))
    t.c.ok(STRANGER, "register")
    assert info(t)[0] == 1
    state = splice(t.c.contract.state, table(base + [whale]), table(base + [whale] + [bal(k, ONE) for k in refill]))
    # the four lists and the 8,191 roots
    rows = b"".join(bal(cm.key(f"p-first-{i}"), CENT) for i in range(PARK))
    rows = b"".join(sorted(rows[i:i + 40] for i in range(0, len(rows), 40)))
    state = splice(state, rows, rows * 4)
    root = bytes.fromhex(listed(t, 0)[0][2:])
    state = splice(state, root, root + b"".join(cm.key(f"p-root-{i}") for i in range(8190)))   # the same on both executors
    t.c.contract.state = state
    assert holders(t) == CAP and info(t)[0] == 8191
    n = 0
    for i in range(26):
        for j in range(20):
            if n == 512:
                break
            t.c.ok(hs[i], "approve", cm.S(cm.b58(cm.key(f"p-sp-{i}-{j}"))), cm.D("1"))
            n += 1
    for _ in range(512):
        t.c.ok(WHALE, "burnForEvm", cm.D("5"), cm.S("0x" + "11" * 20))
    seven = list(range(7))
    for _ in range(1022):
        assert t.order(t.next_id, hs[0], 0, 0, ONE, signers=seven) == "applied"
        t.next_id += 1
    for i in range(100, 100 + PARK):                     # 256 of them may now be parked (no call of theirs parks)
        t.transfer(hs[i], WHALE, "0.99")
    assert info(t)[0] == 8191
    return t, hs


def measure(t, label, fn, reps=5):
    state = t.c.contract.state
    ms = []
    for _ in range(reps):
        t.c.contract.state = state
        t0 = time.perf_counter()
        r = fn()
        ms.append(round((time.perf_counter() - t0) * 1000))
        assert set([r] if isinstance(r, str) else r) == {"applied"}, f"{label}: {r}"
    assert info(t)[0] == 8192, f"{label}: the call parked nothing"
    t.c.contract.state = state
    print(f"DEAREST {label}: median {statistics.median(ms)} ms, max {max(ms)} ms, state {len(state)} B", flush=True)
    assert statistics.median(ms) < 1000, f"{label}: {ms}"


def test_the_dearest_call(deploy, clock):
    t, hs = full_token(deploy, clock)
    clock.advance(hours=1)                               # the hourly snapshot and the buyback slot are due
    order = t.order_cert(t.next_id, cm.key("p-new"), 0, 0, ONE)
    measure(t, "relay MintOrder with a conversion, 64 signatures", lambda: t.c.relay(t.relayer, order))
    nxt = t.counters()[0]
    credit = 0                                           # the toExchange of small_rows, still open
    rows = [(nxt + i, credit, 1, cm.key(f"p-paid-{i}"), 1_000) for i in range(64)]
    cert = t.debits_cert(rows)
    measure(t, "relay ExchangeDebits, 64 debits to new wallets, 64 signatures", lambda: t.c.relay(t.relayer, cert))
    orders = [t.order_cert(t.next_id + i, cm.key(f"p-many-{i}"), ONE, 0, ONE if i == 0 else 0, signers=list(range(7)))
              for i in range(9)]
    measure(t, "relayMany, 9 mint orders of 7 signatures", lambda: many(t, orders))
    one = t.order_cert(t.next_id, cm.key("p-one"), 0, 0, ONE)
    measure(t, "relayMany, one mint order of 64 signatures", lambda: many(t, [one]))


# ---- the attack (brief test 9) ------------------------------------------------------------------------------------

def test_rows_stay_bounded_when_debits_open_them(deploy, clock, executor):
    """100,000 rows of 0.01 through debits, on a node's heap: Token never holds more than 21,744 + 64 rows, and 600 more
    calls after it answer."""
    t = tenv.setup(deploy, clock)
    t.fund(WHALE, "20000")
    credit = t.c.ok(WHALE, "toExchange", cm.D("1002"), cm.D("0"))
    friend = cm.key("p-friend")
    t.fund(friend, "5")
    most, n = 0, 0
    t0 = time.perf_counter()
    while n < 100_000:
        rows = [(n + i, credit, 1, cm.key(f"p-a-{n + i}"), CENT) for i in range(min(64, 100_000 - n))]
        assert t.debits(rows) == "applied"
        n += len(rows)
        most = max(most, holders(t))
        assert most <= CAP - PARK + 64, f"{most} rows after {n}"
    for i in range(300):
        t.transfer(WHALE, friend, "0.01")
        t.c.ok(STRANGER, "register")
    print(f"ATTACK most rows {most}, buckets {info(t)[0]}, state {len(t.c.contract.state)} B, "
          f"{round(time.perf_counter() - t0)} s", flush=True)
    a = t.accounts()
    assert a["parked"] == tenv.Decimal(tenv.dec(info(t)[3])) and info(t)[0] > 300
