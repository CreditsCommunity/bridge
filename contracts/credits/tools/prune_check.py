#!/usr/bin/env python3
"""Independent reachability check of the pruner (plan Task 8b, review fix round 1).

    python3 contracts/credits/tools/prune_check.py [--only NAME] [--fetch]

For every contract that tools/assemble.py prunes: compile its unpruned text, run ProGuard 7.7.0 (the
pinned jars of tools/shrink_probe.py) in shrink-only mode (-dontoptimize -dontobfuscate), keeping the
outer class whole, with -printusage, and require that every member tools/prune.py cuts is one ProGuard
removes too:
- a class cut whole: ProGuard removes the class;
- a method: ProGuard removes every overload of that name in that class;
- a field: ProGuard removes it, or, the one exemption, it is a static field that its own class's static
  initialiser writes once and that every other instruction using it sits in a method ProGuard removes.
  ProGuard's shrinker counts that write as a use, so it keeps such a field; the pruner cuts it with its initialiser only when its
  fail-closed whitelist (prune.Graph.pure_segment) finds no effect but the value. The exemption is
  checked here from `javap -c -p`, without the pruner's graph.
Exit 1, naming the contract and the member, on any cut ProGuard does not confirm.

ProGuard's jars come from $CREDITS_PROGUARD_LIB, else ~/.cache/credits-proguard, checked against the
SHA-1s pinned in tools/shrink_probe.py and downloaded from Maven Central when missing (--fetch does only
that).
"""
import argparse
import hashlib
import os
import pathlib
import re
import subprocess
import sys
import tempfile
import time
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tools"))

import build  # noqa: E402
import prune  # noqa: E402
import shrink_probe  # noqa: E402


def proguard_lib():
    """The directory of ProGuard's jars, each checked against its pinned SHA-1; a missing or different jar
    is downloaded from Maven Central (only the jar: its SHA-1 is pinned), retried with backoff (HTTP 429)."""
    lib = pathlib.Path(os.environ.get("CREDITS_PROGUARD_LIB") or pathlib.Path.home() / ".cache" / "credits-proguard")
    lib.mkdir(parents=True, exist_ok=True)
    for rel in shrink_probe.JARS:
        dest = lib / rel.rsplit("/", 1)[-1]
        pinned = shrink_probe.PINNED_SHA1[dest.name]
        for attempt in range(6):
            if dest.is_file() and hashlib.sha1(dest.read_bytes()).hexdigest() == pinned:
                break
            if attempt:
                time.sleep(10 * 2 ** (attempt - 1))
            try:
                with urllib.request.urlopen(f"{shrink_probe.MAVEN}/{rel}", timeout=300) as r:
                    data = r.read()
            except OSError as e:
                print(f"prune_check.py: {dest.name}: {e} (attempt {attempt + 1})", file=sys.stderr)
                continue
            if hashlib.sha1(data).hexdigest() != pinned:
                raise prune.Fail(f"{dest.name}: SHA-1 differs from the one pinned in tools/shrink_probe.py")
            tmp = dest.with_suffix(f".part{os.getpid()}")
            tmp.write_bytes(data)
            os.replace(tmp, dest)
        else:
            raise prune.Fail(f"{dest.name}: cannot download it from Maven Central")
    return lib


def proguard_usage(jdk, classes, outer, lib):
    """(classes ProGuard removes whole, {class: [(kind, name)] of the members it removes})."""
    with tempfile.TemporaryDirectory(prefix="prune-check-") as tmp:
        tmp = pathlib.Path(tmp)
        shrink_probe.make_jar(jdk, classes, tmp / "in.jar")
        (tmp / "p.pro").write_text("-dontoptimize\n-dontobfuscate\n-dontnote\n-dontwarn\n"
                                   f"-keep class {outer} {{ *; }}\n-printusage {tmp / 'usage.txt'}\n")
        cp = ":".join(str(p) for p in sorted(lib.glob("*.jar")))
        shrink_probe.tool(jdk, "java", "-cp", cp, "proguard.ProGuard", "-include", tmp / "p.pro",
                          "-injars", tmp / "in.jar", "-outjars", tmp / "out.jar",
                          "-libraryjars", f"{jdk}/jmods/java.base.jmod(!**.jar;!module-info.class)",
                          "-libraryjars", build.stubs_classes(jdk))
        usage = (tmp / "usage.txt").read_text()
    whole, members, cur = set(), {}, None
    for line in usage.split("\n"):
        if not line.strip():
            continue
        if not line.startswith(" "):
            if line.endswith(":"):
                cur = line[:-1].strip()
                members.setdefault(cur, [])
            else:
                whole.add(line.strip())
                cur = None
            continue
        if cur is None:
            raise prune.Fail(f"ProGuard usage: a member line outside a class: {line!r}")
        m = re.sub(r"^\s*(\d+:\d+:)?", "", line)
        if "(" in m:
            name = m.split("(", 1)[0].split()[-1]
            members[cur].append(("method", "<init>" if name == cur else name))
        else:
            members[cur].append(("field", m.split()[-1]))
    return whole, members


