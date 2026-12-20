#!/usr/bin/env python3
"""The ten Credits contracts on the private network of CreditsCommunity/node (ci/testnet/run.sh), plan Task 37, spec §12.2.

run.sh has no hook for outside scripts: the CI (.github/actions/credits-testnet) copies ci/testnet/tokens.py of its node checkout to
node_tokens.py and puts this file in its place, so run.sh with CONTRACTS=1 TOKENS=1 runs it as

    tokens.py <work_dir> <nodes> [--via N] [--json OUT] [--strict-api]

with $CREDITS_CONTRACTS (this repository's contracts/credits) and $CREDITS_NODE (the node checkout) in the environment.

It is the scenario of the multi-contract harness (tests/relay: Bridge10, RelaySim, VaultModel, invariants) over the node's API:
tests/relay/network_transport.py makes a deployed contract out of the wallet-signed transactions of the node, and the same
`scenario(env, rec)` runs in the executor harness (tests/harness/multi/test_network_scenario.py) with the executor as `env`, so
every line of it is checked against the contracts before the network sees it. The variant: EVM_CHAIN_ID 31337, USDC_TOKEN as on
Anvil, bonds of 1,000 CS (MIN_BOND 500, BOND_MIN_PAYMENT 100) so that the node wallet pays five founders; everything else is
the committed gen/ at HEAD (deploys built with tools/build.py --deploy form, verified with tools/verify_deploy.py).

The scenario (§12.2): wave 1 (Registry, Bonds), the five founders apply, bond and bind, conditions, activateBootstrap, wave 2
(Token, Mint, Custody, Exchange, Attest, Tally, Gov, Rewards) with SET0_HASH, each deploy checked on every node (a 1518 divergence is
the constants race N14: reported and re-run), verify_deploy.py on all ten, one Genesis relayed to the ten and getGenesis() equal
everywhere; the restart test (RESTART_AT) stops the last node and the flows below run while it resyncs with re-execution (item 1):
an ask, a deposit with conversion (two hops), a burn with its Burn relay, a buy through toExchange with its credit and debits,
deliverCs (item 2), one signature exchanged through `post` and read back with TransactionsGet (item 19), a proof of a false
signature in Custody with its FalseClaim, Slashed and the next SignerSet to nine copies, and (when UTC midnight is near enough)
the BandDay of the new day; then csUSDC balances in the token API against balanceOf (item 7), one state hash on all five nodes,
every channel aligned, the relay latencies (item 17) and the deploy fees (item 21).

Checks of kind consensus fail the run; token API and history reads are findings (they fail with --strict-api); info records facts.
"""
import argparse
import hashlib
import json
import os
import pathlib
import statistics
import sys
import time
from decimal import Decimal

# in the CI this file runs as node/ci/testnet/tokens.py: the repository's contracts/credits is $CREDITS_CONTRACTS there
CREDITS_DIR = pathlib.Path(os.environ.get("CREDITS_CONTRACTS") or pathlib.Path(__file__).resolve().parent.parent.parent)
TESTS = CREDITS_DIR / "tests"

CHAIN_ID = 31337
USDC_ANVIL = "0x5fbdb2315678afecb367f032d93f642f64180aa3"
VARIANT = {"EVM_CHAIN_ID": str(CHAIN_ID), "USDC_TOKEN": USDC_ANVIL, "BOND_INITIAL": "1000", "MIN_BOND": "500",
           "BOND_MIN_PAYMENT": "100"}
BOND = "1000"
EVM = "0x" + "22" * 20
EVIDENCE_UNITS = 500
DAY = 86_400_000
HOUR = 3_600_000
U = 10 ** 6
MIDNIGHT_WAIT_S = 75 * 60          # the BandDay waits for UTC midnight only when it is this near
PROOF_WAIT_S = 200                 # proofDepth: a claim against a record younger than this is not false yet


class Rec:
    """Checks and facts. With a node's Run (network) the checks are its; without one (the executor harness) a failed
    consensus check raises."""

    def __init__(self, run=None):
        self.run = run
        self.facts = {}
        self.log = []

    def check(self, ok, what, kind="consensus"):
        if self.run is not None:
            return self.run.check(ok, what, kind)
        print(f"[{kind}] {what}: {'ok' if ok else 'FAILED'}", flush=True)
        self.log.append({"kind": kind, "check": what, "ok": bool(ok)})
        assert ok or kind != "consensus", what
        return ok


def manifest_consts():
    m = json.load(open(CREDITS_DIR / "manifest.json"))
    return {n: c["consts"] for n, c in m["contracts"].items()}


def consts_of(name, extra=None):
    """The build constants of contract `name`: the variant's values for what it declares, then `extra` (REGISTRY_KEY, SET0_HASH)."""
    declared = manifest_consts()[name]
    out = {k: v for k, v in VARIANT.items() if k in declared}
    out.update(extra or {})
    return out


