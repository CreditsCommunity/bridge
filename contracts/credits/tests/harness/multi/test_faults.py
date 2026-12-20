"""Relay faults across the ten contracts (plan Task 35; spec §12.1, §3.3 items 15, 20, 34, review M-1): fewer than T relayers online
move nothing and the bridge resumes; a certificate type that is withheld shows as a lag on its channel and nothing moves wrongly;
duplicates, reordering and replay change nothing; a skipped status or a withheld BandDay shows and recovers."""
from decimal import Decimal

import pytest

import certs
import contract as cm
from relay import invariants
from relay.sim import Faults, Fact
from relay.world import World

DAY = 86_400_000
U = 10 ** 6
ALICE = cm.key("m-alice")
SELLER = cm.key("m-seller")
EVM = "0x" + "22" * 20
PROVER = cm.key("m-prover")


def lag(w, channel):
    return invariants.alignment(w.b, w.vault)[channel]


def test_t_minus_1_offline_nothing_moves_then_resumes(deploy, clock):
    """Five relayers, T = 3: with two online (T - 1) no certificate reaches its threshold, nothing moves; with three back it flows."""
    w = World(deploy, clock, faults=Faults(colluders=[2, 3, 4], collude_types=tuple(certs_types())))
    w.vault.deposit(ALICE, 100)
    log = w.sim.pump()
    assert not [x for x in log if x.endswith(": applied")], log
    assert w.balance(ALICE) == 0
    w.check(settled=False)
    w.sim.colluders = [3, 4]                                  # T online again
    w.settle()
    assert w.balance(ALICE) > 0


def certs_types():
    return [t.split("(")[0] for t in certs.TYPES]


def test_withhold_mint_order_deposit_waits_in_mint(deploy, clock):
    w = World(deploy, clock, faults=Faults(withhold={"MintOrder"}))
    did = w.vault.deposit(ALICE, 100)
    w.settle(settled=False)
    assert w["Mint"].get("getMint", cm.L(did)).split("|")[1] == "1"           # recorded in Mint, order issued
    assert w["Mint"].get("getOrder", cm.L(did)) != ""
    assert w.balance(ALICE) == 0 and lag(w, "mintOrders") == "lag 1"
    w.sim.withhold = set()
    w.settle()
    assert w.balance(ALICE) > 0 and lag(w, "mintOrders") == "aligned"


def scenario(w, what):
    """Alice funded and the trigger of `what`; returns the channel that lags while the type is withheld."""
    if what == "MintOrder":
        w.vault.deposit(ALICE, 50)
        return "mintOrders"
    if what == "Burn":
        w["Token"].ok(ALICE, "burnForEvm", cm.D("20"), cm.S(EVM))
        return "burns"
    if what == "ExchangeCredit":
        w["Token"].ok(ALICE, "toExchange", cm.D("20"), cm.D("0.06"))
        return "credits"
    if what == "ExchangeDebits":
        w["Token"].ok(ALICE, "toExchange", cm.D("20"), cm.D("0.06"))
        return "debits"
    if what == "Mint":
        w.vault.deposit(ALICE, 50)
        return "mints"
    if what == "SignerSet":
        w.leave(w.b.relayers[4])
        return "sets"
    raise AssertionError(what)


@pytest.mark.parametrize("what", ["MintOrder", "Burn", "ExchangeCredit", "ExchangeDebits", "Mint", "SignerSet"])
def test_withhold_each_type_nothing_moves_wrongly(what, deploy, clock):
    w = World(deploy, clock)
    w.ask(SELLER, 1000, "0.05")
    w.vault.deposit(ALICE, 100)
    w.settle()
    w.sim.withhold = {what}
    ch = scenario(w, what)
    w.sim.withhold = {what}
    w.settle(settled=False)                                     # the invariants hold with the type withheld
    assert lag(w, ch).startswith("lag"), (what, invariants.alignment(w.b, w.vault))
    w.sim.withhold = set()
    w.settle()
    assert lag(w, ch) == "aligned"


