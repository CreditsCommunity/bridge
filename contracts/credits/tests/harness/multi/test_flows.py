"""Deposit, withdrawal and buy through the ten contracts with a relay simulator (plan Task 34; spec §8.1-§8.3, §12.1). Every
scenario calls invariants.check after every pump (World.settle)."""
from decimal import Decimal

import certs
import contract as cm
from relay.world import World

ALICE = cm.key("m-alice")
BOB = cm.key("m-bob")
SELLER = cm.key("m-seller")
EVM = "0x" + "22" * 20
U = 10 ** 6


def usd(units):
    return Decimal(units) / U


def emitted(r):
    return [(cm.b58(t) if isinstance(t, (bytes, bytearray)) else t, Decimal(i) + Decimal(f) / Decimal(10 ** 18))
            for _, t, i, f in r.get("emitted") or []]


def funded(deploy, clock, amount=100, price="0.06", **kw):
    """A world with SELLER's ask of 1,000 CS at 0.05 and a deposit of `amount` csUSDC to ALICE, settled."""
    w = World(deploy, clock, **kw)
    w.ask(SELLER, 1000, "0.05")
    did = w.vault.deposit(ALICE, amount, max_cs_price=price)
    w.settle()
    return w, did


def test_deposit_two_hops_with_conversion(deploy, clock):
    """A deposit of 100 csUSDC with maxCsPrice 0.06: Mint (hop one) records it and issues the order, the relayers carry the
    MintOrder to Token (hop two), Token credits the net to Alice and the conversion to EXCHANGE as a credit for Exchange, which
    fills an ask; its debits go back to Token: the maker is paid, Alice holds the CS claim."""
    w = World(deploy, clock)
    w.ask(SELLER, 1000, "0.05")
    did = w.vault.deposit(ALICE, 100, max_cs_price="0.06")
    log = w.settle()
    net, fee, conv = certs.mint_order(100 * U)
    # hop one: Mint records the deposit and its order; hop two: Token applies the order
    assert w["Mint"].get("getMint", cm.L(did)).startswith(f"{did}|1|")
    assert certs.parse_fields("MintOrder", w["Mint"].get("getOrder", cm.L(did)))[2:5] == [net, fee, conv]
    assert any(x.startswith(f"MintOrder {did} -> Token: applied") for x in log)
    assert w.balance(ALICE) == usd(net)
    # the conversion became credit 0 of kind 1, applied in Exchange; its debits paid the maker and left the rest nowhere
    assert any(x.startswith("ExchangeCredit 0 -> Exchange: applied") for x in log)
    assert any(x.startswith("ExchangeDebits 0 -> Token: applied") for x in log)
    assert w.balance(SELLER) == usd(conv)
    a = dict(zip(("supply", "exchange", "dust", "fund", "residuals"), w["Token"].get("getAccounts").split("|")))
    assert Decimal(a["supply"]) == 100 and Decimal(a["exchange"]) == 0 and Decimal(a["fund"]) == usd(fee)
    assert Decimal(w["Exchange"].get("getCsClaimable", cm.S(cm.b58(ALICE)))) == Decimal(conv) / U / Decimal("0.05")
    assert w["Token"].get("getCertDone", cm.S("MintOrder"), cm.S(str(did))) == "applied"
    # a duplicate delivery of everything answers nothing new: a second pump submits nothing
    assert w.settle() == []


def test_withdrawal_through_burn(deploy, clock):
    """Alice burns 50 csUSDC for an EVM address: Token records the burn request, the relayers carry the Burn (a majority) to
    Custody, whose record equals it, and the vault pays the claim: I1 holds at every step."""
    w, _ = funded(deploy, clock)
    before = w.balance(ALICE)
    wid = w["Token"].ok(ALICE, "burnForEvm", cm.D("50"), cm.S(EVM))
    w.check(settled=False)                                   # before the relays: the burn is in Token only, I1 counts it
    log = w.settle()
    assert any(x.startswith(f"Burn {wid} -> Custody: applied") for x in log)
    rec = w["Custody"].get("getWithdrawal", cm.L(wid)).split("|")
    assert rec[0] == str(wid) and rec[1] == "0" and rec[3] == EVM and Decimal(rec[6]) == Decimal("50") - Decimal("0.25")
    assert w.balance(ALICE) == before - 50
    w.vault.claim(wid)                                       # the vault pays Custody's record
    w.settle()
    assert w.vault.paid_claims()[0]["amount"] == 49_750_000