def patch_chain(chain_id, bond):
    """The harness modules know chain 137 and a bond of 100,000: point them at the variant. Returns the function that restores them."""
    from relay import bridge as rb      # first: it puts the harness directories on the path
    from relay import sim as rs
    import renv
    saved = (renv.CHAIN, rb.CHAIN, rs.CHAIN, rb.BOND, renv.Env.caller)
    renv.CHAIN = rb.CHAIN = rs.CHAIN = chain_id
    rb.BOND = bond

    def restore():
        renv.CHAIN, rb.CHAIN, rs.CHAIN, rb.BOND, renv.Env.caller = saved
    return restore


def claim_sig(key, wid, to, units, chain_id, vault):
    """cenv.claim_sig for another chain: the signature of `key` over Claim(wid, 0, to, units, 0, 0) in the vault's domain."""
    import cenv
    import eip712
    msg = eip712.claim_message(wid, 0, to, units, bytes(32), cenv.ZERO20)
    d = eip712.digest("Claim", msg, eip712.vault_domain(chain_id, vault))
    return "0x" + bytes(key.unsafe_sign_hash(d).signature).hex()


def stats(xs):
    xs = [x for x in xs if x is not None]
    if not xs:
        return None
    return {"n": len(xs), "min": round(min(xs), 1), "median": round(statistics.median(xs), 1), "max": round(max(xs), 1)}


class Net10:
    """The ten contracts, a vault model and the relay simulator (tests/relay/world.py, with the steps spelled out)."""

    def __init__(self, env, rec):
        from relay.bridge import Bridge10
        self.env, self.rec = env, rec
        self.b = Bridge10(self.deploy, env.clock, n=5, nkeys=6)
        self.vault = None
        self.sim = None

    def deploy(self, name, consts=None, patch=None):
        return self.env.deploy(name, consts_of(name, consts))

    def start_sim(self):
        from relay.sim import RelaySim
        from relay.vault_model import VaultModel
        self.vault = VaultModel(self.env.clock)
        self.sim = RelaySim(self.b, self.b.relayers, self.vault, transport=self.env.transport(self.b, self.vault))

    def __getitem__(self, name):
        return self.b[name]

    def settle(self, settled=True):
        from relay import invariants
        log = self.sim.pump()
        invariants.check(self.b, self.vault, settled)
        return log

    def balance(self, who):
        from relay.bridge import cm
        return Decimal(str(self.b["Token"].get("balanceOf", cm.S(cm.b58(who)))))


def usd(units):
    return Decimal(units) / U


def scenario(env, rec):
    """The whole of §12.2 on `env` (the network, or the executor harness for the same lines). Returns the facts."""
    restore = patch_chain(CHAIN_ID, BOND)
    try:
        return _scenario(env, rec)
    finally:
        restore()