def test_reorder_duplicate_replay_done_and_state_equal(deploy, clock):
    w = World(deploy, clock, faults=Faults(reorder=True, duplicate=True, replay=True))
    w.ask(SELLER, 1000, "0.05")
    w.vault.deposit(ALICE, 100, max_cs_price="0.06")
    w.settle()
    w["Token"].ok(ALICE, "burnForEvm", cm.D("20"), cm.S(EVM))
    w["Token"].ok(ALICE, "toExchange", cm.D("10"), cm.D("0.06"))
    log = w.settle()
    again = [x for x in log if "duplicate" in x or "replay" in x]
    assert again and not [x for x in again if x.endswith(" applied")], [x for x in again if x.endswith(" applied")]
    # every repeat answers done (or is counted received for a superseding record): never applied twice
    assert all(("error: done" in x or "received" in x or "error: " in x) for x in again)
    assert not [x for x in w.settle() if ": applied" in x]
    w.check()


def test_skipped_status_change_shows_misalignment(deploy, clock):
    """Decision 18: a status change the relayers skip leaves `statuses` lagging at its targets; once relayed it aligns."""
    from relay.bridge import Relayer
    w = World(deploy, clock, faults=Faults(withhold={"RelayerStatus"}))
    w.settle(settled=False)
    a = Relayer("fault-applicant")
    w.sim.watch(a)
    w.b.reg_env.apply(a)
    w.settle(settled=False)
    assert lag(w, "statuses").startswith("lag")
    w.sim.withhold = set()
    w.settle()
    assert lag(w, "statuses") == "aligned"


def test_band_day_withheld_band_frozen(deploy, clock):
    """§3.3 item 34: without the BandDay certificate the band does not move however much traded; with it, it does."""
    w = World(deploy, clock, faults=Faults(withhold={"BandDay"}))
    w.ask(SELLER, 100_000, "0.055")
    w.vault.deposit(ALICE, 400)
    w.settle()
    g = clock.now // DAY
    w["Token"].ok(ALICE, "toExchange", cm.D("110"), cm.D("0.06"))
    w.settle()
    clock.set((g + 1) * DAY + 3_600_000)
    w.settle(settled=False)
    assert Decimal(w["Exchange"].get("getMarket").split("|")[0]) == Decimal("0.05")
    assert int(w["Exchange"].get("getMarket").split("|")[3]) == g                      # the day has not rolled
    w.sim.withhold = set()
    w.settle()
    assert Decimal(w["Exchange"].get("getMarket").split("|")[0]) == Decimal("0.055")


def test_false_claim_before_bind_refused_then_applies(deploy, clock):
    """Review M-1: a FalseClaim for a key Bonds has not bound is refused `state` (the relayer cannot be slashed on a key it never
    bonded); once the key is bound and locked the same certificate applies."""
    from relay.bridge import Relayer
    w = World(deploy, clock)
    w.settle()
    a = Relayer("late-binder")
    w.sim.watch(a)
    rid = w.b.reg_env.apply(a)
    w.sim.inject(Fact("FalseClaim", [0, a.signer(0), 0, b"\x11" * 32, PROVER, clock.now], "", ("Bonds",)))
    w.sim.silent = set()
    f = w.sim.extra[-1]
    ans = w.sim.t.relay("Bonds", w.sim.cert(f, "Bonds"))
    assert ans.startswith("error: state"), ans
    assert w["Bonds"].get("getSlash", cm.L(0)) == ""
    w.b.bond(a)
    w["Bonds"].ok(a.node, "lockBond")
    ans = w.sim.t.relay("Bonds", w.sim.cert(f, "Bonds"))
    assert ans == "applied", ans
    assert w["Bonds"].get("getSlash", cm.L(0)) != ""


# ---- volume: the windows of 512 records, the credit table (plan Task 35b) -----------------------------------------------------

