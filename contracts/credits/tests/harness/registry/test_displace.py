"""The displacement rule (I-4) on the executor: in Normal, a new application on a full list of 8 displaces the oldest one
that is 3 days into its vote window, never listed by a ConditionsDay and without a passed outcome."""
import certs
import contract as cm
from renv import APPLIED, CANCELLED, DAY, Env, Relayer
from test_activate import act, listed, majority, normal, outcome


def squatters(r, n=8):
    ms = [Relayer(f"s{i}") for i in range(n)]
    return ms, [r.apply(m) for m in ms]


def applied(r):
    return sorted(x["id"] for x in r.relayers() if x["status"] == "Applied")


def test_three_days_then_the_oldest_is_displaced(deploy, clock):
    r, _ = normal(deploy, clock)
    ms, ids = squatters(r)
    x, y = Relayer("x"), Relayer("y")
    clock.advance(days=3, ms=-1)
    r.refused(x, "limit")
    clock.advance(ms=1)
    # a bad Bind signature on a full list is refused and displaces nobody
    before = r.state()
    r.refused(x, "signature", wallet_sig=r.bind_sigs(x, 0, 1)[0])
    r.refused(x, "signature", signer_sig=r.bind_sigs(x, 1, 0)[1])
    assert r.state() == before and applied(r) == ids
    n, acc = r.channel("statuses:source")
    old_bind = r.apply_args(ms[0], nonce=0)                                             # the Bind it applied with
    rx = r.apply(x)
    assert applied(r) == ids[1:] + [rx] and r.relayer(ids[0]) == {}
    gone = r.status(ms[0])
    assert (gone["status"], gone["relayerId"]) == (CANCELLED, ids[0])
    assert gone["seq"] == before["statusSeq"] + 1 and r.status(x)["seq"] == before["statusSeq"] + 2
    terms = sum(certs.acc_term("statuses", *r.status_record(m)) for m in (ms[0], x))
    assert r.channel("statuses:source") == (n + 2, ((int.from_bytes(acc, "big") + terms) % (1 << 256)).to_bytes(32, "big"))
    # the displaced wallet applies again at once, at its kept nonce; the next oldest leaves
    assert r.c.get("getApplyNonce", cm.S(ms[0].b58)) == 1
    r.c.fails(ms[0].node, "applyRelayer", *old_bind, prefix="signature")
    back = r.apply(ms[0])
    assert r.bind(back, 0)["nonce"] == 1 and r.relayer(ids[1]) == {}
    r.refused(y, "signature", wallet_sig="0x" + "00" * 65)
    assert applied(r) == ids[2:] + [rx, back]


def test_listed_or_passed_is_never_displaced(deploy, clock):
    r, fs = normal(deploy, clock)
    ms, ids = squatters(r)
    assert [r.relayer(i)["listed"] for i in ids] == [0] * 8
    listed(r, fs, [ids[0]], day=r.day() - 3)                                           # a day older than yesterday
    listed(r, fs, [ids[1]])
    outcome(r, fs, ids[2])
    assert [r.relayer(i)["listed"] for i in ids] == [1, 1] + [0] * 6
    clock.advance(days=5)                                                               # both listed days are pruned
    rx = r.apply(Relayer("x"))
    assert applied(r) == ids[:3] + ids[4:] + [rx]
    listed(r, fs, ids[4:] + [rx])
    r.refused(Relayer("y"), "limit")


def test_late_outcome_of_a_displaced_application(deploy, clock):
    """A vote can pass in Tally before its VoteOutcome reaches Registry, so `passedAt` is still 0 and the record can be
    displaced. The late outcome is refused (`state`): nothing is recorded, revived or activated, and the wallet's new
    application (another id and voteStart) is untouched."""
    r, fs = normal(deploy, clock)
    ms, ids = squatters(r)
    vs = r.relayer(ids[0])["voteStart"]
    clock.advance(days=3)
    r.apply(Relayer("x"))                                                                  # displaces ms[0]
    back = r.apply(ms[0])
    assert r.relayer(back)["voteStart"] == vs + 3 * DAY

    def seen():
        return r.state(), r.channel("voteOutcomes:target"), r.status(ms[0]), r.relayers()
    before = seen()
    r.relay_refused(r.outcome_cert(fs, ids[0], vs, at=vs + DAY, signers=majority(fs)), "state")
    r.relay_refused(r.outcome_cert(fs, back, vs, at=vs + DAY, signers=majority(fs)), "mismatch")
    assert seen() == before
    assert r.c.get("getCertDone", cm.S("VoteOutcome"), cm.S(f"{ids[0]}:{vs}")) == "none"
    assert r.relayer(ids[0]) == {} and r.relayer(back)["status"] == "Applied"
    assert act(r, back) == "voting"


def test_applicants_left_from_bootstrap_wait_three_days_from_the_genesis(deploy, clock):
    """Their vote window opens at the genesis: 3 days are counted from it, not from `appliedAt`."""
    r = Env(deploy, clock)
    fs = [Relayer(f"f{i}") for i in range(5)]
    for f in fs:
        r.apply(f)
    ms, ids = squatters(r, 3)
    r.conditions(fs)
    r.c.ok(fs[0].node, "activateBootstrap")
    clock.advance(days=10)
    r.relay(r.genesis_cert(fs))
    start = clock.now
    assert [r.relayer(i)["voteStart"] for i in ids] == [start] * 3
    assert all(r.relayer(i)["appliedAt"] == start - 10 * DAY for i in ids)
    clock.advance(days=1)
    more = [r.apply(Relayer(f"n{i}")) for i in range(5)]
    clock.set(start + 3 * DAY - 1)
    r.refused(Relayer("x"), "limit")
    clock.advance(ms=1)
    rx = r.apply(Relayer("x"))
    assert applied(r) == ids[1:] + more + [rx]


def test_bootstrap_is_unchanged(deploy, clock):
    r = Env(deploy, clock)
    ms, ids = squatters(r)
    clock.advance(days=10)
    r.refused(Relayer("x"), "limit")
    assert applied(r) == ids and {r.relayer(i)["status"] for i in ids} == {"Applied"}
