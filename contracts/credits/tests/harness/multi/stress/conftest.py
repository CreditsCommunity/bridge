"""The stress tests of the ten contracts (night of 2026-12-24; never part of the green suites: contract.yml names its files one by one,
the workflow stress-contracts.yml runs these). A test of a known fault is `xfail(strict=True)`: it turns red the day the fault is fixed."""
import os
import pathlib
import sys

import pytest

HERE = pathlib.Path(__file__).resolve().parent
for p in (HERE, HERE.parent.parent / "exchange", HERE.parent.parent / "token", HERE.parent.parent.parent):
    if str(p) not in sys.path:
        sys.path.insert(0, str(p))


@pytest.fixture(scope="session")
def ex(request):
    """The executor with the heap of a node (packaging: -Xmx768m); STRESS_XMX changes it."""
    import executor_harness as h
    trace_dir = request.config.getoption("--trace-dir")
    work = request.config.getoption("--work") or os.path.join(os.path.abspath(trace_dir or "."), "harness-run")
    e = h.Executor(request.config.getoption("--jar"), request.config.getoption("--jdk"), os.path.join(work, "executor"),
                   java_opts=("-Xmx" + os.environ.get("STRESS_XMX", "768m"),))
    e.start()
    yield e
    e.stop()


@pytest.fixture(scope="session")
def report(request):
    """report(name, **values): one line of the results, printed and appended to <trace-dir>/stress.jsonl."""
    import json
    d = request.config.getoption("--trace-dir")

    def add(name, **kw):
        line = json.dumps({"name": name, "executor": request.config.getoption("--executor"), **kw}, default=str)
        print("STRESS " + line, flush=True)
        if d:
            os.makedirs(d, exist_ok=True)
            with open(os.path.join(d, "stress.jsonl"), "a") as f:
                f.write(line + "\n")
    return add
