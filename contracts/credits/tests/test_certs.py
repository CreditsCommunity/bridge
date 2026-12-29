"""certs.py, gen_certs.py and the matrix plumbing (plan Task 6), without an executor:

    python3 -m pytest contracts/credits/tests/test_certs.py -q    (needs tools/vectors/requirements.txt)
"""
import json
import pathlib
import re
import sys

import pytest

CREDITS = pathlib.Path(__file__).resolve().parent.parent
REPO = CREDITS.parent.parent
sys.path.insert(0, str(CREDITS / "tests" / "harness"))
sys.path.insert(0, str(CREDITS / "tests" / "harness" / "matrix"))
sys.path.insert(0, str(REPO / "tools" / "vectors"))

import certs  # noqa: E402
import checks  # noqa: E402
import gen_certs  # noqa: E402
from eth_account import Account  # noqa: E402


def vault_vectors():
    return json.loads((REPO / "testvectors" / "eip712.json").read_text())


def keys_k123():
    return [Account.from_key(k["privateKey"]) for k in vault_vectors()["keys"]]


def test_types_equal_java_and_catalogue():
    src = (CREDITS / "src" / "lib" / "Cert.java").read_text()
    block = src[src.index("TYPES = {"):src.index("};", src.index("TYPES = {"))]
    java = re.findall(r'"([^"]*)"', re.sub(r'"\s*\+\s*"', "", block))
    assert java == certs.TYPES
    plan = (REPO / "docs" / "superpowers" / "plans" / "2026-12-11-credits-split.md").read_text()
    for t in certs.TYPES:
        assert "| `" + t + "`" in plan, t
    assert certs.TYPES[0] == vault_vectors()["vectors"][3]["typeString"]


def test_certs_json_is_generated():
    assert json.loads((REPO / "testvectors" / "certs.json").read_text()) == gen_certs.cert_vectors()


def test_signer_set_reproduces_vault_vector():
    v = next(x for x in vault_vectors()["vectors"] if x["name"] == "signerset-3")
    m = v["message"]
    members = [certs.Member(s, bytes.fromhex(n[2:]), e) for s, n, e in
               zip(m["signers"], m["nodeWallets"], m["evmWallets"])]
    signer = certs.TestSigner(keys_k123(), chain_id=80002, bridge=b"\1" * 32,
                              vault=vault_vectors()["domain"]["verifyingContract"])
    c = signer.signer_set(2, members, freeze=False)
    assert c.fields == "2|0"
    assert c.payload == certs.members_text(members)
    assert signer.digest_of(c).hex() == v["digest"][2:]
    assert c.sigs == "".join(s["sig"] for s in v["signatures"])        # RFC 6979 in both
    assert certs.TestSigner(keys_k123(), bridge=b"\1" * 32, vault="0x" + "11" * 20).signer_set(1, members).fields == "1|1"


def test_cert_vector_signatures_and_resign():
    f = json.loads((REPO / "testvectors" / "certs.json").read_text())
    v = next(x for x in f["vectors"] if x["name"] == "mint")
    bridge = bytes.fromhex(v["message"]["bridge"][2:])
    signer = certs.TestSigner(keys_k123(), chain_id=80002, bridge=bridge)
    c = signer.cert("Mint", certs.parse_fields("Mint", v["fields"]))
    assert c.fields == v["fields"] and c.payload == ""
    assert c.sigs == "".join(s["sig"] for s in v["signatures"])
    two = signer.resign(c, [0, 2])
    assert len(two.sigs) == 2 * 132
    addrs = [signer.recover(signer.digest_of(c), two.sigs[i:i + 132]) for i in (0, 132)]
    assert addrs == sorted(addrs) and set(addrs) == {signer.addresses()[0], signer.addresses()[2]}
    # payloadHash given as None is filled from the payload
    d = signer.cert("ConditionsDay", [5, None], "1,2")
    assert d.fields == "5|0x" + certs.payload_hash("1,2").hex()


def test_fields_text_canonical():
    node = bytes(range(32))
    assert certs.fields_text("RelayerFlag", [1, 3, node, 8, True, 0]) == f"1|3|0x{node.hex()}|8|1|0"
    assert certs.fields_text("Burn", [0, 0, node, "0x" + "AB" * 20, 0, b"\0" * 32, "0x" + "00" * 20]) == \
        f"0|0|0x{node.hex()}|0x{'ab' * 20}|0|0x{'00' * 32}|0x{'00' * 20}"
    assert certs.parse_fields("RelayerFlag", f"1|3|0x{node.hex()}|8|1|0") == [1, 3, node, 8, True, 0]
    for bad in ([1, 3, node, 8, 1, 0], [-1, 3, node, 8, True, 0], [1, 3, node[:31], 8, True, 0], [1, 3, node, 8, True]):
        with pytest.raises(ValueError):
            certs.fields_text("RelayerFlag", bad)


