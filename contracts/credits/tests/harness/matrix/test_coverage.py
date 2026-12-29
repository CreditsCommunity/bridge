"""Coverage of the certificate catalogue (plan Task 35, Task 6b carry): every (type, target) a contract receives has a matrix row,
every contract refuses the types it does not list, no row declares zero checks, and each manifest `types` list is exactly the
catalogue types the contract receives or emits (derived from the channel table of the multi-contract harness, spec §7.11)."""
import json
import pathlib
import re
import sys

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent.parent))      # tests/ for the relay package

import certs  # noqa: E402
import contract as cm  # noqa: E402
import test_cert_matrix as tm  # noqa: E402
from relay import invariants  # noqa: E402  (also puts the env directories on the path)

CONTRACTS = ["Token", "Mint", "Custody", "Bonds", "Exchange", "Attest", "Tally", "Rewards", "Gov", "Registry"]
CATALOGUE = [t.split("(")[0] for t in certs.TYPES]
CHANNEL_TYPE = {"mintOrders": "MintOrder", "burns": "Burn", "credits": "ExchangeCredit", "debits": "ExchangeDebits",
                "sets": "SignerSet", "falseClaims": "FalseClaim", "slashes": "Slashed", "statuses": "RelayerStatus",
                "conditionsDays": "ConditionsDay", "voteOutcomes": "VoteOutcome", "payouts": "Payout"}


def channel_type(ch):
    if ch in CHANNEL_TYPE:
        return CHANNEL_TYPE[ch]
    head = ch.split(".")[0]
    return {"flags": "RelayerFlag", "participation": "Participation", "decisions": "Decision"}[head]


def received():
    """{(type, contract)}: the channel targets, plus what travels outside a channel (the vault view, Mint's `mint`, the Payees,
    the band day, the bond clear, the bootstrap conditions) and the Genesis of every contract."""
    out = {(channel_type(ch), t) for ch, (_, targets) in invariants.CHANNELS.items() for t in targets}
    out |= {("VaultView", c) for c in ("Token", "Mint", "Bonds")}
    out |= {("Mint", "Mint"), ("Payees", "Rewards"), ("BandDay", "Exchange"), ("BondClear", "Bonds"),
            ("BootstrapConditions", "Registry")}
    out |= {("Genesis", c) for c in CONTRACTS}
    return out


def emitted():
    out = {(channel_type(ch), src) for ch, (src, _) in invariants.CHANNELS.items() if ch != "sets"}
    return out


def row_pairs():
    return {(r.type, re.sub(r"\(.*", "", r.target)) for _, r in tm.ROWS}


def manifest():
    m = json.load(open(HERE.parent.parent.parent / "manifest.json"))
    m = m.get("contracts", m)
    return {k.replace("CsUsdc", ""): c for k, c in m.items() if isinstance(c, dict) and c.get("types") is not None}


def test_every_type_target_pair_has_a_row():
    missing = sorted(received() - row_pairs() - {("Mint", "Token")})
    assert not missing, f"received (type, contract) pairs with no matrix row: {missing}"
    assert len(set(CATALOGUE)) == 21


def test_no_row_declares_zero_checks():
    assert all(r.checks for _, r in tm.ROWS)
    assert all(len(r.checks) >= 2 for _, r in tm.ROWS if r.type != "Mint" or r.target != "Token")


def test_manifest_types_cover_catalogue():
    man = manifest()
    assert sorted(man) == sorted(set(CONTRACTS) - {"Registry"} | {"Registry"})
    for name, c in man.items():
        expect = {t for t, n in (received() | emitted()) if n == name and t not in ("Genesis", "SignerSet")}
        assert set(c["types"]) == expect, f"{name}: manifest {sorted(c['types'])}, catalogue {sorted(expect)}"
        assert set(c["types"]) <= set(CATALOGUE)


def test_every_contract_refuses_unlisted_types(deploy, clock):
    """A certificate of a catalogue type the contract does not list is refused before anything else (`state`): nothing changes."""
    from relay.bridge import Bridge10
    b = Bridge10.up(deploy, clock, n=3)
    man = manifest()
    for name in CONTRACTS:
        c = b[name]
        listed = set(man[name]["types"]) | {"Genesis", "SignerSet"}
        before = c.get("getChannels")
        unlisted = sorted(set(CATALOGUE) - listed)
        assert unlisted
        for t in unlisted:
            r = c.call(b.submitter, "relay", cm.S(t), cm.S(""), cm.S(""), cm.S(""))
            assert not r["ok"] and cm.error_message(r["error"]).startswith("state"), (name, t, r.get("error"))
        assert c.get("getChannels") == before
