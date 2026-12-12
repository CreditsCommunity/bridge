"""Reward pots and Payout parts (plan Task 11; spec §5.7.4, M10, I28): `relay Payout` at T credits floor6(pot × ppb
/ 10^9) to each wallet's claim; an entry without a claim slot stays pending and is retried by the same part; Σ ppb of
an epoch ≤ 10^9; four open epochs, an epoch closes into the current pot; the `payouts` target end."""
from decimal import Decimal

import certs
import contract as cm
import xenv
from test_asks import S1, fill_claims

DAY = 86_400_000
EPOCH = 7 * DAY
U = 10 ** 6
ZERO = b"\0" * 32


def setup(deploy, clock, **kw):
    return xenv.audit(xenv.setup(deploy, clock, **kw))


def wallet(i):
    return cm.key(f"x-payee-{i}")


def payload(entries):
    """`wallet:ppb,...` sorted by raw key (spec §5.4 payload formats)."""
    return ",".join(f"{cm.b58(w)}:{p}" for w, p in sorted(entries))


def cert(x, epoch, part, entries, signers=None):
    p = payload(entries) if isinstance(entries, list) else entries
    return x.signer.cert("Payout", [epoch, part, None], p, signers=signers)


def relay(x, epoch, part, entries):
    return x.c.relay(x.relayer, cert(x, epoch, part, entries))


def refused(x, epoch, part, entries, prefix):
    c = cert(x, epoch, part, entries)
    return x.c.fails(x.relayer, "relay", cm.v_str(c.type), cm.v_str(c.fields), cm.v_str(c.payload), cm.v_str(c.sigs),
                     prefix=prefix)


def pot(x, epoch):
    e, p, paid, parts, closed = x.c.get("getPot", cm.L(epoch)).split("|")
    return Decimal(p), Decimal(paid), int(parts), int(closed)


def at_epoch(clock, e):
    clock.set(max(clock.now, xenv.T0 + e * EPOCH))


def slice_pot(x, cid, units):
    """A slice of units csUSDC on an ask of S1 at 0.05: units × 20 CS into the current pot."""
    x.ask(S1, str(Decimal(units) * 20 / U + 10), "0.05")
    assert x.credit(cid, 2, ZERO, units) == "applied"


def test_credit_floor6_pot_ppb(deploy, clock):
    x = setup(deploy, clock)
    slice_pot(x, 0, 12_500_000)                                     # 250 CS
    refused(x, 0, 0, [(wallet(0), 1)], "time")                      # epoch 0 has not ended
    at_epoch(clock, 1)
    assert relay(x, 0, 0, [(wallet(0), 333_333_333), (wallet(1), 333_333_333)]) == "applied"
    assert x.claimable(wallet(0)) == Decimal("83.333333") == x.claimable(wallet(1))
    assert pot(x, 0) == (Decimal("250"), Decimal("166.666666"), 1, 0)
    assert x.c.get("getCertDone", cm.S("Payout"), cm.S("0:0")) == "applied"
    refused(x, 0, 0, [(wallet(0), 333_333_333), (wallet(1), 333_333_333)], "done")
    x.i4()


def test_sum_parts_at_most_1e9(deploy, clock):
    x = setup(deploy, clock)
    slice_pot(x, 0, 12_500_000)
    at_epoch(clock, 1)
    assert relay(x, 0, 0, [(wallet(0), 600_000_000)]) == "applied"
    refused(x, 0, 1, [(wallet(1), 400_000_001)], "cap")
    assert x.c.get("getCertDone", cm.S("Payout"), cm.S("0:1")) == "none"
    assert relay(x, 0, 1, [(wallet(1), 400_000_000)]) == "applied"
    assert pot(x, 0) == (Decimal("250"), Decimal("250"), 2, 1)       # 10^9 reached: closed
    refused(x, 0, 2, [(wallet(2), 1)], "done")
    assert x.c.get("getCertDone", cm.S("Payout"), cm.S("0:2")) == "stale"
    x.i4()