def crowd(prefix, n):
    return [cm.key(f"{prefix}-{i}") for i in range(n)]


def names(keys):
    return [cm.b58(k) for k in keys]


def give(w, frm, tos, amount):
    for t in tos:
        w["Token"].ok(frm, "transfer", cm.S(cm.b58(t)), cm.D(str(amount)))


def deposits(w, who, total):
    """Deposits of at most 900 csUSDC to `who` until `total` is reached."""
    left = total
    while left > 0:
        w.vault.deposit(who, min(900, left))
        left -= 900


def next_ids(w):
    return (int(w["Token"].get("getNextWithdrawalId")), w["Token"].channels()["credits:source"][0],
            int(w["Exchange"].get("getNextDebitId")))


def kept(w, getter, count, key=cm.L):
    return [i for i in range(count) if w[getter[0]].get(getter[1], key(i)) != ""]


def test_512_burns_512_credits_520_debits_one_minute(deploy, clock):
    """N2, C1 (spec §3.3 item 37, §12.1): inside one minute 520 burn requests, 512 credits and 500+ debits pass through; Token and
    Exchange keep the last 512 records, the older ones leave the getters, and they are certified all the same: from the relayers'
    archive (read at first sight), which the replay of the deployed source checks record for record. Every channel aligns."""
    w = World(deploy, clock)
    for _ in range(10):
        w.ask(SELLER, 1000, "0.05")
    deposits(w, ALICE, 3600)
    w.settle()
    buyers = crowd("m-buyer", 64)
    t0 = clock.now
    give(w, ALICE, buyers, 8)
    for half in range(2):
        for _ in range(260):
            w["Token"].ok(ALICE, "burnForEvm", cm.D("5"), cm.S(EVM))
        for b in buyers[32 * half:32 * half + 32]:
            for _ in range(8):
                w["Token"].ok(b, "toExchange", cm.D("1"), cm.D("0.06"))
        clock.advance(seconds=10)
        w.settle(wallets=names(buyers))
    assert clock.now - t0 < 60_000
    burns, credits, debits = next_ids(w)
    assert (burns, credits) == (520, 512 + 4) and debits > 512, (burns, credits, debits)       # 4: the deposits' own conversion credits
    assert [w["Token"].get("getBurn", cm.L(i)) for i in range(8)] == [""] * 8 and w["Token"].get("getBurn", cm.L(8)) != ""
    assert len(kept(w, ("Token", "getCredit"), credits)) == 512                # the 4 oldest closed credits left the getter
    assert w["Exchange"].get("getDebit", cm.L(debits - 513)) == "" and w["Exchange"].get("getDebit", cm.L(debits - 512)) != ""
    assert len(w["Custody"].get("getWithdrawalsFrom", cm.L(0), cm.I(100)).splitlines()) > 0
    assert int(w["Custody"].get("getNextWithdrawalId")) == 520                 # every request certified, the evicted ones too
    assert int(w["Token"].get("getDebits").split("|")[0]) == debits            # every debit applied in Token
    # the replay of the deployed bytes gives, record for record, what the relayers archived at first sight
    gone_b = list(range(8))
    gone_d = list(range(debits - 512))
    gone_c = [i for i in range(credits) if w["Token"].get("getCredit", cm.L(i)) == ""]
    assert len(gone_c) == 4
    for kind, ids in (("Burn", gone_b), ("ExchangeCredit", gone_c), ("Debit", gone_d)):
        rebuilt = w.sim.rebuild(kind, ids)
        assert sorted(rebuilt) == ids
        assert all(rebuilt[i].split("|")[:len(w.sim.texts[(kind, i)])] == w.sim.texts[(kind, i)] for i in ids), kind
    assert w.sim.replay_log == [("Burn", gone_b), ("ExchangeCredit", gone_c), ("Debit", gone_d)]   # the pumps needed no replay: the archive had them
    w.settle(wallets=names(buyers))


def fund_of(w):
    return Decimal(w["Token"].get("getAccounts").split("|")[3])


