#!/usr/bin/env python3
"""Check a deployed contract against the bytes rebuilt from the commit its pointer names (plan Task 3).

    python3 contracts/credits/tools/verify_deploy.py --api HOST:PORT --address B58 --deployer B58 \
        --inner-id N --commit SHA NAME [--const K=V ...]

It takes gen/NAME.java at --commit (git show), applies the constants with tools/build.py (the
pinned JDK) and rebuilds the classes and the pointer source, then asks the node for
SmartContractGet(address). Exit 0 when the three hold:
- every class equals the node's byteCodeObjects (by name; none missing, none extra);
- the stored sourceCode equals the pointer source;
- blake2s(deployer || innerID 6 B LE || concat(byte code)) equals the address, over the node's own
  order of the classes (and that order is the deploy order, sorted by class name).

The pointer of a test-only contract (manifest "test") is the one build.py writes without --deploy;
of any other contract, the --deploy one. Needs the Thrift IDL ($CREDITS_NODE) and git.
"""
import argparse
import hashlib
import json
import pathlib
import subprocess
import sys
import tempfile

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tools"))

import build  # noqa: E402
import deploy_tx  # noqa: E402


def gen_at(commit, name):
    """gen/NAME.java at commit."""
    prefix = build.git("rev-parse", "--show-prefix")
    if prefix.returncode != 0:
        raise build.Fail("verify_deploy.py needs a git checkout")
    path = prefix.stdout.decode().strip() + f"gen/{name}.java"
    r = build.git("show", f"{commit}:{path}")
    if r.returncode != 0:
        raise build.Fail(f"no {path} at {commit}: {r.stderr.decode().strip()}")
    return r.stdout.decode("utf-8")


# Constants a non-test deploy may not change (Task 19): Token's holder cap is the one StateBudgetTest.testTokenWorstCase
# computed (the largest multiple of 500 keeping the worst-case state at or below 1.2 MB).
FINAL_CONSTS = {"CsUsdcToken": {"HOLDER_CAP": 22000}}


def check_final(name, consts, deploy):
    """Fail when a non-test deploy gives a final constant another value (a missing one takes the manifest default)."""
    for k, want in FINAL_CONSTS.get(name, {}).items():
        if deploy and k in consts and int(consts[k].rstrip("lL").replace("_", "")) != want:
            raise build.Fail(f"{name}: {k} is {consts[k]}, the final value is {want}")


def expected(name, consts, commit, out):
    """(pointer source, [(class name, bytes)] sorted by name) rebuilt from gen/NAME.java at commit."""
    _, contracts = build.assemble.load_manifest()
    if name not in contracts:
        raise build.Fail(f"{name}: no such contract in manifest.json")
    deploy = not contracts[name].get("test")
    check_final(name, consts, deploy)
    build.build(name, consts, out, deploy=deploy, commit=commit, gen_text=gen_at(commit, name))
    d = pathlib.Path(out) / name
    classes = sorted((p.stem, p.read_bytes()) for p in (d / "classes").glob("*.class"))
    return (d / "pointer.txt").read_bytes().decode("utf-8"), classes


def check(classes, pointer, *, address, deployer, inner_id, source_code, objects):
    """The problems found (empty: the deploy is these bytes and this pointer)."""
    problems = []
    want = dict(classes)
    got = {}
    for n, b in objects:
        if n in got:
            problems.append(f"class {n} twice on the node")
        got[n] = b
    for n in sorted(want):
        if n not in got:
            problems.append(f"class {n} missing on the node")
        elif got[n] != want[n]:
            problems.append(f"class {n} differs (node {len(got[n])} B, rebuilt {len(want[n])} B, sha256 "
                            f"{hashlib.sha256(got[n]).hexdigest()[:16]} vs {hashlib.sha256(want[n]).hexdigest()[:16]})")
    for n in sorted(set(got) - set(want)):
        problems.append(f"class {n} on the node is not in the rebuild")
    if source_code != pointer:
        problems.append(f"sourceCode differs from the pointer source ({source_code[:120]!r} vs {pointer[:120]!r})")
    node_order = hashlib.blake2s(deployer + inner_id.to_bytes(6, "little") + b"".join(b for _, b in objects)).digest()
    if node_order != address:
        problems.append("address is not blake2s(deployer || innerID || byte code) of the node's classes")
    if deploy_tx.contract_address(deployer, inner_id, classes) != address:
        problems.append("address is not blake2s(deployer || innerID || byte code sorted by class name)")
    return problems


def fetch(api_hostport, address):
    """(sourceCode, [(name, byteCode)] in the node's order) of SmartContractGet(address)."""
    from thriftpy2.protocol import TBinaryProtocolFactory
    from thriftpy2.rpc import make_client
    from thriftpy2.transport import TBufferedTransportFactory
    api, _ = deploy_tx.thrift()
    host, _, port = api_hostport.rpartition(":")
    c = make_client(api.API, host=host or "127.0.0.1", port=int(port), proto_factory=TBinaryProtocolFactory(),
                    trans_factory=TBufferedTransportFactory(), timeout=120000)
    try:
        r = c.SmartContractGet(address)
    finally:
        c.close()
    if r.status.code != 0 or r.smartContract is None:
        raise build.Fail(f"SmartContractGet: status {r.status.code} {r.status.message!r}")
    d = r.smartContract.smartContractDeploy
    return d.sourceCode, [(o.name, bytes(o.byteCode)) for o in d.byteCodeObjects]


def main(argv):
    import base58
    ap = argparse.ArgumentParser(description="Check a deployed Credits contract against its rebuild")
    ap.add_argument("name")
    ap.add_argument("--api", required=True, metavar="HOST:PORT")
    ap.add_argument("--address", required=True)
    ap.add_argument("--deployer", required=True)
    ap.add_argument("--inner-id", required=True, type=int)
    ap.add_argument("--commit", required=True)
    ap.add_argument("--const", action="append", default=[], metavar="K=V")
    ap.add_argument("--json", help="write the result here")
    a = ap.parse_args(argv)
    consts = dict(kv.split("=", 1) for kv in a.const)
    address, deployer = base58.b58decode(a.address), base58.b58decode(a.deployer)
    try:
        with tempfile.TemporaryDirectory() as tmp:
            pointer, classes = expected(a.name, consts, a.commit, tmp)
        source, objects = fetch(a.api, address)
        problems = check(classes, pointer, address=address, deployer=deployer, inner_id=a.inner_id,
                         source_code=source, objects=objects)
    except (build.Fail, ValueError, RuntimeError, OSError) as e:
        problems = [f"{type(e).__name__}: {e}"]
    for p in problems:
        print(f"verify_deploy.py: {a.name} {a.address}: {p}", file=sys.stderr)
    if not problems:
        print(f"verify_deploy.py: {a.name} {a.address}: {len(classes)} classes, the pointer source and the "
              f"address match the rebuild of gen/{a.name}.java at {a.commit}")
    if a.json:
        pathlib.Path(a.json).write_text(json.dumps({"name": a.name, "address": a.address, "ok": not problems,
                                                    "problems": problems}, indent=1) + "\n")
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
