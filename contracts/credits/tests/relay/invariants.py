"""Cross-contract invariants of the multi-contract scenarios (plan Task 34; spec §10, §12.1).

    invariants.check(bridge, vault)        # after every pump: I1, I2, I5, I23, the copies, every channel aligned
    invariants.alignment(bridge)           # {channel: "aligned" | "lag <n>" | "alarm"}: the relayer's `alignment` command

`check(..., settled=False)` skips the checks that only hold once the relays have settled (copies at one nonce, every channel
aligned): a scenario that withholds a certificate on purpose calls it so, and asserts the alignment it expects itself.
"""
import json
from decimal import Decimal

import certs
import contract as cm

U = 10 ** 6
COPIES = ("Token", "Mint", "Custody", "Bonds", "Exchange", "Attest", "Tally", "Rewards", "Gov")

# channel -> (source contract(s), target contracts); decisions.<target> is Gov -> that contract
CHANNELS = {
    "mintOrders": ("Mint", ("Token",)),
    "burns": ("Token", ("Custody",)),
    "credits": ("Token", ("Exchange",)),
    "debits": ("Exchange", ("Token",)),
    "sets": ("Registry", COPIES),
    "falseClaims": ("Custody", ("Bonds",)),
    "slashes": ("Bonds", ("Registry", "Gov")),
    "statuses": ("Registry", ("Bonds", "Attest", "Tally", "Rewards")),
    "flags.token": ("Token", ("Registry",)),
    "flags.attest": ("Attest", ("Registry",)),
    "flags.tally": ("Tally", ("Registry",)),
    "flags.mint": ("Mint", ("Registry",)),
    "flags.rewards": ("Rewards", ("Registry",)),
    "conditionsDays": ("Attest", ("Registry",)),
    "voteOutcomes": ("Tally", ("Registry",)),
    "participation.attest": ("Attest", ("Rewards",)),
    "participation.mint": ("Mint", ("Rewards",)),
    "participation.tally": ("Tally", ("Rewards",)),
    "payouts": ("Rewards", ("Exchange",)),
    **{f"decisions.{t.lower()}": ("Gov", (t,)) for t in ("Token", "Custody", "Registry", "Attest", "Tally", "Bonds", "Mint",
                                                          "Rewards")},
}


def ends(bridge) -> dict:
    """{contract: {"<channel>:<role>": (count, acc hex)}} of every contract's getChannels."""
    return {n: bridge[n].channels() for n in bridge.contracts}


def alignment(bridge, vault=None) -> dict:
    """Each channel against its source end: "aligned" (equal count and acc at every target), "lag <n>" (a target has
    fewer records), "alarm" (equal counters, different accumulators, or more records than the source). `mints` (a target
    end only) is compared with the accumulator over the vault model's deposits when a vault is given."""
    e = ends(bridge)
    out = {}
    for ch, (src, targets) in CHANNELS.items():
        s = e[src].get(f"{ch}:source")
        if s is None:
            out[ch] = f"missing source end at {src}"
            continue
        worst = "aligned"
        for t in targets:
            r = e[t].get(f"{ch}:target")
            if r is None:
                worst = f"missing target end at {t}"
            elif r[0] == s[0] and r[1] != s[1] or r[0] > s[0]:
                worst = "alarm"
            elif r[0] < s[0] and worst == "aligned":
                worst = f"lag {s[0] - r[0]}"
        out[ch] = worst
    if vault is not None:
        recs = [(str(d), certs.struct_hash("Mint", [bridge.reg_key, d, v["to"], v["amount"], v["max_cs_price"], v["tx"]]))
                for d, v in sorted(vault.deposits.items())]
        n, a = certs.acc("mints", recs)
        got = e["Mint"].get("mints:target")
        out["mints"] = "aligned" if got and (got[0], bytes.fromhex(got[1][2:])) == (n, a) else (
            f"lag {n - got[0]}" if got and got[0] < n else "alarm")
    return out


# ---- readings ----------------------------------------------------------------------------------------------
def dec(text):
    return int(Decimal(str(text)) * U)


def accounts(bridge) -> dict:
    return dict(zip(("supply", "exchange", "dust", "fund", "residuals", "parked"),
                    (dec(v) for v in bridge["Token"].get("getAccounts").split("|"))))


def burns(bridge) -> list:
    """Token's kept burn requests as [(id, from b58, units)]."""
    out, i = [], 0
    n = int(bridge["Token"].get("getNextWithdrawalId"))
    while i < n:
        t = bridge["Token"].get("getBurnsFrom", cm.L(i), cm.I(100))
        for line in t.splitlines() if t else []:
            v = line.split("|")
            out.append((int(v[0]), cm.b58(bytes.fromhex(v[2][2:])), int(v[4])))
        i += 100
    return out


def holders(bridge, vault) -> set:
    """Every wallet that can hold csUSDC as far as the scenario shows: deposit recipients, burners, credit and debit wallets,
    the wallets the scenario registered in bridge.wallets."""
    w = set(cm.b58(d["to"]) for d in (vault.deposits.values() if vault else []))
    w |= {f for _, f, _ in burns(bridge)}
    for i in range(0, bridge["Token"].channels()["credits:source"][0], 100):       # a page lists only the kept ids of its 100
        t = bridge["Token"].get("getCreditsFrom", cm.L(i), cm.I(100))
        w |= {cm.b58(bytes.fromhex(l.split("|")[2][2:])) for l in (t.splitlines() if t else [])}
    for i in range(0, int(bridge["Exchange"].get("getNextDebitId")), 100):
        t = bridge["Exchange"].get("getDebitsFrom", cm.L(i), cm.I(100))
        w |= {l.split("|")[3] for l in (t.splitlines() if t else [])}
    w |= set(getattr(bridge, "wallets", ()))
    return w


