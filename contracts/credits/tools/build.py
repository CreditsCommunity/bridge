#!/usr/bin/env python3
"""Build one contract into the bytes of its deploy, and measure the deploy (plan Task 2, Decisions 3, 4, 19).

    python3 contracts/credits/tools/build.py NAME [--const K=V ...] [--network polygon] [--out DIR]
                                             [--report] [--gate BYTES] [--deploy --commit SHA]

It writes, under DIR (default contracts/credits/build):
- DIR/NAME/NAME.java      gen/NAME.java with the constants applied (and, for the probe, PROBE_PAD
                          expanded): the file that is compiled and whose sha256 the pointer names;
- DIR/NAME/classes/*.class  javac --release 11 -g:none of that file against tests/stubs-classes;
- DIR/NAME/pointer.txt    the one-line pointer source the deploy carries (no final newline);
- DIR/NAME/report.json    {"bytecode", "classes", "deploy_api", "deploy_stream", "deploy",
                          "sha256_java", "sha256_classes"}.

Constants. Every constant NAME declares (manifest.json) takes its default, then the --network value
(polygon: EVM_CHAIN_ID 137 and the Polygon PoS USDC), then --const K=V. A --const for a constant the
contract does not declare fails. Values are written as the pointer shows them: a long without L, a
String without quotes; variants.py checks the shapes of USDC_TOKEN, REGISTRY_KEY and SET0_HASH.

JDK. Only the Temurin of tools/jdk.lock, downloaded into ~/.cache/credits-jdk (or $CREDITS_JDK_CACHE)
and checked against its sha256; never a system javac. tests/stubs is compiled once into
tests/stubs-classes (again when the stubs or the JDK change).

Deploy size. tools/deploy_tx.py builds the real deploy transaction (pointer source, classes sorted by
name) and gives its two sizes; "deploy" is the stream size, the node's to_byte_stream(), which is what
the node limits (102,400 B). It needs the Thrift IDL of a CreditsCommunity/node checkout
($CREDITS_NODE, or node/ at the repository root).

--report prints the sizes against the 90,000 B byte-code target and the 100,352 B gate (Decision 19).
--gate BYTES exits 1 when "deploy" is above BYTES (the outputs are still written).
--deploy builds for a real deploy: it needs --commit (40 hex) naming a commit whose
gen/NAME.java is the one built, and it refuses a test-only contract (manifest "test": true) and an
empty placeholder (Decision 3). Without --deploy, --commit only names the commit in the pointer
(default: git HEAD, else 40 zeros).

sha256_classes is the sha256 over the classes sorted by name of: name (UTF-8), a zero byte, the
length (8 bytes big-endian) and the class bytes.
"""
import argparse
import hashlib
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tools"))
sys.path.insert(0, str(ROOT / "tests"))

import assemble  # noqa: E402
import deploy_tx  # noqa: E402
import variants  # noqa: E402

# Lever L6 (owner decision 2026-12-13): string concatenation compiled inline (StringBuilder chains) instead of
# invokedynamic call sites, for the contracts whose manifest entry has "l6": true; recorded as --l6 in the
# pointer's build command. Same JDK, so reproducible on both CI images.
L6_FLAG = "-XDstringConcat=inline"
BYTECODE_TARGET = 90_000      # design target per contract (-g:none), Decision 19 (owner, 2026-12-11)
DEPLOY_GATE = 100_352         # CI gate (98 KiB) on deploy_stream, the node's to_byte_stream() (limit 102,400)
NETWORKS = {
    "polygon": {"EVM_CHAIN_ID": "137", "USDC_TOKEN": "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359"},
}
PAD_MARKER = "    //@PROBE_PAD\n"
PAD_CHUNK = 1000              # characters per string constant of the probe's Pad class
PAD_MAX = 2_000_000
DEPLOYER = bytes(32)          # the size does not depend on the deployer or the inner id
INNER_ID = 1


class Fail(Exception):
    pass


