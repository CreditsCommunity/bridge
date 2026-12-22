"""Tally's own participation on the executor (plan Task 31b; spec §5.9.2, §7.7): per epoch and member, expected = 1 per hour
(added at the first call of the hour for each Active member of the copy) and done = 1 per fresh digest; 10 minutes after the
epoch end the first call closes it: the payload `nodeWallet:done:expected,...`, its Participation record (source 6) on the
`participation.tally` source end, `getParticipation(epoch)` and getCertDone `epoch:6`."""
import certs
import contract as cm
import tallyenv
from tallyenv import HOUR, T0, setup

EPOCH = 7 * 86_400_000


def hx(i):
    return "0x" + (bytes([i]) * 32).hex()


def test_epoch_participation_is_emitted_ten_minutes_after_the_end(deploy, clock):
    y = setup(deploy, clock)
    clock.set(max(clock.now, T0) // HOUR * HOUR + 1)
    clock.advance(hours=1)                                               # the statuses of the setup came in the first hour
    for _ in range(5):
        for i in range(13):                                              # member 13 never submits
            y.digest(i, y.hour, hx(1))
        clock.advance(hours=1)
    epoch = (clock.now - T0) // EPOCH
    clock.set(T0 + (epoch + 1) * EPOCH + 600_000 - 1)
    y.tick("y-t1")
    assert y.c.get("getParticipation", cm.L(epoch)) == ""                # not yet: 10 minutes after the end
    assert y.c.channels()["participation.tally:source"][0] == 0
    clock.advance(seconds=1)
    y.tick("y-t2")
    text = y.c.get("getParticipation", cm.L(epoch))
    e, source, phash, payload = text.split("|")
    assert (int(e), int(source)) == (epoch, 6) and phash == "0x" + certs.payload_hash(payload).hex()
    rows = [r.split(":") for r in payload.split(",")]
    assert len(rows) == 14
    by = {r[0]: (int(r[1]), int(r[2])) for r in rows}
    exp = by[cm.b58(y.node(0))][1]
    assert exp == 5
    assert all(by[cm.b58(y.node(i))] == (5, exp) for i in range(13))
    assert by[cm.b58(y.node(13))] == (0, exp)
    rec = certs.struct_hash("Participation", [tallyenv.REG, epoch, 6, certs.payload_hash(payload)])
    n, acc = certs.acc("participation.tally", [(f"{epoch}:6", rec)])
    assert y.c.channels()["participation.tally:source"] == (1, "0x" + acc.hex())
    assert y.c.get("getCertDone", cm.S("Participation"), cm.S(f"{epoch}:6")) == "applied"
    assert y.c.get("getCertDone", cm.S("Participation"), cm.S(f"{epoch + 1}:6")) == "none"
    y.tick("y-t3")
    assert y.c.channels()["participation.tally:source"][0] == 1          # once


def test_an_epoch_with_nothing_expected_has_no_record(deploy, clock):
    y = setup(deploy, clock, mirror=False)                               # no statuses: no Active member, nothing expected
    clock.set(T0 + EPOCH + 700_000)
    y.c.ok(cm.key("y-anyone"), "registerVoter")
    assert y.c.get("getParticipation", cm.L(0)) == ""
    assert y.c.channels()["participation.tally:source"][0] == 0


def test_done_only_for_digests_that_agree_with_the_accepted_one(deploy, clock):
    """A divergent digest earns no `done`; an agreeing one is credited when the period is decided (the early ones) or at
    once (the later ones), exactly once (a repeat adds nothing)."""
    y = setup(deploy, clock)
    clock.set(max(clock.now, T0) // HOUR * HOUR + 1)
    clock.advance(hours=1)
    h = y.hour
    for i in range(6):
        assert y.digest(i, h, hx(1)) == "pending " + str(i + 1)           # early: credited when the period is decided
    assert y.digest(6, h, hx(1)) == "accepted"                            # the 7th is T: 0..6 credited now
    assert y.digest(7, h, hx(2)) == "divergent"                           # marked: nothing
    assert y.digest(8, h, hx(1)) == "accepted"                            # later, agreeing: credited at once
    assert y.digest(8, h, hx(1)) == "accepted"                            # a repeat: nothing more
    epoch = (clock.now - T0) // EPOCH
    clock.set(T0 + (epoch + 1) * EPOCH + 600_000)
    y.tick("y-d1")
    payload = y.c.get("getParticipation", cm.L(epoch)).split("|")[3]
    by = {r.split(":")[0]: int(r.split(":")[1]) for r in payload.split(",")}
    assert [by[cm.b58(y.node(i))] for i in range(14)] == [1] * 7 + [0] + [1] + [0] * 5