def test_buy_through_to_exchange(deploy, clock):
    """Alice buys CS with 10 csUSDC through Token's toExchange: the credit goes to Exchange (a majority), fills the ask, the debits
    pay the maker and the swap fee is the fund's; Alice then claims her CS in Exchange, which emits them."""
    w, _ = funded(deploy, clock)
    before = w.balance(ALICE)
    seller_before = w.balance(SELLER)
    k = w["Token"].ok(ALICE, "toExchange", cm.D("10"), cm.D("0.06"))
    w.check(settled=False)
    log = w.settle()
    assert any(x.startswith(f"ExchangeCredit {k} -> Exchange: applied") for x in log)
    fee = Decimal("0.05")                                    # max(swapFee x 10, 0.05): the minimum swap fee
    assert w.balance(ALICE) == before - 10
    assert w.balance(SELLER) == seller_before + (10 - fee)
    claim = Decimal(w["Exchange"].get("getCsClaimable", cm.S(cm.b58(ALICE))))
    assert claim > Decimal("39.94")
    r = w["Exchange"].call(ALICE, "claimCs")
    assert r["ok"] and emitted(r) == [(cm.b58(ALICE), claim)]
    w.settle()


def test_block_with_pending_mint_orders_credited_in_full(deploy, clock):
    """C-2 (spec §5.5.3): three deposits are minted in Mint with their fee and conversion, but their mint orders are held back;
    Gov blocks the bridge (a decision to Token, Mint, Bonds, Registry, Attest, Tally and Rewards); the orders reach Token while
    it is blocked and are credited in full to the depositors: no fee, no conversion, no credit to Exchange."""
    w = World(deploy, clock)
    w.ask(SELLER, 1000, "0.05")
    users = [cm.key(f"m-user-{i}") for i in range(3)]
    for u in users:
        w.vault.deposit(u, 100, max_cs_price="0.06")
    w.sim.withhold = {"MintOrder"}
    w.settle(settled=False)
    assert [w["Mint"].get("getOrder", cm.L(i)) != "" for i in range(3)] == [True] * 3
    assert all(w.balance(u) == 0 for u in users)
    pid = w.govern("block", wait=False)
    log = w.sim.pump()
    assert {t for x in log if x.startswith(f"Decision {pid} ->") for t in [x.split("-> ")[1].split(":")[0]]} == \
        {"Token", "Registry", "Attest", "Tally", "Bonds", "Mint", "Rewards"}
    assert w["Token"].get("getState").split("|")[1] == "1"                           # blocked
    w.sim.withhold = set()
    log = w.settle()
    assert [x for x in log if x.startswith("MintOrder")] == [f"MintOrder {i} -> Token: applied" for i in range(3)]
    assert [w.balance(u) for u in users] == [Decimal(100)] * 3                       # the whole amount, nothing converted
    a = w["Token"].get("getAccounts").split("|")
    assert Decimal(a[0]) == 300 and Decimal(a[1]) == 0 and Decimal(a[3]) == 0        # supply 300, EXCHANGE 0, fund 0
    assert w["Token"].get("getOpenCredits").split("|")[0] == "0"