def _scenario(env, rec):
    import certs
    import contract as cm
    from relay import invariants
    from relay.bridge import COPIES, CONTRACTS, WAVE1, WAVE2

    facts = rec.facts
    import renv
    n = Net10(env, rec)
    b = n.b
    renv.Env.caller = b.submitter      # Registry's conditions are relayed by the submitter's wallet (restored by scenario())
    alice, seller, carol = cm.key("m-alice"), cm.key("m-seller"), cm.key("m-carol")
    facts["variant"] = VARIANT

    # ---- funding: the wallets that send transactions ----------------------------------------------------------
    funding = ([(r.node, int(BOND) + 600) for r in b.relayers] + [(b.submitter, 4000), (alice, 400), (seller, 3600), (carol, 800)])
    rec.check(env.fund(funding), f"{len(funding)} wallets (five relayers, the submitter, three users) funded from the node wallet")

    # ---- wave 1, bootstrap, wave 2 -----------------------------------------------------------------------------
    print("wave 1: Registry and Bonds", flush=True)
    b.deploy_first_wave()
    env.clock_from(b["Registry"])
    rec.check(tuple(b.contracts) == WAVE1, "wave 1 deployed: Registry and Bonds")
    print("bootstrap: apply, bond, bind, conditions, activate", flush=True)
    b.bootstrap()
    state = json.loads(b["Registry"].get("getState"))["state"]
    rec.check(state == 2, f"activateBootstrap: Registry AwaitingVault (state {state})")
    bonds = [b["Bonds"].get("getBond", cm.S(r.b58)) for r in b.relayers]
    rec.check(all(t and Decimal(t.split("|")[4]) == Decimal(BOND) for t in bonds), f"five bonds of {BOND} CS bound in Bonds")
    print("wave 2: the eight others, SET0_HASH", flush=True)
    b.deploy_second_wave(b.set0_hash())
    rec.check(tuple(b.contracts) == WAVE1 + WAVE2 and len({c.address for c in b.contracts.values()}) == 10,
              "ten contracts at ten distinct addresses")
    env.verify_all(b, rec)

    # ---- Genesis to the ten ------------------------------------------------------------------------------------
    t0 = env.clock.now // HOUR * HOUR
    cert = b.genesis_cert(t0=t0)
    genesis = {}
    for name in ("Registry",) + COPIES:
        genesis[name] = env.timed(lambda name=name: b.contracts[name].relay(b.submitter, cert), "Genesis", name, "0")
    b._observe_gov()
    rec.check(set(genesis.values()) == {"applied"}, f"Genesis applied by the ten ({genesis})")
    hashes = b.genesis_hashes()
    rec.check(len(set(hashes.values())) == 1 and next(iter(hashes.values())).startswith("0x"),
              f"getGenesis() equal on the ten contracts ({next(iter(hashes.values()))[:18]}...)")
    per_node = {name: env.read_everywhere(b[name], "getGenesis") for name in CONTRACTS}
    rec.check(all(len(set(v.values())) == 1 for v in per_node.values()) and len({tuple(v.values())[0] for v in per_node.values()}) == 1,
              "getGenesis() equal on every node, for every contract", kind="consensus")
    rec.check(json.loads(b["Registry"].get("getState"))["state"] == 3, "Registry Normal after the Genesis")
    invariants.check_copies(b, None)
    facts["genesis_hash"] = next(iter(hashes.values()))
    facts["t0"] = t0

    n.start_sim()
    log = n.settle()
    facts["first_pump"] = log[:12]

    # ---- the restart test: the flows run while the last node resyncs ---------------------------------------------
    facts["restart"] = env.wait_restart()

    # ---- an ask, a deposit with conversion (two hops) -------------------------------------------------------------
    print("ask and the first deposit", flush=True)
    r = b["Exchange"].pay(seller, "3000", "ask|0.05")
    rec.check(r["ok"], f"the seller's ask of 3000 CS at 0.05 ({r['error']})")
    t_dep = time.time()
    did = n.vault.deposit(alice, 200, max_cs_price="0.06")
    log = n.settle()
    net, fee, conv = certs.mint_order(200 * U)
    rec.check(b["Mint"].get("getMint", cm.L(did)).startswith(f"{did}|1|"), f"hop one: Mint recorded deposit {did}")
    rec.check(certs.parse_fields("MintOrder", b["Mint"].get("getOrder", cm.L(did)))[2:5] == [net, fee, conv],
              f"Mint's order of deposit {did} is (net, fee, conversion) = ({net}, {fee}, {conv})")
    rec.check(any(x.startswith(f"MintOrder {did} -> Token: applied") for x in log), "hop two: Token applied the MintOrder")
    rec.check(n.balance(alice) == usd(net), f"Alice holds the net {usd(net)} csUSDC (got {n.balance(alice)})")
    rec.check(any(x.startswith("ExchangeCredit 0 -> Exchange: applied") for x in log), "the conversion credit reached Exchange")
    rec.check(any(x.startswith("ExchangeDebits 0 -> Token: applied") for x in log), "its debits came back to Token")
    rec.check(n.balance(seller) == usd(conv), f"the maker was paid the conversion {usd(conv)} csUSDC (got {n.balance(seller)})")
    claim0 = Decimal(b["Exchange"].get("getCsClaimable", cm.S(cm.b58(alice))))
    rec.check(claim0 == Decimal(conv) / U / Decimal("0.05"), f"Alice's CS claim from the conversion is {claim0}")
    rec.check(b["Token"].get("getCertDone", cm.S("MintOrder"), cm.S(str(did))) == "applied", "MintOrder done in Token")
    lat = {"mint": [], "mint_order": [], "credit": [], "debit": [], "burn": [], "false_claim": [], "set": []}
    env.latency(lat["mint"], t_dep, "Mint", "Mint", did)
    mint_ev = env.first(("Mint", "Mint", str(did)))
    if mint_ev:
        env.latency(lat["mint_order"], mint_ev["t1"], "MintOrder", "Token", did)
    cred_ev = env.first(("ExchangeCredit", "Exchange", "0"))
    if cred_ev:
        # the credit exists in Token when the MintOrder is applied; Exchange's debits go back after the credit is applied
        order_ev = env.first(("MintOrder", "Token", str(did)))
        if order_ev:
            env.latency(lat["credit"], order_ev["t1"], "ExchangeCredit", "Exchange", 0)
        deb = env.first_after("ExchangeDebits", "Token", cred_ev["t1"])
        if deb:
            lat["debit"].append(round(deb["t1"] - cred_ev["t1"], 1))
    rec.check(n.settle() == [], "a second pump submits nothing", kind="consensus" if not env.network else "info")

    # ---- a second deposit without conversion (more hop samples), a burn with its Burn relay -------------------------
    print("second deposit, burn", flush=True)
    t_dep2 = time.time()
    did2 = n.vault.deposit(carol, 20)
    n.settle()
    env.latency(lat["mint"], t_dep2, "Mint", "Mint", did2)
    ev = env.first(("Mint", "Mint", str(did2)))
    if ev:
        env.latency(lat["mint_order"], ev["t1"], "MintOrder", "Token", did2)
    before = n.balance(alice)
    wid = b["Token"].ok(alice, "burnForEvm", cm.D("50"), cm.S(EVM))
    t_burn = time.time()
    log = n.settle()
    rec.check(any(x.startswith(f"Burn {wid} -> Custody: applied") for x in log), f"Burn {wid} relayed to Custody")
    env.latency(lat["burn"], t_burn, "Burn", "Custody", wid)
    got = b["Custody"].get("getWithdrawal", cm.L(wid)).split("|")
    rec.check(got[0] == str(wid) and got[1] == "0" and Decimal(got[6]) == Decimal("49.95"),
              f"Custody's record of withdrawal {wid}: 49.95 net ({got})")
    rec.check(n.balance(alice) == before - 50, "Alice's balance fell by the burn")
    n.vault.claim(wid)
    n.settle()

    # ---- a buy through toExchange, deliverCs ------------------------------------------------------------------------
    print("toExchange buy and deliverCs", flush=True)
    before = n.balance(alice)
    seller_before = n.balance(seller)
    k = b["Token"].ok(alice, "toExchange", cm.D("110"), cm.D("0.06"))
    t_buy = time.time()
    log = n.settle()
    rec.check(any(x.startswith(f"ExchangeCredit {k} -> Exchange: applied") for x in log), f"ExchangeCredit {k} applied in Exchange")
    env.latency(lat["credit"], t_buy, "ExchangeCredit", "Exchange", k)
    cred = env.first(("ExchangeCredit", "Exchange", str(k)))
    deb = env.first_after("ExchangeDebits", "Token", cred["t1"]) if cred else None
    if deb:
        lat["debit"].append(round(deb["t1"] - cred["t1"], 1))
    rec.check(n.balance(alice) == before - 110, f"the buy debited 110 csUSDC (balance {n.balance(alice)})")
    paid = n.balance(seller) - seller_before
    rec.check(Decimal("109") < paid <= Decimal("110"), f"the maker was paid the fill ({paid} csUSDC, the swap fee is the fund's)")
    claim = Decimal(b["Exchange"].get("getCsClaimable", cm.S(cm.b58(alice))))
    rec.check(claim > claim0 + Decimal("2100"), f"Alice's CS claim after the buy: {claim}")
    got_cs = env.deliver(b, carol, alice, claim)
    rec.check(got_cs is None or claim - Decimal("0.000001") <= got_cs <= claim,
              f"deliverCs by Carol: Alice received the claim {claim} CS through the double of sendTransaction, never more, at most "
              f"0.000001 less (received {got_cs})")
    rec.check(Decimal(b["Exchange"].get("getCsClaimable", cm.S(cm.b58(alice)))) == 0, "Alice's claim is spent")
    facts["deliver"] = {"claim": str(claim), "received": None if got_cs is None else str(got_cs)}
    n.settle()

    # ---- one signature through post, read back with TransactionsGet (item 19) ---------------------------------------
    print("post and TransactionsGet", flush=True)
    env.post_roundtrip(b, rec)

    # ---- a withdrawal, a proof of a false signature in Custody, its FalseClaim -----------------------------------------
    print("withdrawal and a false claim", flush=True)
    wid2 = b["Token"].ok(alice, "burnForEvm", cm.D("20"), cm.S(EVM))
    t_burn = time.time()
    n.settle()
    env.latency(lat["burn"], t_burn, "Burn", "Custody", wid2)
    env.pause(PROOF_WAIT_S)                                              # proofDepth: a claim against a younger record is not false yet
    victim = b.relayers[4]
    import cenv
    from relay.bridge import VAULT
    sig = claim_sig(victim.keys[0], wid2, EVM, EVIDENCE_UNITS * U, CHAIN_ID, VAULT)
    fid = b["Custody"].ok(carol, "proveFalseSignature", *cenv.prove_args(wid2, 0, EVM, EVIDENCE_UNITS * U, sig))
    t_prove = time.time()
    rec.check(b["Custody"].get("getFalseClaim", cm.L(fid)).split("|")[1] == victim.signer(0), f"Custody holds the FalseClaim {fid} against relayer 4's key")
    log = n.settle()
    rec.check(f"FalseClaim {fid} -> Bonds: applied" in log, f"FalseClaim {fid} applied in Bonds")
    rec.check("Slashed 0 -> Registry: applied" in log and "Slashed 0 -> Gov: applied" in log, "Slashed 0 reached Registry and Gov")
    env.latency(lat["false_claim"], t_prove, "FalseClaim", "Bonds", fid)
    bond = dict(zip(n.sim.BOND_FIELDS, b["Bonds"].get("getBond", cm.S(victim.b58)).split("|")))
    rec.check(bond["slashId"] == "0", "relayer 4's bond is slashed (slash 0)")
    reg = json.loads(b["Registry"].get("getSignerSet", cm.L(-1)))
    rec.check(reg["nonce"] == 1 and victim.signer(0) not in reg["signers"], "the next signer set (nonce 1) leaves the slashed key out")
    rec.check(n.vault.signer_nonce == 1, "the vault model follows to signer set 1")
    copies = {x.split("-> ")[1].split(":")[0] for x in log if x.startswith("SignerSet 1 -> ") and x.endswith(": applied")}
    rec.check(copies == set(COPIES), f"SignerSet 1 applied by the nine copies ({sorted(copies)})")
    sets = [e for e in env.events() if e["type"] == "SignerSet" and e["key"] == "1" and e["answer"] == "applied"]
    slashed_ev = env.first(("Slashed", "Registry", "0"))
    if sets and slashed_ev:
        lat["set"].append(round(max(e["t1"] for e in sets) - slashed_ev["t1"], 1))
        facts["set_fee"] = str(sum(Decimal(e["fee"]) for e in sets))

    # ---- the BandDay of the new day (UTC midnight) ------------------------------------------------------------------------
    print("band day", flush=True)
    day = env.clock.now // DAY
    held = int(b["Exchange"].get("getMarket").split("|")[3])
    facts["band_day"] = {"day_before": day, "held_day": held}
    if held < day or env.wait_until((day + 1) * DAY + 90_000, MIDNIGHT_WAIT_S):     # held < day: UTC midnight passed since the Genesis
        log = n.settle()
        today = env.clock.now // DAY
        rec.check(any(x.startswith(f"BandDay {today} -> Exchange: applied") for x in log), f"BandDay {today} applied in Exchange", )
        market = b["Exchange"].get("getMarket").split("|")
        rec.check(int(market[3]) == today, f"the held band moved to day {today} (market {market[:4]})")
        facts["band_day"].update(applied=True, day_after=today, market=market[:4])
    else:
        facts["band_day"].update(applied=False, why=f"UTC midnight is {((day + 1) * DAY - env.clock.now) / 60000:.0f} min away (> "
                                                    f"{MIDNIGHT_WAIT_S // 60}): a BandDay needs the next UTC day")
        rec.check(False, f"BandDay not exercised: {facts['band_day']['why']}", kind="info")

    # ---- end checks -----------------------------------------------------------------------------------------------------
    n.settle()
    al = invariants.alignment(b, n.vault)
    facts["alignment"] = al
    rec.check(set(al.values()) == {"aligned"}, f"every channel aligned ({len(al)} channels)")
    facts["latency_s"] = {k: stats(v) for k, v in lat.items()}
    every = [x for v in lat.values() for x in v]
    facts["latency_all_s"] = stats(every)
    rec.check(bool(every), f"relay latencies recorded: {facts['latency_all_s']}", kind="info")
    env.final(b, n, rec, [alice, seller, carol])
    return facts


