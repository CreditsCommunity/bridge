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


def test_probe_channel_on_executor(ex, recorder, clock, executor):
    """Chan, SeqWin and Snap on the executor (plan Task 8): the deployed end equals the Python reference
    certs.acc, a refusal is exact and changes nothing, and the hour's snapshot carries the channel words."""
    import certs

    c = cm.deploy_contract(ex, recorder, "CsUsdcProbe", None, executor)
    user = cm.key("probe-user")
    assert c.channels() == {"burns:source": (0, "0x" + "00" * 32)}
    assert c.ok(user, "fill", cm.L(3)) == 3
    recs = [(str(i), certs.keccak(i.to_bytes(8, "big"))) for i in range(1, 4)]
    n, a = certs.acc("burns", recs)
    assert c.channels() == {"burns:source": (n, "0x" + a.hex())}
    period = clock.now // 3_600_000
    assert c.get("getSnapshot") == f"{period}|0|0|0x" + "00" * 32
    assert c.fails(user, "fill", cm.L(65), prefix="limit") == "limit: records"
    assert c.get("getCount") == 3
    clock.advance(hours=1)
    assert c.ok(user, "fill", cm.L(1)) == 4
    assert c.get("getSnapshot") == f"{period}|0|0|0x" + "00" * 32 + f"\n{period + 1}|3|3|0x" + a.hex()
    n, a = certs.acc("burns", recs + [("4", certs.keccak((4).to_bytes(8, "big")))])
    assert c.channels()["burns:source"] == (4, "0x" + a.hex())
