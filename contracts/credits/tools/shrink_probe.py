#!/usr/bin/env python3
"""Shrinker probe per contract: how much ProGuard would save. Information only (Q5, plan Task 4).

    python3 contracts/credits/tools/shrink_probe.py --out DIR [--summary FILE] [--contracts NAME ...]

For every non-test contract of manifest.json (or the NAMEs given, test ones too) and once for the
frozen legacy/CsUsdcBridge.java as a baseline, it builds the byte code (tools/build.py for the
contracts, the same javac for the legacy file), runs ProGuard 7.7.0 in two variants and measures the
class bytes:
  (a) shrink and optimize;  (b) (a) and renaming of the members that are not serialized.
The shrunk byte code is NOT run on any executor and is never deployed: the deploy build has no shrinker.

Serialized-form check: for the contract class and every Serializable class, the class must survive
and keep its serialVersionUID and its instance fields (names and types), compared with javap.

The ProGuard jars and the jars it needs at run time (gson, log4j-api, log4j-core, org.json: the
runtime dependencies of proguard-base-7.7.0.pom) are downloaded into DIR/lib, each verified against the
SHA-1 that Maven Central publishes next to it. Needs the pinned JDK of tools/jdk.lock (build.py) and
CREDITS_NODE for build.py. Exit 1 on a failure or a serialized-form difference.
"""
import argparse
import concurrent.futures
import hashlib
import json
import pathlib
import re
import subprocess
import sys
import urllib.request
import zipfile

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tools"))

import build  # noqa: E402

MAVEN = "https://repo1.maven.org/maven2"
JARS = [
    "com/guardsquare/proguard-base/7.7.0/proguard-base-7.7.0.jar",
    "com/guardsquare/proguard-core/9.1.10/proguard-core-9.1.10.jar",
    "org/jetbrains/kotlin/kotlin-stdlib/2.1.0/kotlin-stdlib-2.1.0.jar",
    "com/google/code/gson/gson/2.11.0/gson-2.11.0.jar",
    "org/apache/logging/log4j/log4j-api/2.24.2/log4j-api-2.24.2.jar",
    "org/apache/logging/log4j/log4j-core/2.24.2/log4j-core-2.24.2.jar",
    "org/json/json/20231013/json-20231013.jar",
]
SHRINKER = ROOT / "tools" / "shrinker"
LEGACY = "CsUsdcBridge"
Fail = build.Fail


def check_sha1(path, published):
    want = published.split()[0].strip().lower()[:40] if published.strip() else ""
    got = hashlib.sha1(pathlib.Path(path).read_bytes()).hexdigest()
    if want != got:
        raise Fail(f"SHA-1 MISMATCH {pathlib.Path(path).name}: published {want}, got {got}")


def fetch_jars(lib):
    lib.mkdir(parents=True, exist_ok=True)
    for rel in JARS:
        dest = lib / rel.rsplit("/", 1)[-1]
        sha = urllib.request.urlopen(f"{MAVEN}/{rel}.sha1", timeout=60).read().decode()
        if not dest.is_file() or hashlib.sha1(dest.read_bytes()).hexdigest() != sha.split()[0][:40]:
            with urllib.request.urlopen(f"{MAVEN}/{rel}", timeout=300) as r:
                dest.write_bytes(r.read())
        check_sha1(dest, sha)
        print(f"ok {dest.name} sha1={sha.split()[0][:40]}", file=sys.stderr)


def tool(jdk, name, *args, **kw):
    r = subprocess.run([str(jdk / "bin" / name), *map(str, args)], capture_output=True, text=True, **kw)
    if r.returncode != 0:
        raise Fail(f"{name} failed:\n{(r.stdout + r.stderr).strip()[-3000:]}")
    return r.stdout


def make_jar(jdk, classes_dir, jar):
    tool(jdk, "jar", "cf", jar, "-C", classes_dir, ".")


def class_sizes(jar):
    with zipfile.ZipFile(jar) as z:
        return {i.filename[:-6]: i.file_size for i in z.infolist() if i.filename.endswith(".class")}


def run_proguard(jdk, lib, variant, injar, outjar, stubs_jar, mapping):
    cp = ":".join(str(p) for p in sorted(lib.glob("*.jar")))
    tool(jdk, "java", "-cp", cp, "proguard.ProGuard",
         "-include", SHRINKER / "common.pro", "-include", SHRINKER / f"{variant}.pro",
         "-injars", injar, "-outjars", outjar, "-libraryjars", stubs_jar,
         "-libraryjars", f"{jdk}/jmods/java.base.jmod(!**.jar;!module-info.class)",
         "-printmapping", mapping)


# ---- serialized form --------------------------------------------------------------------------------
def is_serial(javap_out):
    head = javap_out.split("{")[0]
    return "java.io.Serializable" in head or "com.credits.scapi.v3.SmartContract" in head


MODIFIERS = re.compile(r"\b(public|protected|private|final|volatile)\b\s*")


def erase(field):
    """A field line without access modifiers, `final` and generic arguments: what the serialized form
    depends on is the name and the erased type (ProGuard may widen access and drops Signature)."""
    field = MODIFIERS.sub("", field)
    while re.search(r"<[^<>]*>", field):
        field = re.sub(r"<[^<>]*>", "", field)
    return re.sub(r"\s+", " ", field).strip()