def in_flight(bridge, vault) -> int:
    """Deposits whose mint order Token has not applied (not yet minted in Mint, or the order not yet relayed)."""
    total = 0
    for did, d in vault.deposits.items():
        if bridge["Token"].get("getCertDone", cm.S("MintOrder"), cm.S(str(did))) != "applied":
            total += d["amount"]
    return total


def custody_unclaimed(bridge, vault) -> int:
    total = 0
    n = int(bridge["Custody"].get("getNextWithdrawalId"))
    for i in range(n):
        if i in vault.claims:
            continue
        t = bridge["Custody"].get("getWithdrawal", cm.L(i))
        # Custody compacts its old records into bucket roots: the amount is the one its Burn certificate carried
        total += dec(t.split("|")[6]) if t else bridge.burn_units.get(i, 0)
    return total


def check_i1(bridge, vault):
    """I1 (spec §10 item 1): userUsdc = Token supply + Custody records not claimed on the vault + Token burn requests not yet
    in Custody + the deposits in flight (equality), so the bridge never owes more than the vault holds."""
    a = accounts(bridge)
    n_custody = int(bridge["Custody"].get("getNextWithdrawalId"))
    not_recorded = sum(u for i, _, u in burns(bridge) if i >= n_custody)
    owed = a["supply"] + custody_unclaimed(bridge, vault) + not_recorded
    flight = in_flight(bridge, vault)
    assert owed <= vault.user_usdc, f"I1: owed {owed} > userUsdc {vault.user_usdc}"
    assert owed + flight == vault.user_usdc, f"I1: owed {owed} + in flight {flight} != userUsdc {vault.user_usdc}"


def check_i2(bridge, vault):
    """I2: Mint records a deposit once and issues at most one order per id; Token applied only orders Mint issued."""
    for did in vault.deposits:
        minted = bridge["Mint"].get("getMint", cm.L(did))
        order = bridge["Mint"].get("getOrder", cm.L(did))
        applied = bridge["Token"].get("getCertDone", cm.S("MintOrder"), cm.S(str(did))) == "applied"
        assert bool(minted) or not order, f"I2: an order of deposit {did} without a mint record"
        assert not applied or bool(order) or bool(minted), f"I2: Token applied an order of deposit {did} Mint never issued"


def check_i5(bridge, vault):
    """I5: Σ balances (EXCHANGE included) + buybackFund + usdcDust + parked = totalSupply, over every holder the scenario
    shows (parked: the balances moved to a root and not taken back, spec §5.5.2; balanceOf does not count them)."""
    a = accounts(bridge)
    total = sum(dec(bridge["Token"].get("balanceOf", cm.S(w))) for w in sorted(holders(bridge, vault)))
    assert total + a["exchange"] + a["fund"] + a["dust"] + a["parked"] == a["supply"], \
        f"I5: balances {total} + exchange {a['exchange']} + fund {a['fund']} + dust {a['dust']} + parked {a['parked']} " \
        f"!= supply {a['supply']}"


def check_i23(bridge, vault):
    """I23: Token's EXCHANGE balance = Σ residuals of the open credits."""
    a = accounts(bridge)
    assert a["exchange"] == a["residuals"], f"I23: EXCHANGE {a['exchange']} != residuals {a['residuals']}"


def copy_nonces(bridge) -> dict:
    return {n: int(bridge[n].get("getSignerSet", cm.L(-1)).split("|")[0]) for n in COPIES}


def check_copies(bridge, vault):
    """Equal copy nonces (nine copies), equal to Registry's latest set and the vault's; and each copy's members hash, as
    the copy parses them, to the struct hash Registry recorded for that nonce (the producer's hashStruct is what the copies verify)."""
    nonces = copy_nonces(bridge)
    reg = json.loads(bridge["Registry"].get("getSignerSet", cm.L(-1)))
    assert set(nonces.values()) == {reg["nonce"]}, f"copies at {nonces}, Registry at {reg['nonce']}"
    if vault is not None:
        assert vault.signer_nonce == reg["nonce"], f"vault at {vault.signer_nonce}, Registry at {reg['nonce']}"
    for n in COPIES:
        nonce, _, members = bridge[n].get("getSignerSet", cm.L(-1)).split("|")
        ms = [certs.Member(a, certs.b58decode(node), e) for a, node, e in (m.split(":") for m in members.split(","))]
        h = "0x" + certs.struct_hash("SignerSet", certs.signer_set_values(int(nonce), ms, int(nonce) > 0)).hex()
        assert h == reg["hash"], f"{n}: the copy's set hashes to {h}, Registry recorded {reg['hash']}"


def check(bridge, vault, settled=True, *, wallets=None, alarms=()):
    """The invariants after a pump. settled=False skips the copies' nonces and the channel alignment."""
    if wallets:
        bridge.wallets = set(getattr(bridge, "wallets", ())) | set(wallets)
    check_i1(bridge, vault)
    check_i2(bridge, vault)
    check_i5(bridge, vault)
    check_i23(bridge, vault)
    if settled:
        check_copies(bridge, vault)
        a = alignment(bridge, vault)
        bad = {k: v for k, v in a.items() if v != "aligned" and not (k in alarms and v == "alarm")}
        assert not bad, f"channels not aligned: {bad}"
