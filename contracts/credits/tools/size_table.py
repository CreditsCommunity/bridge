#!/usr/bin/env python3
"""Build every contract of manifest.json and measure its deploy (CI jobs size and reproducible).

    python3 contracts/credits/tools/size_table.py --out DIR [--summary FILE] [--hashes FILE]

Each contract is built with tools/build.py at its largest constants: the Polygon network
(EVM_CHAIN_ID, USDC_TOKEN), a 44-character REGISTRY_KEY and a 66-character SET0_HASH where it
declares them; the pointer names git HEAD. A contract that is not test-only (manifest "test") fails
the run above the 100,352 B gate on the stream size; byte code above 90,000 B is flagged (Decision
19), not failed. Test-only contracts are measured and listed, never gated.

--summary appends a Markdown table (the job summary); --hashes writes one line per contract,
"NAME sha256_classes", in manifest order (the reproducible job compares two runner images).
Exit 1 when a build fails or a gated contract is above the gate.
"""
import argparse
import json
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tools"))

import build  # noqa: E402

# the longest values the constants take: a Credits key in base58 (44 characters), a 0x + 64 hex hash
SIZE_CONSTS = {"REGISTRY_KEY": "A6YP6PjnYMg5Cw8xWhQM1f5iCjUzKW8q9JpAVy6Kh8am", "SET0_HASH": "0x" + "ab" * 32}
NETWORK = "polygon"


def main(argv):
    ap = argparse.ArgumentParser(description="Build and measure every contract of manifest.json")
    ap.add_argument("--out", required=True)
    ap.add_argument("--summary")
    ap.add_argument("--hashes")
    a = ap.parse_args(argv)
    contracts = json.loads((ROOT / "manifest.json").read_text())["contracts"]
    rows, hashes, failed = [], [], False
    for name, c in contracts.items():
        test = bool(c.get("test"))
        consts = {k: v for k, v in SIZE_CONSTS.items() if k in c["consts"]}
        try:
            r = build.build(name, consts, a.out, network=NETWORK)
        except (build.Fail, ValueError, RuntimeError) as e:
            print(f"size_table.py: {name}: {e}", file=sys.stderr)
            rows.append(f"| {name}{' (test)' if test else ''} | build failed | | | | |")
            failed = True
            continue
        print(build.report_line(name, r) + (" [test only, not gated]" if test else ""))
        hashes.append(f"{name} {r['sha256_classes']}")
        over_gate = r["deploy"] > build.DEPLOY_GATE
        over_target = r["bytecode"] > build.BYTECODE_TARGET
        if over_gate and not test:
            failed = True
        verdict = []
        if over_target:
            verdict.append(f"byte code ABOVE {build.BYTECODE_TARGET:,} (Decision 19)")
        if over_gate:
            verdict.append(f"deploy ABOVE {build.DEPLOY_GATE:,}" + (" (test only, not gated)" if test else ": FAIL"))
        rows.append(f"| {name}{' (test)' if test else ''} | {r['bytecode']:,} | "
                    f"{r['bytecode'] / build.BYTECODE_TARGET:.1%} | "
                    f"{r['deploy']:,} ({r['deploy_api']:,} / {r['deploy_stream']:,}) | "
                    f"{r['deploy'] / build.DEPLOY_GATE:.1%} | {'; '.join(verdict) or 'ok'} |")
    if a.summary:
        with open(a.summary, "a") as f:
            f.write("### Deploy size\n\n"
                    f"| Contract | Byte code (B) | of {build.BYTECODE_TARGET:,} | Deploy (B; api / stream) | "
                    f"of {build.DEPLOY_GATE:,} | Verdict |\n"
                    "|---|---:|---:|---:|---:|---|\n" + "\n".join(rows) + "\n\n"
                    "Byte code with `-g:none`; deploy = the node's byte stream (`to_byte_stream`, what the node "
                    "limits), with the pointer source; the Thrift `api.Transaction` size is shown for reference. "
                    "Test-only contracts are not gated.\n")
    if a.hashes:
        pathlib.Path(a.hashes).write_text("".join(line + "\n" for line in hashes))
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
