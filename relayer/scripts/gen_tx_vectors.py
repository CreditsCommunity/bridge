#!/usr/bin/env python3
"""Writes relayer/internal/credits/testdata/tx_vectors.json from the code the node was proven with.

Usage: gen_tx_vectors.py <node-checkout>

<node-checkout> is a CreditsCommunity/node checkout with the submodule
third-party/thrift-interface-definitions; CI pins the commit (.github/workflows/relayer.yml) and the
file records it. Transfers, calls and getters come from the node's ci/testnet/fund.py and contracts.py;
the text transfer (how a contract's payable is reached) from probes/network/bridge_net.py; the deploy
from contracts/credits/tools/deploy_tx.py. Needs thriftpy2, base58 and pynacl. Nothing is sent to any node.

The only key is the fixed test seed below.
"""
import hashlib
import json
import pathlib
import subprocess
import sys

SEED = bytes([9]) * 32
EXPIRY = 1798761600
UNITS = 10 ** 6                  # CS amounts in the relayer: 10^-6 CS
FRACTION_PER_UNIT = 10 ** 12     # the node's Amount fraction: 10^-18 CS
REPO = pathlib.Path(__file__).resolve().parents[2]
OUT = REPO / "relayer" / "internal" / "credits" / "testdata" / "tx_vectors.json"

sys.dont_write_bytecode = True
if len(sys.argv) != 2:
    sys.exit(__doc__)
NODE = pathlib.Path(sys.argv[1]).resolve()
sys.path[:0] = [str(NODE / "ci" / "testnet"), str(REPO / "probes" / "network"), str(REPO / "contracts" / "credits" / "tools")]

import fund  # noqa: E402
import contracts  # noqa: E402
import tokens  # noqa: E402
sys.modules["node_tokens"] = tokens  # the name the probe's CI copies the node's tokens.py to
import bridge_net  # noqa: E402
import deploy_tx  # noqa: E402

deploy_tx._thrift.update(api=fund.api, general=fund.general)  # the IDL the node's modules loaded

from thriftpy2.protocol import TBinaryProtocolFactory  # noqa: E402
from thriftpy2.utils import serialize  # noqa: E402

general = fund.general
FIELD = {"string": "v_string", "long": "v_long", "bool": "v_boolean", "decimal": "v_big_decimal", "int": "v_int"}


def address(name):
    """A made-up contract or wallet address: 32 fixed bytes."""
    return hashlib.sha256(b"tx vector " + name.encode()).digest()


def variants(params):
    return [general.Variant(**{FIELD[kind]: value}) for kind, value in params]


def invocation_hex(sci):
    return serialize(sci, TBinaryProtocolFactory()).hex()


class Recorder:
    """An account of the node's scripts whose signing key remembers the bytes it was given."""

    def __init__(self):
        self.account = fund.Account(SEED)
        self.pk, self.sk, self.signed = self.account.pk, self, None
        self.next_inner_id = None

    def sign(self, payload):
        self.signed = bytes(payload)
        return self.account.sk.sign(payload)


def case(name, kind, src, tx, **inputs):
    """One vector: the inputs, then what the reference code signed and sends."""
    d = {"name": name, "kind": kind, "innerId": tx.id, "target": bytes(tx.target).hex(), **inputs,
         "type": tx.type, "currency": tx.currency, "maxFee": tx.fee.commission,
         "amountIntegral": tx.amount.integral, "amountFraction": tx.amount.fraction,
         "signedBytesHex": src.signed.hex() if src else "", "signatureHex": bytes(tx.signature).hex(),
         "userFieldsHex": bytes(tx.userFields or b"").hex()}
    if tx.smartContract is not None:
        d["invocationHex"] = invocation_hex(tx.smartContract)
    return d


