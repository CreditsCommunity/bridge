#!/usr/bin/env python3
"""Compare the per-test traces of two executor jars (conftest.py --trace-dir).

Usage: compare_traces.py TRACES_A TRACES_B

Every step of every test must be identical on both jars, except the deploy-time token standard
that getContractMethods reports (field "tokenStandard"): the API reads it, contract execution
never does, and §12.1 accepts that the official executor 1518 reports 0 where the community one
reports 3 or 4 (plan F16). That field is removed before comparing. Exit 1 on any difference or
on a test present in only one directory; prints the first 10 differing steps of each test.
"""
import json
import os
import sys

IGNORED = ("tokenStandard",)


def load(path):
    steps = []
    with open(path) as f:
        for line in f:
            line = line.strip()
            if not line:
                continue
            step = json.loads(line)
            for k in IGNORED:
                step.pop(k, None)
            steps.append(json.dumps(step, sort_keys=True))
    return steps


def main(argv):
    if len(argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    a_dir, b_dir = argv[1], argv[2]
    a_files = {f for f in os.listdir(a_dir) if f.endswith(".jsonl")}
    b_files = {f for f in os.listdir(b_dir) if f.endswith(".jsonl")}
    print(f"comparing {a_dir} ({len(a_files)} tests) with {b_dir} ({len(b_files)} tests)")
    print("ignored field: tokenStandard (deploy-time token standard, the one accepted difference, §12.1 / F16)")
    if not a_files and not b_files:
        print("FAIL: no traces found")
        return 1
    failed = 0
    for name in sorted(a_files ^ b_files):
        print(f"FAIL {name}: only in {a_dir if name in a_files else b_dir}")
        failed += 1
    total = 0
    for name in sorted(a_files & b_files):
        a, b = load(os.path.join(a_dir, name)), load(os.path.join(b_dir, name))
        total += len(a)
        diffs = [i for i, (x, y) in enumerate(zip(a, b)) if x != y]
        if len(a) != len(b):
            diffs.append(min(len(a), len(b)))
        if diffs:
            failed += 1
            print(f"FAIL {name}: {len(diffs)} differing steps ({len(a)} against {len(b)} steps)")
            for i in diffs[:10]:
                print(f"  step {i}:\n    A: {a[i][:400] if i < len(a) else None}\n    B: {b[i][:400] if i < len(b) else None}")
    print(f"{len(a_files & b_files)} tests, {total} steps compared, {failed} tests differ")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
