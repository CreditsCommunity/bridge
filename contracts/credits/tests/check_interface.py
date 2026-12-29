#!/usr/bin/env python3
"""Check the README section "Relayer interface" against the contracts (Task 38).

Compiles gen/CsUsdc<Contract>.java of the ten contracts against the executor stubs, reads `javap -public` of each
class, and compares the public methods (name, parameter types, return type) with the tables of the README section:
the table "Methods every contract has" applies to all ten, "#### <Contract>" tables add that contract's own methods.
Fails (exit 1) on a method that is in the code and not in the tables, in the tables and not in the code, or whose
types differ. Usage: check_interface.py [--classes DIR]  (DIR: reuse already compiled classes of gen/ and the stubs).
"""
import re
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
CONTRACTS = ["Token", "Mint", "Custody", "Bonds", "Exchange", "Registry", "Attest", "Tally", "Rewards", "Gov"]
SHORT = {"java.lang.String": "String", "java.math.BigDecimal": "BigDecimal"}


def short(t):
    return SHORT.get(t, t)


def compile_all(out):
    stubs = sorted(str(p) for p in (ROOT / "tests" / "stubs").rglob("*.java"))
    gens = [str(ROOT / "gen" / f"CsUsdc{c}.java") for c in CONTRACTS]
    subprocess.run(["javac", "--release", "11", "-encoding", "UTF-8", "-Xlint:-options", "-d", str(out)] + stubs + gens,
                   check=True)


def javap(classes, contract):
    res = subprocess.run(["javap", "-public", "-cp", str(classes), f"CsUsdc{contract}"], check=True,
                         capture_output=True, text=True).stdout
    methods = {}
    for line in res.splitlines():
        m = re.match(r"\s+public (?:static )?(\S+) (\w+)\((.*)\);", line)
        if not m:
            continue  # the class line, the constructor, fields
        ret, name, params = m.groups()
        ps = [short(p.strip()) for p in params.split(",")] if params.strip() else []
        methods[(name, tuple(ps))] = short(ret)
    return methods


def readme_tables():
    text = (ROOT / "README.md").read_text(encoding="utf-8")
    start = text.index("## Relayer interface")
    end = text.index("\n## ", start + 5)
    common, own, cur = {}, {}, None
    for line in text[start:end].splitlines():
        h = re.match(r"#+ (.*)", line)
        if h:
            title = h.group(1)
            if title.startswith("Methods every contract has"):
                cur = common
            else:
                m = re.match(r"(\w+) \(`CsUsdc\1`\)", title)
                cur = own.setdefault(m.group(1), {}) if m else None
            continue
        if cur is None or not line.startswith("| `"):
            continue
        cells = re.match(r"\| `([^`]*)` \| `([^`]*)` \|", line)
        if not cells:
            continue
        sig, ret = cells.groups()
        m = re.match(r"(\w+)\((.*)\)$", sig)
        if not m:
            raise SystemExit(f"README: cannot parse the signature {sig!r}")
        ps = [p.strip().split(" ")[0] for p in m.group(2).split(",")] if m.group(2).strip() else []
        key = (m.group(1), tuple(ps))
        if key in cur:
            raise SystemExit(f"README: {sig} listed twice")
        cur[key] = ret
    return common, own


def main():
    args = sys.argv[1:]
    tmp = None
    if args[:1] == ["--classes"]:
        classes = Path(args[1])
    else:
        tmp = tempfile.TemporaryDirectory(prefix="csusdc-iface-")
        classes = Path(tmp.name)
        compile_all(classes)
    common, own = readme_tables()
    problems, checked = [], 0
    for c in CONTRACTS:
        if c not in own:
            problems.append(f"{c}: no table in the README")
            continue
        want = dict(common)
        for k, v in own[c].items():
            if k in want:
                problems.append(f"{c}: {k[0]} is in the common table and in its own")
            want[k] = v
        have = javap(classes, c)
        for k in sorted(set(want) - set(have)):
            problems.append(f"{c}: {k[0]}({', '.join(k[1])}) is in the README, not in the contract")
        for k in sorted(set(have) - set(want)):
            problems.append(f"{c}: {k[0]}({', '.join(k[1])}) is public in the contract, not in the README")
        for k in sorted(set(have) & set(want)):
            checked += 1
            if have[k] != want[k]:
                problems.append(f"{c}: {k[0]} returns {have[k]}, the README says {want[k]}")
    if tmp:
        tmp.cleanup()
    if problems:
        print("check_interface: FAIL")
        for p in problems:
            print("  " + p)
        return 1
    print(f"check_interface: PASS ({checked} methods of {len(CONTRACTS)} contracts)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
