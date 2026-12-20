"""The scenario of the private-network job (tests/network/bridge_contract_net.py, plan Task 37) on the executor harness: the same
lines, the variant constants (EVM_CHAIN_ID 31337, test bonds), the clock moved where the network waits. Every line the network runs
is checked against the contracts here first."""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent.parent / "network"))

import bridge_contract_net as scn  # noqa: E402


def test_network_scenario_on_the_executor_harness(deploy, clock):
    rec = scn.Rec()
    facts = scn.scenario(scn.HarnessEnv(deploy, clock), rec)
    assert facts["band_day"]["applied"] is True
    assert set(facts["alignment"].values()) == {"aligned"}
    assert facts["variant"]["EVM_CHAIN_ID"] == "31337"
