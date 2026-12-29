"""The multi-contract harness (plan Task 34): the ten contracts in one executor, a relay simulator, invariants.

The session wiring (options, the executor, the stub without its idle timeout, the deploy fixture) is the parent
conftest's; this one adds tests/ to the path for the `relay` package and the `bridge` / `sim` fixtures."""
import pathlib
import sys

import pytest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent.parent))


@pytest.fixture
def bridge(deploy, clock):
    from relay.bridge import Bridge10
    return Bridge10.up(deploy, clock)
