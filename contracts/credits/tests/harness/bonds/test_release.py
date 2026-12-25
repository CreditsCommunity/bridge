"""Bonds releases (plan Task 14; spec 9.8 §5.6.3 items 3-5, §5.4 BondClear and VaultView, review H-2): a former
member's bond leaves only after its BondClear (two thirds, the bond's own last exitNonce, a canonical `at`), the vault
view's removedFromVaultAt, the excess release, the bond-table eviction (owner ruling 2026-12-13) and no pause."""
from decimal import Decimal

import certs
import contract as cm
from benv import Env, Relayer, emitted, linked, canonical_at, DAY, HOUR, K_BOND, RS_CANCELLED, RS_REJECTED


def ex_member(deploy, clock, n=4):
    """f[0] leaves the copy at nonce 1, leaves Bonds and the vault view shows it; 30 days and an hour pass."""
    b, f = linked(deploy, clock, n)
    rest = b.exit(f, [f[0]])
    clock.advance(days=30, hours=1)
    return b, f, rest


def test_withdraw_needs_bond_clear_for_former_member(deploy, clock):
    b, f, _ = ex_member(deploy, clock)
    bond = b.bond(f[0])
    assert (bond["exitNonce"], bond["clearedExitNonce"]) == ("1", "-1")
    assert int(bond["removedAt"]) > int(bond["exitAt"]) > 0
    assert b.c.fails(f[0].node, "withdrawBond", prefix="state") == "state: no BondClear"
    assert b.clear(f[0]) == "applied"
    assert b.bond(f[0])["clearedExitNonce"] == "1"
    assert b.c.get("getCertDone", cm.S("BondClear"), cm.S(f"{f[0].b58}:1")) == "applied"
    assert b.c.get("getCertDone", cm.S("BondClear"), cm.S(f"{f[0].b58}:0")) == "none"
    res = b.c.call(f[0].node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(f[0].ret), Decimal(100000))]
    assert b.bond(f[0]) == {}


def test_bond_clear_two_thirds(deploy, clock):
    """N = 7 after the exit: ceil(14/3) = 5; 4 signatures `signature`, 5 applied."""
    b, f, rest = ex_member(deploy, clock, 8)
    cert = b.clear_cert(f[0], 1, canonical_at(b.bond(f[0])))
    assert b.refused(b.signer.resign(cert, list(range(4))), "signature") == "signature: below the threshold"
    assert b.c.relay(b.relayer, b.signer.resign(cert, list(range(5)))) == "applied"
    assert b.refused(cert, "done") == "done: BondClear"


def test_bond_clear_earlier_exit_releases_nothing(deploy, clock):
    """f[0] leaves at nonce 1, rejoins at 2 and leaves again at 3: a clear of exitNonce 1 is refused `state`."""
    b, f = linked(deploy, clock, 4)
    rest = b.exit(f, [f[0]])
    clock.advance(days=31)
    old = canonical_at(b.bond(f[0]))
    b.signer_set(2, [r.member() for r in f], [r.keys[0] for r in f])
    assert b.bond(f[0])["exitNonce"] == "-1"
    b.signer_set(3, [r.member() for r in rest], [r.keys[0] for r in rest])
    b.clock.advance(hours=1)
    b.view(3)
    clock.advance(days=31)
    assert b.bond(f[0])["exitNonce"] == "3"
    assert b.refused(b.clear_cert(f[0], 1, old), "state") == "state: BondClear"
    assert b.clear(f[0]) == "applied"
    b.c.ok(f[0].node, "withdrawBond")


def test_bond_clear_refused_before_exit_at_plus_30_days_or_at_in_future(deploy, clock):
    b, f = linked(deploy, clock, 4)
    b.exit(f, [f[0]])
    at = canonical_at(b.bond(f[0]))
    clock.set(at - 1)
    assert b.refused(b.clear_cert(f[0], 1, at), "state") == "state: BondClear"          # at above now
    clock.set(at)
    assert b.refused(b.clear_cert(f[0], 1, at + 1), "state") == "state: BondClear"      # at above now
    bond = b.bond(f[0])
    early = max(int(bond["exitAt"]), int(bond["removedAt"])) + 30 * DAY - 1
    assert b.refused(b.clear_cert(f[0], 1, early), "state") == "state: BondClear"       # below exit + 30 days
    assert b.c.relay(b.relayer, b.clear_cert(f[0], 1, at)) == "applied"


