"""Token's pause, both levels (plan Task 19; spec §5.10, §8.9, §5.12, §3.3 items 27 and 33; D2, D9, D16, H2). Three
founders: T = 2, U = 2. A single pause stops mint orders, toExchange, migrate, the buyback slices and burns of net
1,000 csUSDC or more; transfers, small burns and debits go on. A second distinct pauser makes the full level for 72 h
(a further distinct pauser renews it), which stops small burns and debits too. Nothing makes a full pause by itself
(revision 9.6). Unfounded: U members declare it, each pauser gets the flag (reason 16) on `flags.token` for 30 days
and cannot pause for 30 days."""
from decimal import Decimal

import contract as cm
import tenv

ALICE = cm.key("t-alice")
BOB = cm.key("t-bob")
CAROL = cm.key("t-carol")
EVM = "0x" + "11" * 20
HOUR = 3_600_000
DAY = 24 * HOUR
EPOCH = 168 * HOUR
NEW_TOKEN = cm.key("t-new-token")
NEW_VAULT = "0x" + "9e" * 20


def node(t, i):
    return t.members[i].node


def pause(t, i, reason="watchdog"):
    return t.c.ok(node(t, i), "pause", cm.S(reason))


def approve(t, i, nonce=1, unfounded=False):
    return t.c.ok(node(t, i), "approveUnpause", cm.L(nonce), cm.B(unfounded))


def kind(t):
    return int(t.c.get("getPause").split("|")[0])


def hex32(b):
    return "0x" + b.hex()


def flag(t, i):
    return t.c.get("getFlag", cm.S(cm.b58(node(t, i))), cm.I(16))


def touch(t):
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))


def burn(t, who, amount):
    return t.c.ok(who, "burnForEvm", cm.D(amount), cm.S(EVM))


def burn_refused(t, who, amount, prefix="paused"):
    return t.c.fails(who, "burnForEvm", cm.D(amount), cm.S(EVM), prefix=prefix)


def test_single_pause_stops_mint_orders_to_exchange_migrate_large_burns(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "5000")
    assert t.c.get("getPause") == "0|0|-1|-1|-1|-1"
    t.c.fails(ALICE, "pause", cm.S("x"), prefix="not relayer")
    t.c.fails(node(t, 0), "pause", cm.S("x" * 81), prefix="limit")
    t.c.fails(node(t, 0), "pause", cm.S("tab\there"), prefix="mismatch")
    assert pause(t, 0) == "paused"
    assert t.c.get("getPause") == f"1|1|{hex32(node(t, 0))}|-1|{clock.now}|-1"
    # mint orders wait (refused, not recorded) and are relayed later
    before = (t.c.get("getAccounts"), t.c.get("getOrdersApplied"), t.c.get("getChannels"))
    t.refused(t.order_cert(t.next_id, BOB, 1_000_000), "paused")
    assert (t.c.get("getAccounts"), t.c.get("getOrdersApplied"), t.c.get("getChannels")) == before
    assert t.c.get("getCertDone", cm.S("MintOrder"), cm.S(str(t.next_id))) == "none"
    t.c.fails(ALICE, "toExchange", cm.D("10"), cm.D("0"), prefix="paused")
    # burns: net 1,000 or more wait, below go on
    burn_refused(t, ALICE, "1005.025125")                                  # net 1,000.00
    burn_refused(t, ALICE, "3000")
    assert burn(t, ALICE, "1005.025124") == 0                              # net 999.999999
    assert burn(t, ALICE, "5") == 1
    assert t.balance(ALICE) == Decimal("3989.974876")
    # transfers and allowances go on
    assert t.transfer(ALICE, BOB, "10")
    t.c.ok(ALICE, "approve", cm.S(cm.b58(CAROL)), cm.D("5"))
    # the pause itself is open at every level; the same pauser cannot pause again in the episode
    t.c.fails(node(t, 0), "pause", cm.S("again"), prefix="state")
    # lifting: the episode `nonce`, members only
    t.c.fails(ALICE, "approveUnpause", cm.L(1), cm.B(False), prefix="not relayer")
    t.c.fails(node(t, 1), "approveUnpause", cm.L(2), cm.B(False), prefix="mismatch")
    assert approve(t, 1) == "pending 1"
    assert approve(t, 1) == "pending 1"                                    # once each
    assert approve(t, 2) == "unpaused"
    assert t.c.get("getPause") == "0|1|-1|-1|-1|-1"
    assert approve(t, 0) == "done"
    assert t.order(t.next_id, BOB, 1_000_000) == "applied"                 # relayed later
    t.next_id += 1
    assert t.c.ok(ALICE, "toExchange", cm.D("10"), cm.D("0")) == 0


