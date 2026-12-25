"""Rewards' accounting on the executor (plan Task 31; spec §5.9.2, §5.7.4, §7.11): the Participation of Mint and Attest
(a majority; sources 9 and 5), the Payees of a member (T), `closeAccounting` (both sources or 2 days after the epoch end),
the split in parts per 10^9 recorded as Payout parts of at most 64 wallets, the participation flag (reason 1) and the
decisions (ownerShare, versions, block).

Fourteen members: T = 7, the majority 8. Epoch 0 is [T0, T0 + 7 days); the last ended epoch is the only one accepted.
Relayer i is key i, node wallet t-node-i, relayer id 100 + i, mirror slot i, csReturn y-cs-(100 + i).
"""
import pathlib
import sys

import certs
import contract as cm
import rwenv
from rwenv import (EPOCH, PPB, SRC_ATTEST, SRC_MINT, SRC_TALLY, K_ADMIT, K_BLOCK, K_PARAM, T0, DAY, setup)

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "attest"))

import aenv  # noqa: E402


def cs(i):
    return cm.b58(cm.key(f"y-cs-{100 + i}"))


def wallet(i):
    return cm.key(f"y-payee-{i}")


def by_key(ws):
    return sorted(ws)


def own(share, ppm=500_000):
    """What a member without a Payees list is paid of its share: the owner's part alone (review F3-2)."""
    return share * ppm // 1_000_000


# ---- participation and the close ------------------------------------------------------------------------------

def test_close_after_both_sources_or_2_days(deploy, clock):
    """The three sources (Mint 9, Attest 5, Tally's digests 6) arrived: closeAccounting decides at once; else two days after
    the epoch end with what arrived (only the sources that arrived count in `expected`; at least one). Before the end, `time`."""
    y = setup(deploy, clock)
    y.epoch_end(0, -1)
    y.refused_close(0, "time")
    y.epoch_end(0)
    y.refused_close(0, "time")                                           # no source yet
    assert y.participate(0, SRC_MINT, {i: (10, 10) for i in range(14)}) == "applied"
    y.refused_close(0, "time")                                           # one source of three: wait
    assert y.accounting(0)["sources"] == 2
    clock.advance(days=2, seconds=-1)
    y.refused_close(0, "time")
    clock.advance(seconds=1)
    assert y.close(0) == "done"                                          # what arrived: Mint alone
    a = y.accounting(0)
    assert a["closed"] == 1 and a["eligible"] == 14 and a["parts"] == 1
    y.refused_close(0, "done")
    # the three sources: at once
    z = setup(deploy, clock)
    z.epoch_end(0)
    assert z.full() == ["applied", "applied", "applied"]
    assert z.accounting(0)["sources"] == 7
    assert z.close(0) == "done"
    # a source arriving after the close is `done`, never counted
    y.refused_cert(y.part_cert(0, SRC_ATTEST, {0: (1, 1)}), "done")