def test_bond_clear_refused_vault_view_behind_or_slashed(deploy, clock):
    b, f = linked(deploy, clock, 5)
    rest = [r for r in f if r is not f[0] and r is not f[1]]
    b.signer_set(1, [r.member() for r in rest], [r.keys[0] for r in rest])
    b.leave(f[0])
    b.leave(f[1])
    clock.advance(hours=1)
    assert b.view(0) == "applied"                                  # the vault is behind: nonce 0
    clock.advance(days=31)
    assert b.bond(f[0])["removedAt"] == "0"
    late = (clock.now // HOUR) * HOUR
    assert b.refused(b.clear_cert(f[0], 1, late), "state") == "state: BondClear"
    assert b.view(1) == "applied"
    assert b.bond(f[0])["removedAt"] == str(clock.now)
    clock.advance(days=31)
    assert b.slash(f[1], 0) == "applied"                           # a former member's old key, proven: slashed
    assert b.refused(b.clear_cert(f[1], 1, canonical_at(b.bond(f[1]))), "state") == "state: BondClear"
    assert b.clear(f[0]) == "applied"


def test_bond_clear_at_canonical(deploy, clock):
    """Review H-2: three signers a minute apart compute the same canonical at and sign the same struct; an at below
    max(exitAt, removedFromVaultAt) + 30 days or above now is refused."""
    b, f, rest = ex_member(deploy, clock, 4)
    ats = []
    for _ in range(3):
        ats.append(canonical_at(b.bond(f[0])))
        clock.advance(minutes=1)
    assert len(set(ats)) == 1 and ats[0] % HOUR == 0
    certs3 = [b.clear_cert(f[0], 1, ats[0], signers=[i]) for i in range(3)]
    assert len({c.fields for c in certs3}) == 1
    assert b.refused(b.clear_cert(f[0], 1, ats[0] - HOUR - 30 * DAY), "state") == "state: BondClear"
    assert b.refused(b.clear_cert(f[0], 1, clock.now + 1), "state") == "state: BondClear"
    assert b.c.relay(b.relayer, b.clear_cert(f[0], 1, ats[0])) == "applied"


def test_never_member_needs_no_bond_clear(deploy, clock):
    b, f = linked(deploy, clock)
    a = b.bonded(Relayer("a0"))
    b.c.ok(a.node, "lockBond")
    b.status(a, 1, RS_CANCELLED)
    clock.advance(days=7)
    res = b.c.call(a.node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(a.ret), Decimal(100000))]


def test_second_lowering_starts_the_excess_wait_anew(deploy, clock):
    """Every lowering sets excessReleaseAt 30 days on, also for a bond whose earlier wait is over and whose excess was
    not taken: the second lowering releases nothing at once (review F2 M-3)."""
    b, f, rest = ex_member(deploy, clock, 4)
    assert b.decide(1, K_BOND, "", "80000.000000") == "applied"
    clock.advance(days=31)
    assert b.decide(2, K_BOND, "", "60000.000000", seq=2) == "applied"
    assert b.bond(f[1])["excessReleaseAt"] == str(clock.now + 30 * DAY)
    assert b.c.fails(b.relayer, "releaseExcessBond", cm.S(f[1].b58), prefix="time") == "time: excess"
    clock.advance(days=30)
    res = b.c.call(b.relayer, "releaseExcessBond", cm.S(f[1].b58))
    assert res["ok"] and emitted(res) == [(cm.b58(f[1].ret), Decimal(40000))]