def bytecode(jdk, classes):
    """{class: {"methods": {name: count of overloads}, "fields": {name: static?}}} and the field
    references [(owner, name, op, in class, in method)] of every instruction, from `javap -c -p`."""
    names = sorted(p.stem for p in pathlib.Path(classes).glob("*.class"))
    out = subprocess.run([str(jdk / "bin" / "javap"), "-c", "-p", "-cp", str(classes), *names],
                         capture_output=True, text=True, check=True).stdout
    info, refs, cls, method = {}, [], None, None
    for line in out.split("\n"):
        h = re.match(r"^(?:[\w ]*?\b)?(?:class|interface|enum)\s+(\S+)", prune._strip_generics(line))
        if not line.startswith(" ") and h and line.rstrip().endswith("{"):
            cls = prune._internal(h.group(1))
            info[cls] = {"methods": {}, "fields": {}}
            continue
        if cls is None:
            continue
        if line.startswith("  ") and not line.startswith("   ") and line.rstrip().endswith(";"):
            head = prune._strip_generics(line.strip()).rstrip(";")
            if head.startswith("static {}"):
                method = "<clinit>"
                info[cls]["methods"]["<clinit>"] = 1
            elif "(" in head:
                n = head.split("(", 1)[0].split()[-1]
                method = "<init>" if n == cls.replace("/", ".") else n
                info[cls]["methods"][method] = info[cls]["methods"].get(method, 0) + 1
            else:
                info[cls]["fields"][head.split()[-1]] = " static " in f" {head} "
            continue
        r = re.match(r"^\s+\d+: (getstatic|putstatic|getfield|putfield)\s+#\d+\s+// Field (\S+?):", line)
        if r:
            target = r.group(2)
            owner, name = (target.rsplit(".", 1) if "." in target else (cls, target))
            refs.append((owner.strip('"'), name.strip('"'), r.group(1), cls, method))
    return info, refs


def crosscheck(name, unpruned_text, jdk, report=None, lib=None):
    """(problems, number of cut members checked) for contract name's unpruned text."""
    jdk = pathlib.Path(jdk)
    report = report or prune.prune(name, unpruned_text, jdk)
    with tempfile.TemporaryDirectory(prefix="prune-check-") as tmp:
        classes = prune._compile(jdk, name, unpruned_text, pathlib.Path(tmp) / "u")
        whole, removed = proguard_usage(jdk, classes, name, lib or proguard_lib())
        info, refs = bytecode(jdk, classes)
    problems, n = [], 0
    for cls, kind, member in report.removed:
        gone = cls in whole or any(cls.startswith(w + "$") for w in whole)
        if kind == "class":
            n += 1
            if not gone:
                problems.append(f"{name}: {cls}: cut whole, ProGuard keeps the class")
            continue
        if gone:
            n += 1
            continue
        pg = removed.get(cls, [])
        if kind == "method":
            have = info.get(cls, {}).get("methods", {}).get(member, 0)
            if have == 0:
                continue                      # no such method in the byte code: nothing was cut
            n += 1
            if sum(1 for k, m in pg if k == "method" and m == member) < have:
                problems.append(f"{name}: {cls}.{member}(): cut, ProGuard keeps it (or one of its overloads)")
        else:
            fields = info.get(cls, {}).get("fields", {})
            if member not in fields:
                continue                      # a name the source reader over-collected, not a field
            n += 1
            if ("field", member) in pg:
                continue
            uses = [r for r in refs if r[0] == cls and r[1] == member]
            init = [u for u in uses if u[2] == "putstatic" and u[3] == cls and u[4] == "<clinit>"]
            # every other use sits in a method ProGuard removes (or in a class it removes whole)
            dead = all(u[3] in whole or ("method", u[4]) in removed.get(u[3], []) for u in uses if u not in init)
            write_only = fields[member] and len(init) == 1 and dead
            if not write_only:
                problems.append(f"{name}: {cls}.{member}: cut, ProGuard keeps it and it is not written only by "
                                f"its own static initialiser ({len(uses)} references)")
    return problems, n


def main(argv):
    ap = argparse.ArgumentParser(description="Check every cut of tools/prune.py against ProGuard shrink-only")
    ap.add_argument("--only", metavar="NAME")
    ap.add_argument("--fetch", action="store_true", help="only make sure ProGuard's pinned jars are present")
    a = ap.parse_args(argv)
    if a.fetch:
        print(f"prune_check.py: ProGuard jars in {proguard_lib()}")
        return 0
    import assemble
    _, contracts = assemble.load_manifest()
    jdk = build.jdk_home()
    lib = proguard_lib()
    bad = 0
    for name, c in contracts.items():
        if not c.get("prune", True) or (a.only and a.only != name):
            continue
        text = assemble.generate(name, prune=False)[f"{name}.java"]
        report = prune.prune_cached(name, text, jdk)
        problems, n = crosscheck(name, text, jdk, report, lib)
        for p in problems:
            print(f"prune_check.py: {p}", file=sys.stderr)
        bad += len(problems)
        print(f"prune_check.py: {name}: {n} cut members, {'all confirmed by ProGuard' if not problems else f'{len(problems)} NOT confirmed'}")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