def form(javap_out):
    """serialVersionUID (with its value) and the instance fields (names, erased types), sorted; static
    fields other than serialVersionUID and transient fields left out."""
    out = []
    for l in javap_out.splitlines():
        l = l.strip()
        if not l.endswith(";") or "(" in l or " transient " in f" {l} ":
            continue
        if " static " in f" {l} " and "serialVersionUID" not in l:
            continue
        out.append(erase(l))
    return sorted(out)


def javap_all(jdk, jar, names):
    """{class: javap -p -constants output}, a class absent from the jar left out. One JVM per class, so
    in parallel."""
    def one(n):
        r = subprocess.run([str(jdk / "bin" / "javap"), "-p", "-constants", "-cp", str(jar), n.replace("/", ".")],
                           capture_output=True, text=True)
        return n, r.stdout if r.returncode == 0 else None
    with concurrent.futures.ThreadPoolExecutor(max_workers=8) as ex:
        return {n: o for n, o in ex.map(one, names) if o is not None}


def compare_forms(before, after):
    """(classes checked, problems): every Serializable class and the contract of `before` must be in
    `after` with the same form."""
    bad, checked = [], 0
    for n in sorted(before):
        if not is_serial(before[n]):
            continue
        checked += 1
        if n not in after:
            bad.append(f"{n} MISSING")
        elif form(before[n]) != form(after[n]):
            bad.append(f"{n} FIELDS DIFFER")
    return checked, bad


# ---- report -----------------------------------------------------------------------------------------
def table(rows):
    out = ["| contract | byte code before | (a) shrink+optimize | (b) + rename non-serialized |", "|---|---:|---:|---:|"]
    for name, r in rows.items():
        b = r["before"]
        out.append(f"| {name} | {b:,} | {r['a']:,} ({100 * r['a'] / b:.1f}%) | {r['b']:,} ({100 * r['b'] / b:.1f}%) |")
    return "\n".join(out)


def probe(name, classes_dir, work, jdk, lib, stubs_jar):
    work.mkdir(parents=True, exist_ok=True)
    before = work / "before.jar"
    make_jar(jdk, classes_dir, before)
    res, jars = {"before": sum(class_sizes(before).values()), "classes": len(class_sizes(before))}, {}
    for v in "ab":
        jars[v] = work / f"shrunk-{v}.jar"
        run_proguard(jdk, lib, v, before, jars[v], stubs_jar, work / f"{v}.mapping")
        res[v] = sum(class_sizes(jars[v]).values())
    names = sorted(class_sizes(before))
    ob = javap_all(jdk, before, names)
    res["checks"] = {}
    for v in "ab":
        res["checks"][v] = compare_forms(ob, javap_all(jdk, jars[v], names))
    return res


def main(argv):
    ap = argparse.ArgumentParser(description="ProGuard size probe per contract (information only)")
    ap.add_argument("--out", required=True)
    ap.add_argument("--summary")
    ap.add_argument("--contracts", nargs="*", help="contracts to probe (default: every non-test one); the legacy baseline always runs")
    a = ap.parse_args(argv)
    out = pathlib.Path(a.out).resolve()
    out.mkdir(parents=True, exist_ok=True)
    manifest = json.loads((ROOT / "manifest.json").read_text())["contracts"]
    names = a.contracts if a.contracts is not None else [n for n, c in manifest.items() if not c.get("test")]
    lib = out / "lib"
    fetch_jars(lib)
    jdk = build.jdk_home()
    stubs = build.stubs_classes(jdk)
    stubs_jar = out / "stubs.jar"
    make_jar(jdk, stubs, stubs_jar)
    rows, problems, notes = {}, [], []
    targets = []
    for n in names:
        build.build(n, network="polygon", out=out / "build", consts=None)
        targets.append((n, out / "build" / n / "classes"))
    legacy_dir = out / "build" / LEGACY / "classes"
    legacy_dir.mkdir(parents=True, exist_ok=True)
    build.javac(jdk, "-cp", str(stubs), "-d", str(legacy_dir), str(ROOT / "legacy" / "CsUsdcBridge.java"))
    targets.append((f"legacy/{LEGACY} (baseline)", legacy_dir))
    for n, d in targets:
        res = probe(n, d, out / "work" / re.sub(r"\W", "_", n), jdk, lib, stubs_jar)
        rows[n] = res
        for v in "ab":
            c, bad = res["checks"][v]
            notes.append(f"- {n}, variant ({v}): {c} classes checked, "
                         + ("all identical" if not bad else "PROBLEMS: " + ", ".join(bad)))
            problems += [f"{n} ({v}) {p}" for p in bad]
    text = ("## Shrinker probe (ProGuard 7.7.0, information only; the shrunk byte code is not run)\n\n"
            + table(rows) + "\n\nSerialized-form check (class present; same serialVersionUID and instance fields):\n\n"
            + "\n".join(notes) + "\n")
    (out / "report.md").write_text(text)
    print(text)
    if a.summary:
        with open(a.summary, "a") as f:
            f.write(text)
    return 1 if problems else 0


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except Fail as e:
        print(f"shrink_probe.py: {e}", file=sys.stderr)
        sys.exit(1)