def open_credits(w):
    return int(w["Token"].get("getOpenCredits").split("|")[0])


def test_512_to_exchange_then_deposit(deploy, clock):
    """N1 (spec §5.5.2, §5.5.3): 512 credits are open (Exchange has not applied them: ExchangeCredit withheld); a deposit with a
    conversion is still minted and credited in full, its conversion becomes the 513th open credit; once Exchange hears the
    credits every one settles and I23 holds."""
    w = World(deploy, clock)
    for _ in range(10):
        w.ask(SELLER, 1000, "0.05")
    deposits(w, ALICE, 600)
    w.settle()                                                       # the deposit's own conversion credit is applied and closed
    w.sim.withhold = {"ExchangeCredit"}
    buyers = crowd("m-buyer", 64)
    give(w, ALICE, buyers, 8)
    for b in buyers:
        for _ in range(8):
            w["Token"].ok(b, "toExchange", cm.D("1"), cm.D("0.06"))
    w.settle(settled=False, wallets=names(buyers))
    assert open_credits(w) == 512 and lag(w, "credits") == "lag 512"
    carol = cm.key("m-carol")
    w.vault.deposit(carol, 100, max_cs_price="0.06")
    w.settle(settled=False, wallets=names(buyers + [carol]))
    net, fee, conv = certs.mint_order(100 * U)
    assert w.balance(carol) == Decimal(net) / U                                # credited, not refused by any table
    assert open_credits(w) == 513
    w.sim.withhold = set()
    w.settle(wallets=names(buyers + [carol]))
    assert open_credits(w) == 0 and Decimal(w["Token"].get("getAccounts").split("|")[1]) == 0
    assert lag(w, "credits") == "aligned" and lag(w, "debits") == "aligned"


def test_1000_to_exchange_fee_and_limit(deploy, clock):
    """R1, P2 (spec §5.5.2): every toExchange pays max(swapFee x amount, 0.05) to the buyback fund whether or not anything fills;
    a wallet is refused `limit` with 8 open credits, a wallet with an open credit at 768 open, anyone at 1,024; a refused call
    changes nothing. A deposit with a conversion at 1,024 open is credited with the conversion added to its net (N1)."""
    w = World(deploy, clock)
    deposits(w, ALICE, 1500)
    w.settle()                                                       # the deposits' conversion credits are applied and closed
    w.sim.withhold = {"ExchangeCredit"}
    old = crowd("m-old", 96)
    fresh = crowd("m-fresh", 256)
    give(w, ALICE, old, 8)
    give(w, ALICE, fresh, 1)
    f0 = fund_of(w)
    for b in old:
        for _ in range(8):
            w["Token"].ok(b, "toExchange", cm.D("1"), cm.D("0"))
    swap = Decimal(w["Token"].get("getParams").split("|")[2])
    f1 = fund_of(w)
    w["Token"].ok(ALICE, "toExchange", cm.D("100"), cm.D("0"))                          # swapFee x 100, above the minimum
    assert fund_of(w) - f1 == max(swap * 100, Decimal("0.05")) == swap * 100
    assert open_credits(w) == 769 and f1 - f0 == Decimal("0.05") * 768              # the minimum fee of every other one
    w["Token"].fails(old[0], "toExchange", cm.D("1"), cm.D("0"), prefix="limit")          # 8 open of its own
    w["Token"].fails(ALICE, "toExchange", cm.D("1"), cm.D("0"), prefix="limit")           # at 768 or more a wallet with an open credit
    for b in fresh[:255]:                                                              # a wallet with no open credit takes a reserved slot
        w["Token"].ok(b, "toExchange", cm.D("1"), cm.D("0"))
    assert open_credits(w) == 1024
    w["Token"].fails(fresh[255], "toExchange", cm.D("1"), cm.D("0"), prefix="limit")      # none left, a newcomer too
    assert fund_of(w) - f0 == Decimal("0.05") * 1023 + swap * 100
    w.settle(settled=False, wallets=names(old + fresh))
    carol = cm.key("m-carol")
    w.vault.deposit(carol, 100, max_cs_price="0.06")
    w.settle(settled=False, wallets=names(old + fresh + [carol]))
    net, fee, conv = certs.mint_order(100 * U)
    assert w.balance(carol) == Decimal(net + conv) / U and open_credits(w) == 1024      # the conversion joined the net
    w.sim.withhold = set()
    w.settle(wallets=names(old + fresh + [carol]))
    assert open_credits(w) == 0