def test_participation_source_token_refused(deploy, clock):
    """Only Mint (9), Attest (5) and Tally (6, its digests) are sources; Token (1) and any other value is `state`; a source once per epoch; only the
    last ended epoch (`time`); a majority of the copy (`signature`)."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    rows = {i: (10, 10) for i in range(14)}
    for src in (1, 0, 2, 4, 7, 8, 10):
        y.refused_cert(y.part_cert(0, src, rows), "state")
    y.refused_cert(y.part_cert(1, SRC_MINT, rows), "time")                # epoch 1 has not ended
    y.refused_cert(y.part_cert(0, SRC_MINT, rows, signers=y.maj()[:-1]), "signature")
    y.refused_cert(y.part_cert(0, SRC_MINT, rows, signers=list(range(7))), "signature")
    y.refused_cert(y.part_cert(0, SRC_MINT, {}, payload=""), "mismatch")
    assert y.participate(0, SRC_MINT, rows) == "applied"
    y.refused_cert(y.part_cert(0, SRC_MINT, rows), "done")
    ch = y.c.channels()
    assert ch["participation.mint:target"][0] == 1 and ch["participation.attest:target"][0] == 0
    clock.advance(days=7)                                                # epoch 0 is no longer the last ended one
    y.refused_cert(y.part_cert(0, SRC_ATTEST, rows), "time")
    y.refused_close(0, "time")


def test_close_accounting_at_epoch_boundary(deploy, clock):
    """The epoch ends at T0 + 7 days (the genesis t0): one millisecond before, `time`; at it, accepted; the close of a
    window that has moved on is `time` and never pays an epoch again."""
    y = setup(deploy, clock)
    rows = {i: (10, 10) for i in range(14)}
    y.epoch_end(0, -1)
    y.refused_cert(y.part_cert(0, SRC_MINT, rows), "time")
    y.refused_close(0, "time")
    y.epoch_end(0)
    assert y.full() == ["applied", "applied", "applied"]
    assert y.close(0) == "done"
    y.refused_close(0, "done")
    y.refused_close(1, "time")
    clock.advance(days=14)                                               # epoch 0 is out of the window: still never paid again
    y.refused_close(0, "done")
    assert y.c.channels()["payouts:source"][0] == 1


def test_eligible_member_whole_epoch_80_percent(deploy, clock):
    """Eligible: a member of the copy for the whole epoch, Active, with done >= 80 % of expected (nothing expected counts
    as 100 %); the sources add up, and the digests' own participation counts too."""
    y = setup(deploy, clock)
    # a 15th member joins in epoch 0 (set 1 at the majority, 8, of the old copy): not a member for the whole epoch
    newcomer = rwenv.members(certs.make_keys(1, "y-late"))
    late = certs.Member(newcomer[0].signer, cm.key("y-late-node"), newcomer[0].evm)
    assert y.relay_status(3000, 300, late.node, rwenv.ACTIVE) == "applied"
    assert y.c.relay(y.relayer, y.signer.signer_set(1, y.members + [late], signers=list(range(8)))) == "applied"
    assert y.state()["n"] == 15
    y.epoch_end(0)
    rows = {i: (10, 10) for i in range(14)}
    rows[0] = (8, 10)                                                    # exactly 80 %
    rows[1] = (79, 100)                                                  # 79 %
    rows[2] = (0, 0)                                                     # nothing expected
    rows[3] = (7, 10)
    assert y.participate(0, SRC_MINT, rows) == "applied"
    assert y.participate(0, SRC_ATTEST, {i: (0, 0) for i in range(14)}) == "applied"
    assert y.participate(0, SRC_TALLY, {i: (0, 0) for i in range(14)}) == "applied"
    assert y.close(0) == "done"
    got = y.payout_map(0)
    elig = [i for i in range(14) if i not in (1, 3)]                     # the 15th is not eligible, 1 and 3 are below 80 %
    assert y.accounting(0)["eligible"] == len(elig) == 12
    assert set(got) == {cs(i) for i in elig} and all(v == own(PPB // 12) for v in got.values())   # no lists: the owner's part
    assert sum(got.values()) == 12 * own(PPB // 12) < PPB                # the rest is nobody's


def test_owner_share_snapshot_50_percent_to_csreturn_from_status(deploy, clock):
    """Each share: ownerShare (50 %, the value of the close) to the csReturn of the relayer's RelayerStatus; a decision that
    raises it is held 7 days and changes nothing already recorded; the rest pro rata to the payees."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    y.full()
    assert y.decide(1, K_PARAM, "ownerShare", "0.6").startswith("pending ")         # more to the owners: held 7 days
    assert y.params()["ownerShare"] == "0.500000"
    a, b = by_key([wallet(1), wallet(2)])
    assert y.payees(0, 0, [(a, 300), (b, 100)]) == "applied"
    assert y.close(0) == "done"
    got = y.payout_map(0)
    share = PPB // 14                                                    # 71,428,571
    owner = share * 500_000 // 1_000_000                                 # 35,714,285
    rest = share - owner
    pa, pb = rest * 300 // 400, rest * 100 // 400
    assert got[cm.b58(a)] == pa and got[cm.b58(b)] == pb
    assert got[cs(0)] == share - pa - pb                                 # owner share and the rounding
    assert all(got[cs(i)] == owner for i in range(1, 14))                # no Payees list: the owner's share only
    assert sum(got.values()) == share + 13 * owner
    # after 7 days the 0.6 is in force; the epoch recorded keeps its 50 %
    clock.advance(days=7)
    y.tick()
    assert y.params()["ownerShare"] == "0.600000"
    assert y.payout_map(0)[cs(0)] == got[cs(0)]


def test_owner_share_of_the_epoch_end(deploy, clock):
    """An epoch is split with the ownerShare in force when it ended: a raise that comes due after the end does not reach
    back, even when it is in force at the close (review F2 M-1)."""
    y = setup(deploy, clock)
    clock.advance(days=1)
    assert y.decide(1, K_PARAM, "ownerShare", "0.8").startswith("pending ")         # due one day after epoch 0 ends
    y.epoch_end(0, plus=2 * DAY)
    y.full()
    assert y.params()["ownerShare"] == "0.800000"
    a = wallet(1)
    assert y.payees(0, 0, [(a, 100)]) == "applied"
    assert y.close(0) == "done"
    share = PPB // 14
    assert y.payout_map(0)[cm.b58(a)] == share - share * 500_000 // 1_000_000       # the payees' part at 50 %


def test_payees_pro_rata(deploy, clock):
    """The rest of a share goes pro rata to the payees of the relayer's Payees certificate, floor of the exact product."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    y.full()
    ws = by_key([wallet(i) for i in range(3)])
    assert y.payees(0, 5, [(ws[0], 5), (ws[1], 3), (ws[2], 1)]) == "applied"
    assert y.close(0) == "done"
    got = y.payout_map(0)
    share = PPB // 14
    rest = share - share * 500_000 // 1_000_000
    parts = [rest * 5 // 9, rest * 3 // 9, rest * 1 // 9]
    for w, p in zip(ws, parts):
        assert got[cm.b58(w)] == p
    assert got[cs(5)] == share - sum(parts)
    assert sum(got.values()) == share + 13 * own(share)


def test_payees_16_and_17(deploy, clock):
    """At most 16 payees (`limit` for 17), once per (epoch, member), by amount descending then key, a member of the copy,
    whole CS 1 to 10^12; T signatures."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    ws = by_key([wallet(i) for i in range(17)])
    y.refused_cert(y.payees_cert(0, 0, [(w, 5) for w in ws]), "limit")
    assert y.payees(0, 0, [(w, 5) for w in ws[:16]]) == "applied"
    y.refused_cert(y.payees_cert(0, 0, [(w, 5) for w in ws[:2]]), "done")
    y.refused_cert(y.payees_cert(0, 1, [(ws[0], 1), (ws[1], 2)]), "mismatch")          # amounts must descend
    y.refused_cert(y.payees_cert(0, 1, [(ws[0], 0)]), "mismatch")
    y.refused_cert(y.payees_cert(0, 1, [(ws[0], 10 ** 12 + 1)]), "mismatch")
    y.refused_cert(y.payees_cert(0, 1, [(ws[0], 1), (ws[0], 1)]), "mismatch")
    y.refused_cert(y.payees_cert(0, 1, [(ws[0], 1)], signers=list(range(6))), "signature")
    y.refused_cert(y.payees_cert(1, 1, [(ws[0], 1)]), "time")
    c = y.signer.cert("Payees", [0, cm.key("y-not-a-member"), certs.payload_hash("")], "", signers=list(range(7)))
    y.refused_cert(c, "not relayer")
    assert y.payees(0, 1, [(ws[0], 10 ** 12)]) == "applied"
    y.full()
    assert y.close(0) == "done"
    got = y.payout_map(0)
    assert all(cm.b58(w) in got for w in ws[:16]) and cm.b58(ws[0]) in got
    assert sum(got.values()) == 2 * (PPB // 14) + 12 * own(PPB // 14)    # two members with a list, twelve without


def test_small_parts_are_paid_to_nobody(deploy, clock):
    """A payee part below 1,000,000 ppb (0.001 of the pot) is paid to nobody: it stays in the pot, not at csReturn
    (review F2 M-2)."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    y.full()
    big, dust = wallet(1), wallet(2)
    assert y.payees(0, 0, [(dust, 10 ** 12), (big, 1)]) == "applied"
    assert y.close(0) == "done"
    got = y.payout_map(0)
    assert cm.b58(big) not in got and cm.b58(dust) in got
    share = PPB // 14
    assert sum(got.values()) == share + 13 * own(share)                  # the floor of 1 beside 10^12 is 0: nothing is left out
    # a payee part exactly at the limit stays: share x 80 % x a / (a + b) = 1,000,000 needs a ratio we can reach
    z = setup(deploy, clock)
    z.epoch_end(0)
    z.full()
    rest = share - share * 500_000 // 1_000_000                          # 35,714,286
    a_amt = 1
    b_amt = 57                                                           # rest x 1 / 58 = 615,763: below
    ws = sorted([wallet(3), wallet(4)])
    z.payees(0, 0, [(ws[0], b_amt), (ws[1], a_amt)])
    assert z.close(0) == "done"
    g = z.payout_map(0)
    assert cm.b58(ws[1]) not in g
    assert rest * b_amt // (a_amt + b_amt) >= 1_000_000
    pb, pa = rest * b_amt // (a_amt + b_amt), rest * a_amt // (a_amt + b_amt)
    assert g[cm.b58(ws[0])] == pb
    assert g[cs(0)] == share - rest + (rest - pb - pa)                   # the owner's share and the rounding: not the 615,763


def test_parts_at_most_64_wallets_sum_1e9(deploy, clock):
    """14 relayers with 16 payees each are 238 wallets: four parts of at most 64 wallets, each wallet once, the parts add
    up to at most 10^9 ppb, sorted by wallet key."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    y.full()
    for i in range(14):
        ws = by_key([wallet(100 * i + k) for k in range(16)])
        assert y.payees(0, i, [(w, 7) for w in ws]) == "applied"
    assert y.close(0) == "done"
    a = y.accounting(0)
    assert a["parts"] == 4 and a["eligible"] == 14
    got = y.payout_map(0)
    assert len(got) == 14 * 17 and sum(got.values()) == 14 * (PPB // 14) <= PPB
    for j in range(4):
        keys = [e.split(":")[0] for e in y.payout(0, j)["payload"].split(",")]
        assert keys == sorted(keys, key=certs.b58decode)
        assert len(keys) == (64 if j < 3 else 238 - 192)
    assert y.payout(0, 4) == {}


def test_pending_shares_never_redistributed(deploy, clock):
    """The share is floor(10^9 / eligible): what no eligible relayer receives (the remainder, and the share of one that
    cannot be paid) is nobody's and joins the next pot at Exchange; it is never given to the others."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    rows = {i: (10, 10) for i in range(14)}
    rows.update({0: (0, 10), 1: (0, 10)})                               # two are below 80 %: 12 eligible
    y.participate(0, SRC_MINT, rows)
    y.participate(0, SRC_ATTEST, {i: (0, 0) for i in range(14)})
    y.participate(0, SRC_TALLY, {i: (0, 0) for i in range(14)})
    assert y.close(0) == "done"
    got = y.payout_map(0)
    assert set(got) == {cs(i) for i in range(2, 14)}
    assert set(got.values()) == {own(PPB // 12)}
    assert sum(got.values()) == 12 * own(PPB // 12)
    # a member whose record the mirror lost while eligible is paid nothing and its share is not redistributed
    z = setup(deploy, clock)
    z.epoch_end(0)
    z.full()
    assert z.set_status(100 + 4, z.node(4), rwenv.EXITED) == "applied"          # no longer Active
    assert z.close(0) == "done"
    g = z.payout_map(0)
    assert cs(4) not in g and set(g.values()) == {own(PPB // 13)} and sum(g.values()) == 13 * own(PPB // 13) < PPB


# ---- the participation flag ----------------------------------------------------------------------------------

def test_low_participation_flag_two_epochs_cleared_on_recovery(deploy, clock):
    """Done below 50 % of expected over the two complete epochs before (the one closed and the one before it) raises the
    participation flag (RelayerFlag reason 1, source 6) at the next call, lowest ratio first and only while at least
    max(3, T) relayers stay Active; a recovery (the two epochs together at 50 % or more) clears it."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    rows = {i: (10, 10) for i in range(14)}
    rows[3] = (1, 10)
    y.participate(0, SRC_MINT, rows)
    y.participate(0, SRC_ATTEST, {i: (0, 0) for i in range(14)})
    y.participate(0, SRC_TALLY, {i: (0, 0) for i in range(14)})
    assert y.close(0) == "done"
    assert y.flag(3, 1)["on"] == 0                                        # a lazy step of the next call
    y.tick()
    f = y.flag(3, 1)
    assert f["on"] == 1 and f["seq"] == 1 and f["at"] == clock.now
    assert y.flag(4, 1) == {"seq": 0, "on": 0, "at": 0}
    rec = certs.struct_hash("RelayerFlag", [rwenv.REG, 10, 1, y.node(3), 1, True, f["at"]])
    n, acc = certs.acc("flags.rewards", [(f"10:{cm.b58(y.node(3))}:1:1", rec)])
    assert y.c.channels()["flags.rewards:source"] == (1, "0x" + acc.hex())
    # epoch 1: full participation: the two epochs together are 11 of 20: not low, the flag clears
    y.epoch_end(1)
    y.full(1)
    assert y.close(1) == "done"
    y.tick("y-clear")
    assert y.flag(3, 1)["on"] == 0 and y.flag(3, 1)["seq"] == 2
    assert y.c.channels()["flags.rewards:source"][0] == 2


def test_low_participation_floor_keeps_max3_t_active(deploy, clock):
    """Nine members at 0 %: only the lowest ratios (then the lowest slot) are flagged, while max(3, T = 7) = 7 stay."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    rows = {i: ((0 if i < 9 else 10), 10) for i in range(14)}
    rows.update({i: (i // 3, 10) for i in range(9)})                   # 0,0,0,1,1,1,2,2,2: the lowest first
    y.participate(0, SRC_MINT, rows)
    y.participate(0, SRC_ATTEST, {i: (0, 0) for i in range(14)})
    y.participate(0, SRC_TALLY, {i: (0, 0) for i in range(14)})
    assert y.close(0) == "done"
    y.tick()
    on = [i for i in range(14) if y.flag(i, 1)["on"]]
    assert on == [0, 1, 2, 3, 4, 5, 6][:14 - 7]                          # 14 Active, floor 7: seven may go
    assert len(on) == 7


def test_participation_flag_waits_for_room(deploy, clock):
    """The flag is the lazy step's, never part of the close or of any call's refusal: a call that follows the close keeps
    working whatever the flag table holds (the full table is the unit test of flagWork)."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    rows = {i: (10, 10) for i in range(14)}
    rows[0] = (0, 10)
    y.participate(0, SRC_MINT, rows)
    y.participate(0, SRC_ATTEST, {i: (0, 0) for i in range(14)})
    y.participate(0, SRC_TALLY, {i: (0, 0) for i in range(14)})
    assert y.close(0) == "done"
    assert y.c.channels()["flags.rewards:source"][0] == 0                  # the close raised none
    y.tick()
    assert y.flag(0, 1)["on"] == 1
    assert y.c.get("getFlag", cm.S(cm.b58(cm.key("y-nobody"))), cm.I(1)) == "0|0|0"


# ---- decisions: ownerShare, versions, block ----------------------------------------------------------------

def test_owner_share_from_50_to_80(deploy, clock):
    """ownerShare is from 50 % to 80 %, both included (`cap` outside), a decimal of at most 6 decimals (`mismatch`); a raise
    is held 7 days, a cut applies at once; another contract's key is `state`."""
    y = setup(deploy, clock)
    for bad, prefix in (("0.800001", "cap"), ("0.81", "cap"), ("1", "cap"), ("0.499999", "cap"), ("0", "cap"),
                        ("0,3", "mismatch"), ("0.1234567", "mismatch"), ("", "mismatch")):
        y.refused_cert(y.decision(10, K_PARAM, "ownerShare", bad), prefix)
    y.refused_cert(y.decision(11, K_PARAM, "delegationMin", "600000"), "state")
    d = y.decision(12, K_PARAM, "ownerShare", "0.8")
    assert y.c.relay(y.relayer, d).startswith("pending ")
    assert y.params()["ownerShare"] == "0.500000"
    assert y.decide(13, K_PARAM, "ownerShare", "0.5", seq=2) == "applied"     # not a raise: at once, replaces the pending 0.8
    clock.advance(days=8)
    y.tick()
    assert y.params()["ownerShare"] == "0.500000"                        # the replaced raise is gone
    assert y.decide(14, K_PARAM, "ownerShare", "0.7", seq=3).startswith("pending ")
    clock.advance(days=7)
    y.tick()
    assert y.params()["ownerShare"] == "0.700000"
    assert y.decide(15, K_PARAM, "ownerShare", "0.6", seq=4) == "applied"     # a cut: at once
    assert y.params()["ownerShare"] == "0.600000"


def test_block_leaves_the_accounting_open(deploy, clock):
    """A block decision sets `blocked` (getParams) but closes nothing here: Participation, Payees and closeAccounting go on
    (the accounting must be able to finish; the vote's `blocked` is Tally's, test_vote.py); a versions decision still applies."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    assert y.decide(20, K_BLOCK) == "applied"
    assert y.state()["blocked"] is True and y.params()["blocked"] is True
    assert y.full() == ["applied", "applied", "applied"]
    assert y.payees(0, 0, [(wallet(1), 5)]) == "applied"
    assert y.close(0) == "done"
    assert y.decide(21, K_ADMIT, "2.0.0") == "applied"


def test_block_target_answers_risk_class(deploy, clock):
    """Rewards' decision target: the block and a version at once, an ownerShare raise 7 days, a cut at once, an unknown key
    `state`; once per proposal id; getCertDone: pending, applied, late, none."""
    y = setup(deploy, clock)
    assert y.decide(1, K_ADMIT, "2.0.0") == "applied"
    assert y.params()["versions"] == ["1.0.0", "2.0.0"]
    assert y.decide(2, K_PARAM, "ownerShare", "0.6").startswith("pending ")
    assert y.c.get("getCertDone", cm.S("Decision"), cm.S("2")).startswith("pending ")
    y.refused_cert(y.decision(2, K_PARAM, "ownerShare", "0.6"), "done")      # the same seq again
    y.refused_cert(y.decision(4, 12, "x", "y"), "state")
    assert y.decide(5, rwenv.K_RETIRE, "2.0.0") == "applied"
    assert y.c.get("getCertDone", cm.S("Decision"), cm.S("5")) == "applied"
    assert y.c.get("getCertDone", cm.S("Decision"), cm.S("99")) == "none"
    clock.advance(days=14, seconds=1)                                    # the retired version is over
    assert y.decide(6, K_BLOCK) == "applied"
    assert y.c.channels()["decisions.rewards:target"][0] == 4              # 1, 2, 5 and 6: the refused ones count nothing
    ahead = y.decision(7, K_BLOCK, executed_at=clock.now + 2 * 3_600_000)
    y.refused_cert(ahead, "time")
    y.refused_cert(y.decision(8, K_BLOCK, signers=y.maj()[:-1]), "signature")


# ---- the channels ---------------------------------------------------------------------------------------------

def test_participation_and_payouts_channel_acc(deploy, clock):
    """participation.attest / .mint target ends count each (epoch, source) once on first receipt; payouts is a source end
    with one record per part; refused certificates add nothing."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    rows = {i: (10, 10) for i in range(14)}
    cm_ = y.part_cert(0, SRC_MINT, rows)
    ca = y.part_cert(0, SRC_ATTEST, rows)
    ct = y.part_cert(0, SRC_TALLY, {i: (0, 0) for i in range(14)})
    y.refused_cert(y.part_cert(0, SRC_MINT, rows, signers=y.maj()[:-1]), "signature")
    assert y.c.relay(y.relayer, cm_) == "applied" and y.c.relay(y.relayer, ca) == "applied"
    assert y.c.relay(y.relayer, ct) == "applied"
    y.refused_cert(cm_, "done")
    ch = y.c.channels()
    reg = rwenv.REG
    n, acc = certs.acc("participation.mint", [("0:9", certs.struct_hash("Participation", [reg, 0, 9, certs.payload_hash(cm_.payload)]))])
    assert ch["participation.mint:target"] == (1, "0x" + acc.hex())
    n, acc = certs.acc("participation.attest", [("0:5", certs.struct_hash("Participation", [reg, 0, 5, certs.payload_hash(ca.payload)]))])
    assert ch["participation.attest:target"] == (1, "0x" + acc.hex())
    n, acc = certs.acc("participation.tally", [("0:6", certs.struct_hash("Participation", [reg, 0, 6, certs.payload_hash(ct.payload)]))])
    assert ch["participation.tally:target"] == (1, "0x" + acc.hex())
    for i in range(14):
        ws = by_key([wallet(100 * i + k) for k in range(16)])
        y.payees(0, i, [(w, 7) for w in ws])
    assert y.close(0) == "done"
    parts = y.accounting(0)["parts"]
    assert parts == 4
    recs = []
    for j in range(parts):
        p = y.payout(0, j)
        assert p["payloadHash"] == "0x" + certs.payload_hash(p["payload"]).hex()
        recs.append((f"0:{j}", certs.struct_hash("Payout", [reg, 0, j, certs.payload_hash(p["payload"])])))
    n, acc = certs.acc("payouts", recs)
    assert y.c.channels()["payouts:source"] == (parts, "0x" + acc.hex())
    y.refused_close(0, "done")
    assert y.c.channels()["payouts:source"][0] == parts


def test_early_close_waits_for_payees(deploy, clock):
    """All three sources in: the early close needs every eligible member's Payees; with one missing it is `time` until the
    epoch end + 2 days, then it closes (the missing member is paid its owner's share only, the rest stays in the pot); with
    all in it closes at the end."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    y.full()
    for i in range(13):
        assert y.payees(0, i, [(cm.key(f"w-pay-{i}"), 5)]) == "applied"
    y.refused_close(0, "time")
    clock.advance(days=2, seconds=-1)
    y.refused_close(0, "time")
    clock.advance(seconds=1)
    assert y.close(0, early=True) == "done"
    assert y.payout_map(0)[cs(13)] == own(PPB // 14)
    z = setup(deploy, clock)
    z.epoch_end(0)
    z.full()
    for i in range(14):
        assert z.payees(0, i, [(cm.key(f"w-pay-{i}"), 5)]) == "applied"
    assert z.close(0, early=True) == "done"


def test_dust_payee_emits_no_zero_line(deploy, clock):
    """A payee below the 10^6 ppb floor gets no `:0` line in any Payout part (Exchange accepts only [1-9][0-9]{0,9} and
    would refuse the whole part), and the amounts add up to the shares."""
    import re
    y = setup(deploy, clock)
    y.epoch_end(0)
    y.full()
    for i in range(14):
        big, dust = cm.key(f"w-big-{i}"), cm.key(f"w-dust-{i}")
        assert y.payees(0, i, [(big, 1_000_000_000_000), (dust, 1)]) == "applied"
    assert y.close(0, early=True) == "done"
    total = lines = 0
    for j in range(y.accounting(0)["parts"]):
        for e in y.payout(0, j)["payload"].split(","):
            assert re.fullmatch(r"[A-Za-z0-9]+:[1-9][0-9]{0,9}", e), e
            total += int(e.split(":")[1])
            lines += 1
    assert lines == 28                                                   # 14 csReturns and the 14 big payees
    assert total == 14 * (PPB // 14)


def test_participation_done_above_expected_is_clamped(deploy, clock):
    """An entry with done above expected counts as expected (never refused: one member would void the source's epoch for
    everybody); the other entries count as they are; the recorded hash is the source's."""
    y = setup(deploy, clock)
    y.epoch_end(0)
    cert = y.part_cert(0, SRC_MINT, {0: (11, 10), 1: (10, 10), 2: (1, 0), 3: (7, 10)})
    assert y.c.relay(y.relayer, cert) == "applied"
    clock.advance(days=2)
    assert y.close(0) == "done"
    assert y.accounting(0)["eligible"] == 13                                       # all but 7/10 (nothing expected: eligible)


def test_attest_participation_above_expected_is_accepted(deploy, clock):
    """Attest credits `done` to the epoch of the call and adds `expected` at the first call of each UTC day: the epochs
    start at 22:13 UTC here, so a member that attests after it on the first day and before it on the last one has 8 days
    of done against 7 of expected. Rewards takes that payload as Attest certified it."""
    y = setup(deploy, clock)
    a = aenv.setup(deploy, clock)
    boundary = T0 + EPOCH                                                          # the start of epoch 1

    def submit(i):
        a.attest(i, a.today, "conditions", "112:1111")
        a.attest(i, a.today - 1, "participation", aenv.report(a.today - 1, [1, 2]))

    clock.set(boundary - rwenv.HOUR)
    submit(0)                                                                      # that day's expected: epoch 0
    clock.set(boundary + 60_000)
    submit(1)
    for k in range(1, 8):
        clock.set(boundary + k * DAY - rwenv.HOUR)
        submit(1)
    clock.set(T0 + 2 * EPOCH + 600_000)
    submit(2)                                                                      # closes epoch 1 (10 minutes after its end)
    epoch, source, _, payload = a.c.get("getParticipation", cm.L(1)).split("|", 3)
    assert (epoch, source) == ("1", "5")
    assert f"{cm.b58(a.node(1))}:16:14" in payload.split(",")
    assert y.participate(1, SRC_ATTEST, {}, payload=payload) == "applied"
    assert y.c.channels()["participation.attest:target"][0] == 1
    assert y.close(1) == "done"
    assert y.accounting(1)["eligible"] == 1                                        # relayer 1: 14 of 14