def test_token_pause_300_deposits_then_unpause_all_credited(deploy, clock):
    """H-3: Token is paused by a relayer; 300 deposits are minted in Mint and their orders are refused `paused` by Token; once U relayers approve the unpause, every one of the 300
    orders is relayed again and credited, beyond Token's window of 256 too."""
    w = World(deploy, clock)
    nodes = [r.node for r in w.b.relayers]
    assert w["Token"].ok(nodes[0], "pause", cm.S("hold")) == "paused"
    users = [cm.key(f"m-user-{i}") for i in range(300)]
    for u in users:
        w.vault.deposit(u, 5)
    w.sim.withhold = {"MintOrder"}
    w.settle(settled=False)
    st = [w["Mint"].get("getMint", cm.L(i)).split("|")[1] for i in range(300)]
    assert st[:44] == ["2"] * 44 and st[44:] == ["1"] * 256                   # Mint keeps 256 records (the older are evicted)
    # a mint order sent while Token is paused is refused, and nothing is recorded
    sent = w.sim.t.relay("Token", w.sim.cert(next(f for f in w.sim.facts() if f.type == "MintOrder" and f.values[0] == 0), "Token"))
    assert sent.startswith("error: paused")
    n = len(w.b.relayers)
    approvals = max(2, -(-2 * n // 3))
    for i in range(approvals):
        r = w["Token"].ok(nodes[i], "approveUnpause", cm.L(1), cm.B(False))
    assert r == "unpaused"
    w.sim.withhold = set()
    log = w.settle()
    assert len([x for x in log if x.startswith("MintOrder") and x.endswith(": applied")]) == 300
    net = w.balance(users[0])
    assert Decimal("4.9") < net < 5 and all(w.balance(users[i]) == net for i in (1, 43, 44, 255, 256, 299))
    assert Decimal(w["Token"].get("getAccounts").split("|")[0]) == 300 * 5                     # the supply: net to the holders, the fee in the fund


def test_band_day_from_a_day_of_fills(deploy, clock):
    """§3.3 item 34: a day of fills in Exchange (a qualifying 110 csUSDC buy at 0.055), then the relayers derive the BandDay of the
    next day (certs.band_day from Exchange's accumulator and Gov's executed parameters), a majority applies it and the held band
    moves to the day's VWAP; with no trade the day after, the band holds."""
    w = World(deploy, clock)
    w.ask(SELLER, 100_000, "0.055")
    w.vault.deposit(ALICE, 400)                                   # 400 csUSDC, the conversion budget buys at 0.055 too
    w.settle()
    g = clock.now // 86_400_000
    k = w["Token"].ok(ALICE, "toExchange", cm.D("110"), cm.D("0.06"))
    log = w.settle()
    assert any(x.startswith(f"ExchangeCredit {k} -> Exchange: applied") for x in log)
    ref0, _, _, day0 = w["Exchange"].get("getMarket").split("|")[:4]
    assert int(day0) == g and Decimal(ref0) == Decimal("0.05")
    clock.set((g + 1) * 86_400_000 + 3_600_000)
    log = w.settle()
    assert any(x.startswith(f"BandDay {g + 1} -> Exchange: applied") for x in log), log[-5:]
    ref, floor, ceil, day = w["Exchange"].get("getMarket").split("|")[:4]
    assert int(day) == g + 1 and Decimal(ref) == Decimal("0.055")        # the VWAP of the qualifying fills of day g
    assert Decimal(floor) == Decimal("0.05225") and Decimal(ceil) == Decimal("0.066")
    # a day with no fills: the band continues from the held band (no qualifying day within bandIdleDays: no decay yet)
    clock.set((g + 2) * 86_400_000 + 3_600_000)
    w.settle()
    assert int(w["Exchange"].get("getMarket").split("|")[3]) == g + 2


def test_fault_mode_duplicates_reordering_and_a_silent_minority_change_nothing(deploy, clock):
    """§12.1 fault mode: every certificate submitted twice (the second answers `done` or is not counted twice), the order of
    submission reversed, and a minority of silent relayers (below the thresholds): the bridge settles to the same state and the
    channels align; with a majority silent a majority-threshold certificate waits (the channel shows its lag) and flows once they speak."""
    w = World(deploy, clock)
    w.sim.duplicate = True
    w.sim.reorder = True
    w.sim.silent = {4}                                          # one of five: T = 3 and the majority 3 are still reached
    w.ask(SELLER, 1000, "0.05")
    w.vault.deposit(ALICE, 100, max_cs_price="0.06")
    log = w.settle()
    assert any("duplicate" in x for x in log)
    assert w.balance(ALICE) > 0
    wid = w["Token"].ok(ALICE, "burnForEvm", cm.D("20"), cm.S(EVM))
    w.sim.silent = {2, 3, 4}                                    # a majority silent: Burn (a majority) cannot be certified
    w.sim.pump()
    w.check(settled=False)
    assert w["Custody"].get("getWithdrawal", cm.L(wid)) == ""
    assert "lag 1" == __import__("relay.invariants", fromlist=["x"]).alignment(w.b, w.vault)["burns"]
    w.sim.silent = set()
    w.settle()
    assert w["Custody"].get("getWithdrawal", cm.L(wid)) != ""
