"""Exchange's channel ends against the reference accumulator (plan Task 9 fix round 1; Decision 18, spec §7.11):
`sets` (target), `credits` (target) and `debits` (source, the R3 leaf of certs.debit_leaf)."""
from decimal import Decimal

import certs
import contract as cm
import xenv
from test_asks import S1, BUYER


def end(x, name):
    n, a = x.c.channels()[name]
    return n, bytes.fromhex(a[2:])


def test_pad32_and_debit_leaf_reference():
    assert certs.pad32(1) == b"\0" * 31 + b"\1" and len(certs.pad32(2 ** 63 - 1)) == 32
    w = bytes(range(32))
    want = certs.keccak(certs.pad32(7) + certs.pad32(3) + certs.pad32(1) + w + certs.pad32(475_000))
    assert certs.debit_leaf(7, 3, 1, w, 475_000) == want


def test_sets_credits_debits_ends_equal_reference(deploy, clock):
    x = xenv.setup(deploy, clock)
    # sets: SignerSet 1 signed by T of set 0
    nxt = xenv.members(certs.make_keys(3, "x-member-next"))
    assert x.c.relay(x.relayer, x.signer.signer_set(1, nxt)) == "applied"
    set_hash = certs.struct_hash("SignerSet", certs.signer_set_values(1, nxt, True))
    assert end(x, "sets:target") == certs.acc("sets", [("1", set_hash)])
    # the new set signs from now on
    x.signer = certs.TestSigner(certs.make_keys(3, "x-member-next"), chain_id=137, bridge=xenv.REG, vault=xenv.VAULT)

    # two credits: the first spends exactly 10 CS of the ask, the second more than the ask holds (a rest)
    x.ask(S1, "30", "0.05")
    credits = [(0, 0, BUYER, 500_000, 0), (1, 0, BUYER, 2_000_000, 0)]
    for v in credits:
        assert x.credit(*v) == "applied"
    rec = [(str(v[0]), certs.struct_hash("ExchangeCredit", [xenv.REG] + list(v))) for v in credits]
    assert end(x, "credits:target") == certs.acc("credits", rec)

    # debits 0 (maker, credit 0), 1 (maker, credit 1: the ask's last 20 CS for 1 csUSDC), 2 (the rest of credit 1)
    lines = x.c.gett("getDebitsFrom", cm.L(0), cm.I(10))
    want = [(0, 0, 1, S1, 500_000), (1, 1, 1, S1, 1_000_000), (2, 1, 0, BUYER, 1_000_000)]
    assert [tuple(line.split("|")[:5]) for line in lines] == [
        (str(i), str(c), str(k), cm.b58(w), f"{Decimal(u) / 10 ** 6:.6f}") for i, c, k, w, u in want]
    leaves = [(str(i), certs.debit_leaf(i, c, k, w, u)) for i, c, k, w, u in want]
    assert end(x, "debits:source") == certs.acc("debits", leaves)
    assert x.c.channels()["payouts:target"] == (0, "0x" + "00" * 32)
    # the channel tests (a)-(c) of Decision 18 on the source end: equal in any order, no gap
    certs.check_channel(x.c, "debits", "source", leaves, resend=lambda keys: None)