def cases():
    src = Recorder()
    out = []

    src.next_inner_id = 1
    units = 12_500_001
    tx = fund.transfer(src, address("wallet"), units // UNITS, units % UNITS * FRACTION_PER_UNIT)
    out.append(case("plain transfer", "transfer", src, tx, amountUnits=units))

    src.next_inner_id = 2
    tx = bridge_net.transfer_with_text(src, address("Bonds"), 100000, b"bond")
    out.append(case("text transfer bond to Bonds", "textTransfer", src, tx, amountUnits=100000 * UNITS, text="bond"))

    sig = "0x" + "ab" * 64 + "1b"
    sig2 = "0x" + "cd" * 64 + "1c"
    b58 = bridge_net.b58(address("recipient"))
    calls = [
        ("execute relay", "Token", "relay", 3, [("string", "Burn"), ("string", f"7|{b58}|100.000000"),
                                                ("string", ""), ("string", sig)]),
        ("execute mint", "Mint", "mint", 4, [("long", 7), ("string", b58), ("decimal", "100.000000"),
                                             ("decimal", "0.030000"), ("string", sig), ("string", sig2)]),
        # inner id above 2^32: the six-byte encoding is used in full
        ("execute post", "Registry", "post", 0x0000_A1B2_C3D4_E5F6, [("string", "Mint"), ("string", "7"),
                                                                     ("string", sig)]),
    ]
    for name, contract, method, inner, params in calls:
        src.next_inner_id = inner
        sci = contracts.invocation(method=method)
        sci.params = variants(params)
        tx = contracts.smart_transaction(src, address(contract), sci, contracts.TT_EXECUTE)
        out.append(case(name, "call", src, tx, method=method, params=[{"type": k, "value": v} for k, v in params]))

    src.next_inner_id = 5
    tx = fund.transfer(src, address("delegate"), 50000, delegated=EXPIRY)
    out.append(case("delegation", "delegation", src, tx, amountUnits=50000 * UNITS, expiry=EXPIRY))

    # a getter is not signed (64 zero bytes) and uses no inner id; its params cover every variant kind
    params = [("string", "héllo"), ("long", -(2 ** 40)), ("bool", True), ("decimal", "-0.000001"), ("int", -5)]
    tx = contracts.read_transaction(src, address("Token"), "getCertDone")
    tx.smartContract.params = variants(params)
    out.append(case("getter", "getter", None, tx, method="getCertDone", params=[{"type": k, "value": v} for k, v in params]))

    # the deploy: byte code already in the deploy order (by class name), which the address covers
    classes = [("Counter", bytes(range(48))), ("Counter$Entry", bytes([0xCA, 0xFE, 0xBA, 0xBE]))]
    classes.sort()
    inner = 6
    tx = deploy_tx.deploy_transaction("Counter", classes, "// Counter", 0, src.pk, inner)
    tx.signature = src.sign(deploy_tx.signed_payload(tx)).signature
    out.append(case("deploy", "deploy", src, tx, source="// Counter", tokenStandard=0,
                    byteCode=[{"name": n, "hex": b.hex()} for n, b in classes]))
    return out


def main():
    commit = subprocess.run(["git", "-C", str(NODE), "rev-parse", "HEAD"], check=True, capture_output=True,
                            text=True).stdout.strip()
    fees = [-1.0, 0.0, 1e-18, 0.000999999, 0.001, 0.02, 0.03, 0.0874, 0.1, 0.5, 1.0, 1.5, 3.1622776601683795,
            9.99999, 10.0, 100.0, 1000.0, 12345.678, 1e12]
    doc = {
        "nodeCommit": commit,
        "seed": SEED.hex(),
        "publicKey": fund.Account(SEED).pk.hex(),
        "maxFeeTable": [{"cs": v, "encoded": fund.encode_max_fee(v)} for v in fees],
        "cases": cases(),
    }
    OUT.write_text(json.dumps(doc, indent=1) + "\n", encoding="utf-8")
    print(f"{OUT}: {len(doc['cases'])} cases, node {commit}")


if __name__ == "__main__":
    main()
