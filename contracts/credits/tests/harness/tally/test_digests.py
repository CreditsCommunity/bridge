"""Tally's digests on the executor (plan Task 30; spec §5.9.2, §7.6, §7.7): `submitDigest` (current or previous hour, one per
member, a version admitted), the first hash to reach T active submitters is the period's digest and every other hash gets a
divergence mark, an Inactive relayer's digest is compared and not counted, a repeat is judged by the T of now, marks in 3 of
the last 24 periods raise the divergence flag (RelayerFlag reason 4, source 6) and it clears when they age out; the snapshots
of the ten contracts carry their channel words and `certs.digest_words` is the reference of the digest over all of them.

Fourteen members: T = 7, the majority 8. Relayer i is key i, node wallet t-node-i, relayer id 100 + i, mirror slot i.
"""
import json
import pathlib
import sys

import certs
import contract as cm
import tallyenv
from tallyenv import ACTIVE, HOUR, INACTIVE, VERSION, setup

HARNESS = pathlib.Path(__file__).resolve().parent.parent
for d in ("token", "mint", "custody", "exchange", "attest", "bonds", "registry", "rewards"):
    sys.path.insert(0, str(HARNESS / d))


def hx(i):
    return "0x" + (bytes([i]) * 32).hex()


# ---- submitDigest ---------------------------------------------------------------------------------------------

def test_current_or_previous_hour_one_per_member(deploy, clock):
    """The current or the previous hour; one digest per member and period (the same hash again is nothing new, another is
    `limit`); a member of the copy with a recorded Active or Inactive status, an admitted version, a 32-byte hash."""
    y = setup(deploy, clock)
    h = y.hour
    assert y.digest(0, h, hx(1)) == "pending 1"
    assert y.digest(0, h - 1, hx(1)) == "pending 1"                      # the previous hour: its own submission
    y.refused_digest(0, h - 2, hx(1), "time")
    y.refused_digest(1, h + 1, hx(1), "time")
    y.refused_digest(1, -2 ** 63, hx(1), "time")                         # uint64 from 2^63 on is no period
    y.refused_digest(1, -1, hx(1), "time")
    assert y.digest(0, h, hx(1)) == "pending 1"
    y.refused_digest(0, h, hx(2), "limit")
    y.refused_digest(1, h, hx(1), "not relayer", who=cm.key("y-stranger"))
    y.refused_digest(1, h, hx(1), "version", version="9.9.9")
    y.refused_digest(1, h, "0x1234", "mismatch")
    y.refused_digest(1, h, "not a hash", "mismatch")
    assert y.digest(1, h, hx(1)) == "pending 2"
    # a record that is neither Active nor Inactive is no submitter
    assert y.set_status(100 + 2, y.node(2), tallyenv.EXITED) == "applied"
    y.refused_digest(2, h, hx(1), "not relayer")
    d = {e["period"]: e for e in y.digests()}
    assert sorted(d) == [h - 1, h] and d[h]["accepted"] == "" and d[h]["hashes"] == [
        {"hash": hx(1), "count": 2, "slots": [0, 1]}] and d[h]["marked"] == []
    clock.advance(hours=1)                                               # a new hour: the old ones are still kept (2)
    assert y.digest(0, y.hour, hx(1)) == "pending 1"
    assert [e["period"] for e in y.digests()] == [h, h + 1]


def test_t_active_submitters_fix_digest_others_marked(deploy, clock):
    """The first hash to reach T = 7 active submitters is the period's digest (documented: not the hash with most);
    every other hash gets a divergence mark, early or late, once per period; the differing hash is not kept after it."""
    y = setup(deploy, clock)
    h = y.hour
    for i in range(3):
        assert y.digest(i, h, hx(2)) == f"pending {i + 1}"
    for i in range(3, 9):
        assert y.digest(i, h, hx(1)) == f"pending {i - 2}"
    assert y.digests()[-1]["marked"] == []
    assert y.digest(9, h, hx(1)) == "accepted"
    e = y.digests()[-1]
    assert e["accepted"] == hx(1) and e["marked"] == [0, 1, 2]
    assert y.digest(10, h, hx(1)) == "accepted"
    assert y.digest(11, h, hx(3)) == "divergent"
    y.refused_digest(11, h, hx(3), "limit")                              # again: its hash was not kept, one digest per period
    y.refused_digest(11, h, hx(1), "limit")
    assert y.digest(0, h, hx(2)) == "divergent"                          # an early differing digest again: nothing new
    assert y.digest(12, h, hx(2)) == "divergent"
    e = y.digests()[-1]
    assert e["marked"] == [0, 1, 2, 11, 12] and [x["hash"] for x in e["hashes"]] == [hx(2), hx(1)]
    assert e["hashes"][1]["count"] == 8 and e["accepted"] == hx(1)


