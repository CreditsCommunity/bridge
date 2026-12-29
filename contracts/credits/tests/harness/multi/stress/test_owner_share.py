"""The owner's share (0.5 to 0.8, 866afc1) against a model of its own: random participation and payees (equal amounts, amounts of 1 and of
10^12, a payee shared by several relayers, a relayer's own csReturn as payee), closes at the edges of the range. STRESS_SEEDS picks the seeds."""
import os
import pathlib
import random
import sys

import contract as cm
import pytest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[2] / "rewards"))
import rwenv  # noqa: E402
from rwenv import EPOCH, K_PARAM, PPB, SRC_ATTEST, SRC_MINT, SRC_TALLY, T0  # noqa: E402

SHARES = [500_000, 500_001, 650_000, 799_999, 800_000]                         # ppm
_a, _, _b = os.environ.get("STRESS_SEEDS", "0-1").partition("-")
SEEDS = range(int(_a), int(_b or _a) + 1)


def cs(i):
    return cm.b58(cm.key(f"y-cs-{100 + i}"))


def model(eligible, payees, ppm):
    """The payout map: the owner's share and every rounding to csReturn, a payee part below 10^6 ppb merged into it."""
    out, owners = {}, {}
    share = PPB // len(eligible)
    for i in eligible:
        rest = share - share * ppm // 1_000_000
        entries = payees.get(i, [])
        total = sum(a for _, a in entries)
        paid = 0
        for w, a in entries:
            part = rest * a // total
            if part >= 1_000_000:
                out[cm.b58(w)] = out.get(cm.b58(w), 0) + part
                paid += part
        out[cs(i)] = out.get(cs(i), 0) + share - paid
        owners[i] = share - paid
        assert owners[i] * 1_000_000 >= share * ppm - 1_000_000, "the owner gets less than its share"
    return out


@pytest.mark.parametrize("seed", SEEDS)
def test_owner_share_at_the_edges(deploy, clock, report, seed):
    r = random.Random(seed)
    y = rwenv.setup(deploy, clock)
    shares = r.sample(SHARES, len(SHARES))
    for k, ppm in enumerate(shares):
        e = 2 * k + 1                                      # every other epoch: a raise waits 7 days from the day it arrives
        clock.set(max(clock.now, T0 + 2 * k * EPOCH + 1))
        y.decide(100 + k, K_PARAM, "ownerShare", f"0.{ppm:06d}", seq=k + 1)
        y.epoch_end(e, plus=2)
        y.tick()
        assert y.params()["ownerShare"] == f"0.{ppm:06d}"
        done = {i: (r.choice([10, 9, 8, 8, 7, 0]) if r.random() < .5 else 10) for i in range(14)}
        for s in (SRC_ATTEST, SRC_MINT, SRC_TALLY):
            assert y.participate(e, s, {i: (done[i], 10) for i in done}) == "applied"
        shared = [cm.key(f"os-shared-{k}") for k in range(4)] + [cm.key(f"y-cs-{100 + k}") for k in range(3)]
        payees = {}
        for i in range(14):
            n = r.choice([0, 1, 2, 7, 16])
            ws = r.sample(shared + [cm.key(f"os-{seed}-{e}-{i}-{k}") for k in range(16)], n)
            amounts = [r.choice([1, 1, 3, 500_000, 10 ** 12, r.randint(1, 10 ** 12)]) for _ in ws]
            payees[i] = sorted(zip(ws, amounts), key=lambda x: (-x[1], x[0]))
            if n:
                assert y.payees(e, i, payees[i]) == "applied"
        while (a := y.close(e)) != "done":
            assert a == "more"
        want = model([i for i in done if done[i] >= 8], payees, ppm)
        got = y.payout_map(e)
        assert got == want, {k: (got.get(k), want.get(k)) for k in set(got) | set(want) if got.get(k) != want.get(k)}
        assert sum(got.values()) <= PPB
        if k == 0:                                         # the comparison can fail: a model with one ppm more differs
            assert model([i for i in done if done[i] >= 8], payees, ppm + 100) != got or not any(payees.values())
        report("owner-share", seed=seed, epoch=e, ppm=ppm, wallets=len(got), total_ppb=sum(got.values()))
