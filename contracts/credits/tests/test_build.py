"""Tests of tools/build.py and tools/deploy_tx.py (plan Task 2, Decisions 3 and 4; rulings B2, S19).

    CREDITS_NODE=/path/to/CreditsCommunity/node python3 -m pytest contracts/credits/tests/test_build.py -q

CREDITS_NODE is a node checkout with third-party/thrift-interface-definitions (the deploy
transaction's IDL). The first build downloads the pinned JDK of tools/jdk.lock into
~/.cache/credits-jdk. Builds that change the tree run on a copy of it in a temporary directory.
"""
import hashlib
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys

import pytest

CREDITS = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(CREDITS / "tools"))

import deploy_tx  # noqa: E402

COMMIT = "0123456789abcdef0123456789abcdef01234567"
USDC = "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359"
REGISTRY_KEY = "A6YP6PjnYMg5Cw8xWhQM1f5iCjUzKW8q9JpAVy6Kh8am"
SET0_HASH = "0x" + "ab" * 32
JDK_SHA = "191baa2e052627614022171400a917d28f0987dc54da48aaf07b06f552bb9884"

# The pointer source of the global constraints, exactly: one line, nothing after the command.
POINTER = re.compile(
    r"// (?P<name>CsUsdc[A-Za-z]+) CreditsCommunity/bridge@(?P<commit>[0-9a-f]{40}) "
    r"contracts/credits/gen/(?P=name)\.java sha256=(?P<sha>[0-9a-f]{64}); "
    r"consts: (?P<consts>[A-Z][A-Z0-9_]*=[^ ;\n]*(?: [A-Z][A-Z0-9_]*=[^ ;\n]*)*); "
    r"jdk: Temurin 11\.0\.25\+9 sha256=(?P<jdk>[0-9a-f]{64}); "
    r"build: (?P<command>python3 contracts/credits/tools/build\.py [^\n]+)")


def run_build(root, *args):
    return subprocess.run([sys.executable, str(root / "tools" / "build.py"), *args], capture_output=True, text=True)


def report(out, name):
    return json.loads((out / name / "report.json").read_text())


def tree(tmp_path):
    """A copy of the contract tree (no build/, no stubs-classes) under tmp_path/contracts/credits."""
    root = tmp_path / "contracts" / "credits"
    root.mkdir(parents=True)
    shutil.copy(CREDITS / "manifest.json", root / "manifest.json")
    for d in ("src", "gen", "tools", "tests/stubs"):
        shutil.copytree(CREDITS / d, root / d, ignore=shutil.ignore_patterns("__pycache__"))
    shutil.copy(CREDITS / "tests" / "variants.py", root / "tests" / "variants.py")
    return root


def test_pointer_source_format(tmp_path):
    kinds = {
        "CsUsdcRegistry": {"USDC_TOKEN": USDC, "EVM_CHAIN_ID": "137"},
        "CsUsdcCustody": {"USDC_TOKEN": USDC, "REGISTRY_KEY": REGISTRY_KEY, "EVM_CHAIN_ID": "137"},
        "CsUsdcToken": {"SET0_HASH": SET0_HASH, "USDC_TOKEN": USDC, "REGISTRY_KEY": REGISTRY_KEY,
                        "EVM_CHAIN_ID": "137"},
    }
    order = {"CsUsdcRegistry": "EVM_CHAIN_ID USDC_TOKEN",
             "CsUsdcCustody": "EVM_CHAIN_ID REGISTRY_KEY USDC_TOKEN",
             "CsUsdcToken": "EVM_CHAIN_ID REGISTRY_KEY SET0_HASH USDC_TOKEN"}
    for name, consts in kinds.items():
        sha = hashlib.sha256(name.encode()).hexdigest()
        command = deploy_tx.build_command(name, consts, COMMIT)
        p = deploy_tx.pointer_source(name, COMMIT, f"contracts/credits/gen/{name}.java", sha, consts,
                                     f"Temurin 11.0.25+9 sha256={JDK_SHA}", command)
        m = POINTER.fullmatch(p)
        assert m, p
        assert "\n" not in p and len(p.encode()) <= 1024, (name, len(p.encode()))
        assert m["name"] == name and m["commit"] == COMMIT and m["sha"] == sha and m["jdk"] == JDK_SHA
        # only the declared constants, in the fixed order, whatever order the dict has (S19)
        assert [kv.split("=")[0] for kv in m["consts"].split()] == order[name].split(), p
        assert dict(kv.split("=", 1) for kv in m["consts"].split()) == consts
        assert m["command"] == command
    with pytest.raises(ValueError):
        deploy_tx.pointer_source("CsUsdcToken", COMMIT, "contracts/credits/gen/CsUsdcToken.java", "0" * 64,
                                 {"EVM_CHAIN_ID": "137", "NOT_DECLARED": "1"}, f"Temurin 11.0.25+9 sha256={JDK_SHA}", "x")

    # through build.py: the sha256 is that of <NAME>.java with the constants applied, not of gen/
    out = tmp_path / "out"
    r = run_build(CREDITS, "CsUsdcProbe", "--const", f"USDC_TOKEN={USDC}", "--commit", COMMIT, "--out", str(out))
    assert r.returncode == 0, r.stdout + r.stderr
    applied = (out / "CsUsdcProbe" / "CsUsdcProbe.java").read_bytes()
    pointer = (out / "CsUsdcProbe" / "pointer.txt").read_bytes().decode("utf-8")
    m = POINTER.fullmatch(pointer)
    assert m, pointer
    assert m["sha"] == hashlib.sha256(applied).hexdigest() == report(out, "CsUsdcProbe")["sha256_java"]
    assert m["sha"] != hashlib.sha256((CREDITS / "gen" / "CsUsdcProbe.java").read_bytes()).hexdigest()
    assert f"USDC_TOKEN={USDC}" in m["consts"].split()
    assert m["jdk"] == JDK_SHA


