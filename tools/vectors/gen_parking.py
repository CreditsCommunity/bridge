#!/usr/bin/env python3
"""Vectors of Token's parked balances (spec §5.5.2 "Parking"): what is parked, the root, two proofs.

    python3 tools/vectors/gen_parking.py > testvectors/parking.json

Written from the text of the spec, never with the contract's code. Read by the Java unit tests of Token, the Go tests
of the simulator and of the parked lists, and the node test of the claim page. Deterministic: CI regenerates the file
and diffs it. The schema is in testvectors/README.md.
"""
import hashlib
import json
import os
import sys

from eth_utils import keccak

REPO = os.path.abspath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".."))
sys.path.insert(0, os.path.join(REPO, "contracts", "credits", "tests", "harness"))

import certs  # noqa: E402

BUCKET = 256                    # rows of one parking
DEPTH = 8                       # siblings of a proof
ONE = 1_000_000                 # units of 1 csUSDC: a row from here on is never parked
EXCHANGE = b"\0" * 32
TIE = 777_777                   # the units on which the cut falls


def key(i: int) -> bytes:
    return hashlib.sha256(f"parking-vector-wallet-{i}".encode()).digest()


def leaf(k: bytes, units: int) -> bytes:
    return keccak(k + units.to_bytes(8, "big"))


def levels(leaves):
    out = [list(leaves)]
    while len(out[-1]) > 1:
        a = out[-1]
        out.append([keccak(a[i] + a[i + 1]) for i in range(0, len(a), 2)])
    return out


def path(tree, index: int) -> bytes:
    return b"".join(tree[d][(index >> d) ^ 1] for d in range(DEPTH))


def hx(b: bytes) -> str:
    return "0x" + b.hex()


def dec(units: int) -> str:
    return f"{units // ONE}.{units % ONE:06d}"


def row(k: bytes, units: int) -> dict:
    return {"key": hx(k), "wallet": certs.b58(k), "units": str(units), "amount": dec(units)}


def main():
    # 240 small rows, 40 equal ones of which 16 still fit, and rows that are never parked
    ledger = {key(i): 10_000 + i * 1_009 for i in range(240)}
    ledger.update({key(240 + i): TIE for i in range(40)})
    allowed = key(300)
    ledger[allowed] = 10_000                       # small, but its owner has given an allowance
    ledger[key(301)] = ONE                         # exactly 1 csUSDC
    ledger[key(302)] = ONE - 1                     # below 1 csUSDC, above the cut
    ledger[key(303)] = 5_000 * ONE
    ledger[EXCHANGE] = 20_000                      # the EXCHANGE account

    may = [(u, k) for k, u in ledger.items() if u < ONE and k not in (EXCHANGE, allowed)]
    chosen = sorted(may)[:BUCKET]                  # by units, then by key as unsigned bytes
    rows = sorted((k, u) for u, k in chosen)       # the leaves: by key
    assert len(rows) == BUCKET and sum(u == TIE for _, u in rows) == 16

    leaves = [leaf(k, u) for k, u in rows]
    tree = levels(leaves)
    root = tree[-1][0]
    first, second = 7, 200
    proofs = []
    for i in (first, second):
        before = tree[-1][0]
        p = path(tree, i)
        leaves[i] = b"\0" * 32                     # a leaf taken back is 32 zero bytes
        tree = levels(leaves)
        proofs.append({"index": str(i), **row(*rows[i]), "leaf": hx(leaf(*rows[i])), "path": hx(p),
                       "rootBefore": hx(before), "rootAfter": hx(tree[-1][0])})
    stale = path(levels([leaf(k, u) for k, u in rows]), second)
    assert hx(stale) != proofs[1]["path"]
    json.dump({
        "format": 1,
        "bucketRows": str(BUCKET),
        "ledger": [row(k, u) for k, u in sorted(ledger.items())],
        "allowanceOwners": [hx(allowed)],
        "rows": [row(k, u) for k, u in rows],
        "parked": str(sum(u for _, u in rows)),
        "root": hx(root),
        "proofs": proofs,
        "stalePath": hx(stale),
    }, sys.stdout, indent=1)
    print()


if __name__ == "__main__":
    main()