def test_keys_decision7():
    node = bytes(range(32))
    w = certs.b58(node)
    assert certs.key("RelayerFlag", [1, 3, node, 8, True, 0]) == f"1:{w}:8:3"
    assert certs.key("RelayerStatus", [9, 4, node, 1, b"\0" * 32, 0, 0]) == f"{w}:9"
    assert certs.key("Payees", [12, node, b"\0" * 32]) == f"12:{w}"
    assert certs.key("Payout", [12, 0, b"\0" * 32]) == "12:0"
    assert certs.key("Genesis", [b"\0" * 32] * 6) == "0"
    assert certs.key("Mint", [7, node, 1, 1, node]) == "7"
    assert certs.b58decode(w) == node and certs.b58(b"\0" + node[1:]).startswith("1")


# ---- channel accumulator (Decision 18) ---------------------------------------------------------------
RECS = [(str(i), certs.keccak(bytes([i]))) for i in range(6)]


def test_acc_order_free_and_wraps():
    n, a = certs.acc("burns", RECS)
    assert n == 6 and certs.acc("burns", RECS[::-1]) == (n, a)
    total = sum(certs.acc_term("burns", k, h) for k, h in RECS)
    assert total >= 1 << 256 and int.from_bytes(a, "big") == total % (1 << 256)
    assert certs.acc("credits", RECS) != (n, a)                  # the channel id separates
    assert certs.acc("burns", []) == (0, b"\0" * 32)


class FakeEnd:
    """A channel end: counts each key once; superseded keys repeat without effect unless broken."""

    def __init__(self, held, every, broken=False):
        self.held = list(held)
        self.every = dict(every)
        self.broken = broken

    def channels(self):
        n, a = certs.acc("statuses", self.held)
        return {"statuses:target": (n, "0x" + a.hex())}

    def resend(self, keys):
        for k in keys:
            if self.broken or k not in [x for x, _ in self.held]:
                self.held.append((k, self.every[k]))


def test_check_channel():
    every = RECS[:4] + RECS[4:]
    end = FakeEnd(every, every)
    certs.check_channel(end, "statuses", "target", RECS[:4], resend=end.resend, superseded=RECS[4:])
    gap = FakeEnd([RECS[0], RECS[2], RECS[3], RECS[4], RECS[5]], every)      # record 1 withheld
    sent = []
    certs.check_channel(gap, "statuses", "target", RECS[:4], superseded=RECS[4:],
                        resend=lambda ks: (sent.extend(ks), gap.resend(ks)))
    assert sent[0] == "1"
    forged = FakeEnd(every[:-1] + [("5", b"\1" * 32)], every)
    with pytest.raises(AssertionError):
        certs.check_channel(forged, "statuses", "target", RECS[:4], resend=forged.resend, superseded=RECS[4:])
    broken = FakeEnd(every, every, broken=True)
    with pytest.raises(AssertionError):
        certs.check_channel(broken, "statuses", "target", RECS[:4], resend=broken.resend, superseded=RECS[4:])


# ---- the relayers' BandDay (spec §5.7.3; plan Task 11) -----------------------------------------------
def _band_params(prev, cur=None, at=0):
    from decimal import Decimal
    conv = lambda d: {k: Decimal(v) if isinstance(v, str) else v for k, v in d.items()}
    return {"previous": conv(prev), "current": conv(cur or prev), "executedAt": at}


BASE = {"bandDown": "0.05", "bandUp": "0.2", "bandMinTrade": 100_000_000, "bandIdleDays": 3}


