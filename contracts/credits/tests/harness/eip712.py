#!/usr/bin/env python3
"""EIP-712 reference for the Credits contracts (copied from the legacy harness), built with
eth-account (never with the contract's code).

`encode_typed_data(full_message=...)` gives `.header` (the domain separator) and `.body` (the
hashStruct); signatures come from `Account.sign_typed_data`. Type strings are those of spec §4.1
(Bind, Leave) and §6.2 (vault messages).

CLI:
    python3 contracts/credits/tests/harness/eip712.py bind-vectors > testvectors/bind.json

writes the shared Bind/Leave vectors (owned by the Credits contract plan) in the schema of
testvectors/eip712.json: chainId 80002, the keys K1-K3 of eip712.json, fixed Credits keys below.
The output is deterministic (RFC 6979 signatures), so CI regenerates it and diffs.
"""
import json
import os
import sys

from eth_account import Account
from eth_account.messages import encode_typed_data
from eth_utils import keccak

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", "..", ".."))
VAULT_VECTORS = os.path.join(REPO, "testvectors", "eip712.json")

ZERO_ADDR = "0x" + "00" * 20
ZERO32 = b"\0" * 32
VECTOR_CHAIN_ID = 80002
U64_MAX = 2 ** 64 - 1

# Fixed Credits-side keys of bind.json (sha256 of the label; any 32 bytes are valid ed25519 keys here).
VECTOR_NODE_WALLET = bytes.fromhex("0a9a3afa8366cb49eafeac31b2a8df325fc2e7cc8c80c075acec48028a952a48")   # "bind-vector-node-wallet"
VECTOR_CS_RETURN = bytes.fromhex("704a6b7e6975099eda4ccbfdcc2206b7948547a1f7cea1bf8ee5882583c5bbb3")     # "bind-vector-cs-return"
VECTOR_CONTRACT = bytes.fromhex("e7a66fe32866a9185828c0b5ada09e8651e2fed3b1df9f3c5455ae101c2f06f7")      # "bind-vector-credits-contract"

VAULT_NAME, BIND_NAME, VERSION = "CreditsUsdcVault", "CreditsUsdcBridgeBind", "1"

TYPE_STRINGS = {
    "Claim": "Claim(uint64 withdrawalId,uint8 kind,address to,uint256 amount,bytes32 creditsTo,address fallback)",
    "SignerSet": "SignerSet(uint64 nonce,address[] signers,bytes32[] nodeWallets,address[] evmWallets,"
                 "address[] foundersToAdd,bool freezeFounders)",
    "Bind": "Bind(bytes32 nodeWallet,address evmWallet,address evmSigner,bytes32 csReturn,uint256 chainId,"
            "bytes32 creditsContract,uint64 nonce)",
    "Leave": "Leave(bytes32 nodeWallet,uint256 chainId,bytes32 creditsContract,uint64 nonce)",
    "Pause": "Pause(uint64 nonce,uint64 deadline)",
}


def fields(type_string):
    body = type_string[type_string.index("(") + 1:-1]
    return [{"name": p.rsplit(" ", 1)[1], "type": p.rsplit(" ", 1)[0]} for p in body.split(",") if p]


def vault_domain(chain_id=VECTOR_CHAIN_ID, vault="0x000000000000000000000000000000000005a017"):
    return {"name": VAULT_NAME, "version": VERSION, "chainId": chain_id, "verifyingContract": vault}


def bind_domain(chain_id=VECTOR_CHAIN_ID):
    return {"name": BIND_NAME, "version": VERSION, "chainId": chain_id}


def full_message(primary, message, domain):
    dom_types = [{"name": "name", "type": "string"}, {"name": "version", "type": "string"},
                 {"name": "chainId", "type": "uint256"}]
    if "verifyingContract" in domain:
        dom_types.append({"name": "verifyingContract", "type": "address"})
    return {"types": {"EIP712Domain": dom_types, primary: fields(TYPE_STRINGS[primary])},
            "primaryType": primary, "domain": domain, "message": message}


def signable(primary, message, domain):
    return encode_typed_data(full_message=full_message(primary, message, domain))


def struct_hash(primary, message, domain=None):
    return bytes(signable(primary, message, domain or vault_domain()).body)


def separator(domain):
    # any message gives the same header
    return bytes(signable("Pause", {"nonce": 0, "deadline": 0}, domain).header)


def digest(primary, message, domain):
    s = signable(primary, message, domain)
    return keccak(b"\x19\x01" + bytes(s.header) + bytes(s.body))


def sign(key, primary, message, domain):
    """65-byte r ‖ s ‖ v (v 27/28) of key over the typed message."""
    return bytes(Account.sign_typed_data(key, full_message=full_message(primary, message, domain)).signature)


