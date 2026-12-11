"""Time of one contract call against the serialized state size, on one executor.

Grows StateSizeProbe's state to each target size, then times TOUCHES touch() calls (wall time of
the whole executeByteCode round trip: deserialize + method + serialize, as the harness sees it).
Writes state-size-<executor>.csv and .md into --trace-dir.
"""
import csv
import os
import statistics
import sys
import time

import pytest

HERE = os.path.dirname(os.path.abspath(__file__))
TARGETS = [250_000, 500_000, 1_000_000, 2_000_000, 4_000_000, 8_000_000]
TOUCHES = 5
GROW_MAX = 5000                      # entries per grow() call (the contract's bound)
BLOB_KB = 16                         # a small blob first, so state = map + blob
RACE_ERROR = "java.lang.NullPointerException: contract constants is null."
DEPLOY_ATTEMPTS = 3                  # official 1518 WeakHashMap constants race (contracts/credits/legacy/README.md)


def deploy(h, ex, rec, executor):
    with open(os.path.join(HERE, "StateSizeProbe.java")) as f:
        src = f.read()
    bco = None
    for attempt in range(1, DEPLOY_ATTEMPTS + 1):
        c = h.Contract(ex, "StateSizeProbe", src, h.key("deployer"), rec)
        if bco is not None:
            c.bco = bco
        r = c.deploy()
        bco = c.bco
        if (r and not r["ok"] and executor == "official" and attempt < DEPLOY_ATTEMPTS
                and str(r.get("error") or "").startswith(RACE_ERROR)):
            print(f"official 1518 constants race, deploy retried (attempt {attempt + 1})", file=sys.stderr)
            continue
        break
    assert r and r["ok"], f"deploy failed: {r and r['error']}"
    return c


def timed(c, who, method, *args):
    t0 = time.perf_counter()
    r = c.call(who, method, *args)
    return (time.perf_counter() - t0) * 1000, r


def test_state_size(ex, request):
    import executor_harness as h
    executor = request.config.getoption("--executor")
    out = os.path.abspath(request.config.getoption("--trace-dir"))
    os.makedirs(out, exist_ok=True)
    rec = h.Recorder()
    who = h.key("alice")
    c = deploy(h, ex, rec, executor)
    rows, growth = [], []

    def finish():
        base = os.path.join(out, f"state-size-{executor}")
        with open(base + ".csv", "w", newline="") as f:
            w = csv.writer(f)
            w.writerow(["executor", "kind", "target_bytes", "state_bytes", "calls", "min_ms", "median_ms", "max_ms",
                        "total_ms", "note"])
            for r in rows + growth:
                w.writerow(r)
        with open(base + ".md", "w") as f:
            f.write(f"# State size vs call time, {executor} executor\n\n")
            f.write("| kind | target B | state B | calls | min ms | median ms | max ms | total ms | note |\n"
                    "|---|---|---|---|---|---|---|---|---|\n")
            for r in rows + growth:
                f.write("| " + " | ".join(str(x) for x in r[1:]) + " |\n")

    try:
        r = c.call(who, "growBlob", h.v_int(BLOB_KB))
        assert r["ok"], r["error"]
        for target in TARGETS:
            times, err = [], ""
            while len(c.state) < target and not err:
                # entries needed, estimated at ~115 B/entry, never past the contract's per-call bound
                need = max(1, min(GROW_MAX, (target - len(c.state)) // 115))
                ms, r = timed(c, who, "grow", h.v_int(need))
                if not r["ok"]:
                    err = r["error"]
                    break
                times.append(ms)
            if times:
                growth.append([executor, "grow", target, len(c.state), len(times), round(min(times), 1),
                               round(statistics.median(times), 1), round(max(times), 1), round(sum(times), 1),
                               err or "last grow call at this size"])
            ts = []
            for _ in range(TOUCHES):
                ms, r = timed(c, who, "touch")
                if not r["ok"]:
                    err = err or r["error"]
                    break
                ts.append(ms)
            if ts:
                rows.append([executor, "touch", target, len(c.state), len(ts), round(min(ts), 1),
                             round(statistics.median(ts), 1), round(max(ts), 1), round(sum(ts), 1), err])
            else:
                rows.append([executor, "touch", target, len(c.state), 0, "", "", "", "", err or "no call succeeded"])
            print(f"{executor} state={len(c.state)} touch ms={[round(x) for x in ts]} {err}", flush=True)
            if err:
                break
        g = c.get("size")
        assert g["ok"], g["error"]
    finally:
        finish()
    assert all(r[4] == TOUCHES for r in rows), "some touch calls failed: " + "; ".join(str(r[-1]) for r in rows if r[-1])