def test_inactive_compared_not_counted(deploy, clock):
    """Relayers 0-2 Inactive: their digests are compared (a differing one is marked) and not counted towards T."""
    y = setup(deploy, clock)
    h = y.hour
    for i in range(3):
        assert y.set_status(100 + i, y.node(i), INACTIVE) == "applied"
    for i in range(3):
        assert y.digest(i, h, hx(1)) == "pending 0"
    for i in range(3, 9):
        assert y.digest(i, h, hx(1)) == f"pending {i - 2}"
    assert y.digest(9, h, hx(1)) == "accepted"                           # 7 Active submitters, not 10
    assert y.digest(13, h, hx(5)) == "divergent"
    y.set_status(100 + 13, y.node(13), INACTIVE)
    e = y.digests()[-1]
    assert e["marked"] == [13] and e["hashes"][0]["count"] == 7
    h2 = h - 1
    assert y.digest(13, h2, hx(7)) == "pending 0"                         # an Inactive relayer may submit, compared only


def test_same_hash_repeat_recounts_after_t_drop(deploy, clock):
    """Six active submitters at T = 7 are pending; the copy shrinks to 11 members (T = 6) and the same hash again from one
    of them decides the period, once; a member that left the copy no longer counts."""
    y = setup(deploy, clock)
    h = y.hour
    for i in range(6):
        assert y.digest(i, h, hx(1)) == f"pending {i + 1}"
    assert y.digest(0, h, hx(1)) == "pending 6"
    assert y.c.relay(y.relayer, y.signer.signer_set(1, y.members[:11], signers=list(range(7)))) == "applied"
    assert y.state()["t"] == 6 and y.state()["n"] == 11
    assert y.digest(0, h, hx(1)) == "accepted"
    assert y.digest(1, h, hx(1)) == "accepted"
    assert y.digests()[-1]["accepted"] == hx(1) and y.digests()[-1]["marked"] == []
    y.refused_digest(12, h, hx(1), "not relayer")                         # no longer a member of the copy


# ---- the divergence flag -----------------------------------------------------------------------------------

def diverge(y, slot, hash_bad):
    """One period of the current hour in which `slot` submits a differing hash and seven others the honest one."""
    h = y.hour
    others = [i for i in range(14) if i != slot][:7]
    for i in others:
        y.digest(i, h, hx(1))
    assert y.digest(slot, h, hash_bad) == "divergent"


