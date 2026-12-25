"""Token beyond its holder cap. HOLDER_CAP (22,000) binds `transfer` only: a mint order and a debit always create their holder
(spec §3.3 item 16, "the cost degrades gracefully, 20 ms per MB"). How far does it degrade, and what does a holder cost?

Since parking (revision 9.19, §5.5.2) a `relay`, `relayMany` or `register` at 21,744 rows or more moves 256 rows below 1 csUSDC
out of the ledger, when 256 such rows exist: not `transfer`, and nothing with fewer candidates, as at the small caps below."""
import time

import certs
import contract as cm
import pytest
import tenv
from splice import splice, table

WHALE = cm.key("s-whale")
CENT = 10_000                                   # the least balance that keeps an entry
ENTRY = 40
CAP = 22_000


def bal(k, units):
    return k + units.to_bytes(8, "big")


def grown(t, n):
    """t's state with n holders: the whale and n - 1 wallets of 0.01 csUSDC taken from the whale's balance."""
    whole = int(t.balance(WHALE) * 10 ** 6)
    rows = [bal(cm.key(f"s-h-{i}"), CENT) for i in range(n - 1)] + [bal(WHALE, whole - (n - 1) * CENT)]
    return splice(t.c.contract.state, bal(WHALE, whole), table(rows))


def timed(fn):
    t0 = time.perf_counter()
    r = fn()
    return r, round((time.perf_counter() - t0) * 1000)


def relay(t, cert):
    return t.c.call(t.relayer, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs))


def test_state_of_token_against_its_holders(deploy, clock, report):
    """From the cap up to 3 million holders: the size, a transfer, a mint order to a new wallet. The first step where a call fails
    or lasts more than the 4 s a node waits (executor_receive_timeout) ends the run; it must be far beyond the cap."""
    t = tenv.setup(deploy, clock)
    t.fund(WHALE, "900000")
    base = t.c.contract.state
    last_ok = 0
    did = t.next_id
    for n in (CAP, 50_000, 100_000, 200_000, 400_000, 700_000, 1_000_000, 1_500_000, 2_000_000, 3_000_000):
        t.c.contract.state = base
        st = grown(t, n)
        row = {}
        for label, fn in (("transfer", lambda: t.c.call(WHALE, "transfer", cm.S(cm.b58(cm.key("s-h-3"))), cm.D("1"))),
                          ("mintOrder", lambda: relay(t, t.order_cert(did, cm.key(f"s-new-{n}"), 5_000_000)))):
            ms, r = [], None
            for _ in range(4):
                t.c.contract.state = st
                try:
                    r, x = timed(fn)
                except Exception as e:                                                   # noqa: BLE001 - the measure
                    r, x = {"ok": False, "error": f"{type(e).__name__}: {e}"[:200]}, -1
                ms.append(x)
                if not r["ok"]:
                    break
            row[label] = {"ms": ms, "ok": r["ok"], "error": r.get("error", "")[:160]}
        report("token-holders", holders=n, state=len(st), **row)
        if not all(v["ok"] and min(v["ms"]) < 4000 for v in row.values()):
            break
        assert int(t.c.get("getState").split("|")[4]) == n + 1 - 256      # the order made one more, after parking 256 cents
        last_ok = n
    report("token-holders-last-ok", holders=last_ok)
    assert last_ok >= 100_000


def test_a_holder_slot_costs_a_cent_not_a_coin(deploy, clock, report):
    """A new holder needs 1 csUSDC, but it may send 0.99 on: the entry stays with 0.01. So filling the table costs
    22,000 x 0.01 = 220 csUSDC and two calls each, not the 20,000 USDC of §3.3 item 16. At the real cap the next relayer call
    parks 256 of those rows (§5.5.2); here there are never 256, so none is."""
    t = tenv.setup(deploy, clock, HOLDER_CAP="30")
    t.fund(WHALE, "10")
    made = 0
    while True:
        w = cm.key(f"s-cent-{made}")
        r = t.c.call(WHALE, "transfer", cm.S(cm.b58(w)), cm.D("1"))
        if not r["ok"]:
            assert cm.error_message(r["error"]) == "limit: holders"
            break
        t.transfer(w, WHALE, "0.99")
        made += 1
    spent = 10 - t.balance(WHALE)
    report("holder-slot-cost", holders=made, csUSDC=str(spent), at_cap=str(CAP * spent / made))
    assert made == 29 and str(spent) == "0.290000"
    # the whole table is a stranger's: a transfer to a new wallet is refused, a deposit still gets its holder
    t.fund(cm.key("s-depositor"), "5")
    assert int(t.c.get("getState").split("|")[4]) == 31


def test_fifty_holders_for_one_swap_fee(deploy, clock, report):
    """The cheapest holders above the cap are the makers a buy pays: one debit range of 64 makers makes 64 holders, whatever the cap;
    the buyer pays one swap fee of 0.05 csUSDC, the makers' csUSDC and the CS stay with the attacker. Rows below 1 csUSDC, as
    here, are parked once the table is near its cap and 256 of them exist (§5.5.2)."""
    t = tenv.setup(deploy, clock, HOLDER_CAP="2")
    t.fund(WHALE, "100")
    k = t.c.ok(WHALE, "toExchange", cm.D("26"), cm.D("0"))
    rows = [(i, k, 1, cm.key(f"s-maker-{i}"), 500_000) for i in range(50)]
    assert t.debits(rows) == "applied"
    n = int(t.c.get("getState").split("|")[4])
    report("holders-by-debits", holders=n, fund=str(t.accounts()["fund"]))
    assert n == 51 and str(t.accounts()["fund"]) == "0.050000"


def test_the_512_allowances_of_everybody_for_a_quarter(deploy, clock, report):
    """512 allowances in all, 20 per owner: 26 wallets of 0.01 csUSDC take them all and nobody else can `approve` again.
    An open allowance also keeps its owner's row from being parked (§5.5.2): at most 512 rows."""
    t = tenv.setup(deploy, clock)
    t.fund(WHALE, "100")
    left = 512
    owners = 0
    while left:
        o = cm.key(f"s-owner-{owners}")
        owners += 1
        t.transfer(WHALE, o, "1")
        t.transfer(o, WHALE, "0.99")
        for j in range(min(20, left)):
            t.c.ok(o, "approve", cm.S(cm.b58(cm.key(f"s-sp-{j}"))), cm.D("0.000001"))
            left -= 1
    r = t.c.call(WHALE, "approve", cm.S(cm.b58(cm.key("s-dex"))), cm.D("5"))
    report("allowances-taken", owners=owners, csUSDC=str(owners * 0.01), calls=512 + 2 * owners, refused=cm.error_message(r["error"]))
    assert not r["ok"] and cm.error_message(r["error"]) == "limit: allowances"
    clock.advance(days=365)                                       # they never expire
    assert not t.c.call(WHALE, "approve", cm.S(cm.b58(cm.key("s-dex"))), cm.D("5"))["ok"]