def test_noncanonical_payload_mismatch(deploy, clock):
    x = setup(deploy, clock)
    slice_pot(x, 0, 1_000_000)
    at_epoch(clock, 1)
    a, b = sorted([wallet(3), wallet(4)])
    # unsorted, duplicate, a leading zero, zero, empty, not a wallet
    for bad in (f"{cm.b58(b)}:1,{cm.b58(a)}:1", f"{cm.b58(a)}:1,{cm.b58(a)}:1", f"{cm.b58(a)}:01", f"{cm.b58(a)}:0",
                "", "not-a-wallet:1"):
        refused(x, 0, 0, bad, "mismatch")
    refused(x, 0, 0, f"{cm.b58(a)}:1000000001", "cap")
    refused(x, 0, 64, [(a, 1)], "limit")
    x.i4()


def test_entry_without_slot_pending_retried(deploy, clock):
    x = xenv.audit(xenv.setup(deploy, clock, n=2))
    fill_claims(x)                                                  # 1,024 claims of 0.002 CS
    slice_pot(x, 1024, 1_000_000)                                   # 20 CS
    at_epoch(clock, 1)
    entries = [(wallet(0), 500_000_000), (wallet(1), 250_000_000)]
    assert relay(x, 0, 0, entries) == "pending"
    assert x.c.get("getCertDone", cm.S("Payout"), cm.S("0:0")) == "pending"
    assert x.c.get("getBounds").split("|")[5] == "2/256"
    assert relay(x, 0, 0, entries) == "pending"                     # retried: still no slot
    assert pot(x, 0) == (Decimal("20"), Decimal("0"), 1, 0)
    r = x.c.call(S1, "deliverCs", cm.S(cm.b58(cm.key("x-claim-0"))))
    assert r["ok"]
    assert relay(x, 0, 0, entries) == "pending"                     # one slot: the first entry by key
    x.c.ok(S1, "deliverCs", cm.S(cm.b58(cm.key("x-claim-1"))))
    assert relay(x, 0, 0, entries) == "applied"
    assert x.claimable(wallet(0)) == Decimal("10") and x.claimable(wallet(1)) == Decimal("5")
    assert x.c.get("getCertDone", cm.S("Payout"), cm.S("0:0")) == "applied"
    refused(x, 0, 0, entries, "done")
    x.i4()


def test_payout_part_64_and_65_wallets(deploy, clock):
    x = setup(deploy, clock)
    slice_pot(x, 0, 1_000_000)
    at_epoch(clock, 1)
    assert relay(x, 0, 0, [(wallet(i), 1_000_000) for i in range(64)]) == "applied"
    assert x.claimable(wallet(63)) == Decimal("0.02")
    refused(x, 0, 1, [(wallet(100 + i), 1_000) for i in range(65)], "limit")
    x.i4()


def test_epoch_closed_after_4_joins_next_done(deploy, clock):
    """A pot whose payout has not started 4 epochs later joins the current pot and its epoch closes (`done`); a
    started epoch closes the same way, its rest joining the pot."""
    x = setup(deploy, clock)
    slice_pot(x, 0, 1_000_000)                                      # epoch 0: 20 CS
    at_epoch(clock, 1)
    slice_pot(x, 1, 2_000_000)                                      # epoch 1: 40 CS
    at_epoch(clock, 2)
    assert relay(x, 1, 0, [(wallet(0), 500_000_000)]) == "applied"  # epoch 1 started: 20 CS paid
    at_epoch(clock, 3)
    x.ask(S1, "10", "0.05")                                         # any call rolls
    assert pot(x, 0)[3] == 0 and x.c.get("getBounds").split("|")[4] == "2/4"
    at_epoch(clock, 4)
    x.ask(S1, "10", "0.05")
    assert pot(x, 0) == (Decimal("0"), Decimal("0"), 0, 1)
    assert pot(x, 4) == (Decimal("20"), Decimal("0"), 0, 0)
    refused(x, 0, 0, [(wallet(1), 1)], "done")
    assert x.c.get("getCertDone", cm.S("Payout"), cm.S("0:0")) == "stale"
    at_epoch(clock, 5)
    x.ask(S1, "10", "0.05")
    assert pot(x, 5) == (Decimal("20"), Decimal("0"), 0, 0)          # epoch 1's unpaid half
    refused(x, 1, 1, [(wallet(1), 1)], "done")
    assert int(x.c.get("getBounds").split("|")[4].split("/")[0]) <= 4
    x.i4()


