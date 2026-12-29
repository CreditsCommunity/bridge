#!/usr/bin/env python3
"""Which harness groups a CI run executes (the `plan` job of contract.yml).

    ci_plan.py --event push|workflow_dispatch --before SHA --after SHA [--multi] [--heavy-only]

Prints `harness=<JSON matrix>` for $GITHUB_OUTPUT: {"include": [{"group": ..., "path": ...}, ...]}, and `any=true|false`.

- A push runs the harness group of each contract the commit touches (src/<c>/, gen/CsUsdc<C>.java,
  tests/harness/<c>/, tests/unit/<c>/, tests/bounds/<c>.py). A change to lib or shared modules, to tools/,
  to the other tests, to manifest.json, to the test vectors, to the workflow or to the actions it uses, and a diff that is
  unknown (a new branch, a force push), runs every per-contract group. The `multi-*` shards (ten contracts
  with the relay simulator) never run on a push.
- A dispatch runs every per-contract group, and the `multi-*` shards with `--multi` (the `multi` input).
  With `--heavy-only` (only network, deploy_probe, shrinker or legacy asked for) it runs nothing.
"""
import argparse
import json
import pathlib
import re
import subprocess
import sys

PREFIX = "contracts/credits/"
GROUPS = ["lib", "exchange", "bonds", "token", "mint", "custody", "registry", "attest", "tally", "rewards", "gov"]
CONTRACT_GROUPS = [g for g in GROUPS if g != "lib"]
# the harness shards of the ten contracts together: group -> pytest arguments
MULTI = {
    'multi-flows': 'contracts/credits/tests/harness/multi/test_flows.py',
    'multi-slashing': 'contracts/credits/tests/harness/multi/test_slashing.py',
    'multi-governance': 'contracts/credits/tests/harness/multi/test_governance.py contracts/credits/tests/harness/multi/test_life.py contracts/credits/tests/harness/multi/test_genesis.py',
    'multi-admission': 'contracts/credits/tests/harness/multi/test_admission.py contracts/credits/tests/harness/multi/test_epoch.py',
    'multi-faults': 'contracts/credits/tests/harness/multi/test_faults.py -k "t_minus_1 or withhold_mint_order or withhold_each or reorder or skipped or band_day or before_bind"',
    'multi-faults-windows': 'contracts/credits/tests/harness/multi/test_faults.py -k "vault_view or copy_lag or never_delivered or below_window or bond_clear_withheld or false_claim_evicted or burst_above"',
    'multi-faults-volume': 'contracts/credits/tests/harness/multi/test_faults.py -k "512_burns"',
    'multi-faults-credits': 'contracts/credits/tests/harness/multi/test_faults.py -k "512_to_exchange or 1000_to"',
    'multi-attacks': 'contracts/credits/tests/harness/multi/test_attacks.py -k "decision_with_future or stale_first or prover_payout or junk_reimburse or false_burn or false_credit or t_false_debits"',
    'multi-attacks-keys': 'contracts/credits/tests/harness/multi/test_attacks.py -k "slashed_without or stranger_genesis or hijacked or unbonded_member or key_lives or rotation_in_registry or unbound_key or self_proof"',
    'multi-attacks-windows': 'contracts/credits/tests/harness/multi/test_attacks.py -k "undeliverable or void_shortfall or small_burn or earlier_exit or majority_band_day or mint_conflict"',
    'multi-attacks-n14': 'contracts/credits/tests/harness/multi/test_attacks.py -k "vote_outcome or n14"',
    'multi-attacks-coalition': 'contracts/credits/tests/harness/multi/test_attacks.py -k "coalition"',
    'multi-attacks-reserve': 'contracts/credits/tests/harness/multi/test_attacks.py -k "fabricated"',
    'multi-network-scenario': 'contracts/credits/tests/harness/multi/test_network_scenario.py',
}


def changed_files(before: str, after: str):
    if not before or re.fullmatch(r"0+", before):
        return None
    try:
        subprocess.run(["git", "cat-file", "-e", before + "^{commit}"], check=True, capture_output=True)
        out = subprocess.run(["git", "diff", "--name-only", before, after], check=True, capture_output=True, text=True)
    except (subprocess.CalledProcessError, FileNotFoundError):
        return None
    return [line for line in out.stdout.splitlines() if line]


def touched(changed) -> list:
    """The per-contract groups a push runs; every one for a change outside one contract's own paths."""
    if changed is None:
        return list(GROUPS)
    groups = set()
    for f in changed:
        if not f.startswith(PREFIX):
            if f.startswith(("testvectors/", "tools/vectors/", ".github/")):
                return list(GROUPS)
            continue                                    # docs and the like
        rest = f[len(PREFIX):]
        m = (re.match(r"src/([a-z]+)/", rest) or re.match(r"gen/CsUsdc([A-Za-z]+)\.java$", rest)
             or re.match(r"tests/(?:harness|unit)/([a-z]+)/", rest) or re.match(r"tests/bounds/([a-z]+)\.py$", rest))
        c = m.group(1).lower() if m else None
        if c in CONTRACT_GROUPS:
            groups.add(c)
        elif c in ("lib", "shared", "common", "multi", "matrix", "probe") or c is None and not rest.startswith(("README", "docs/")):
            if c == "multi":
                continue                                # a push never runs the multi shards
            if rest.startswith(("legacy/", "tests/network/", "tests/relay/")):
                continue                                # the legacy contract; the network scenario (dispatch only)
            return list(GROUPS)                         # lib, shared, tools, the other tests, manifest.json: everything
    return [g for g in GROUPS if g in groups]


def plan(event: str, changed, multi: bool, heavy_only: bool) -> list:
    if event == "workflow_dispatch":
        if heavy_only:
            return []
        out = [{"group": g} for g in GROUPS]
        if multi:
            out += [{"group": g, "path": p} for g, p in MULTI.items()]
        return out
    return [{"group": g} for g in touched(changed)]


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--event", required=True)
    ap.add_argument("--before", default="")
    ap.add_argument("--after", default="HEAD")
    ap.add_argument("--multi", action="store_true")
    ap.add_argument("--heavy-only", action="store_true")
    a = ap.parse_args(argv)
    changed = None if a.event == "workflow_dispatch" else changed_files(a.before, a.after)
    inc = plan(a.event, changed, a.multi, a.heavy_only)
    print("harness=" + json.dumps({"include": inc}))
    print("any=" + ("true" if inc else "false"))
    print("ci_plan: " + ", ".join(i["group"] for i in inc), file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
