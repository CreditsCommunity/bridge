"""pytest wiring for the CsUsdcBridge scenario tests on one executor jar.

    python3 -m pytest contracts/credits/tests/harness -q --node NODE_CHECKOUT --jar contract-executor.jar \
        --jdk JDK_DIR [--executor official|community] [--trace-dir DIR]

One executor process per session; every test deploys a fresh contract (compiled once). Each
test's harness steps go through executor_harness.comparable into <trace-dir>/<test>.jsonl, which
compare_traces.py compares between two jars.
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
                     help="which executor the jar is (token-standard expectations); omitted: either")
    parser.addoption("--trace-dir", default=None, help="where to write one trace file per test")
    parser.addoption("--work", default=None, help="executor work directory (default: under --trace-dir or ./harness-run)")


def pytest_configure(config):
    node = os.path.abspath(config.getoption("--node"))
    sys.path.insert(0, os.path.join(node, "ci", "contracts"))
    # tests/variants.py (compile-time constants) for deploy_variant
    sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "..")))


@pytest.fixture(scope="session")
def executor(request):
    """The executor kind given by --executor: "official", "community" or None."""
    return request.config.getoption("--executor")


@pytest.fixture(scope="session")
def ex(request):
    import executor_harness as h
    trace_dir = request.config.getoption("--trace-dir")
    work = request.config.getoption("--work") or os.path.join(os.path.abspath(trace_dir or "."), "harness-run")
    e = h.Executor(request.config.getoption("--jar"), request.config.getoption("--jdk"), os.path.join(work, "executor"))
    e.start()
    yield e
    e.stop()


@pytest.fixture(scope="session")
def bytecode(ex):
    import executor_harness as h
    import bridge as bm
    c = h.Contract(ex, bm.CLASS_NAME, bm.source(), h.key("deployer"), h.Recorder())
    assert c.compile(), "CsUsdcBridge does not compile: " + str(c.rec.steps[-1])
    return c.bco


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
    import bridge as bm
    c = bm.Clock()
    c.set(bm.DEFAULT_TIME_MS)
    yield c
    c.set(bm.DEFAULT_TIME_MS)


@pytest.fixture
def bridge(ex, bytecode, recorder, clock, executor):
    import bridge as bm
    return bm.deploy(ex, recorder, bytecode, executor=executor)


@pytest.fixture
def alice():
    import bridge as bm
    return bm.key("alice")


@pytest.fixture
def bob():
    import bridge as bm
    return bm.key("bob")


@pytest.fixture(scope="session")
def _variant_bytecode():
    return {}


@pytest.fixture
def deploy_variant(ex, recorder, clock, _variant_bytecode, executor):
    """deploy_variant({"EVM_CHAIN_ID": "80002L"}) -> Bridge: a fresh contract with other constants
    (compiled once per set of constants in the session)."""
    import bridge as bm

    def make(constants):
        return bm.deploy_variant(ex, recorder, constants, _variant_bytecode, executor=executor)
    return make


@pytest.fixture
def rel():
    """One relayer's identities (no contract state)."""
    import bridge as bm
    return bm.make_relayers(1)[0]


@pytest.fixture
def r1():
    """The node wallet of a would-be relayer (a Credits key)."""
    import bridge as bm
    return bm.key("r1")


@pytest.fixture
def rels3(bridge, clock):
    """Task 10 (F15): the bridge fixture in Normal with three founders R0-R2 (bridge.rels)."""
    import bridge as bm
    return bm.normal(bridge, clock, 3)


@pytest.fixture
def rels7(bridge, clock):
    """Task 10 (F15): three founders R0-R2 plus R3-R6 admitted by the community vote (admit): seven
    Active relayers (bridge.rels)."""
    import bridge as bm
    bm.normal(bridge, clock, 3)
    for rel in bm.make_relayers(7)[3:]:
        bm.admit(bridge, clock, rel)
    return bridge.rels