# ---- the other withheld types, copy lag, windows and replay (plan Task 35b) ---------------------------------------------------

def test_withhold_vault_view_deposit_waits_view_stale(deploy, clock):
    """§3.3 item 20 for VaultView (it has no channel: the contracts' own held hour shows it): while it is withheld the held view
    of Token, Mint and Bonds stays at its hour, a deposit made since is still minted (Mint does not read the view), nothing moves wrongly;
    released, the view catches up."""
    w = World(deploy, clock, faults=Faults(withhold={"VaultView"}))
    w.settle()
    h0 = int(w["Token"].get("getVaultView").split("|")[0])
    clock.advance(hours=3)
    did = w.vault.deposit(ALICE, 100)
    w.settle(settled=False)
    for name in ("Token", "Mint", "Bonds"):
        assert int(w[name].get("getVaultView").split("|")[0]) == h0, name
    # Mint takes a deposit with no regard to the held view (it keeps its own window): the deposit is minted, the view is what stalls
    assert w.balance(ALICE) > 0 and w["Mint"].get("getMint", cm.L(did)) != ""
    w.sim.withhold = set()
    w.settle()
    for name in ("Token", "Mint", "Bonds"):
        assert int(w[name].get("getVaultView").split("|")[0]) == clock.now // 3_600_000, name