def test_migrate_refused_while_paused(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    t.withdraw_only(clock)
    assert t.decide(1, tenv.K_MIGRATION, cm.b58(NEW_TOKEN), NEW_VAULT, executed_at=clock.now) == "applied"
    clock.advance(ms=tenv.WEEK)
    pause(t, 0)
    t.c.fails(ALICE, "migrate", cm.D("10"), cm.S(cm.b58(cm.key("t-new-me"))), cm.S(EVM), prefix="paused")
    assert approve(t, 1) == "pending 1" and approve(t, 2) == "unpaused"
    assert t.c.ok(ALICE, "migrate", cm.D("10"), cm.S(cm.b58(cm.key("t-new-me"))), cm.S(EVM)) == 0


def test_full_pause_second_distinct_pauser_72h_renewable_by_third(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "5000")
    assert pause(t, 0) == "paused"
    assert burn(t, ALICE, "10") == 0                                       # single: small burns go on
    t.c.fails(node(t, 0), "pause", cm.S("again"), prefix="state")          # once per episode
    at = clock.now
    assert pause(t, 1, "confirmed") == "full"
    until = at + 72 * HOUR
    assert t.c.get("getPause") == f"2|1|{hex32(node(t, 0))}|{hex32(node(t, 1))}|{at}|{until}"
    burn_refused(t, ALICE, "10")                                           # full: small burns stop
    assert t.transfer(ALICE, BOB, "10")                                    # transfers go on
    clock.advance(hours=72, ms=-1)
    burn_refused(t, ALICE, "10")
    clock.advance(ms=1)                                                    # the full level expired
    assert kind(t) == 2                                                    # getPause reads no time: that of the last call
    assert burn(t, ALICE, "10") == 1
    assert kind(t) == 1
    burn_refused(t, ALICE, "1005.025125")                                  # still paused at the single level
    renew = clock.now
    assert pause(t, 2, "renew") == "full"                                  # a third distinct pauser renews it
    assert t.c.get("getPause") == f"2|1|{hex32(node(t, 0))}|{hex32(node(t, 1))}|{at}|{renew + 72 * HOUR}"
    burn_refused(t, ALICE, "10")
    t.c.fails(node(t, 2), "pause", cm.S("again"), prefix="state")
    assert approve(t, 0) == "pending 1" and approve(t, 1) == "unpaused"    # U lifts both levels
    assert t.c.get("getPause") == "0|1|-1|-1|-1|-1"
    assert burn(t, ALICE, "10") == 2


def test_no_automatic_full_pause(deploy, clock):
    """Revision 9.6: nothing turns a single pause into a full one: not time, not a mint order refused, not a conflict."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "5000")
    pause(t, 0)
    for _ in range(3):
        clock.advance(days=10)
        assert kind(t) == 1
        assert burn(t, ALICE, "5") >= 0
    t.refused(t.order_cert(t.next_id, BOB, 1_000_000), "paused")
    assert kind(t) == 1 and t.c.get("getPause").split("|")[3:] == ["-1", str(clock.now - 30 * DAY), "-1"]


def test_u_to_lift_unfounded_flag_30_days(deploy, clock):
    """U declare it unfounded: the pauser gets the flag (reason 16) for 30 days and cannot pause for 30 days; a founded
    lifting gives a 7-day cooldown and no flag."""
    t = tenv.setup(deploy, clock)
    pause(t, 0)
    assert approve(t, 1, unfounded=True) == "pending 1"
    assert approve(t, 2, unfounded=False) == "unpaused"                    # only one of two declared it unfounded
    assert flag(t, 0) == "0|0|0"
    t.c.fails(node(t, 0), "pause", cm.S("x"), prefix="time")               # 7-day cooldown
    clock.advance(days=7)
    at = clock.now
    assert pause(t, 0) == "paused"
    clock.advance(hours=2)
    assert approve(t, 1, nonce=2, unfounded=True) == "pending 1"
    ended = clock.now
    assert approve(t, 2, nonce=2, unfounded=True) == "unfounded"
    assert flag(t, 0) == "0|0|0"                                           # approveUnpause makes no flag change itself (§5.11)
    touch(t)                                                               # the next call's lazy step raises it
    assert flag(t, 0) == f"1|1|{ended}"
    assert flag(t, 1) == "0|0|0"
    ch = [l for l in t.c.get("getChannels").split("\n") if "flags.token" in l][0].split("|")
    assert ch[2] == "1"                                                    # one record on the flags.token source end
    clock.advance(days=29)
    t.c.fails(node(t, 0), "pause", cm.S("x"), prefix="time")               # 30 days after the unfounded one
    assert flag(t, 0) == f"1|1|{ended}"
    clock.advance(days=1)
    lift = clock.now
    assert pause(t, 0) == "paused"                                         # the first call after 30 days lowers the flag
    assert flag(t, 0) == f"2|0|{lift}"
    ch = [l for l in t.c.get("getChannels").split("\n") if "flags.token" in l][0].split("|")
    assert ch[2] == "2"
    assert at < ended


def test_unfounded_flag_waits_for_room(deploy, clock):
    """Task 8 carry: a full flag table never refuses approveUnpause; the flag waits for room (an entry off for 30 days
    can be evicted). Built with the table at 2 entries (a test-only patch)."""
    t = tenv.setup(deploy, clock, patch=("static final int MAX = 128;", "static final int MAX = 2;"))
    pause(t, 0)                                                            # day 0: A, unfounded
    approve(t, 1, 1, True)
    assert approve(t, 2, 1, True) == "unfounded"
    touch(t)
    assert flag(t, 0).startswith("1|1|")
    clock.advance(days=20)
    pause(t, 1)                                                            # day 20: B, unfounded
    approve(t, 0, 2, True)
    assert approve(t, 2, 2, True) == "unfounded"
    touch(t)
    assert flag(t, 1).startswith("2|1|")
    clock.advance(days=11)                                                 # day 31: the first call lowers A's flag
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))
    assert flag(t, 0).startswith("3|0|")
    clock.advance(days=4)                                                  # day 35: A off since day 31, B on till 50
    pause(t, 2)                                                            # C, unfounded: the table is full
    approve(t, 0, 3, True)
    assert approve(t, 1, 3, True) == "unfounded"                           # never refused
    assert flag(t, 2) == "0|0|0"
    clock.set(tenv.T0 + 60 * DAY)
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))
    assert flag(t, 2) == "0|0|0"                                           # A has been off for 29 days only (since day 31)
    clock.set(tenv.T0 + 62 * DAY)
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))                 # now A's entry can be evicted: C's flag is raised
    assert flag(t, 2).startswith("5|1|")                                   # seq 5: A on, B on, A off, B off (day 60), C on
    assert flag(t, 0) == "0|0|0"                                           # A's entry was evicted
    clock.set(tenv.T0 + 70 * DAY)
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))
    assert flag(t, 2).split("|")[1] == "0"                                 # lowered 30 days after C's episode (day 65)


def test_small_burn_open_while_paused_closed_full_pause(deploy, clock):
    """§3.3 item 27, §5.12: a burn of net below delayThreshold is recorded as usual during a single pause and refused
    during a full pause; one of net 1,000 or more is refused in both."""
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "5000")
    pause(t, 0)
    assert burn(t, ALICE, "999.95") == 0                                   # net 994.95025
    assert t.c.get("getBurn", cm.L(0)).split("|")[4] == "994950250"
    burn_refused(t, ALICE, "1005.025125")                                  # net exactly 1,000: closed
    assert burn(t, ALICE, "1000") == 1                                     # net 995
    pause(t, 1)
    burn_refused(t, ALICE, "5")
    assert t.c.get("getNextWithdrawalId") == 2


def test_to_exchange_refused_paused(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    pause(t, 0)
    before = (t.c.get("getAccounts"), t.c.get("getOpenCredits"), t.c.get("getChannels"), t.balance(ALICE))
    t.c.fails(ALICE, "toExchange", cm.D("10"), cm.D("0"), prefix="paused")
    assert (t.c.get("getAccounts"), t.c.get("getOpenCredits"), t.c.get("getChannels"), t.balance(ALICE)) == before
    pause(t, 1)
    t.c.fails(ALICE, "toExchange", cm.D("10"), cm.D("0"), prefix="paused")


def test_no_slice_while_paused(deploy, clock):
    """The first call of an hour slot moves a slice only while Token is not paused; a skipped slot is not consumed."""
    t = tenv.setup(deploy, clock)
    assert t.order(t.next_id, ALICE, 5_000_000, 1_680_000) == "applied"
    t.next_id += 1
    pause(t, 0)
    clock.set(tenv.T0 + EPOCH)
    touch = lambda: t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))
    touch()
    clock.advance(hours=3)
    touch()
    assert t.c.get("getCredit", cm.L(0)) == "" and t.accounts()["exchange"] == 0
    assert t.c.get("getEpoch").split("|")[:2] == ["0", "0"]   # slot 0 was consumed by the pause call itself; no later one while paused
    assert approve(t, 1) == "pending 1" and approve(t, 2) == "unpaused"
    touch()
    assert t.c.get("getCredit", cm.L(0)) != "" and t.accounts()["exchange"] == Decimal("0.01")


def test_debits_refused_in_full_pause_applied_in_single_pause(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.fund(ALICE, "100")
    for _ in range(2):
        assert t.c.ok(ALICE, "toExchange", cm.D("10"), cm.D("0")) in (0, 1)
    pause(t, 0)
    assert t.debits([(0, 0, 1, CAROL, 1_000_000)]) == "applied"            # single level: applied
    assert t.c.get("getDebits").split("|")[0] == "1"
    pause(t, 1)
    before = (t.c.get("getDebits"), t.c.get("getAccounts"), t.c.get("getChannels"))
    t.refused(t.debits_cert([(1, 1, 1, CAROL, 1_000_000)]), "paused")
    assert (t.c.get("getDebits"), t.c.get("getAccounts"), t.c.get("getChannels")) == before
    clock.advance(hours=72)                                                # the full level expired
    assert t.debits([(1, 1, 1, CAROL, 1_000_000)]) == "applied"
    assert t.balance(CAROL) == Decimal("2")


def test_mint_order_refused_paused_relayed_later(deploy, clock):
    t = tenv.setup(deploy, clock)
    pause(t, 0)
    cert = t.order_cert(0, ALICE, 5_000_000, 50_000, 1_000_000, 9)
    t.refused(cert, "paused")
    pause(t, 1)
    t.refused(cert, "paused")                                              # a full pause too
    assert approve(t, 0) == "pending 1" and approve(t, 2) == "unpaused"
    assert t.c.relay(t.relayer, cert) == "applied"
    assert t.balance(ALICE) == Decimal("5")
    assert t.c.get("getCertDone", cm.S("MintOrder"), cm.S("0")) == "applied"


def test_decisions_wait_while_paused_unless_lowering(deploy, clock):
    """Spec §5.4: a decision that reaches a paused Token waits unless it lowers risk (a lowering param, the block)."""
    t = tenv.setup(deploy, clock)
    pause(t, 0)
    assert t.decide(1, tenv.K_PARAM, "bridgeFee", "0.1").startswith("pending ")      # a raise (0.05 -> 0.1): waits
    assert t.decide(2, tenv.K_PARAM, "swapFee", "0.0001").startswith("applied")      # a lowering: applied
    clock.advance(ms=tenv.WEEK)
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))
    assert t.c.get("getParams").split("|")[0] == "0.050000"                # due, but waits for the unpause
    assert approve(t, 1) == "pending 1" and approve(t, 2) == "unpaused"
    t.c.ok(ALICE, "approve", cm.S(cm.b58(BOB)), cm.D("0"))
    assert t.c.get("getParams").split("|")[0] == "0.100000"


def test_old_nonce_replayed_in_a_later_episode_is_mismatch(deploy, clock):
    t = tenv.setup(deploy, clock)
    pause(t, 0)
    assert approve(t, 1) == "pending 1" and approve(t, 2) == "unpaused"
    assert approve(t, 0) == "done"                                         # episode 1 just ended
    clock.advance(days=8)
    pause(t, 0)                                                            # episode 2
    t.c.fails(node(t, 1), "approveUnpause", cm.L(1), cm.B(False), prefix="mismatch")
    t.c.fails(node(t, 1), "approveUnpause", cm.L(3), cm.B(False), prefix="mismatch")
    assert approve(t, 1, nonce=2) == "pending 1"
