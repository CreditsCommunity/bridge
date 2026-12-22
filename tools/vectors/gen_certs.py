#!/usr/bin/env python3
"""Certificate vectors of the Credits contracts (plan Tasks 6 and 9): one vector per cert-domain type (20).

    python3 tools/vectors/gen_certs.py > testvectors/certs.json

Format 1, the schema of testvectors/eip712.json with the three-field domain CreditsUsdcBridgeCert
(chainId 80002, no verifyingContract) and three more fields per vector: `fields` (the relay text of
the values after bridge, Decision 6), `payload` (the relay payload, "" when the type has none) and
`key` (Decision 7). Signatures by K1-K3 of eip712.json, sorted by signer. SignerSet is not here: it
is the vault's message, checked against eip712.json. `channels` holds the references of the channel
accumulator (Decision 18, certs.acc) that the Java Chan must match. Built with eth-account through
contracts/credits/tests/harness/certs.py, never with the contract's code. Deterministic (RFC 6979):
CI regenerates the file and diffs it.
"""
import hashlib
import json
import os
import sys

from eth_account import Account

REPO = os.path.abspath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".."))
sys.path.insert(0, os.path.join(REPO, "contracts", "credits", "tests", "harness"))

import certs  # noqa: E402

CHAIN_ID = 80002


def label(s: str) -> bytes:
    """A fixed 32-byte value: sha256 of the label."""
    return hashlib.sha256(s.encode()).digest()


BRIDGE = label("cert-vector-bridge")            # Registry's key in the vectors
WALLET = [label(f"cert-vector-wallet-{i}") for i in range(4)]
NODE = [label(f"cert-vector-node-{i}") for i in range(3)]
ADDR = ["0x" + label(f"cert-vector-address-{i}")[:20].hex() for i in range(3)]
ZERO_ADDR = "0x" + "00" * 20
ZERO32 = b"\0" * 32


def b58(b):
    return certs.b58(b)


def payloads(keys):
    """Each list payload in its spec format (§5.4 Payload formats)."""
    k1, k2, k3 = keys
    set0 = [certs.Member(k["address"], NODE[i], ADDR[i]) for i, k in enumerate((k1, k2, k3))]
    w = sorted(WALLET[:3])                                     # wallets sorted by raw key
    return {
        "set0": set0,
        "versions": "1.0.0,1.1.0",
        "ExchangeDebits": f"11:7:0:{b58(WALLET[0])}:12.500000,12:7:1:{b58(WALLET[1])}:3.000000,"
                          f"13:8:2:{b58(WALLET[2])}:0.120000",
        "ConditionsDay": "1,2,5",
        "BootstrapConditions": "1:1111,2:1101,3:11u1",
        "Participation": ",".join(f"{b58(x)}:{d}:6" for x, d in zip(w, (6, 5, 6))),
        "Payees": f"{b58(WALLET[1])}:600000,{b58(WALLET[0])}:400000",
        "Payout": ",".join(f"{b58(x)}:{p}" for x, p in zip(w, (500000000, 300000000, 200000000))),
        "Decision": "swapFee|0.003000",
    }