def test_same_bytes_twice(tmp_path):
    outs = [tmp_path / "a", tmp_path / "b"]
    for out in outs:
        r = run_build(CREDITS, "CsUsdcProbe", "--const", "PROBE_PAD=3000", "--out", str(out))
        assert r.returncode == 0, r.stdout + r.stderr
    a, b = (report(o, "CsUsdcProbe") for o in outs)
    assert a == b
    ca = sorted(p.name for p in (outs[0] / "CsUsdcProbe" / "classes").glob("*.class"))
    cb = sorted(p.name for p in (outs[1] / "CsUsdcProbe" / "classes").glob("*.class"))
    assert ca == cb and len(ca) == a["classes"]
    for n in ca:
        assert (outs[0] / "CsUsdcProbe" / "classes" / n).read_bytes() == \
               (outs[1] / "CsUsdcProbe" / "classes" / n).read_bytes(), n
    assert (outs[0] / "CsUsdcProbe" / "pointer.txt").read_bytes() == \
           (outs[1] / "CsUsdcProbe" / "pointer.txt").read_bytes()


def test_deploy_refuses_placeholders(tmp_path):
    # a test-only contract is never built for a deploy (manifest "test": true)
    r = run_build(CREDITS, "CsUsdcProbe", "--const", f"USDC_TOKEN={USDC}", "--deploy", "--commit", COMMIT,
                  "--out", str(tmp_path / "out"))
    assert r.returncode == 1
    assert "test" in r.stderr

    # the same contract as a deployable one, in a git repository of its own
    root = tree(tmp_path / "repo")
    m = json.loads((root / "manifest.json").read_text())
    m["contracts"]["CsUsdcProbe"]["test"] = False
    (root / "manifest.json").write_text(json.dumps(m, indent=2) + "\n")
    top = tmp_path / "repo"
    git = ["git", "-C", str(top), "-c", "user.name=t", "-c", "user.email=t@t"]
    subprocess.run(git + ["init", "-q"], check=True)
    subprocess.run(git + ["add", "-A"], check=True)
    subprocess.run(git + ["commit", "-q", "-m", "t"], check=True)
    head = subprocess.run(git + ["rev-parse", "HEAD"], capture_output=True, text=True, check=True).stdout.strip()

    out = str(tmp_path / "out")
    r = run_build(root, "CsUsdcProbe", "--deploy", "--commit", head, "--out", out)        # USDC_TOKEN ""
    assert r.returncode == 1 and "USDC_TOKEN" in r.stderr, r.stderr
    r = run_build(root, "CsUsdcProbe", "--const", "USDC_TOKEN=", "--deploy", "--commit", head, "--out", out)
    assert r.returncode == 1 and "USDC_TOKEN" in r.stderr, r.stderr
    r = run_build(root, "CsUsdcProbe", "--const", f"USDC_TOKEN={USDC}", "--deploy", "--out", out)   # no commit
    assert r.returncode != 0 and "--commit" in r.stderr, r.stderr
    r = run_build(root, "CsUsdcProbe", "--const", f"USDC_TOKEN={USDC}", "--deploy", "--commit", COMMIT, "--out", out)
    assert r.returncode == 1 and COMMIT in r.stderr, r.stderr                                    # unknown commit
    r = run_build(root, "CsUsdcProbe", "--const", "USDC_TOKEN=0x3C499C", "--deploy", "--commit", head, "--out", out)
    assert r.returncode == 1 and "USDC_TOKEN" in r.stderr, r.stderr                              # bad shape
    r = run_build(root, "CsUsdcProbe", "--const", "REGISTRY_KEY=x", "--out", out)
    assert r.returncode == 1 and "REGISTRY_KEY" in r.stderr, r.stderr                            # not declared

    # gen/ changed after the commit: the pointer would name other text
    g = root / "gen" / "CsUsdcProbe.java"
    g.write_text(g.read_text() + "\n")
    r = run_build(root, "CsUsdcProbe", "--const", f"USDC_TOKEN={USDC}", "--deploy", "--commit", head, "--out", out)
    assert r.returncode == 1 and "gen/CsUsdcProbe.java" in r.stderr, r.stderr
    subprocess.run(git + ["checkout", "-q", "--", "."], check=True)

    r = run_build(root, "CsUsdcProbe", "--const", f"USDC_TOKEN={USDC}", "--deploy", "--commit", head, "--out", out)
    assert r.returncode == 0, r.stdout + r.stderr
    m = POINTER.fullmatch((tmp_path / "out" / "CsUsdcProbe" / "pointer.txt").read_text())
    assert m and m["commit"] == head and "--deploy" in m["command"]


