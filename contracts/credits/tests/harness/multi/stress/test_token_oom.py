"""S1-4: a Token state grown past HOLDER_CAP by mint orders and debits (both exempt, spec 3.3 item 16), at the heap of a node
(-Xmx768m, STRESS_XMX). One call on a fresh executor, then many calls in one process as a node makes them: at which size does a call
fail, does the process answer again by itself, and does a restart help while the state stays that large?

The first version of the second test (commits 9b592b8 to d1d791e) never grew the state: its "no failure to 800,000" was void."""
import os
import statistics
import subprocess
import time

import contract as cm
import tenv
from splice import splice, table

WHALE = cm.key("s-whale")
CENT = 10_000
ENTRY = 40
NODE_TIMEOUT_MS = 4000


def grown(t, n):
    whole = int(t.balance(WHALE) * 10 ** 6)
    rows = [cm.key(f"s-h-{i}") + CENT.to_bytes(8, "big") for i in range(n - 1)]
    rows.append(WHALE + (whole - (n - 1) * CENT).to_bytes(8, "big"))
    return splice(t.c.contract.state, WHALE + whole.to_bytes(8, "big"), table(rows))


def fresh_token(deploy, clock):
    t = tenv.setup(deploy, clock)
    t.fund(WHALE, "900000")
    return t


def transfer_ms(t, k=3):
    st = t.c.contract.state
    out = []
    for i in range(k):
        t.c.contract.state = st
        t0 = time.perf_counter()
        r = t.c.call(WHALE, "transfer", cm.S(cm.b58(cm.key(f"s-h-{i}"))), cm.D("1"))
        out.append((r, round((time.perf_counter() - t0) * 1000)))
    return out


def test_one_call_on_a_fresh_executor(deploy, clock, report, ex):
    """A fresh executor per count (no accumulated heap): the median of 3 transfers, until it passes the 4 s the node waits."""
    worst = 0
    for n in (500_000, 700_000, 1_000_000):
        ex.restart()
        t = fresh_token(deploy, clock)
        t.c.contract.state = grown(t, n)
        res = transfer_ms(t)
        med = statistics.median(ms for _, ms in res)
        ok = all(r["ok"] for r, _ in res)
        worst = max(worst, med)
        report("oom-timeout", holders=n, state_mb=round(n * ENTRY / 1e6, 1), ms=[ms for _, ms in res],
               median_ms=med, ok=ok, over_node_timeout=med > NODE_TIMEOUT_MS)
        assert ok, f"a transfer fails at {n} holders on a fresh executor"
    # the finding: a fresh process is far under the 4 s the node waits even at 1,000,000 holders (40 MB)
    assert worst < NODE_TIMEOUT_MS, f"a fresh executor crossed the node timeout ({worst} ms): revisit S1-4"


def live_mb(ex):
    """The heap the executor holds after a full collection (jcmd GC.class_histogram collects first and counts live objects)."""
    out = subprocess.run([os.path.join(ex.jdk, "bin", "jcmd"), str(ex.proc.pid), "GC.class_histogram"], capture_output=True, text=True, timeout=120).stdout
    total = [x for x in out.splitlines() if x.startswith("Total")][0].split()
    return round(int(total[2]) / 1e6, 1), [x.split()[1:4] for x in out.splitlines()[3:6]]


def test_memory_kept_per_call(deploy, clock, report, ex):
    """What one process keeps after each call, at the cap of 22,000 holders and above: does the heap grow for ever?"""
    calls = int(os.environ.get("STRESS_CALLS", "600"))
    for n in (5_000, 22_000, 50_000):
        ex.restart()
        t = fresh_token(deploy, clock)
        big = grown(t, n)
        attempt(t, big)
        series = [(1, *live_mb(ex))]
        for k in range(1, 5):
            for _ in range(calls // 4):
                ok, _ms, err = attempt(t, big)
                assert ok, f"{n} holders, after {series}: {err}"
            series.append((1 + k * (calls // 4), *live_mb(ex)))
        time.sleep(35)
        report("memory-kept", holders=n, state=len(big), live_mb=[x[:2] for x in series], after_35_s_idle=live_mb(ex)[0],
               threads=len(os.listdir(f"/proc/{ex.proc.pid}/task")), top=series[-1][2])


CALLS = int(os.environ.get("STRESS_CALLS", "600"))                  # the memory a process keeps levels off after about 150 calls
SIZES = [int(x) for x in os.environ.get("STRESS_HOLDERS", "22000,40000,55000,70000,85000,100000,150000,200000,300000,700000,1500000").split(",")]


def attempt(t, st):
    """One transfer at state st: (answered, milliseconds, error). A transport error is a failure of the executor, as for the node."""
    t.c.contract.state = st
    t0 = time.perf_counter()
    try:
        r = t.c.call(WHALE, "transfer", cm.S(cm.b58(cm.key("s-h-0"))), cm.D("1"))
        ok, err = r["ok"], "" if r["ok"] else r["error"]
    except Exception as e:                                                               # noqa: BLE001 - the measure
        ok, err = False, f"{type(e).__name__}: {e}"
    return ok, round((time.perf_counter() - t0) * 1000), err[:120]


def test_many_calls_in_one_process(deploy, clock, report, ex):
    """A fresh process per size, then CALLS transfers at that size. At the first size where a call fails: five calls on the small
    state in the same process (does it answer again?), then a restart and the large state again (is the restart a cure?)."""
    first = None
    for n in SIZES:
        ex.restart()
        t = fresh_token(deploy, clock)
        small = t.c.contract.state
        big = grown(t, n)
        assert len(big) > n * ENTRY                                   # the state is as large as it says
        runs = []
        for _ in range(CALLS):
            runs.append(attempt(t, big))
            if not runs[-1][0]:
                break
        bad = [r for r in runs if not r[0]]
        slow = sum(ms > NODE_TIMEOUT_MS for ok, ms, _ in runs if ok)
        report("oom-many-calls", holders=n, state=len(big), calls=len(runs), max_ms=max(r[1] for r in runs), over_4s=slow, live_mb=live_mb(ex)[0],
               failed=bad[0][2] if bad else "")
        if not bad:
            continue
        first = n
        after = [attempt(t, small) for _ in range(5)]
        report("oom-same-process-small-state", holders=n, process_alive=ex.proc.poll() is None, answers=after)
        again = [attempt(t, big) for _ in range(3)]
        report("oom-same-process-large-state", holders=n, answers=again, live=live_mb(ex))
        time.sleep(120)                               # does an idle process give the memory back?
        report("oom-same-process-large-state-after-120-s", holders=n, answers=[attempt(t, big) for _ in range(3)], live_mb=live_mb(ex)[0])
        ex.restart()
        t = fresh_token(deploy, clock)
        big, k = grown(t, n), 0                       # grown first: a transfer changes the table it looks for
        while k < CALLS and attempt(t, big)[0]:
            k += 1
        report("oom-after-restart", holders=n, large_state_calls_before_a_failure=k, of=CALLS)
        break
    report("oom-first-size-that-fails", holders=first)
    assert first is None or first > 22_000
