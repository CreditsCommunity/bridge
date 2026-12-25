"""Token's toExchange, credit records and buyback slices (plan Task 17, Decision 11; spec §5.5.1 `credits`, §5.5.2, R1,
P2, P3, N1, R3, D1, N3, §7.11): the amount bounds, the swap fee on the whole amount with its 0.05 minimum, at most 8
open credits per wallet for toExchange, the last 256 of the 1,024 open slots for wallets with no open credit, kinds 1
and 2 in any free slot, the credit leaf as created (residual excluded), the hourly slices of floor6(fund / 168) set at
the epoch roll, and the `credits` source end, equal to Exchange's target end for the same records."""
from decimal import Decimal

import certs
import contract as cm
import tenv

ALICE = cm.key("t-alice")
BOB = cm.key("t-bob")
CAROL = cm.key("t-carol")
DAVE = cm.key("t-dave")
FILLER = cm.key("t-filler")
HOUR = 3_600_000
EPOCH = 168 * HOUR


def to_exchange(t, who, amount, price="0"):
    return t.c.ok(who, "toExchange", cm.D(amount), cm.D(price))


def refused(t, who, amount, prefix, price="0"):
    before = (t.c.get("getAccounts"), t.c.get("getOpenCredits"), t.c.get("getChannels"), t.balance(who))
    t.c.fails(who, "toExchange", cm.D(amount), cm.D(price), prefix=prefix)
    assert (t.c.get("getAccounts"), t.c.get("getOpenCredits"), t.c.get("getChannels"), t.balance(who)) == before


def fill(t, n, to=FILLER, conv=10_000):
    """n mint orders, each with a conversion of conv units to `to`: n kind-1 credits (any free slot, R1)."""
    for _ in range(n):
        assert t.order(t.next_id, to, 0, 0, conv) == "applied"
        t.next_id += 1


def credit(t, cid):
    """getCredit as (ExchangeCredit fields after bridge, time, residual)."""
    parts = t.c.get("getCredit", cm.L(cid)).split("|")
    return certs.parse_fields("ExchangeCredit", "|".join(parts[:5])), int(parts[5]), int(parts[6])


def leaf(values):
    return certs.struct_hash("ExchangeCredit", [tenv.REG] + list(values))


def i5(t, *holders):
    a = t.accounts()
    assert a["supply"] == a["exchange"] + a["dust"] + a["fund"] + sum(t.balance(h) for h in holders)


def epoch(t):
    e, s, budget, fund = t.c.get("getEpoch").split("|")
    return int(e), int(s), Decimal(budget), Decimal(fund)


def test_amount_bounds(deploy, clock):
    """1 ≤ amount ≤ vaultView.dailyCap (4,000), at most 6 decimals, maxPrice 0-10^6 at 6 decimals (`amount`); a balance
    of amount (`amount`); closed before the genesis (`state`) and while blocked (`blocked`). Nothing changes."""
    keys, ms, h = tenv.set0()
    c = deploy("CsUsdcToken", tenv.consts_for(h))
    c.fails(ALICE, "toExchange", cm.D("1"), cm.D("0"), prefix="state")
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "5000")
    for bad in ("0.999999", "0", "-1", "4000.000001", "1.0000001"):
        refused(t, ALICE, bad, "amount")
    for price in ("-0.000001", "1000000.000001", "0.0000001"):
        refused(t, ALICE, "1", "amount", price)
    refused(t, BOB, "1", "amount")                                      # no balance
    assert to_exchange(t, ALICE, "1") == 0                               # credit ids from 0
    assert to_exchange(t, ALICE, "4000", "1000000") == 1
    t.fund(BOB, "1.5")
    refused(t, BOB, "1.500001", "amount")                                # above its balance
    assert t.decide(1, tenv.K_BLOCK, executed_at=clock.now) == "applied"
    refused(t, ALICE, "1", "blocked")


