"""Tests of tools/verify_deploy.py (plan Task 3): a deployed contract matches the bytes and the
pointer source rebuilt from gen/<NAME>.java at the commit, and its address derives from them.

    CREDITS_NODE=/path/to/CreditsCommunity/node python3 -m pytest contracts/credits/tests/test_verify_deploy.py -q

The node's SmartContractGet answer is simulated here; the private-network job (deploy-probe) runs
verify_deploy.py against a real node.
"""
import hashlib
import pathlib
import subprocess
import sys

CREDITS = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(CREDITS / "tools"))

import deploy_tx  # noqa: E402
import verify_deploy  # noqa: E402

USDC = "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359"
CONSTS = {"USDC_TOKEN": USDC, "PROBE_PAD": "1500"}
DEPLOYER = bytes(range(1, 33))
INNER_ID = 42


def head():
    return subprocess.run(["git", "-C", str(CREDITS), "rev-parse", "HEAD"], capture_output=True, text=True,
                          check=True).stdout.strip()


def test_verify_deploy(tmp_path):
    commit = head()
    pointer, classes = verify_deploy.expected("CsUsdcProbe", CONSTS, commit, tmp_path / "build")
    assert f"CreditsCommunity/bridge@{commit} " in pointer
    address = deploy_tx.contract_address(DEPLOYER, INNER_ID, classes)

    def check(source=pointer, objects=classes, addr=address):
        return verify_deploy.check(classes, pointer, address=addr, deployer=DEPLOYER, inner_id=INNER_ID,
                                   source_code=source, objects=objects)

    assert check() == []
    # classes deployed in another order than sorted by class name: same classes, another address
    rev = list(reversed(classes))
    rev_addr = hashlib.blake2s(DEPLOYER + INNER_ID.to_bytes(6, "little") + b"".join(b for _, b in rev)).digest()
    problems = check(objects=rev, addr=rev_addr)
    assert problems == ["address is not blake2s(deployer || innerID || byte code sorted by class name)"], problems

    bad = [(n, b if i else b[:-1] + bytes([b[-1] ^ 1])) for i, (n, b) in enumerate(classes)]
    problems = check(objects=bad)
    assert any(classes[0][0] in p for p in problems), problems
    problems = check(objects=classes[1:])
    assert any("missing" in p and classes[0][0] in p for p in problems), problems
    problems = check(objects=classes + [("CsUsdcProbe$Extra", b"\xca\xfe")])
    assert any("CsUsdcProbe$Extra" in p for p in problems), problems
    problems = check(source=pointer + " ")
    assert any("sourceCode" in p for p in problems), problems
    problems = check(addr=bytes(32))
    assert any("address" in p for p in problems), problems


def test_verify_deploy_uses_gen_at_the_commit(tmp_path):
    """The rebuild reads gen/<NAME>.java at the commit, not the working tree."""
    commit = head()
    a, ca = verify_deploy.expected("CsUsdcProbe", CONSTS, commit, tmp_path / "a")
    show = subprocess.run(["git", "-C", str(CREDITS), "show", f"{commit}:contracts/credits/gen/CsUsdcProbe.java"],
                          capture_output=True, check=True).stdout
    assert verify_deploy.gen_at(commit, "CsUsdcProbe") == show.decode("utf-8")
    applied = (tmp_path / "a" / "CsUsdcProbe" / "CsUsdcProbe.java").read_bytes()
    assert f"sha256={hashlib.sha256(applied).hexdigest()};" in a


def test_final_holder_cap():
    """Task 19: a non-test Token deploy may not change HOLDER_CAP from its final value (22,000), given as exactly its
    decimal digits with an optional L (Java and Python read other forms differently: 022000 is octal in Java, no
    underscores are accepted); a test build may."""
    import pytest
    build = verify_deploy.build
    build.check_final("CsUsdcToken", {}, True)
    build.check_final("CsUsdcToken", {"HOLDER_CAP": "22000"}, True)
    build.check_final("CsUsdcToken", {"HOLDER_CAP": "22000L"}, True)
    build.check_final("CsUsdcToken", {"HOLDER_CAP": "22000l"}, True)
    build.check_final("CsUsdcToken", {"HOLDER_CAP": "3"}, False)
    build.check_final("CsUsdcBonds", {"HOLDER_CAP": "3"}, True)
    for bad in ("20000", "3", "22001L", "022000", "0x55F0", "0X55F0L", "22_000", "22_000L", " 22000", "22000 ", "+22000",
                "0b101010111110000", "022000L", "22000LL", "", "2.2e4"):
        with pytest.raises(build.Fail):
            build.check_final("CsUsdcToken", {"HOLDER_CAP": bad}, True)
        with pytest.raises(build.Fail):
            verify_deploy.expected("CsUsdcToken", {"HOLDER_CAP": bad}, "0" * 40, "/nonexistent")


def test_deploy_build_checks_final_cap(tmp_path):
    """build.build(deploy=True) itself refuses a changed final constant, before anything else of the build."""
    import pytest
    build = verify_deploy.build
    with pytest.raises(build.Fail, match="HOLDER_CAP"):
        build.build("CsUsdcToken", {"HOLDER_CAP": "022000", "REGISTRY_KEY": "k", "SET0_HASH": "h", "USDC_TOKEN": USDC},
                    tmp_path, deploy=True, commit="0" * 40)


def test_final_cap_matches_manifest_and_contract():
    """build.FINAL_CONSTS' HOLDER_CAP is the manifest default and the constant gen/CsUsdcToken.java compiles into
    MAX_HOLDERS (Task 19 review)."""
    import json
    import re
    build = verify_deploy.build
    want = build.FINAL_CONSTS["CsUsdcToken"]["HOLDER_CAP"]
    manifest = json.loads((CREDITS / "manifest.json").read_text())
    assert manifest["consts"]["HOLDER_CAP"]["default"] == want + "L"
    gen = (CREDITS / "gen" / "CsUsdcToken.java").read_text()
    assert re.search(rf"static final long HOLDER_CAP = {want}L;", gen)
    assert "static final int MAX_HOLDERS = (int) HOLDER_CAP;" in gen
    assert (CREDITS / "src" / "token" / "Outer.java").read_text().count(f"HOLDER_CAP = {want}L;") == 1


def test_final_withdrawal_bucket_matches_manifest_and_contract():
    """Task 22: a non-test Custody deploy keeps WITHDRAWAL_BUCKET at 256 (the vault's proof depth follows it); the bucket
    variants of the tests (4) build only as non-deploy builds."""
    import json
    import re
    build = verify_deploy.build
    want = build.FINAL_CONSTS["CsUsdcCustody"]["WITHDRAWAL_BUCKET"]
    manifest = json.loads((CREDITS / "manifest.json").read_text())
    assert manifest["consts"]["WITHDRAWAL_BUCKET"]["default"] == want + "L"
    assert re.search(rf"static final long WITHDRAWAL_BUCKET = {want}L;", (CREDITS / "gen" / "CsUsdcCustody.java").read_text())
    build.check_final("CsUsdcCustody", {"WITHDRAWAL_BUCKET": "256"}, True)
    build.check_final("CsUsdcCustody", {"WITHDRAWAL_BUCKET": "256L"}, True)
    build.check_final("CsUsdcCustody", {"WITHDRAWAL_BUCKET": "4"}, False)
    import pytest
    with pytest.raises(build.Fail, match="WITHDRAWAL_BUCKET"):
        build.check_final("CsUsdcCustody", {"WITHDRAWAL_BUCKET": "4"}, True)