def test_excess_release_needs_no_bond_clear(deploy, clock):
    """A lowering bond decision (two thirds, at once) sets excessReleaseAt 30 days on; releaseExcessBond (anyone)
    then emits the excess to csReturn, for a member as for a former member, without BondClear."""
    b, f, rest = ex_member(deploy, clock, 4)
    assert b.decide(1, K_BOND, "", "60000.000000") == "applied"
    assert b.c.get("getParams") == "60000.000000|50000.000000"
    due = clock.now + 30 * DAY
    assert b.bond(f[0])["excessReleaseAt"] == b.bond(f[1])["excessReleaseAt"] == str(due)
    assert b.c.fails(b.relayer, "releaseExcessBond", cm.S(f[0].b58), prefix="time") == "time: excess"
    clock.set(due)
    for r in (f[0], f[1]):
        res = b.c.call(b.relayer, "releaseExcessBond", cm.S(r.b58))
        assert res["ok"] and Decimal(str(res["ret"])) == Decimal(40000), res["ret"]
        assert emitted(res) == [(cm.b58(r.ret), Decimal(40000))]
        assert (b.bond(r)["bondCs"], b.bond(r)["excessReleaseAt"]) == ("60000.000000", "0")
    b.c.fails(b.relayer, "releaseExcessBond", cm.S(f[1].b58), prefix="state")
    assert b.bond(f[0])["clearedExitNonce"] == "-1"