def test_fee_whole_amount_min_005(deploy, clock):
    """R1/P2: max(swapFee × amount rounded up, 0.05) to buybackFund on the whole amount; the rest from the caller to
    EXCHANGE as credit k of kind 0 (caller, rest, maxPrice), exactly once (I5)."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "1000")
    for k, (amount, fee, price) in enumerate((("1", "0.05", "0"), ("50", "0.05", "0.07"), ("50.000001", "0.050001", "1"),
                                              ("100", "0.1", "0.000001"))):
        before = t.accounts()
        bal = t.balance(ALICE)
        assert to_exchange(t, ALICE, amount, price) == k
        a = t.accounts()
        rest = Decimal(amount) - Decimal(fee)
        assert t.balance(ALICE) == bal - Decimal(amount)
        assert a["fund"] - before["fund"] == Decimal(fee)
        assert a["exchange"] - before["exchange"] == rest
        assert a["residuals"] - before["residuals"] == rest
        assert a["supply"] == before["supply"] and a["dust"] == before["dust"]
        fields, at, residual = credit(t, k)
        assert fields == [k, 0, ALICE, int(rest * 10 ** 6), int(Decimal(price) * 10 ** 6)]
        assert at == clock.now and residual == int(rest * 10 ** 6)
        i5(t, ALICE)
    assert t.c.get("getOpenCredits") == "4|256|8"


def test_per_wallet_8_open(deploy, clock):
    """At most 8 open credits per wallet for toExchange (`limit` before any change); a wallet's open credits are those
    of any kind naming it; kind-1 credits are not bound by it (a mint order is never refused)."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    for k in range(8):
        assert to_exchange(t, ALICE, "1") == k
    refused(t, ALICE, "1", "limit")
    # BOB's 8 conversions count as his open credits, and a 9th conversion still opens
    t.fund(BOB, "100")
    fill(t, 9, BOB)
    assert t.c.get("getOpenCredits") == "17|256|8"
    refused(t, BOB, "1", "limit")
    t.fund(CAROL, "5")
    assert to_exchange(t, CAROL, "1") == 17


def test_last_256_reserved(deploy, clock):
    """From 768 open credits a wallet that already has one is refused (`limit`); a wallet with none still opens, up to
    1,024; at 1,024 everyone is refused."""
    t = tenv.setup(deploy, clock)
    for who in (ALICE, BOB, CAROL, DAVE):
        t.fund(who, "10")
    fill(t, 766)
    assert to_exchange(t, ALICE, "1") == 766
    assert to_exchange(t, ALICE, "1") == 767                            # 767 open before it: allowed
    assert t.c.get("getOpenCredits") == "768|256|8"
    refused(t, ALICE, "1", "limit")                                       # 768 open and ALICE has one
    assert to_exchange(t, BOB, "1") == 768                               # a newcomer takes a reserved slot
    assert t.c.get("getOpenCredits") == "769|255|8"
    refused(t, BOB, "1", "limit")
    fill(t, 254)                                                          # kind 1 takes reserved slots too
    assert to_exchange(t, CAROL, "1") == 1023
    assert t.c.get("getOpenCredits") == "1024|0|8"
    refused(t, DAVE, "1", "limit")                                        # 1,024 open


def test_mint_order_conversion_takes_any_slot_to_net_at_1024(deploy, clock):
    """N1, R1: a mint order's kind-1 credit takes any free slot up to 1,024 (the reserved 256 included); at 1,024 its
    conversion goes to `to` with the net, and the order is never refused."""
    t = tenv.setup(deploy, clock)
    fill(t, 1024)
    assert t.c.get("getOpenCredits") == "1024|0|8"
    a = t.accounts()
    assert t.order(t.next_id, ALICE, 2_000_000, 50_000, 1_000_000, 70_000) == "applied"
    assert t.balance(ALICE) == 3
    b = t.accounts()
    assert b["exchange"] == a["exchange"] and b["residuals"] == a["residuals"] and b["fund"] - a["fund"] == Decimal("0.05")
    assert t.c.get("getCredit", cm.L(1024)) == ""
    assert t.c.channels()["credits:source"][0] == 1024
    assert t.c.get("getBounds").split("|")[2] == "1024/1024"