def test_copy_lag_counts_own_members_then_catches_up(deploy, clock):
    """§3.3 item 15 (D25): relayer 4 leaves and the new set reaches every copy but Token's. Token still counts relayer 4
    (its own members), the others do not: one VaultView signed by {0, 1, 4} is applied by Token and refused `signature` by Mint
    (T = 3 of its four); `alignment` shows `sets` lagging; once Token has the set the copies stand at one nonce."""
    w = World(deploy, clock, faults=Faults(withhold_to={("SignerSet", "Token")}))
    w.settle()
    w.leave(w.b.relayers[4])
    w.settle(settled=False)
    assert [int(w[n].get("getSignerSet", cm.L(-1)).split("|")[0]) for n in ("Token", "Mint", "Custody", "Gov")] == [0, 1, 1, 1]
    assert lag(w, "sets") == "lag 1"
    clock.advance(hours=1)
    view = w.vault.view(clock.now // 3_600_000)
    view[5] = 0                      # the vault's nonce before the set (the held views say 0): Token's copy is still at 0
    f = Fact("VaultView", view, "", ("Token", "Mint"), 3, (0,))
    cert = w.sim.cert(f, "Token", count=3, only=[0, 1, 4])
    assert w.sim.t.relay("Token", cert) == "applied"                       # Token counts relayer 4 still
    ans = w.sim.t.relay("Mint", cert)                                       # the same bytes, a copy that dropped it
    assert ans.startswith("error: signature"), ans
    w.sim.withhold_to = set()
    w.settle()
    assert lag(w, "sets") == "aligned"
    assert {int(w[n].get("getSignerSet", cm.L(-1)).split("|")[0]) for n in invariants.COPIES} == {1}


def test_never_delivered_record_out_of_window_stays_misaligned(deploy, clock):
    """Decision 18: Gov's decision 0 is never delivered to Token; later decisions slide Token's window of 256 proposal ids past it.
    It is then below the window: `getCertDone` answers `none` (not counted, not applied); delivered at last it is applied and
    answers `late`, but the receipt was forgotten, so the `decisions.token` ends stay apart (a lag that never closes).
    `stale` is shown on Exchange: a BandDay for a day at or below the held one."""
    w = World(deploy, clock, faults=Faults(withhold_to={("Decision", "Token", "0")}))
    w.settle()
    pid = w.govern("param", "bridgeFee", "0.04")                           # a lowering: applies at once
    assert pid == 0
    w.settle(settled=False)
    assert w["Token"].get("getCertDone", cm.S("Decision"), cm.S("0")) == "none" and lag(w, "decisions.token") == "lag 1"
    later = w.sim.cert(Fact("Decision", [300, 1, 1, certs.payload_hash("swapFee"), certs.payload_hash("0.0005"),
                                         clock.now], "swapFee|0.0005", ("Token",), 3, (300,)), "Token")
    assert w.sim.t.relay("Token", later) == "applied"                     # proposal 300 slides the window to 45..300
    assert w["Token"].get("getCertDone", cm.S("Decision"), cm.S("0")) == "none"     # below the window, never received
    w.sim.withhold_to = set()
    log = w.sim.pump()
    assert w["Token"].get("getCertDone", cm.S("Decision"), cm.S("0")) == "late", [x for x in log if x.startswith("Decision")]      # applied now, below the window
    a = invariants.alignment(w.b, w.vault)["decisions.token"]
    assert a != "aligned", a                                              # the receipt was forgotten: the ends differ for good
    # `stale` on Exchange: a BandDay of an old day no trade or certificate ever applied can never be applied nor counted
    today = clock.now // 86_400_000
    assert w["Exchange"].get("getCertDone", cm.S("BandDay"), cm.S(str(today - 70))) == "stale"


def test_bond_clear_withheld_by_n_minus_two_thirds_plus_1(deploy, clock):
    """§7.10 liveness table, §3.3 item 32: with seven relayers and one leaver the copy has six and `ceil(2N/3)` = 4: three silent
    relayers (N - 4 + 1) hold the leaver's BondClear and only that; everything else (a deposit) goes on; with two silent the other four
    sign it and the bond is released."""
    w = World(deploy, clock, n=7, faults=Faults(colluders=[4, 5, 6], collude_types=("BondClear",)))
    r = w.b.relayers[0]
    w.settle()
    w.leave(r)
    w.settle()
    clock.advance(hours=1)
    w.settle()
    log = w.advance(days=30, hours=2)
    assert any(x.startswith(f"BondClear {r.b58}:1 -> Bonds: error: signature") for x in log), log[-6:]
    assert w["Bonds"].get("getCertDone", cm.S("BondClear"), cm.S(f"{r.b58}:1")) == "none"
    w["Bonds"].fails(r.node, "withdrawBond", prefix="state")                          # no BondClear
    w.vault.deposit(ALICE, 100)                                                       # nothing else is held
    w.settle()
    assert w.balance(ALICE) > 0
    w.sim.colluders = [5, 6]                                                          # two silent: four sign
    log = w.sim.pump()
    assert f"BondClear {r.b58}:1 -> Bonds: applied" in log, log
    res = w["Bonds"].call(r.node, "withdrawBond")
    assert res["ok"]
    w.settle()


def test_burst_above_512_in_one_block_rebuilt_by_replay(deploy, clock):
    """Review M-3, spec §3.3 item 39: 600 burn requests inside one block, no relayer reading in between: Token shows the last
    512, the first 88 exist only in the call history. The simulator rebuilds them by replaying the deployed bytes from its checkpoint
    (relay/replay.py) and Custody takes all 600 in order, the strict channel `burns` aligned."""
    w = World(deploy, clock)
    deposits(w, ALICE, 3300)
    w.settle()
    for _ in range(600):
        w["Token"].ok(ALICE, "burnForEvm", cm.D("5"), cm.S(EVM))
    assert [w["Token"].get("getBurn", cm.L(i)) for i in (0, 87)] == ["", ""] and w["Token"].get("getBurn", cm.L(88)) != ""
    assert w.sim.replay_log == []
    log = w.settle()
    assert w.sim.replay_log == [("Burn", list(range(88)))]
    assert sum(1 for x in log if x.startswith("Burn ") and x.endswith("-> Custody: applied")) == 600
    assert int(w["Custody"].get("getNextWithdrawalId")) == 600
    rec = w["Custody"].get("getWithdrawal", cm.L(599)).split("|")
    assert rec[3] == EVM and Decimal(rec[6]) == Decimal("4.95")


def test_false_claim_evicted_before_signing_from_archive(deploy, clock):
    """Review M-2: Custody keeps its last false-claim records (the test build keeps 1 instead of 256: relayers' keys are few); the
    first is archived at first sight (the relayers' read), the second evicts it before anyone signs; the FalseClaim of the evicted one
    is signed from the archive, checked by the replay of Custody, and Bonds slashes both keys' wallets."""
    import cenv
    w = World(deploy, clock, patches={"Custody": ("static final int KEPT = 256;", "static final int KEPT = 1;")})
    w.settle()
    clock.advance(seconds=200)
    keys = [w.b.relayers[4].keys[0], w.b.relayers[3].keys[0]]
    w.sim.withhold = {"FalseClaim"}
    for i, k in enumerate(keys):
        wid = int(w["Custody"].get("getNextWithdrawalId")) + 64 + i
        sig = cenv.claim_sig(k, wid, 0, EVM, 7 * U)
        w["Custody"].ok(PROVER, "proveFalseSignature", *cenv.prove_args(wid, 0, EVM, 7 * U, sig))
        w.settle(settled=False)                                                       # the relayers read it: archived
    assert w["Custody"].get("getFalseClaim", cm.L(0)) == "" and w["Custody"].get("getFalseClaim", cm.L(1)) != ""
    assert ("FalseClaim", 0) in w.sim.texts
    assert w.sim.rebuild("FalseClaim", [0])[0].split("|") == w.sim.texts[("FalseClaim", 0)]      # the replay agrees with the archive
    w.sim.withhold = set()
    try:
        log = w.settle()
    except AssertionError:
        print("\n".join(w.sim.log[-40:]))
        raise
    assert "FalseClaim 0 -> Bonds: applied" in log and "FalseClaim 1 -> Bonds: applied" in log, log
    assert {w.bond(w.b.relayers[i])["slashId"] for i in (3, 4)} == {"0", "1"}


@pytest.mark.xfail(strict=True, reason="spec 7.11: a decision below the window whose (kind, key) seq is not above the last applied is `stale` "
                   "(never re-sent); Token answers `none` for every decision below the window that is not in its `late` list "
                   "(src/token/Outer.java:653-660), so relayers would re-send it for ever")
def test_decision_below_window_not_newer_answers_stale(deploy, clock):
    """Decision 18 and spec 7.11: Gov's decision 0 (bridgeFee, seq 1) never reaches Token; proposal 300 for the same (kind, key) with the
    same seq slides the window past it; delivered at last it is refused `done` (not newer) and `getCertDone` must say `stale`."""
    w = World(deploy, clock, faults=Faults(withhold_to={("Decision", "Token", "0")}))
    w.settle()
    assert w.govern("param", "bridgeFee", "0.04") == 0
    w.settle(settled=False)
    later = w.sim.cert(Fact("Decision", [300, 1, 1, certs.payload_hash("bridgeFee"), certs.payload_hash("0.03"),
                                         clock.now], "bridgeFee|0.03", ("Token",), 3, (300,)), "Token")
    assert w.sim.t.relay("Token", later) == "applied"
    w.sim.withhold_to = set()
    log = w.sim.pump()
    assert [x for x in log if x.startswith("Decision 0 -> Token")] == ["Decision 0 -> Token: error: done: decision seq not newer"]
    assert w["Token"].get("getCertDone", cm.S("Decision"), cm.S("0")) == "stale"
