"""pytest wiring for the state-size probe: one executor process (one jar) per session.

    python3 -m pytest probes/state-size -q --node NODE_CHECKOUT --jar contract-executor.jar \
        --jdk JDK_DIR --executor official|community --trace-dir DIR
"""
import os
import sys

import pytest


def pytest_addoption(parser):
    parser.addoption("--node", required=True, help="CreditsCommunity/node checkout (ci/contracts, thrift IDL)")
    parser.addoption("--jar", required=True, help="contract-executor.jar")
    parser.addoption("--jdk", required=True, help="JDK 11 directory the executor runs on")
    parser.addoption("--executor", default="unknown", choices=["official", "community", "unknown"])
    parser.addoption("--trace-dir", default="state-size-out", help="where results and the executor log go")


def pytest_configure(config):
    sys.path.insert(0, os.path.join(os.path.abspath(config.getoption("--node")), "ci", "contracts"))


@pytest.fixture(scope="session")
def ex(request):
    import executor_harness as h
    out = os.path.abspath(request.config.getoption("--trace-dir"))
    e = h.Executor(request.config.getoption("--jar"), request.config.getoption("--jdk"),
                   os.path.join(out, "harness-run", "executor"))
    e.start()
    yield e
    e.stop()