def test_credit_leaf_as_created_residual_excluded(deploy, clock):
    """R3: the recordHash of credit k is hashStruct(ExchangeCredit) of the fields getCredit shows before time|residual,
    computed by Token from the record as created; time and residual are not part of it."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    to_exchange(t, ALICE, "10", "0.05")
    clock.advance(minutes=1)
    assert t.order(t.next_id, BOB, 1_000_000, 0, 2_000_000, 60_000) == "applied"
    recs = []
    for k, want in ((0, [0, 0, ALICE, 9_950_000, 50_000]), (1, [1, 1, BOB, 2_000_000, 60_000])):
        fields, at, residual = credit(t, k)
        assert fields == want and residual == want[3]
        recs.append((str(k), leaf(fields)))
    assert t.c.channels()["credits:source"] == (2, "0x" + certs.acc("credits", recs)[1].hex())
    lines = t.c.get("getCreditsFrom", cm.L(0), cm.I(10)).split("\n")
    assert lines == [t.c.get("getCredit", cm.L(0)), t.c.get("getCredit", cm.L(1))]
    assert t.c.get("getCreditsFrom", cm.L(2), cm.I(5)) == ""
    assert t.c.get("getCreditsFrom", cm.L(1), cm.I(0)) == ""


def roll_with_fund(t, clock, fee_units):
    """A fee of fee_units to buybackFund in epoch 0, then the clock at the start of epoch 1."""
    assert t.order(t.next_id, ALICE, 5_000_000, fee_units) == "applied"
    t.next_id += 1
    clock.set(tenv.T0 + EPOCH)


def touch(t):
    """Any user call (its lazy work runs the slot): an approve of 0, which changes nothing else."""
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))


def test_slice_once_per_hour_same_and_regressing_time(deploy, clock):
    """D1/N3: the first call of each hour slot moves one slice to EXCHANGE with a kind-2 credit (wallet zero, price 0);
    a second call at the same time or at a regressing time is in the same slot and moves nothing."""
    t = tenv.setup(deploy, clock)
    roll_with_fund(t, clock, 1_680_000)
    touch(t)
    assert epoch(t) == (1, 168, Decimal("0.01"), Decimal("1.67"))
    fields, at, residual = credit(t, 0)
    assert fields == [0, 2, bytes(32), 10_000, 0] and at == clock.now and residual == 10_000
    a = t.accounts()
    assert a["exchange"] == Decimal("0.01") and a["residuals"] == Decimal("0.01")
    touch(t)
    clock.set(tenv.T0 + EPOCH - 30 * 60_000)                            # time never goes back
    touch(t)
    assert t.c.get("getCredit", cm.L(1)) == "" and t.accounts() == a
    clock.set(tenv.T0 + EPOCH + HOUR - 1)
    touch(t)
    assert t.c.get("getCredit", cm.L(1)) == ""
    clock.advance(ms=1)
    touch(t)
    assert credit(t, 1)[0] == [1, 2, bytes(32), 10_000, 0]
    assert epoch(t) == (1, 169, Decimal("0.01"), Decimal("1.66"))
    i5(t, ALICE)


def test_register_runs_the_lazy_work(deploy, clock):
    """`register()` by anyone runs the lazy work and nothing else: the hourly snapshot and the slice of the hour slot
    (the call a relayer makes in an hour nobody called Token in), once per hour however often it is called, also by a
    wallet that holds nothing; `getNextCreditId` counts the credit."""
    t = tenv.setup(deploy, clock)
    roll_with_fund(t, clock, 1_680_000)
    stranger = cm.key("t-stranger")
    assert t.c.get("getNextCreditId") == 0
    hour = str(clock.now // 3_600_000)
    assert t.c.get("getSnapshot").split("\n")[-1].split("|")[0] != hour
    t.c.ok(stranger, "register")
    assert t.c.get("getSnapshot").split("\n")[-1].split("|")[0] == hour
    assert credit(t, 0)[0] == [0, 2, bytes(32), 10_000, 0] and t.c.get("getNextCreditId") == 1
    a, state = t.accounts(), t.c.contract.state
    for _ in range(3):                                                   # as often as he likes: nothing more
        t.c.ok(stranger, "register")
    assert t.accounts() == a and t.c.contract.state == state and t.c.get("getNextCreditId") == 1
    clock.advance(hours=1)
    t.c.ok(stranger, "register")
    assert credit(t, 1)[0][3] == 10_000 and t.c.get("getNextCreditId") == 2


def test_slice_budget_fund_div_168_at_roll(deploy, clock):
    """sliceBudget = floor6(buybackFund / 168) at the roll, by whole epochs from t0."""
    t = tenv.setup(deploy, clock)
    roll_with_fund(t, clock, 1_000_001)
    touch(t)
    assert epoch(t) == (1, 168, Decimal("0.005952"), Decimal("0.994049"))
    assert credit(t, 0)[0][3] == 5_952
    clock.set(tenv.T0 + 3 * EPOCH + 5 * HOUR)                            # two epochs later in one step
    touch(t)
    assert epoch(t) == (3, 3 * 168 + 5, Decimal("0.005916"), Decimal("0.988133"))   # floor6(0.994049 / 168)
    assert credit(t, 1)[0][3] == 5_916


def test_slice_fund_below_168_units_moves_nothing(deploy, clock):
    """A fund below 168 units gives a sliceBudget of 0: the slot is consumed, no credit."""
    t = tenv.setup(deploy, clock)
    roll_with_fund(t, clock, 167)
    touch(t)
    assert epoch(t) == (1, 168, Decimal("0"), Decimal("0.000167"))
    assert t.c.get("getCredit", cm.L(0)) == "" and t.accounts()["exchange"] == 0


def test_skipped_slots_not_caught_up(deploy, clock):
    """Hours with no call move nothing later: one call after five idle hours moves one slice."""
    t = tenv.setup(deploy, clock)
    roll_with_fund(t, clock, 1_680_000)
    touch(t)
    clock.advance(hours=5)
    touch(t)
    assert credit(t, 1)[0][3] == 10_000 and t.c.get("getCredit", cm.L(2)) == ""
    assert epoch(t) == (1, 173, Decimal("0.01"), Decimal("1.66"))


def test_fees_wait_next_roll(deploy, clock):
    """Fees that reach buybackFund during an epoch leave sliceBudget unchanged until the next roll."""
    t = tenv.setup(deploy, clock)
    roll_with_fund(t, clock, 1_680_000)
    touch(t)
    assert t.order(t.next_id, ALICE, 1_000_000, 1_680_000) == "applied"   # 1.68 more in epoch 1
    t.next_id += 1
    clock.advance(hours=1)
    touch(t)
    assert epoch(t) == (1, 169, Decimal("0.01"), Decimal("3.34"))
    assert credit(t, 1)[0][3] == 10_000
    clock.set(tenv.T0 + 2 * EPOCH)
    touch(t)
    assert epoch(t) == (2, 336, Decimal("0.019880"), Decimal("3.32012"))   # floor6(3.34 / 168)


def test_slice_skipped_when_table_full(deploy, clock):
    """With 1,024 credits open the slot is consumed without a slice (no credit, the fund unchanged)."""
    t = tenv.setup(deploy, clock)
    assert t.order(t.next_id, ALICE, 5_000_000, 1_680_000) == "applied"
    t.next_id += 1
    fill(t, 1024)
    clock.set(tenv.T0 + EPOCH)
    a = t.accounts()
    touch(t)
    assert epoch(t) == (1, 168, Decimal("0.01"), Decimal("1.68"))
    assert t.accounts() == a and t.c.get("getCredit", cm.L(1024)) == ""


def test_credits_channel_source_acc(deploy, clock):
    """Decision 18 at the `credits` source end: counter and accumulator over the records of kinds 0, 1 and 2; relayed
    to an Exchange of the same bridge, its `credits` target end equals Token's source end."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    to_exchange(t, ALICE, "5", "0.06")                                    # 0: kind 0
    assert t.order(t.next_id, BOB, 1_000_000, 0, 3_000_000, 70_000) == "applied"   # 1: kind 1
    t.next_id += 1
    clock.set(tenv.T0 + EPOCH)
    touch(t)                                                             # 2: kind 2
    recs = [(str(k), leaf(credit(t, k)[0])) for k in range(3)]
    assert [credit(t, k)[0][1] for k in range(3)] == [0, 1, 2]
    assert t.c.channels()["credits:source"] == (3, "0x" + certs.acc("credits", recs)[1].hex())
    others = {k: v for k, v in t.c.channels().items() if k not in ("credits:source", "mintOrders:target")}
    assert others["burns:source"][0] == 0
    # the same records relayed to Exchange (majority of the same set 0, same bridge) give the same end
    keys, ms, h = tenv.set0()
    x = deploy("CsUsdcExchange", tenv.consts_for(h))
    assert x.relay(t.relayer, tenv.genesis_cert(t.signer, ms, h)) == "applied"
    for k in (2, 0, 1):                                                  # any order
        assert x.relay(t.relayer, t.signer.cert("ExchangeCredit", credit(t, k)[0])) == "applied"
    assert x.channels()["credits:target"] == t.c.channels()["credits:source"]
