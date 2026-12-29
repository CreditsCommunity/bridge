"""pytest wiring for the Credits contract scenario tests on one executor jar (plan Task 2).

    python3 -m pytest contracts/credits/tests/harness/<group> -q --node NODE_CHECKOUT \
        --jar contract-executor.jar --jdk JDK_DIR [--executor official|community] [--trace-dir DIR]

One executor process per session; every test deploys fresh contracts from the bytes tools/build.py
makes (contract.deploy_contract). Each test's harness steps go through executor_harness.comparable
into <trace-dir>/<test>.jsonl, which tests/compare_traces.py compares between two jars.

The node-API stub is served without thriftpy2's 3 s client idle timeout for the whole session: the
executor keeps pooled connections to it, and the official 1518 answers TTransportException on a
connection the stub closed (knowledge note platform/executor-harness-stub-idle-timeout).
"""
import os
import re
import sys

import pytest


def pytest_addoption(parser):
    parser.addoption("--node", required=True, help="CreditsCommunity/node checkout (ci/contracts, thrift IDL)")
    parser.addoption("--jar", required=True, help="contract-executor.jar")
    parser.addoption("--jdk", required=True, help="JDK 11 directory the executor runs on")
    parser.addoption("--executor", default=None, choices=["official", "community"],
                     help="which executor the jar is (the deploy race retry is for official only)")
    parser.addoption("--trace-dir", default=None, help="where to write one trace file per test")
    parser.addoption("--work", default=None, help="executor work directory (default: under --trace-dir or ./harness-run)")


def pytest_configure(config):
    node = os.path.abspath(config.getoption("--node"))
    sys.path.insert(0, os.path.join(node, "ci", "contracts"))
    os.environ.setdefault("CREDITS_NODE", node)      # tools/deploy_tx.py: the Thrift IDL
    import executor_harness as h
    if not getattr(h.make_server, "_no_idle_timeout", False):
        make_server = h.make_server

        def no_idle_timeout(*args, **kw):
            return make_server(*args, **{**kw, "client_timeout": None})
        no_idle_timeout._no_idle_timeout = True
        h.make_server = no_idle_timeout


@pytest.fixture(scope="session")
def executor(request):
    """The executor kind given by --executor: "official", "community" or None."""
    return request.config.getoption("--executor")


@pytest.fixture(scope="session")
def ex(request):
    import executor_harness as h
    assert getattr(h.make_server, "_no_idle_timeout", False), "the stub must run without its idle timeout"
    trace_dir = request.config.getoption("--trace-dir")
    work = request.config.getoption("--work") or os.path.join(os.path.abspath(trace_dir or "."), "harness-run")
    e = h.Executor(request.config.getoption("--jar"), request.config.getoption("--jdk"), os.path.join(work, "executor"))
    e.start()
    yield e
    e.stop()


@pytest.fixture
def recorder(request):
    import executor_harness as h
    rec = h.Recorder()
    rec.scenario = request.node.nodeid.split("::", 1)[-1]
    yield rec
    trace_dir = request.config.getoption("--trace-dir")
    if trace_dir:
        os.makedirs(trace_dir, exist_ok=True)
        name = re.sub(r"[^A-Za-z0-9_.-]+", "_", request.node.nodeid.split("/")[-1])
        with open(os.path.join(trace_dir, name + ".jsonl"), "w") as f:
            for line in map(h.comparable, rec.steps):
                if line is not None:
                    f.write(line + "\n")


@pytest.fixture
def clock():
    import contract as cm
    c = cm.Clock()
    c.set(cm.DEFAULT_TIME_MS)
    yield c
    c.set(cm.DEFAULT_TIME_MS)


@pytest.fixture
def deploy(ex, recorder, clock, executor):
    """deploy(name, consts=None, patch=None) -> Contract: a fresh contract from its build with consts (patch: an
    injected bug, contract.load_classes)."""
    import contract as cm

    def make(name, consts=None, patch=None):
        return cm.deploy_contract(ex, recorder, name, consts, executor, patch=patch)
    return make