def relay_values(p):
    """The values after bridge of one certificate per cert-domain type, and its payload."""
    set0 = p["set0"]
    set_hash = certs.struct_hash("SignerSet", certs.signer_set_values(0, set0, False))
    versions_hash = certs.payload_hash(p["versions"])
    key, value = p["Decision"].split("|", 1)
    ph = certs.payload_hash
    return {
        "Genesis": ([label(f"cert-vector-{c}") for c in ("token", "custody", "exchange", "attest", "tally", "gov",
                                                          "bonds", "mint", "rewards")]
                    + ["0x000000000000000000000000000000000005a017", set_hash, 20000000000, 4000000000, 30000,
                       1767225600, versions_hash],
                    certs.members_text(set0) + "|" + p["versions"]),
        "VaultView": ([493712, 1250000000000, 42, 1000000000000, 200000000000, 3, False, certs.U63], ""),
        "Mint": ([7, WALLET[0], 100000000, 30000, label("cert-vector-evm-tx")], ""),
        "Burn": ([4, 1, WALLET[0], ADDR[0], 5000000, WALLET[1], ADDR[1]], ""),
        "ExchangeCredit": ([6, 0, WALLET[2], 25000000, 31000], ""),
        "ExchangeDebits": ([11, 13, ph(p["ExchangeDebits"])], p["ExchangeDebits"]),
        "Slashed": ([2, NODE[1], ADDR[2], 1767229200000, WALLET[3], 50000000000], ""),
        "RelayerFlag": ([1, 3, NODE[2], 8, True, 1767232800000], ""),
        "RelayerStatus": ([9, 4, NODE[0], 1, WALLET[3], 1767225600000, 1768435200000], ""),
        "ConditionsDay": ([20454, ph(p["ConditionsDay"])], p["ConditionsDay"]),
        "VoteOutcome": ([3, 1767225600000, True, 1768435200000], ""),
        "BootstrapConditions": ([20453, ph(p["BootstrapConditions"])], p["BootstrapConditions"]),
        "Participation": ([12, 5, ph(p["Participation"])], p["Participation"]),
        "Payees": ([12, NODE[1], ph(p["Payees"])], p["Payees"]),
        "Payout": ([12, 0, ph(p["Payout"])], p["Payout"]),
        "Decision": ([77, 1, 2, certs.payload_hash(key), certs.payload_hash(value), 1767312000000], p["Decision"]),
        # revision 9.6 (Task 9): the four appended types; BondClear's `at` is a whole hour (spec 9.7, review H-2),
        # BandDay a ref with floor = ceil6(ref x 0.95) and ceil = floor6(ref x 1.2) (review M-7)
        "FalseClaim": ([3, ADDR[2], 41, label("cert-vector-claim"), WALLET[3], 1767240000000], ""),
        "BondClear": ([NODE[1], 2, 1770001200000], ""),
        "BandDay": ([20455, 31000, 29450, 37200], ""),
        "MintOrder": ([7, WALLET[0], 96500000, 3500000, 20000000, 30000], ""),
    }


def json_value(v):
    if isinstance(v, (bytes, bytearray)):
        return "0x" + bytes(v).hex()
    if isinstance(v, bool):
        return "true" if v else "false"
    if isinstance(v, int):
        return str(v)
    return v


def vector(type_name, values, payload, keys):
    full = [BRIDGE] + values
    dom = certs.cert_domain(CHAIN_ID)
    s = certs.struct_hash(type_name, full)
    d = certs.digest(type_name, full, dom)
    sigs = sorted(({"key": k["name"], "signer": k["address"],
                    "sig": "0x" + bytes(Account.from_key(k["privateKey"]).unsafe_sign_hash(d).signature).hex(),
                    "valid": True} for k in keys), key=lambda x: x["signer"])
    msg = certs.message(type_name, full)
    return {"name": type_name.lower(), "primaryType": type_name, "typeString": certs.TYPE_STRINGS[type_name],
            "typeHash": "0x" + certs.keccak(text=certs.TYPE_STRINGS[type_name]).hex(),
            "message": {k: json_value(v) for k, v in msg.items()},
            "fields": certs.fields_text(type_name, values), "payload": payload, "key": certs.key(type_name, values),
            "structHash": "0x" + s.hex(), "digest": "0x" + d.hex(), "signatures": sigs}


def channel_vectors():
    """Decision 18: references of the channel accumulator (certs.acc, the model of the contracts' Chan):
    per vector the channel name, its records [(key text, recordHash)], count and acc. The six records of
    "burns" sum past 2^256 (wraps), the same records on "credits" show the channel id separating them."""
    recs = [(str(i), certs.keccak(bytes([i]))) for i in range(6)]
    flag = [(f"1:{b58(NODE[0])}:8:3", label("cert-vector-flag"))]
    out = []
    for ch, rs in (("burns", recs), ("credits", recs), ("burns", recs[:1]), ("flags.token", flag), ("sets", [])):
        n, a = certs.acc(ch, rs)
        out.append({"channel": ch, "records": [{"key": k, "recordHash": "0x" + bytes(h).hex()} for k, h in rs],
                    "count": n, "acc": "0x" + a.hex(),
                    "wraps": sum(certs.acc_term(ch, k, h) for k, h in rs) >= 1 << 256})
    return out


