#!/usr/bin/env python3
"""Independent checker for the shared EIP-712 test vectors (testvectors/*.json).

Uses eth-account (pinned to 0.13.4: it imports a private module) to recompute type hash,
struct hash and digest from the typeString and message, and to verify every signature.
Usage: verify_eip712.py <vectors.json>
"""
import json
import re
import sys

from eth_account import Account
from eth_account._utils.encode_typed_data.encoding_and_hashing import hash_struct, hash_type
from eth_account.messages import encode_typed_data
from eth_utils import keccak

HALF_N = 0x7FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF5D576E7357A4501DDFE92F46681B20A0

DOMAIN_TYPES = {
    "name": "string",
    "version": "string",
    "chainId": "uint256",
    "verifyingContract": "address",
}


class Mismatch(Exception):
    pass


def parse_type_string(ts, primary):
    m = re.fullmatch(r"(\w+)\((.*)\)", ts)
    if not m or m.group(1) != primary:
        raise Mismatch("typeString does not match primaryType")
    fields = []
    for part in filter(None, m.group(2).split(",")):
        typ, name = part.rsplit(" ", 1)
        fields.append({"name": name, "type": typ})
    return fields


def convert(typ, value):
    if typ.endswith("[]"):
        return [convert(typ[:-2], x) for x in value]
    if typ.startswith("uint") or typ.startswith("int"):
        return int(value, 10)
    if typ == "bool":
        if value not in ("true", "false"):
            raise Mismatch("bad bool %r" % value)
        return value == "true"
    if typ == "address":
        return value
    if typ.startswith("bytes"):
        return bytes.fromhex(value[2:])
    if typ == "string":
        return value
    raise Mismatch("unsupported type " + typ)


def hexb(b):
    return "0x" + bytes(b).hex()


def check_vector(vec, domain):
    fields = parse_type_string(vec["typeString"], vec["primaryType"])
    types = {
        "EIP712Domain": [{"name": k, "type": t} for k, t in DOMAIN_TYPES.items() if k in domain],
        vec["primaryType"]: fields,
    }
    dom = {k: convert(DOMAIN_TYPES[k], domain[k]) for k in DOMAIN_TYPES if k in domain}
    msg = {f["name"]: convert(f["type"], vec["message"][f["name"]]) for f in fields}
    if set(vec["message"]) != {f["name"] for f in fields}:
        raise Mismatch("message fields differ from typeString")
    full = {"types": types, "primaryType": vec["primaryType"], "domain": dom, "message": msg}
    signable = encode_typed_data(full_message=full)
    digest = keccak(b"\x19\x01" + signable.header + signable.body)
    if hexb(digest) != vec["digest"]:
        raise Mismatch("digest %s != %s" % (hexb(digest), vec["digest"]))
    if "separator" in domain and hexb(signable.header) != domain["separator"]:
        raise Mismatch("domain separator")
    if hexb(hash_type(vec["primaryType"], types)) != vec["typeHash"]:
        raise Mismatch("typeHash")
    if hexb(hash_struct(vec["primaryType"], types, msg)) != vec["structHash"]:
        raise Mismatch("structHash")
    if hexb(keccak(text=vec["typeString"])) != vec["typeHash"]:
        raise Mismatch("typeHash vs keccak(typeString)")
    for sg in vec["signatures"]:
        sig = bytes.fromhex(sg["sig"][2:])
        if len(sig) != 65:
            raise Mismatch("signature length")
        s = int.from_bytes(sig[32:64], "big")
        if sg["valid"]:
            if Account._recover_hash(digest, signature=sig).lower() != sg["signer"].lower():
                raise Mismatch("signature of %s does not recover to signer" % sg["key"])
            if s > HALF_N:
                raise Mismatch("valid signature of %s has high s" % sg["key"])
        elif s <= HALF_N:
            raise Mismatch("invalid signature of %s has low s" % sg["key"])


def main(path):
    with open(path) as f:
        data = json.load(f)
    if data.get("format") != 1:
        print("unsupported format", file=sys.stderr)
        return 1
    for k in data.get("keys", []):
        if Account.from_key(k["privateKey"]).address.lower() != k["address"].lower():
            print("FAIL key " + k["name"], file=sys.stderr)
            return 1
    for vec in data["vectors"]:
        try:
            check_vector(vec, data["domain"])
        except Exception as e:  # first mismatch stops the run
            print("FAIL %s: %s" % (vec["name"], e), file=sys.stderr)
            return 1
    print("OK %d vectors" % len(data["vectors"]))
    return 0


if __name__ == "__main__":
    if len(sys.argv) != 2:
        print(__doc__, file=sys.stderr)
        sys.exit(2)
    sys.exit(main(sys.argv[1]))