def test_gate_fails_above_76800(tmp_path):
    out = str(tmp_path / "out")
    r = run_build(CREDITS, "CsUsdcProbe", "--const", "PROBE_PAD=90000", "--gate", "76800", "--out", out)
    assert r.returncode == 1, r.stdout + r.stderr
    assert "76800" in r.stdout + r.stderr
    assert report(tmp_path / "out", "CsUsdcProbe")["deploy"] > 76800
    r = run_build(CREDITS, "CsUsdcProbe", "--const", "PROBE_PAD=1000", "--gate", "76800", "--report", "--out", out)
    assert r.returncode == 0, r.stdout + r.stderr
    assert report(tmp_path / "out", "CsUsdcProbe")["deploy"] <= 76800


def test_sizes_consistent(tmp_path):
    out = tmp_path / "out"
    for pad in ("0", "20000"):
        r = run_build(CREDITS, "CsUsdcProbe", "--const", f"PROBE_PAD={pad}", "--out", str(out))
        assert r.returncode == 0, r.stdout + r.stderr
        rep = report(out, "CsUsdcProbe")
        assert set(rep) == {"bytecode", "classes", "deploy_api", "deploy_stream", "deploy", "sha256_java",
                            "sha256_classes"}
        classes = sorted((out / "CsUsdcProbe" / "classes").glob("*.class"))
        assert rep["classes"] == len(classes)
        assert rep["bytecode"] == sum(p.stat().st_size for p in classes)
        assert rep["deploy_stream"] <= rep["deploy_api"] + 64
        assert rep["deploy_api"] > rep["bytecode"] and rep["deploy_stream"] > rep["bytecode"]
        assert rep["deploy"] == max(rep["deploy_api"], rep["deploy_stream"])
        if pad == "20000":
            assert rep["bytecode"] > 20000
    # the PROBE_PAD class grows the byte code by the pad plus about 3 % (one field per 1,000 characters)
    r = run_build(CREDITS, "CsUsdcProbe", "--const", "PROBE_PAD=0", "--out", str(out))
    small = report(out, "CsUsdcProbe")["bytecode"]
    r = run_build(CREDITS, "CsUsdcProbe", "--const", "PROBE_PAD=40000", "--out", str(out))
    assert r.returncode == 0, r.stdout + r.stderr
    grown = report(out, "CsUsdcProbe")["bytecode"] - small
    assert 40000 <= grown <= 42000, grown


def test_size_table(tmp_path):
    """tools/size_table.py (CI jobs size and reproducible): every contract of the manifest, built at
    its largest constants; test-only contracts are measured but not gated."""
    summary, hashes = tmp_path / "summary.md", tmp_path / "hashes.txt"
    r = subprocess.run([sys.executable, str(CREDITS / "tools" / "size_table.py"), "--out", str(tmp_path / "out"),
                        "--summary", str(summary), "--hashes", str(hashes)], capture_output=True, text=True)
    assert r.returncode == 0, r.stdout + r.stderr
    names = list(json.loads((CREDITS / "manifest.json").read_text())["contracts"])
    lines = hashes.read_text().splitlines()
    assert [line.split()[0] for line in lines] == names
    for line in lines:
        name, sha = line.split()
        assert sha == report(tmp_path / "out", name)["sha256_classes"]
    table = summary.read_text()
    assert "| CsUsdcProbe (test) |" in table and "76,800" in table and "70,000" in table
    pointer = (tmp_path / "out" / "CsUsdcProbe" / "pointer.txt").read_text()
    assert f"USDC_TOKEN={USDC}" in pointer