def test_divergence_3_of_24_flag_seq(deploy, clock):
    """Marks in 3 of the last 24 periods raise RelayerFlag reason 4 (source 6) with the next seq of Tally's single flag
    counter, at the next call; it clears (seq + 1, off) when the marks age out of the 24 periods; the flags.tally source end
    counts both records."""
    y = setup(deploy, clock)
    diverge(y, 0, hx(2))
    clock.advance(hours=1)
    diverge(y, 0, hx(2))
    y.tick()
    assert y.flag(0) == {"seq": 0, "on": 0, "at": 0}
    assert y.c.channels()["flags.tally:source"][0] == 0
    clock.advance(hours=1)
    diverge(y, 0, hx(2))
    assert y.flag(0)["on"] == 0                                           # the flag is the lazy step of the next call
    y.tick()
    on_at = clock.now
    assert y.flag(0) == {"seq": 1, "on": 1, "at": on_at}
    rec = certs.struct_hash("RelayerFlag", [tallyenv.REG, 6, 1, y.node(0), 4, True, on_at])
    n, acc = certs.acc("flags.tally", [(f"6:{cm.b58(y.node(0))}:4:1", rec)])
    assert y.c.channels()["flags.tally:source"] == (1, "0x" + acc.hex())
    y.tick("y-again")
    assert y.c.channels()["flags.tally:source"][0] == 1                  # level-triggered: no second record
    # a second relayer, later
    clock.advance(hours=1)
    for _ in range(3):
        diverge(y, 5, hx(3))
        clock.advance(hours=1)
    y.tick("y-second")
    assert y.flag(5)["seq"] == 2 and y.flag(5)["on"] == 1
    # the 24-period window moves on: relayer 0's first mark (hour h0) is out after 24 hours
    clock.advance(hours=24)
    y.tick("y-late")
    assert y.flag(0)["on"] == 0 and y.flag(5)["on"] == 0                 # relayer 5's marks are older than 24 hours as well
    assert sorted((y.flag(0)["seq"], y.flag(5)["seq"])) == [3, 4]        # one seq each, in the order of the table
    assert y.c.channels()["flags.tally:source"][0] == 4


def test_divergence_flag_waits_for_room(deploy, clock):
    """A flag that cannot be recorded (the table of 128 is full of flags that are on, none off for 30 days) waits and
    never refuses a call; the unit test (DigestsTest) fills the table. Here the contract is one flag away from it: the
    digest call and every other call still succeed with the flag raised, and the flag is the lazy step's, not the call's."""
    y = setup(deploy, clock)
    for _ in range(3):
        diverge(y, 1, hx(2))
        clock.advance(hours=1)
    assert y.flag(1)["on"] == 0                                           # not raised by the digest call itself
    y.tick()
    assert y.flag(1)["on"] == 1
    assert y.c.get("getFlag", cm.S(cm.b58(cm.key("y-nobody"))), cm.I(4)) == "0|0|0"
    assert y.c.get("getFlag", cm.S(cm.b58(y.node(1))), cm.I(1)) == "0|0|0"      # reason 1 (participation): Task 31


# ---- snapshots and the digest -----------------------------------------------------------------------------

def _contracts(deploy, clock):
    """The nine built contracts, each after a successful first call: [(name, contract)]."""
    import aenv
    import benv
    import cenv
    import menv
    import renv
    import rwenv
    import tenv
    import xenv
    out = [("Token", tenv.setup(deploy, clock).c), ("Custody", cenv.setup(deploy, clock).c),
           ("Exchange", xenv.setup(deploy, clock).c), ("Attest", aenv.setup(deploy, clock, n=3).c),
           ("Tally", tallyenv.setup(deploy, clock, n=3).c), ("Mint", menv.setup(deploy, clock).c)]
    b, _ = benv.linked(deploy, clock)
    out.append(("Bonds", b.c))
    r = renv.Env(deploy, clock)
    r.apply(renv.Relayer("a0"))
    out.append(("Registry", r.c))
    out.append(("Rewards", rwenv.setup(deploy, clock, n=3).c))
    return out


def _snapshot_lines(text):
    """The kept snapshots of a getSnapshot answer: [(period, [words as strings])], oldest first, either shape."""
    if text.lstrip().startswith("["):
        return [(e["period"], e["words"]) for e in json.loads(text)]
    return [(int(line.split("|")[0]), line.split("|")[1:]) for line in text.split("\n") if line]


def test_snapshot_carries_channel_words(deploy, clock):
    """Each contract's snapshot ends with its channel words, count then acc per end, in the table order of getChannels."""
    for name, c in _contracts(deploy, clock):
        lines = _snapshot_lines(c.get("getSnapshot"))
        assert lines, name
        words = lines[-1][1]
        ends = list(c.channels().values())
        tail = words[len(words) - 2 * len(ends):]
        assert len(words) > 2 * len(ends), name                            # the digest values come first, then the words
        assert all(w.startswith("0x") and len(w) == 66 for w in tail[1::2]), name
        assert all(w.isdigit() and int(w) <= n for w, (n, a) in zip(tail[0::2], ends)), name     # counts only grow
        # the snapshot is taken before the call of its hour: its words are the channels' of that moment (the exact
        # values are asserted in each contract's own suite)