# ---- the executor harness as an env (tests/harness/multi/test_network_scenario.py) ---------------------------------------
class HarnessEnv:
    """The scenario on the executor harness: the clock moves by itself where the network waits."""
    network = False

    def __init__(self, deploy, clock):
        self._deploy, self.clock = deploy, clock
        self.timeline = []

    def deploy(self, name, consts):
        return self._deploy(name, consts)

    def transport(self, bridge, vault):
        from relay.sim import HarnessTransport
        return HarnessTransport(bridge, vault)

    def fund(self, targets):
        return True

    def clock_from(self, registry):
        pass

    def verify_all(self, b, rec):
        pass

    def timed(self, fn, type_, target, key):
        t0 = time.time()
        ans = fn()
        self.timeline.append({"type": type_, "target": target, "key": key, "answer": ans, "t0": t0, "t1": time.time(), "fee": "0"})
        return ans

    def read_everywhere(self, contract, method):
        return {1: contract.get(method)}

    def wait_restart(self):
        return {"skipped": "executor harness"}

    def events(self):
        return []

    def first(self, key):
        return None

    def first_after(self, type_, target, t):
        return None

    def latency(self, out, t_source, type_, target, key):
        pass

    def pause(self, seconds):
        self.clock.advance(seconds=seconds)

    def wait_until(self, ms, max_s):
        self.clock.set(ms)
        return True

    def deliver(self, b, caller, wallet, claim):
        import contract as cm
        r = b["Exchange"].call(caller, "deliverCs", cm.S(cm.b58(wallet)))
        assert r["ok"], r["error"]
        got = [Decimal(i) + Decimal(f) / Decimal(10 ** 18) for _, _, i, f in r.get("emitted") or []]
        return got[0] if got else None

    def post_roundtrip(self, b, rec):
        import contract as cm
        r0 = b.relayers[0]
        sig = "0x" + bytes(r0.keys[0].unsafe_sign_hash(hashlib.sha256(b"credits-post-test").digest()).signature).hex()
        rec.check(b["Registry"].call(r0.node, "post", cm.S("Genesis"), cm.S("net-post-1"), cm.S(sig))["ok"], "post of one signature")

    def final(self, b, n, rec, users):
        pass