def band_day_vectors():
    """The relayers' BandDay (spec §5.7.3, certs.band_day, plan Task 11): inputs and the certified values."""
    base = {"bandDown": "0.05", "bandUp": "0.2", "bandMinTrade": 100_000_000, "bandIdleDays": 3}
    wider = dict(base, bandDown="0.1", bandMinTrade=10_000_000)
    day = 20_455
    t0 = day * 86_400_000
    cases = [
        ("vwap", (day - 1, 50_000), (day, 4_000_000_000, 220_000_000), day - 1, base, base, 0, False),
        ("idle, no decay yet", (day - 1, 50_000), (day, 0, 0), day - 3, base, base, 0, False),
        ("decay one day", (day - 1, 50_000), (day, 0, 0), day - 4, base, base, 0, False),
        ("decay after missing days", (day - 3, 50_000), (day, 0, 0), day - 9, base, base, 0, False),
        ("no qualifying day ever", (day - 2, 33_333), (day, 0, 0), -1, base, base, 0, False),
        ("neutral while blocked", (day - 1, 50_000), (day, 4_000_000_000, 220_000_000), day - 1, base, base, 0, True),
        ("risk-raising change under 7 days", (day - 1, 50_000), (day, 0, 0), day - 4, base, wider,
         t0 - 6 * 86_400_000, False),
        ("risk-raising change after 7 days", (day - 1, 50_000), (day, 0, 0), day - 4, base, wider,
         t0 - 7 * 86_400_000, False),
        ("at the price cap", (day - 1, 10 ** 12), (day, 1, 10 ** 12), day - 1, base, base, 0, False),
        ("at the price floor", (day - 1, 1), (day, 0, 0), day - 10, base, base, 0, False),
    ]
    out = []
    for name, held, sums, lq, prev, cur, at, blocked in cases:
        params = {"previous": {k: _param(v) for k, v in prev.items()}, "current": {k: _param(v) for k, v in cur.items()},
                  "executedAt": at}
        out.append({"name": name, "held": list(held), "daySums": list(sums), "lastQualifying": lq,
                    "params": {"previous": prev, "current": cur, "executedAt": at}, "blocked": blocked,
                    "bandDay": certs.band_day(held, sums, lq, params, blocked)})
    return out


def _param(v):
    from decimal import Decimal
    return Decimal(v) if isinstance(v, str) else v


def mint_price_vectors():
    """C-1: the vault refuses maxCsPrice above `max`; a relayer signs Mint with min(deposit value, max)."""
    ds = [0, 1, 30000, certs.MAX_CS_PRICE, certs.MAX_CS_PRICE + 1, 2 ** 63 - 1, 2 ** 63, 2 ** 64 - 1]
    return {"max": str(certs.MAX_CS_PRICE),
            "clamp": [{"deposit": str(d), "signed": str(certs.clamp_max_price(d))} for d in ds]}


def cert_vectors():
    with open(os.path.join(REPO, "testvectors", "eip712.json")) as f:
        keys = json.load(f)["keys"]
    by = {k["name"]: k for k in keys}
    vk = [by["K1"], by["K2"], by["K3"]]
    vals = relay_values(payloads(vk))
    vectors = [vector(t, *vals[t], vk) for t in certs.NAMES[1:]]
    return {"format": 1,
            "domain": {"name": certs.CERT_NAME, "version": certs.VERSION, "chainId": str(CHAIN_ID),
                       "separator": "0x" + certs.separator(certs.cert_domain(CHAIN_ID)).hex()},
            "keys": [{"name": k["name"], "privateKey": k["privateKey"], "address": k["address"]} for k in keys],
            "vectors": vectors,
            "channels": channel_vectors(),
            "bandDays": band_day_vectors(),
            "mintPrice": mint_price_vectors()}


def main(argv):
    if len(argv) != 1:
        print(__doc__.strip().splitlines()[2].strip(), file=sys.stderr)
        return 2
    sys.stdout.write(json.dumps(cert_vectors(), indent=2) + "\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