# ---- messages -----------------------------------------------------------------------------------
def claim_message(wid, kind, to, amount_units, credits_to32, fallback):
    return {"withdrawalId": int(wid), "kind": int(kind), "to": to, "amount": int(amount_units),
            "creditsTo": bytes(credits_to32), "fallback": fallback}


def claim_struct(wid, kind, to, amount_units, credits_to32, fallback):
    return struct_hash("Claim", claim_message(wid, kind, to, amount_units, credits_to32, fallback))


def pause_struct(nonce, deadline):
    return struct_hash("Pause", {"nonce": int(nonce), "deadline": int(deadline)})


def signer_set_struct(nonce, signers, node_wallets, evm_wallets, founders_to_add, freeze):
    return struct_hash("SignerSet", {"nonce": int(nonce), "signers": list(signers),
                                     "nodeWallets": [bytes(w) for w in node_wallets],
                                     "evmWallets": list(evm_wallets), "foundersToAdd": list(founders_to_add),
                                     "freezeFounders": bool(freeze)})


def bind_message(node32, evm_wallet, evm_signer, cs_return32, chain_id, contract32, nonce):
    return {"nodeWallet": bytes(node32), "evmWallet": evm_wallet.lower(), "evmSigner": evm_signer.lower(),
            "csReturn": bytes(cs_return32), "chainId": int(chain_id), "creditsContract": bytes(contract32),
            "nonce": int(nonce)}


def leave_message(node32, chain_id, contract32, nonce):
    return {"nodeWallet": bytes(node32), "chainId": int(chain_id), "creditsContract": bytes(contract32),
            "nonce": int(nonce)}


def bind_digest(node32, evm_wallet, evm_signer, cs_return32, chain_id, contract32, nonce):
    return digest("Bind", bind_message(node32, evm_wallet, evm_signer, cs_return32, chain_id, contract32, nonce),
                  bind_domain(chain_id))


def leave_digest(node32, chain_id, contract32, nonce):
    return digest("Leave", leave_message(node32, chain_id, contract32, nonce), bind_domain(chain_id))


# ---- bind.json ----------------------------------------------------------------------------------
def _hex(b):
    return "0x" + bytes(b).hex()


def _json_value(v):
    if isinstance(v, (bytes, bytearray)):
        return _hex(v)
    if isinstance(v, bool):
        return "true" if v else "false"
    if isinstance(v, int):
        return str(v)
    return v


def _vector(name, primary, message, domain, signers):
    s = signable(primary, message, domain)
    d = keccak(b"\x19\x01" + bytes(s.header) + bytes(s.body))
    sigs = []
    for k in signers:
        sig = sign(k["privateKey"], primary, message, domain)
        sigs.append({"key": k["name"], "signer": k["address"], "sig": _hex(sig), "valid": True})
    sigs.sort(key=lambda x: x["signer"])
    return {"name": name, "primaryType": primary, "typeString": TYPE_STRINGS[primary],
            "typeHash": _hex(keccak(text=TYPE_STRINGS[primary])),
            "message": {k: _json_value(v) for k, v in message.items()},
            "structHash": _hex(s.body), "digest": _hex(d), "signatures": sigs}


def bind_vectors():
    with open(VAULT_VECTORS) as f:
        keys = json.load(f)["keys"]
    by = {k["name"]: k for k in keys}
    k1, k2, k3 = by["K1"], by["K2"], by["K3"]
    dom = bind_domain(VECTOR_CHAIN_ID)

    def bind(name, wallet, signer, nonce):
        m = bind_message(VECTOR_NODE_WALLET, wallet["address"], signer["address"], VECTOR_CS_RETURN,
                         VECTOR_CHAIN_ID, VECTOR_CONTRACT, nonce)
        return _vector(name, "Bind", m, dom, [wallet, signer])

    vectors = [
        bind("bind-apply", k1, k2, 0),               # registration: evmWallet K1, evmSigner K2
        bind("bind-rotate", k1, k3, 1),              # signer rotation to K3, bindNonce 1
        bind("bind-max", k1, k2, U64_MAX),           # nonce 2^64-1 (Decision 29)
        _vector("leave", "Leave", leave_message(VECTOR_NODE_WALLET, VECTOR_CHAIN_ID, VECTOR_CONTRACT, 2), dom, [k1]),
    ]
    return {"format": 1,
            "domain": {"name": BIND_NAME, "version": VERSION, "chainId": str(VECTOR_CHAIN_ID),
                       "separator": _hex(separator(dom))},
            "keys": [{"name": k["name"], "privateKey": k["privateKey"], "address": k["address"]} for k in keys],
            "vectors": vectors}


def main(argv):
    if len(argv) != 2 or argv[1] != "bind-vectors":
        print("usage: eip712.py bind-vectors > testvectors/bind.json", file=sys.stderr)
        return 2
    sys.stdout.write(json.dumps(bind_vectors(), indent=2) + "\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