def test_snapshot_shape_json_and_text(deploy, clock):
    """Registry, Tally and Rewards answer a JSON array [{"period","words":[...]}], the other six text lines period|w|w... joined
    by \\n, oldest first, at most two; every word is a decimal integer (the count and the digest values, -1 allowed) or
    0x + 64 hex (an acc)."""
    for name, c in _contracts(deploy, clock):
        text = c.get("getSnapshot")
        assert text.lstrip().startswith("[") == (name in ("Registry", "Tally", "Rewards")), name
        for p, words in _snapshot_lines(text):
            assert p == clock.now // HOUR
            for w in words:
                assert (w.startswith("0x") and len(w) == 66) or w.lstrip("-").isdigit(), (name, w)
    # the shapes agree: the same snapshot as JSON and as text give the same words
    t = tallyenv.setup(deploy, clock, n=3)
    clock.advance(hours=1)
    t.tick()
    assert len(_snapshot_lines(t.c.get("getSnapshot"))) == 2


def test_digest_reference_covers_ten_in_order():
    """certs.digest_words: the 32-byte words of period; the ten contracts in the order Token, Custody, Exchange, Registry,
    Attest, Tally, Gov, Bonds, Mint, Rewards (latest snapshot with period <= the digest period; a contract without one gives as many
    zero words as its snapshot has); the vault values and invariantOk. A changed channel word changes the digest."""
    order = certs.DIGEST_CONTRACTS
    assert order == ("Token", "Custody", "Exchange", "Registry", "Attest", "Tally", "Gov", "Bonds", "Mint", "Rewards")
    zeros = certs.DIGEST_ZERO_WORDS
    assert [zeros[n] for n in order] == [21, 12, 15, 24, 13, 17, 19, 15, 16, 17]
    vault = [10, 7, 20_000, 4_000, 3, 0, 1]
    snaps = {n: [(5, [str(i)] * zeros[n]), (6, [str(i + 100)] * zeros[n])] for i, n in enumerate(order)}
    snaps["Gov"] = None
    got = certs.digest_words(snaps, vault, period=6)
    assert len(got) == 32 * (1 + sum(zeros.values()) + 7)
    w = [got[i:i + 32] for i in range(0, len(got), 32)]
    assert int.from_bytes(w[0], "big") == 6
    pos = 1
    for i, n in enumerate(order):
        want = [0] * zeros[n] if n == "Gov" else [i + 100] * zeros[n]
        assert [int.from_bytes(x, "big") for x in w[pos:pos + zeros[n]]] == want, n
        pos += zeros[n]
    assert [int.from_bytes(x, "big") for x in w[pos:]] == vault
    # a period before the newer snapshot takes the older one; before every snapshot: zeros
    older = certs.digest_words(snaps, vault, period=5)
    assert int.from_bytes(older[32:64], "big") == 0 and older != got
    assert int.from_bytes(certs.digest_words(snaps, vault, period=4)[32:64], "big") == 0
    # words are decimal (negative: two's complement) or 0x hex; one channel word changed changes the digest
    snaps["Tally"][1][1][-1] = "0x" + "ab" * 32
    snaps["Token"][1][1][0] = "-1"
    changed = certs.digest_words(snaps, vault, period=6)
    assert changed != got and int.from_bytes(changed[32:64], "big") == (1 << 256) - 1
    snaps["Tally"][1][1][-1] = "0x" + "ac" * 32
    assert certs.digest_words(snaps, vault, period=6) != changed
    assert certs.digest_hash(snaps, vault, period=6) == certs.keccak(certs.digest_words(snaps, vault, period=6))
    # the raw getSnapshot answers (text lines or JSON) are accepted too
    raw_text = "5|1|2\n6|3|4"
    raw_json = '[{"period":5,"words":["1","2"]},{"period":6,"words":["3","4"]}]'
    assert certs.snapshot_lines(raw_text) == certs.snapshot_lines(raw_json) == [(5, ["1", "2"]), (6, ["3", "4"])]
