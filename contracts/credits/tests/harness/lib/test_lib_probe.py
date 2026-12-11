"""The harness on deployable bytes (plan Task 2): CsUsdcProbe built by tools/build.py, its classes
loaded from build/, deployed on the executor without the executor's compile."""
import pathlib

import contract as cm

KECCAK_ABC = "0x4e03657aea45a94fc7d47ba826c8d667c0d1e6e33a64a036ec44f58fa12d6c45"


def test_probe_runs_deployable_bytes(ex, recorder, clock, executor):
    c = cm.deploy_contract(ex, recorder, "CsUsdcProbe", {"PROBE_PAD": "2000"}, executor)
    assert c.name == "CsUsdcProbe"
    assert c.get("getKeccakAbc") == KECCAK_ABC

    # the deployed classes are exactly the build's class files, sorted by name
    built = cm.build_dir("CsUsdcProbe", {"PROBE_PAD": "2000"}) / "classes"
    files = sorted(built.glob("*.class"), key=lambda p: p.stem)
    assert [b.name for b in c.contract.bco] == [p.stem for p in files] == sorted(p.stem for p in files)
    assert [b.byteCode for b in c.contract.bco] == [p.read_bytes() for p in files]
    assert "CsUsdcProbe$Pad" in [b.name for b in c.contract.bco]

    # the constants reach the deployed bytes: PROBE_PAD as given, USDC_TOKEN as the harness network's
    assert c.get("getPad") == 2000
    assert c.get("getUsdcToken") == cm.NETWORK["USDC_TOKEN"]
    assert c.get("getChainId") == 137