# ---- JDK ------------------------------------------------------------------------------------------
def jdk_lock():
    lock = {}
    for line in (ROOT / "tools" / "jdk.lock").read_text().splitlines():
        line = line.strip()
        if line and not line.startswith("#"):
            k, _, v = line.partition("=")
            lock[k.strip()] = v.strip()
    for k in ("TEMURIN_11_VERSION", "TEMURIN_11_URL", "TEMURIN_11_SHA256"):
        if not lock.get(k):
            raise Fail(f"tools/jdk.lock: {k} missing")
    return lock


def sha256_file(p):
    h = hashlib.sha256()
    with open(p, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def jdk_home():
    """The pinned Temurin's home, downloaded and checked on first use."""
    lock = jdk_lock()
    sha = lock["TEMURIN_11_SHA256"]
    cache = pathlib.Path(os.environ.get("CREDITS_JDK_CACHE") or pathlib.Path.home() / ".cache" / "credits-jdk")
    home = cache / f"temurin-{lock['TEMURIN_11_VERSION'].replace('+', '_')}-{sha[:12]}"
    javac = list(home.glob("*/bin/javac"))
    if len(javac) == 1:
        return javac[0].parent.parent
    cache.mkdir(parents=True, exist_ok=True)
    archive = cache / lock["TEMURIN_11_URL"].rsplit("/", 1)[-1].replace("%2B", "+")
    if not archive.is_file() or sha256_file(archive) != sha:
        print(f"build.py: downloading {lock['TEMURIN_11_URL']}", file=sys.stderr)
        part = archive.with_suffix(archive.suffix + f".part{os.getpid()}")
        with urllib.request.urlopen(lock["TEMURIN_11_URL"], timeout=300) as r, open(part, "wb") as f:
            shutil.copyfileobj(r, f)
        got = sha256_file(part)
        if got != sha:
            part.unlink()
            raise Fail(f"JDK archive sha256 {got}, tools/jdk.lock pins {sha}")
        os.replace(part, archive)
    tmp = pathlib.Path(tempfile.mkdtemp(dir=cache, prefix=".extract-"))
    try:
        # the archive is pinned by its sha256; tar itself, since the tarfile "data" filter of some
        # Python 3.10 builds refuses the JDK's relative legal/ symlinks (CI run 48776370946)
        r = subprocess.run(["tar", "-xzf", str(archive), "-C", str(tmp)], capture_output=True, text=True)
        if r.returncode != 0:
            raise Fail(f"{archive}: tar failed: {r.stderr.strip()}")
        if len(list(tmp.glob("*/bin/javac"))) != 1:
            raise Fail(f"{archive}: no single */bin/javac inside")
        try:
            os.rename(tmp, home)
        except OSError:
            if not list(home.glob("*/bin/javac")):      # another build extracted it meanwhile
                raise
    finally:
        shutil.rmtree(tmp, ignore_errors=True)
    return list(home.glob("*/bin/javac"))[0].parent.parent


def jdk_label():
    lock = jdk_lock()
    return f"Temurin {lock['TEMURIN_11_VERSION']} sha256={lock['TEMURIN_11_SHA256']}"


def javac(jdk, *args):
    r = subprocess.run([str(jdk / "bin" / "javac"), "--release", "11", "-g:none", "-encoding", "UTF-8",
                        "-proc:none", "-implicit:none", *args], capture_output=True, text=True)
    if r.returncode != 0:
        raise Fail("javac failed:\n" + (r.stdout + r.stderr).strip())


def stubs_classes(jdk):
    """tests/stubs compiled into tests/stubs-classes, again only when the stubs or the JDK change."""
    stubs = ROOT / "tests" / "stubs"
    out = ROOT / "tests" / "stubs-classes"
    files = sorted(stubs.rglob("*.java"))
    h = hashlib.sha256(jdk_label().encode())
    for f in files:
        h.update(str(f.relative_to(stubs)).encode() + b"\0" + f.read_bytes())
    stamp = h.hexdigest()
    if (out / ".stamp").is_file() and (out / ".stamp").read_text() == stamp:
        return out
    tmp = pathlib.Path(tempfile.mkdtemp(dir=ROOT / "tests", prefix=".stubs-"))
    try:
        javac(jdk, "-d", str(tmp), *map(str, files))
        (tmp / ".stamp").write_text(stamp)
        shutil.rmtree(out, ignore_errors=True)
        os.rename(tmp, out)
    finally:
        shutil.rmtree(tmp, ignore_errors=True)
    return out


# ---- constants ------------------------------------------------------------------------------------
def resolve_consts(name, c, table, network=None, given=None):
    """{NAME: value text} for every declared constant, in the manifest's order."""
    given = dict(given or {})
    undeclared = sorted(set(given) - set(c["consts"]))
    if undeclared:
        raise Fail(f"{name} does not declare {', '.join(undeclared)} (manifest.json)")
    if network is not None and network not in NETWORKS:
        raise Fail(f"unknown network {network!r} (known: {', '.join(NETWORKS)})")
    out = {}
    for k in c["consts"]:
        v = table[k]["default"]
        if network and k in NETWORKS[network]:
            v = NETWORKS[network][k]
        if k in given:
            v = given[k]
        out[k] = deploy_tx.const_text(v)
    return out


def pad_class(n):
    """The probe's nested class Pad: n characters of distinct string constants, PAD_CHUNK per constant."""
    lines = ["    /** PROBE_PAD characters of distinct string constants (tools/build.py; test probe only). */",
             "    static final class Pad {"]
    i = 0
    while n > 0:
        size = min(PAD_CHUNK, n)
        text = "".join(hashlib.sha256(f"pad:{i}:{j}".encode()).hexdigest() for j in range(size // 64 + 1))[:size]
        lines.append(f'        static final String P{i} = "{text}";')
        n -= size
        i += 1
    lines.append("    }")
    return "\n".join(lines) + "\n"


def apply_consts(name, gen_text, consts, table):
    """gen/NAME.java with the constants applied, as compiled (the probe's Pad written out)."""
    literals = {k: v if table[k]["type"] == "long" else f'"{v}"' for k, v in consts.items()}
    try:
        text = variants.with_constants(gen_text, literals)
    except ValueError as e:
        raise Fail(f"{name}: {e}")
    if "PROBE_PAD" in consts:
        n = int(consts["PROBE_PAD"])
        if not 0 <= n <= PAD_MAX:
            raise Fail(f"{name}: PROBE_PAD {n} outside 0..{PAD_MAX}")
        if text.count(PAD_MARKER) != 1:
            raise Fail(f"{name}: declares PROBE_PAD but has no single line '{PAD_MARKER.rstrip()}'")
        text = text.replace(PAD_MARKER, pad_class(n))
    elif "//@PROBE_PAD" in text:
        raise Fail(f"{name}: has the //@PROBE_PAD marker but does not declare PROBE_PAD")
    return text


def token_standard(text, name):
    """The executor's TokenStandardId of the top-level class: 4 Extension, 3 Basic, 0 none."""
    m = re.search(r"^public\s+(?:final\s+)?class\s+" + name + r"\b([^{]*)\{", text, re.MULTILINE)
    implements = m.group(1) if m else ""
    if re.search(r"\bExtensionTokenStandard\b", implements):
        return 4
    if re.search(r"\bBasicTokenStandard\b", implements):
        return 3
    return 0


# ---- git ------------------------------------------------------------------------------------------
def git(*args):
    return subprocess.run(["git", "-C", str(ROOT), *args], capture_output=True)


def head_commit():
    r = git("rev-parse", "HEAD")
    return r.stdout.decode().strip() if r.returncode == 0 else "0" * 40


def check_commit(name, commit, gen_text=None):
    """--deploy: commit exists and its gen/NAME.java is the file built (gen_text, else the working file)."""
    prefix = git("rev-parse", "--show-prefix")
    if prefix.returncode != 0:
        raise Fail(f"--deploy needs a git checkout to check --commit {commit}")
    path = prefix.stdout.decode().strip() + f"gen/{name}.java"
    r = git("cat-file", "-e", f"{commit}^{{commit}}")
    if r.returncode != 0:
        raise Fail(f"--commit {commit}: no such commit in this repository")
    r = git("show", f"{commit}:{path}")
    if r.returncode != 0:
        raise Fail(f"--commit {commit} has no {path}")
    built = gen_text.encode("utf-8") if gen_text is not None else (ROOT / "gen" / f"{name}.java").read_bytes()
    if r.stdout != built:
        raise Fail(f"gen/{name}.java differs from {path} at {commit}: the pointer would name other text")


# ---- build ----------------------------------------------------------------------------------------
def sha256_classes(classes):
    h = hashlib.sha256()
    for n, b in sorted(classes):
        h.update(n.encode() + b"\0" + len(b).to_bytes(8, "big") + b)
    return h.hexdigest()


# Constants a non-test (deploy) build may not change (Task 19): Token's holder cap is the one
# StateBudgetTest.testTokenWorstCase computed (the largest multiple of 500 keeping the worst-case state within 1.2 MB).
FINAL_CONSTS = {"CsUsdcToken": {"HOLDER_CAP": "22000"}, "CsUsdcCustody": {"WITHDRAWAL_BUCKET": "256"}}


def check_final(name, consts, deploy):
    """Fail when a deploy gives a final constant any text but exactly its canonical decimal digits with an optional
    L or l (no sign, no spaces, no leading zero: Java reads 020000 as octal, 0x4E20 as hex; no underscores either,
    though Java accepts them). consts: {NAME: text}; a missing one takes the manifest default."""
    for k, want in FINAL_CONSTS.get(name, {}).items():
        v = (consts or {}).get(k)
        if deploy and v is not None and v not in (want, want + "L", want + "l"):
            raise Fail(f"{name}: {k} is {v!r}, the final value is {want} (plain decimal digits, optional L)")


def build(name, consts=None, out=None, network=None, deploy=False, commit=None, gen_text=None, l6=None):
    """Build NAME into out/NAME (see the module doc); returns the report dict. Raises Fail.

    gen_text replaces gen/NAME.java (tools/verify_deploy.py: the file at a commit); it is not compared
    with what src/ produces now. l6 (the --l6 option) must match the manifest's "l6" when given."""
    table, contracts = assemble.load_manifest()
    if name not in contracts:
        raise Fail(f"{name}: no such contract in manifest.json")
    c = contracts[name]
    use_l6 = bool(c.get("l6"))
    if l6 is not None and bool(l6) != use_l6:
        raise Fail(f"{name}: --l6 given, but manifest.json has no \"l6\": true for it (lever L6 is the manifest's)")
    if deploy and c.get("test"):
        raise Fail(f"{name} is a test-only contract (manifest.json \"test\": true): no deploy build")
    if commit is not None and not re.fullmatch(r"[0-9a-f]{40}", commit):
        raise Fail(f"--commit {commit!r}: expected 40 lowercase hex")
    if deploy and commit is None:
        raise Fail("--deploy needs --commit SHA")
    values = resolve_consts(name, c, table, network, consts)
    check_final(name, consts, deploy)
    check_final(name, values, deploy)
    if gen_text is None:
        gen = ROOT / "gen" / f"{name}.java"
        if not gen.is_file():
            raise Fail(f"gen/{name}.java missing (run tools/assemble.py)")
        try:
            fresh = assemble.generate(name)[f"{name}.java"]
        except assemble.Fail as e:
            raise Fail(str(e))
        gen_text = gen.read_bytes().decode("utf-8")
        if fresh != gen_text:
            raise Fail(f"gen/{name}.java differs from what manifest.json and src/ produce (run tools/assemble.py)")
    if deploy:
        empty = [k for k, v in values.items() if v == ""]
        if empty:
            raise Fail(f"{name}: empty placeholder {' '.join(empty)}: give a value with --const (Decision 3)")
        check_commit(name, commit, gen_text)
    text = apply_consts(name, gen_text, values, table)

    out = pathlib.Path(out or ROOT / "build") / name
    classes_dir = out / "classes"
    shutil.rmtree(classes_dir, ignore_errors=True)
    classes_dir.mkdir(parents=True)
    java = out / f"{name}.java"
    with open(java, "w", encoding="utf-8", newline="\n") as f:
        f.write(text)
    jdk = jdk_home()
    javac(jdk, *([L6_FLAG] if use_l6 else []), "-cp", str(stubs_classes(jdk)), "-d", str(classes_dir), str(java))
    classes = sorted((p.stem, p.read_bytes()) for p in classes_dir.glob("*.class"))
    if list(classes_dir.rglob("*.class")) != list(classes_dir.glob("*.class")):
        raise Fail(f"{name}: classes in packages; a contract is in the default package")

    sha_java = hashlib.sha256(java.read_bytes()).hexdigest()
    commit = commit or head_commit()
    pointer = deploy_tx.pointer_source(name, commit, f"contracts/credits/gen/{name}.java", sha_java, values,
                                       jdk_label(), deploy_tx.build_command(name, values, commit if deploy else None,
                                                                            deploy, use_l6))
    (out / "pointer.txt").write_bytes(pointer.encode("utf-8"))
    tx = deploy_tx.deploy_transaction(name, classes, pointer, token_standard(text, name), DEPLOYER, INNER_ID)
    s = deploy_tx.sizes(tx)
    report = {"bytecode": sum(len(b) for _, b in classes), "classes": len(classes), "deploy_api": s["api"],
              "deploy_stream": s["stream"], "deploy": s["stream"], "sha256_java": sha_java,
              "sha256_classes": sha256_classes(classes)}
    (out / "report.json").write_text(json.dumps(report, indent=2) + "\n")
    return report


def report_line(name, r):
    flags = []
    if r["bytecode"] > BYTECODE_TARGET:
        flags.append(f"BYTE CODE ABOVE {BYTECODE_TARGET} (Decision 19)")
    if r["deploy"] > DEPLOY_GATE:
        flags.append(f"DEPLOY ABOVE {DEPLOY_GATE}")
    return (f"{name}: byte code {r['bytecode']} B in {r['classes']} classes (target {BYTECODE_TARGET}); deploy "
            f"{r['deploy']} B (api {r['deploy_api']}, stream {r['deploy_stream']}; gate {DEPLOY_GATE})"
            + ("; " + "; ".join(flags) if flags else ""))


def main(argv):
    ap = argparse.ArgumentParser(description="Build a Credits contract into its deploy bytes and measure the deploy")
    ap.add_argument("name")
    ap.add_argument("--const", action="append", default=[], metavar="K=V", help="a constant's value (repeatable)")
    ap.add_argument("--network", choices=sorted(NETWORKS), help="EVM_CHAIN_ID and USDC_TOKEN of a network")
    ap.add_argument("--out", help="output directory (default contracts/credits/build)")
    ap.add_argument("--report", action="store_true", help="print the sizes against the target and the gate")
    ap.add_argument("--gate", type=int, metavar="BYTES", help="exit 1 when the deploy is above BYTES")
    ap.add_argument("--deploy", action="store_true", help="build for a real deploy (needs --commit)")
    ap.add_argument("--commit", help="the commit the pointer names (40 hex)")
    ap.add_argument("--l6", action="store_true", default=None,
                    help="lever L6 (javac -XDstringConcat=inline); must match the manifest's \"l6\" when given")
    a = ap.parse_args(argv)
    consts = {}
    for kv in a.const:
        k, sep, v = kv.partition("=")
        if not sep or not k:
            ap.error(f"--const {kv!r}: expected K=V")
        if k in consts:
            ap.error(f"--const {k} given twice")
        consts[k] = v
    try:
        r = build(a.name, consts, a.out, a.network, a.deploy, a.commit, l6=a.l6)
    except (Fail, ValueError, RuntimeError) as e:
        for line in str(e).split("\n"):
            print(f"build.py: {line}", file=sys.stderr)
        return 1
    if a.report:
        print(report_line(a.name, r))
    if a.gate is not None and r["deploy"] > a.gate:
        print(f"build.py: {a.name}: deploy transaction {r['deploy']} B is above the gate of {a.gate} B",
              file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