# ---- the network as an env ---------------------------------------------------------------------------------------------------
class NetEnv:
    network = True

    def __init__(self, net, rec, args, commit):
        from relay.network_transport import NetClock, Watch
        self.net, self.rec, self.args, self.commit = net, rec, args, commit
        self.clock = NetClock(None)
        self._transport = None
        self.restart_node = int((os.environ.get("RESTART_NODES") or os.environ.get("TRUSTED_NODES") or str(args.nodes)).split()[0])
        self.watch = Watch(self.restart_node)
        self.watch.start()
        self.out = pathlib.Path(args.work) / "deploy-build"
        self.timeline = []
        self.start = time.time()
        self._deploy = net.deployer(commit, lambda name, consts: consts, str(self.out))

    def deploy(self, name, consts):
        return self._deploy(name, consts)

    def transport(self, bridge, vault):
        from relay.network_transport import NetworkTransport
        self._transport = NetworkTransport(bridge, vault, self.net)
        self.timeline = self._transport.events
        return self._transport

    def fund(self, targets):
        ok = self.net.fund_all(targets)
        self.net.facts["funded"] = [(self.net.keys.account(pk).name, c) for pk, c in targets]
        return ok

    def clock_from(self, registry):
        api = self.net.api

        def pool_time():
            return int(api.PoolListGet(0, 1).pools[0].time)

        def sample():
            # the contract's getTime() = max(getBlockchainTimeMills(), last time); as a getter (forgetNewState) it has no block to read the
            # time from on a real node (run 50670050105: "Credits Node error: Failure: "), so the newest block's time stands in for it
            if self.clock_getter:
                r = registry.contract.get("getTime")
                if r["ok"] and str(r["ret"]).lstrip("-").isdigit():
                    return int(r["ret"])
                self.clock_getter = False
                self.net.facts["clock_source"] = f"newest block time (getter getTime returned {r!r})"
                print(f"  clock: getTime getter unusable ({r!r}), using the newest block's time", flush=True)
            return pool_time()
        self.clock_getter = True
        self.net.facts["clock_source"] = "getter getTime"
        self.clock.sample = sample
        self.clock.sync()
        self.net.facts["clock_offset_ms"] = round(self.clock.offset)

    def verify_all(self, b, rec):
        ds = self.net.facts.get("deploys", {})
        for name, e in ds.items():
            rec.check(e.get("verify_deploy", {}).get("exit") == 0, f"verify_deploy.py: {name}'s classes, pointer source and address match the rebuild")
        fees = {n: e.get("fee_paid") for n, e in ds.items()}
        self.net.facts["deploy_fees"] = fees
        rec.check(len(fees) == 10, f"deploy fee of each contract recorded: {fees}", kind="info")

    def timed(self, fn, type_, target, key):
        b0 = self.net.balance(self.net.keys.key("m-submitter"))
        t0 = time.time()
        ans = fn()
        t1 = time.time()
        fee = b0 - self.net.balance(self.net.keys.key("m-submitter"))
        self.timeline.append({"type": type_, "target": target, "key": key, "answer": ans, "t0": t0, "t1": t1, "fee": str(fee)})
        return ans

    def read_everywhere(self, contract, method, *args, seconds=300):
        """The getter on every node; a node that is down (the restart) is asked until it answers."""
        out = {}
        for i in range(1, self.args.nodes + 1):
            deadline = time.time() + seconds
            while True:
                r = contract.contract.get(method, *args, node=i)
                if r["ok"] or time.time() >= deadline:
                    out[i] = r["ret"]
                    break
                time.sleep(5)
        return out

    def wait_restart(self, seconds=1800):
        """Legacy bridge_contract_net.py: the flows after the restart reach the restarted node through its sync (contract re-execution,
        §13.2 item 1): wait for run.sh to stop it (RESTART_AT) unless that has happened."""
        done = pathlib.Path(self.args.work) / "restart-done"
        node = self.restart_node
        if done.exists() or self.watch.went_down():
            print(f"n{node} already restarted or stopped: the flows below are not all part of its resync", flush=True)
            return {"wait": "already restarted", "node": node}
        print(f"waiting for the restart test to stop n{node} (RESTART_AT)", flush=True)
        t0 = time.time()
        while not self.watch.went_down() and not done.exists() and time.time() < t0 + seconds:
            time.sleep(2)
        self.restart_from = time.time()
        return {"wait": f"{time.time() - t0:.0f} s", "node": node, "down": self.watch.went_down()}

    def events(self):
        return self.timeline

    def first(self, key):
        type_, target, k = key
        for e in self.timeline:
            if e["type"] == type_ and e["target"] == target and e["key"] == k and e["answer"] == "applied":
                return e
        return None

    def first_after(self, type_, target, t):
        for e in self.timeline:
            if e["type"] == type_ and e["target"] == target and e["answer"] == "applied" and e["t1"] > t:
                return e
        return None

    def latency(self, out, t_source, type_, target, key):
        e = self.first((type_, target, str(key)))
        if e is not None:
            out.append(round(e["t1"] - t_source, 1))

    def pause(self, seconds):
        time.sleep(seconds)

    def wait_until(self, ms, max_s):
        """Sleep until block time `ms` when it is at most max_s away; False (nothing waited) otherwise."""
        wait = (ms - self.clock.now) / 1000
        if wait > max_s:
            return False
        print(f"waiting {wait:.0f} s for block time {ms}", flush=True)
        while self.clock.now < ms:
            time.sleep(5)
        return True

    def deliver(self, b, caller, wallet, claim):
        import contract as cm
        before = self.net.balance(wallet)
        r = b["Exchange"].call(caller, "deliverCs", cm.S(cm.b58(wallet)))
        self.rec.check(r["ok"], f"deliverCs of Alice's claim by Carol ({r['error']})")
        deadline = time.time() + 120
        while time.time() < deadline:
            d = self.net.balance(wallet) - before
            if d:
                return d
            time.sleep(3)
        return Decimal(0)

    def post_roundtrip(self, b, rec):
        import contract as cm
        from relay.network_transport import b58
        r0 = b.relayers[0]
        sig = "0x" + bytes(r0.keys[0].unsafe_sign_hash(hashlib.sha256(b"credits-post-test").digest()).signature).hex()
        key = "net-post-1"
        r = b["Registry"].call(r0.node, "post", cm.S("Genesis"), cm.S(key), cm.S(sig))
        rec.check(r["ok"], f"post of one signature to Registry ({r['error']})")
        net = self.net
        found, seen, last = None, 0, None
        deadline = time.time() + 120
        while time.time() < deadline and not found:
            for offset in range(0, 300, 100):
                try:
                    res = net.api.TransactionsGet(b["Registry"].contract.address, offset, 100)
                except Exception as e:
                    last = f"{type(e).__name__}: {e}"
                    break
                txs = res.transactions or []
                seen += len(txs)
                for t in txs:
                    sc = t.trxn.smartContract
                    if sc is not None and sc.method == "post" and any(net.plain(p) == sig for p in (sc.params or [])):
                        found = t
                        break
                if found or len(txs) < 100:
                    break
            if not found:
                time.sleep(5)
        info = {"found": found is not None, "transactions_seen": seen, "error": last}
        if found is not None:
            sc = found.trxn.smartContract
            info.update(source=b58(found.trxn.source), method=sc.method, params=[net.plain(p) for p in sc.params])
        net.facts["post_readback"] = info
        rec.check(found is not None, f"TransactionsGet returns the arguments of the post call (item 19): {info}", kind="api")

    def final(self, b, n, rec, users):
        import contract as cm
        net = self.net
        # the token API (item 7)
        token = b["Token"].contract.address
        want = {net.keys.account(u).name: Decimal(str(b["Token"].get("balanceOf", cm.S(cm.b58(u))))) for u in users}
        supply = Decimal(str(b["Token"].get("totalSupply")))

        def api_balances():
            out = {}
            for u in users:
                tb = net.api.TokenBalancesGet(u)
                got = {bytes(x.token): x.balance for x in (tb.balances or [])}
                out[net.keys.account(u).name] = got.get(token)
            return out

        # the node's token cache learns a holder from a standard transfer(String, amount) or transferFrom call (node api/src/tokens.cpp,
        # isTransfer / isTransferFrom, initiateHolder), never from a state change made by a relay: a wallet credited only by
        # MintOrder or ExchangeDebits is not listed (run 50672877481: m-seller and m-carol None, m-alice listed)
        deadline, seen = time.time() + 90, None
        while time.time() < deadline:
            seen = api_balances()
            if all(seen[k] is None or Decimal(seen[k]) == want[k] for k in want):
                break
            time.sleep(5)
        net.facts["token_api_balances"] = {k: None if v is None else str(v) for k, v in seen.items()}
        net.facts["balanceOf"] = {k: str(v) for k, v in want.items()}
        for k in want:
            if seen[k] is None:
                rec.check(True, f"TokenBalancesGet {k}: not listed (the node learns holders from transfer calls); balanceOf {want[k]}", kind="info")
            else:
                rec.check(Decimal(seen[k]) == want[k], f"TokenBalancesGet {k}: {seen[k]} = balanceOf {want[k]}", kind="api")
        info = net.api.TokenInfoGet(token)
        if info.status.code == 0:
            t = info.token
            net.facts["token_info"] = {"name": t.name, "code": t.code, "standard": t.tokenStandard, "totalSupply": t.totalSupply,
                                       "holders": t.holdersCount, "transfers": t.transfersCount}
            rec.check(t.totalSupply is not None and Decimal(t.totalSupply) == supply, f"TokenInfoGet totalSupply {t.totalSupply} = totalSupply {supply}", kind="api")
        else:
            rec.check(False, f"TokenInfoGet answers ({info.status.message!r})", kind="api")

        # the restart: run.sh lets the calls after it go, then every node's state
        done = pathlib.Path(self.args.work) / "restart-done"
        t0 = time.time()
        while not done.exists() and time.time() < t0 + 1200:
            time.sleep(5)
        downs = [e["t"] for e in self.watch.events if not e["up"]]
        down_at = downs[0] if downs else None
        in_resync = [c["label"] for c in net.calls if down_at and c["t"] >= down_at]
        net.facts["restart"] = {"node": self.restart_node, "events": self.watch.events, "restart_done": done.exists(),
                                "calls_after_the_node_went_down": len(in_resync)}
        rec.check(bool(in_resync), f"{len(in_resync)} calls were sent after n{self.restart_node} went down (they reached it through its sync)", kind="info")
        time.sleep(30)
        states = {}
        for name, c in b.contracts.items():
            st, agree = net.states(c.contract.address, 300)
            states[name] = st
            rec.check(agree, f"{name}: one state hash on all {self.args.nodes} nodes ({sorted(set(st.values()))})")
        net.facts["state_hash_per_node"] = states
        for u in users:
            per = {i: str(Decimal(str(v))) for i, v in self.read_everywhere(b["Token"], "balanceOf", cm.S(cm.b58(u))).items()}
            rec.check(set(per.values()) == {str(want[net.keys.account(u).name])}, f"balanceOf {net.keys.account(u).name} equal on every node ({per})")
        # events: fees and the timeline
        net.facts["relay_events"] = self.timeline
        net.facts["relay_fees"] = {}
        for e in self.timeline:
            if e["answer"] == "applied":
                net.facts["relay_fees"].setdefault(e["type"], []).append(e["fee"])
        net.facts["calls"] = len(net.calls)