def test_rounding_and_dust_to_next_pot(deploy, clock):
    x = setup(deploy, clock)
    slice_pot(x, 0, 1)                                              # 0.00002 CS
    at_epoch(clock, 1)
    x.credit(1, 0, cm.key("x-buyer"), 499_975)                     # leaves 0.0005 CS on S1's ask
    x.c.ok(S1, "cancelAsk", cm.L(1))                                # to the dust
    parts = [(wallet(0), 333_333_333), (wallet(1), 333_333_333), (wallet(2), 333_333_334)]
    assert relay(x, 0, 0, parts) == "applied"                       # 6 + 6 + 6 units of 20: 2 units of rounding
    assert pot(x, 0) == (Decimal("0.00002"), Decimal("0.000018"), 1, 1)
    assert pot(x, 1) == (Decimal("0.000002"), Decimal("0"), 0, 0)    # the rounding joins the current pot
    at_epoch(clock, 2)
    x.ask(S1, "10", "0.05")
    assert pot(x, 2) == (Decimal("0.0005"), Decimal("0"), 0, 0)      # the dust joins the next pot at the roll
    x.i4()


def test_slices_while_blocked_still_pot(deploy, clock):
    """Exchange knows no block (Token's flag): a slice credit is applied in every state and its CS join the pot,
    so the last fees reach the relayers through the same split (spec §5.7.4)."""
    x = setup(deploy, clock)
    slice_pot(x, 0, 1_000_000)
    at_epoch(clock, 1)
    slice_pot(x, 1, 1_000_000)
    assert pot(x, 0)[0] == pot(x, 1)[0] == Decimal("20")
    assert relay(x, 0, 0, [(wallet(0), 1_000_000_000)]) == "applied"
    assert x.claimable(wallet(0)) == Decimal("20")
    x.i4()


def test_emitted_cs_keeps_i4(deploy, clock):
    """The emitted leg of I4: claimCs, deliverCs and a small cancel return emit CS."""
    x = setup(deploy, clock)
    slice_pot(x, 0, 1_000_000)
    at_epoch(clock, 1)
    relay(x, 0, 0, [(wallet(0), 500_000_000), (wallet(1), 500_000_000)])
    r = x.c.call(wallet(0), "claimCs")
    assert r["ok"] and xenv.emitted_cs(r) == [(cm.b58(wallet(0)), Decimal("10"))]
    r = x.c.call(S1, "deliverCs", cm.S(cm.b58(wallet(1))))
    assert r["ok"] and xenv.emitted_cs(r) == [(cm.b58(wallet(1)), Decimal("10"))]
    x.credit(1, 0, cm.key("x-buyer"), 475_000)                     # 9.5 CS of S1's 10-CS ask
    r = x.c.call(S1, "cancelAsk", cm.L(1))
    assert r["ok"] and xenv.emitted_cs(r) == [(cm.b58(S1), Decimal("0.5"))]
    x.i4()


def test_payouts_channel_target_acc(deploy, clock):
    """Decision 18: a part is added when first accepted, never again on its retries; a refused one adds nothing."""
    x = xenv.audit(xenv.setup(deploy, clock, n=2))
    fill_claims(x)
    slice_pot(x, 1024, 1_000_000)
    at_epoch(clock, 1)
    a = [(wallet(0), 500_000_000)]
    b = [(wallet(1), 100_000_000)]
    assert relay(x, 0, 0, a) == "pending"
    assert relay(x, 0, 0, a) == "pending"
    assert relay(x, 0, 1, b) == "pending"
    refused(x, 0, 2, [(wallet(2), 400_000_001)], "cap")
    rec = [(f"0:{p}", certs.struct_hash("Payout", [xenv.REG, 0, p, certs.payload_hash(payload(e))]))
           for p, e in ((0, a), (1, b))]
    n, acc = x.c.channels()["payouts:target"]
    assert (n, bytes.fromhex(acc[2:])) == certs.acc("payouts", rec)
    certs.check_channel(x.c, "payouts", "target", rec, resend=lambda keys: None)
    x.i4()