def test_band_day_reference_hand_computed():
    d = 20_455
    p = _band_params(BASE)
    assert certs.band_day((d - 1, 50_000), (d, 4_000_000_000, 220_000_000), d - 1, p, False) == [d, 55_000, 52_250, 66_000]
    assert certs.band_day((d - 1, 50_000), (d, 0, 0), d - 3, p, False) == [d, 50_000, 47_500, 60_000]     # idle 2 days
    assert certs.band_day((d - 1, 50_000), (d, 0, 0), d - 4, p, False)[1] == 47_500                      # decays
    # two withheld days: decay continues from the held band, day by day, floored (50,000 → 47,500 → 45,125 → 42,868)
    assert certs.band_day((d - 3, 50_000), (d, 0, 0), d - 9, p, False)[1] == 42_868
    assert certs.band_day((d - 1, 50_000), (d, 4_000_000_000, 220_000_000), d - 1, p, True)[1] == 50_000  # neutral
    assert certs.band_day((d - 1, 1), (d, 0, 0), d - 10, p, False) == [d, 1, 1, 2]
    assert certs.band_day((d - 1, 10 ** 12), (d, 1, 10 ** 12), d - 1, p, False)[1] == 10 ** 12
    wider = dict(BASE, bandDown="0.1", bandMinTrade=10_000_000)
    t0 = d * 86_400_000
    assert certs.band_day((d - 1, 50_000), (d, 0, 0), d - 4, _band_params(BASE, wider, t0 - 6 * 86_400_000),
                          False)[1] == 47_500                     # risk-raising: not yet
    assert certs.band_day((d - 1, 50_000), (d, 0, 0), d - 4, _band_params(BASE, wider, t0 - 7 * 86_400_000),
                          False)[1] == 45_000
    narrower = dict(BASE, bandDown="0.02")
    assert certs.band_day((d - 1, 50_000), (d, 0, 0), d - 4, _band_params(BASE, narrower, t0), False)[1] == 49_000


def test_band_day_vectors_match_reference():
    import json
    import pathlib
    data = json.loads((pathlib.Path(__file__).resolve().parents[3] / "testvectors" / "certs.json").read_text())
    assert len(data["bandDays"]) == 10
    for v in data["bandDays"]:
        p = _band_params(v["params"]["previous"], v["params"]["current"], v["params"]["executedAt"])
        assert certs.band_day(tuple(v["held"]), tuple(v["daySums"]), v["lastQualifying"], p, v["blocked"]) == v["bandDay"]


def test_mint_price_vectors_match_reference():
    """C-1: Mint carries min(deposit maxCsPrice, 10^12); every signed value is one Mint can parse and price."""
    data = json.loads((REPO / "testvectors" / "certs.json").read_text())["mintPrice"]
    assert data["max"] == str(certs.MAX_CS_PRICE) == "1000000000000"
    assert len(data["clamp"]) == 8
    for v in data["clamp"]:
        assert str(certs.clamp_max_price(int(v["deposit"]))) == v["signed"]
        assert int(v["signed"]) <= 2 ** 63 - 1 and int(v["signed"]) <= certs.MAX_CS_PRICE


def test_mint_order_reference_hand_computed():
    """Mint's order (spec §5.5b step 3, R2), by hand: net + fee + conversion = amount in every case."""
    assert certs.mint_order(100_000_000) == (97_510_000, 501_990, 1_988_010)     # fee 0.5; 2 % of 99.5, swap 0.001 of it
    assert certs.mint_order(3_000_000) == (2_891_000, 50_059, 58_941)            # below 10 x conversionMin: the rate alone
    assert certs.mint_order(1_000_000_000) == (975_100_000, 5_019_900, 19_880_100)  # 2 % of 995 is just below conversionMax
    assert certs.mint_order(20_050_000) == (18_949_750, 101_250, 999_000)        # raised to conversionMin (n ≥ 10)
    assert certs.mint_order(100_000_000, blocked=True) == (100_000_000, 0, 0)    # no fee, no conversion
    assert certs.mint_order(100_000_000, to_is_genesis=True) == (99_500_000, 500_000, 0)  # N8
    assert certs.mint_order(40_000) == (0, 40_000, 0)                            # a deposit below the fee
    for a in (1, 40_000, 3_000_000, 20_050_000, 999_999_999, 1_000_000_000_000):
        for kw in ({}, {"blocked": True}, {"to_is_genesis": True}):
            assert sum(certs.mint_order(a, **kw)) == a


# ---- matrix plumbing (S12, N8) ---------------------------------------------------------------------
def test_matrix_declared_checks_only():
    assert [f.__name__ for f in checks.CHECKS] == checks.CHECK_NAMES == [
        "threshold_edge", "replay", "replay_same_block", "wrong_target", "stale_set", "lag", "before_genesis",
        "noncanonical", "superseded_seq"]
    r = checks.Row("Mint", "Token", lambda env: None, {"replay", "noncanonical"})
    p = checks.plan([r])
    assert len(p) == 9 and {c for _, c, runs in p if runs} == {"replay", "noncanonical"}
    with pytest.raises(ValueError):
        checks.Row("Mint", "Token", lambda env: None, {"replays"})
    with pytest.raises(ValueError):
        checks.Row("RelayerStatus", "Custody", lambda env: None, {"superseded_seq"})
    assert checks.plan([]) == []