# ---- the network main ---------------------------------------------------------------------------------------------------------
def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("work")
    parser.add_argument("nodes", type=int)
    parser.add_argument("--via", type=int, default=1)
    parser.add_argument("--json", default="")
    parser.add_argument("--strict-api", action="store_true")
    args = parser.parse_args()

    credits = os.environ["CREDITS_CONTRACTS"]
    node = os.environ["CREDITS_NODE"]
    sys.path[:0] = [os.path.join(credits, "tools"), os.path.join(node, "ci", "contracts")]
    sys.path.insert(0, str(TESTS))
    import build  # noqa: E402
    import deploy_tx  # noqa: E402
    from node_tokens import Run  # noqa: E402  the original ci/testnet/tokens.py, copied aside by the CI
    from relay.network_transport import Keys, NodeApi  # noqa: E402

    run = Run(args.nodes, args.strict_api, args.via)
    rec = Rec(run)
    keys = Keys(salt=hashlib.sha256(open(os.path.join(args.work, f"n{args.nodes}", "NodePrivate.txt"), "rb").read()).digest()).install()
    net = NodeApi(args.work, args.nodes, args.via, keys, build, deploy_tx, run=run)
    commit = build.head_commit()
    print(f"deployer: the wallet of n{args.nodes}, commit {commit}", flush=True)
    net.facts["commit"] = commit
    env = NetEnv(net, rec, args, commit)
    code = 0
    try:
        scenario(env, rec)
    except Exception as e:  # report what ran, then fail
        import traceback
        traceback.print_exc()
        run.check(False, f"the scenario ran to its end ({type(e).__name__}: {e})")
    out = {"facts": {**rec.facts, **net.facts}, "checks": run.log, "calls": net.calls}
    print(json.dumps(out["facts"], indent=1, default=str), flush=True)
    print(f"\n{run.failures} failures, {len(run.findings)} findings", flush=True)
    for f in run.findings:
        print("  " + f)
    for path in filter(None, [args.json, os.path.join(args.work, "bridge_net.json")]):
        with open(path, "w") as f:
            json.dump(out, f, indent=1, default=str)
    if run.failures and os.environ.get("CREDITS_FAIL_FAST") == "1":
        # run.sh would wait for its target sequence (about an hour more) before it reports tokens.py's failure: stop it now
        import subprocess
        print("scenario failed: stopping run.sh (CREDITS_FAIL_FAST)", flush=True)
        subprocess.run(["pkill", "-TERM", "-f", "ci/testnet/run.sh"])
    sys.exit(1 if run.failures else code)


if __name__ == "__main__":
    main()