def test_vault_view_hour_boundary(deploy, clock):
    """VaultView (T): the current or the previous hour only (`time`), newer than the held one (`done`), signerNonce not
    above the copy's (`mismatch`)."""
    b, f = linked(deploy, clock)
    clock.set((clock.now // HOUR + 1) * HOUR)                      # exactly an hour boundary
    h = clock.now // HOUR
    assert b.refused(b.view_cert(0, hour=h + 1), "time") == "time: hour"
    assert b.refused(b.view_cert(0, hour=h - 2), "time") == "time: hour"
    assert b.refused(b.view_cert(1, hour=h), "mismatch").startswith("mismatch")
    assert b.view(0, hour=h - 1) == "applied"
    assert b.view(0, 5, hour=h) == "applied"
    assert b.refused(b.view_cert(0, hour=h), "done") == "done: hour"
    assert b.refused(b.view_cert(0, hour=h - 1), "done") == "done: hour"
    assert b.c.get("getVaultView").split("|")[:2] == [str(h), "5"]
    assert b.c.get("getCertDone", cm.S("VaultView"), cm.S(str(h))) == "applied"
    assert b.c.get("getCertDone", cm.S("VaultView"), cm.S(str(h + 1))) == "none"
    clock.advance(hours=1)
    assert b.refused(b.view_cert(0, hour=h + 1, signers=[0]), "signature")          # T = 2 of 3


def test_no_pause_methods(deploy, clock):
    """Bonds has no pause: releases open in every state but the end-of-life hold."""
    b, f, rest = ex_member(deploy, clock, 4)
    for m in ("pause", "approveUnpause", "unpause"):
        assert not b.c.call(f[1].node, m)["ok"], f"Bonds has no {m}"
    assert b.clear(f[0]) == "applied"
    b.c.ok(f[0].node, "withdrawBond")


# ---- table stuffing (owner ruling 2026-12-13) --------------------------------------------------------------

def fill(b, label, n, start=0):
    """n bonds bound a second apart (a defined eviction order)."""
    out = []
    for i in range(start, start + n):
        out.append(b.bonded(Relayer(f"{label}{i}", 2)))
        b.clock.advance(seconds=1)
    return out


def test_idle_bonds_evicted_oldest_first_to_node_wallets(deploy, clock):
    """64 idle bonds (inert for 7 days, or locked applicants withdrawable) are evicted oldest-bound first by new binds,
    each in the binding call, their CS emitted to their node wallets."""
    b, f = linked(deploy, clock)
    olds = []
    for i in range(61):
        olds += fill(b, "s", 1, i)
        clock.advance(minutes=1)
    for a in olds[:5]:
        b.c.ok(a.node, "lockBond")                                 # locked applicants, Rejected later
        b.status(a, 1 + olds.index(a), RS_REJECTED)
    assert b.state()["bonds"] == 64
    n0 = Relayer("n0", 2)
    b.pay(n0)
    assert b.c.fails(n0.node, "bindBond", *b.bind_args(n0), prefix="limit") == "limit: bonds"
    clock.advance(days=7)
    news = []
    for i, a in enumerate(olds):
        r = n0 if i == 0 else Relayer(f"n{i}", 2)
        if i:
            b.pay(r)
        res = b.c.call(r.node, "bindBond", *b.bind_args(r))
        assert res["ok"] and emitted(res) == [(a.b58, Decimal(100000))], i
        assert b.bond(a) == {}
        news.append(r)
        clock.advance(minutes=1)                                   # distinct bind times: a defined order
    assert b.state()["bonds"] == 64
    clock.advance(days=7)
    for i in range(3):                                             # then the newer idle ones, oldest first
        r = Relayer(f"m{i}", 2)
        b.pay(r)
        res = b.c.call(r.node, "bindBond", *b.bind_args(r))
        assert res["ok"] and emitted(res) == [(news[i].b58, Decimal(100000))]


def test_member_past_member_slashed_never_evicted(deploy, clock):
    """Bonds of current or past members (listed) and slashed bonds are never evicted: with no idle bond the bind
    answers `limit` and changes nothing."""
    b, f = linked(deploy, clock, 4)
    rest = b.exit(f, [f[0]])                                       # f[0] a past member
    b.slash(f[1], 0)                                               # f[1] slashed (and still listed)
    others = fill(b, "o", 60)
    for a in others:
        b.c.ok(a.node, "lockBond")                                 # locked applicants, not yet withdrawable
    assert b.state()["bonds"] == 64
    clock.advance(days=179)
    r = Relayer("late", 2)
    b.pay(r)
    assert b.c.fails(r.node, "bindBond", *b.bind_args(r), prefix="limit") == "limit: bonds"
    clock.advance(days=2)                                          # 180 days after their lock: the applicants go
    res = b.c.call(r.node, "bindBond", *b.bind_args(r))
    assert res["ok"] and emitted(res) == [(others[0].b58, Decimal(100000))]
    for x in f:
        assert b.bond(x) != {}


def test_no_idle_bond_limit_changes_nothing(deploy, clock):
    b, f = linked(deploy, clock)
    first = clock.now
    fill(b, "o", 61)
    clock.set(first + 7 * DAY - 1)
    r = Relayer("late", 2)
    b.pay(r)
    before = (b.c.get("getBounds"), b.c.get("getBondDeposit", cm.S(r.b58)))
    assert b.c.fails(r.node, "bindBond", *b.bind_args(r), prefix="limit") == "limit: bonds"
    assert (b.c.get("getBounds"), b.c.get("getBondDeposit", cm.S(r.b58))) == before


def test_contract_csreturn_does_not_stop_eviction(deploy, clock):
    """An idle bond whose csReturn is a contract (an emission to it would fail the call) is still evicted: its CS go
    to its node wallet."""
    b, f = linked(deploy, clock)
    other = deploy("CsUsdcProbe")                                  # a contract address as the csReturn
    trap = Relayer("trap", 2)
    trap.ret = certs.b58decode(other.address)
    b.pay(trap)
    b.bind(trap, ret=trap.ret)
    clock.advance(minutes=1)                                       # bound first: the oldest idle bond
    fill(b, "o", 60)
    clock.advance(days=7)
    r = Relayer("late", 2)
    b.pay(r)
    res = b.c.call(r.node, "bindBond", *b.bind_args(r))
    assert res["ok"] and emitted(res) == [(trap.b58, Decimal(100000))]


def test_wallet_table_stuffing_with_fresh_wallets_frees_records(deploy, clock):
    """Table stuffing 1a: a bind/withdraw loop over fresh node wallets leaves no wallet record (every life inert and
    never listed, no status); a wallet with a status keeps its record."""
    b, f = linked(deploy, clock)
    w0 = b.bounds()[3]
    for i in range(20):
        a = b.bonded(Relayer(f"w{i}", 2))
        assert b.c.call(a.node, "withdrawBond")["ok"]
    assert b.bounds()[3] == w0
    a = b.bonded(Relayer("st", 2))
    b.status(a, 1, RS_CANCELLED)
    b.c.ok(a.node, "withdrawBond")
    assert b.bounds()[3] != w0
    lone = Relayer("lone", 1)                                      # no bond: the status makes the record (N7)
    for i, r in enumerate([Relayer(f"z{i}", 1) for i in range(3)] + [lone]):
        assert b.status(r, 5 + i, RS_CANCELLED) == "applied"
    assert b.status(lone, 4, RS_CANCELLED) == "received"           # not newer than the stored 8
