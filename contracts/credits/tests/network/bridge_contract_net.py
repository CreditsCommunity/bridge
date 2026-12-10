#!/usr/bin/env python3
"""CsUsdcBridge on the private Credits network of CreditsCommunity/node (ci/testnet/run.sh), plan Task 20.

run.sh has no hook for outside scripts: the CI (.github/actions/credits-testnet) copies
ci/testnet/tokens.py of its node checkout to node_tokens.py and puts this file in its place, so
run.sh with CONTRACTS=1 TOKENS=1 runs it as

    tokens.py <work_dir> <nodes> [--via N] [--json OUT] [--strict-api]

The contract source is read from $BRIDGE_CONTRACT_SOURCE and deployed as the network variant
(tests/variants.py, VARIANT below: small bonds the node wallet can pay, the Anvil chain id). The
wallet of the last node (fund.py gave it 60,000 CS; nothing else signs with it once fund.py's load
is over) deploys it and funds 3 founders and 3 users (Alice, Bob, Carol); every key is derived from
that wallet, which run.sh generates for each run, and the Polygon keys are generated here: all of
them are throwaway test keys.

The scenario (§12.2), every transaction through node --via (TOKENS_VIA, default 1):
- Bootstrap: each founder pays its bond (`payable` `bond`) and applies with real eth-account Bind
  signatures (the contract's bindDigest compared first); conditions and participation attestations;
  activateBootstrap; link; a vault view;
- Bob asks 500 CS at 0.02 (`payable` `ask|0.02`);
- the script then waits for the restart test of run.sh (RESTART_AT) to stop the restarted node, so
  the calls below reach that node through its sync after the quick start, with contract
  re-execution (§13.2 item 1);
- a deposit of 100 approved by two founders (the conversion buys CS from Bob's ask), a failed
  approveMint and a failed burnForEvm (item 4), deliverCs by Carol for Alice (item 2: an amount with
  6 decimals through the double of sendTransaction), buy, claimCs, burnForEvm, a csUSDC transfer to
  a new holder;
- a malformed payment (`ask|x`): payable throws and the CS come back to Carol;
- Bob cancels his ask, sets a contract as his return address, and deliverCs for him fails (an
  emitted transfer to a contract fails the call): his CS stay claimable;
- the token API of node --via (tokens_cache=true) against balanceOf (item 7);
- once run.sh has let the calls after the restart go (restart-done), the contract state and the
  balances on every node.

Checks of kind consensus fail the run; token API mismatches are findings (they fail with
--strict-api); info records facts. Results: --json (tokens.json) and stdout (tokens.log).
"""
import argparse
import hashlib
import json
import os
import socket
import struct
import sys
import threading
import time
from decimal import Decimal

import base58
from thriftpy2.protocol import TBinaryProtocolFactory
from thriftpy2.utils import serialize

from contracts import CURRENCY_CS, SMART_MAX_FEE, TT_DEPLOY, TT_EXECUTE, deploy, invocation
from fund import MAX_FEE, Account, Client, api, balance, encode_max_fee, general, node_account, pack_inner_id, send
from node_tokens import Run, plain  # the original ci/testnet/tokens.py, copied aside by the CI

SOURCE = os.environ["BRIDGE_CONTRACT_SOURCE"]
TESTS = os.path.join(os.path.dirname(os.path.abspath(SOURCE)), "tests")
sys.path += [TESTS, os.path.join(TESTS, "harness")]   # appended: node's contracts.py and fund.py come first
import eip712  # noqa: E402  (tests/harness/eip712.py: eth-account reference, never the contract's code)
import variants  # noqa: E402
from eth_account import Account as EvmAccount  # noqa: E402
from eth_utils import keccak  # noqa: E402

CHAIN_ID = 31337
# The network variant (plan Decision 5): bond 1,000 CS so the node wallet pays 3 founders; MIN_BOND
# (the governance floor) and BOND_MIN_PAYMENT scaled alike; USDC_TOKEN as on Anvil (first deployment
# of the default account), never a vault or a recipient here.
VARIANT = {"EVM_CHAIN_ID": f"{CHAIN_ID}L", "BOND_INITIAL": "1000L", "MIN_BOND": "500L", "BOND_MIN_PAYMENT": "100L",
           "USDC_TOKEN": '"0x5fbdb2315678afecb367f032d93f642f64180aa3"'}
BOND = 1000
VERSION = "v1"
VAULT = "0x" + "11" * 20
ALICE_EVM = "0x" + "a1" * 20
DAY_MS = 86_400_000
HOUR_MS = 3_600_000
UF_TEXT = 1           # cs::trx_uf::ordinary::Text: the user data payable() receives
UF_TYPE_STRING = 2    # csdb::UserField::String
TX_TYPE_TRANSFER = 0
# A deploy pays by size (csnode/src/fee.cpp): the bridge (about 930 KB of source and byte code) is in
# the 768 KB - 1 MB level, 5,732.42 CS; above 1 MB, 5,732.42 CS per MB
DEPLOY_MAX_FEE = encode_max_fee(9000.0)
# Consensus::MaxTransactionSize (solver/src/consensus.cpp, 100 KiB; special order 26 changes it for
# consensus only): also the Thrift string limit of the node API (api/src/csconnector.cpp kStringLimit),
# so SmartContractCompile and TransactionFlow drop the connection on a longer source or deploy
MAX_TRANSACTION_SIZE = 100 * 1024

SINK = """import com.credits.scapi.v3.SmartContract;

import java.math.BigDecimal;

/** A contract wallet as a return address: CS emitted to it fail the emitting call. */
public class BridgeSink extends SmartContract {
    private int payments;

    public BridgeSink() {
        super();
    }

    public String payable(BigDecimal amount, byte[] userData) {
        payments++;
        return "ok";
    }

    public int getPayments() {
        return payments;
    }
}
"""


def b58(pk):
    return base58.b58encode(pk).decode()


def V_str(s):
    return general.Variant(v_string=str(s))


def V_dec(s):
    return general.Variant(v_big_decimal=str(s))


def V_long(i):
    return general.Variant(v_long=int(i))


def V_int(i):
    return general.Variant(v_int=int(i))


def usdc6(v):
    return f"{Decimal(str(v)):.6f}"


def amount_of(a):
    """A general.Amount (fraction in 10^-18) as a Decimal."""
    return Decimal(a.integral) + Decimal(a.fraction) / Decimal(10) ** 18


def exact_balance(client, pk):
    return amount_of(client.WalletBalanceGet(pk).balance)


# ---- payloads (tests/harness/bridge.py, without the executor harness) ---------------------------
def conditions_payload(ids, own):
    return ",".join(f"{i}:{'uuu' if i == own else '111'}" for i in sorted(ids))


def participation_payloads(day, keys):
    ks = sorted(set(bytes(k) for k in keys))
    list_hash = "0x" + keccak(b"".join(ks)).hex()
    count = max(1, (len(ks) + 63) // 64)
    return [f"{day}|{i}|{count}|{list_hash}|" + ",".join(b58(k) for k in ks[64 * i:64 * i + 64])
            for i in range(count)]


def link_payload(set_hash, cap="10000", daily="2000", price="0.02"):
    return f"{VAULT}|{CHAIN_ID}|{set_hash}|{usdc6(cap)}|{usdc6(daily)}|{usdc6(price)}"


def vault_payload(user_usdc, next_deposit, cap="10000", daily="2000", nonce=0):
    return f"{usdc6(user_usdc)}|{next_deposit}|{usdc6(cap)}|{usdc6(daily)}|{nonce}|0|0"


# ---- transactions -------------------------------------------------------------------------------
def smart_transaction(src, target, sci, tx_type, max_fee):
    """contracts.smart_transaction with a max fee of our own (the bridge deploy costs far more than 10 CS)."""
    code = serialize(sci, TBinaryProtocolFactory())
    payload = b"".join([
        pack_inner_id(src.next_inner_id), src.pk, target, struct.pack("<iQ", 0, 0),
        struct.pack("<H", max_fee), struct.pack("<B", CURRENCY_CS), struct.pack("<BI", 1, len(code)) + code,
    ])
    t = api.Transaction()
    t.id = src.next_inner_id
    t.source = src.pk
    t.target = target
    t.amount = general.Amount(integral=0, fraction=0)
    t.balance = general.Amount(integral=0, fraction=0)
    t.currency = CURRENCY_CS
    t.signature = src.sk.sign(payload).signature
    t.smartContract = sci
    t.fee = api.AmountCommission(commission=max_fee)
    t.timeCreation = int(time.time() * 1000)
    t.type = tx_type
    return t


def transfer_with_text(src, dst_pk, amount_int, text):
    """A CS transfer carrying a string user field 1 (probes/network/bridge_net.py)."""
    fields_for_sig = struct.pack("<BI", 1, len(text)) + text
    payload = b"".join([
        pack_inner_id(src.next_inner_id), src.pk, dst_pk, struct.pack("<iQ", amount_int, 0),
        struct.pack("<H", MAX_FEE), struct.pack("<B", CURRENCY_CS), fields_for_sig,
    ])
    t = api.Transaction()
    t.id = src.next_inner_id
    t.source = src.pk
    t.target = dst_pk
    t.amount = general.Amount(integral=amount_int, fraction=0)
    t.balance = general.Amount(integral=0, fraction=0)
    t.currency = CURRENCY_CS
    t.signature = src.sk.sign(payload).signature
    t.fee = api.AmountCommission(commission=MAX_FEE)
    t.timeCreation = int(time.time() * 1000)
    t.userFields = struct.pack("<BBIBI", 0, 1, UF_TEXT, UF_TYPE_STRING, len(text)) + text
    t.type = TX_TYPE_TRANSFER
    t.poolNumber = 0
    return t


def read_transaction(src, contract, method, params):
    sci = api.SmartContractInvocation(method=method, params=list(params), usedContracts=[], forgetNewState=True,
                                      smartContractDeploy=None, version=1)
    return api.Transaction(id=0, source=src.pk, target=contract, amount=general.Amount(integral=0, fraction=0),
                           balance=general.Amount(integral=0, fraction=0), currency=CURRENCY_CS, signature=bytes(64),
                           smartContract=sci, fee=api.AmountCommission(commission=SMART_MAX_FEE),
                           timeCreation=int(time.time() * 1000), type=TT_EXECUTE)


def port_of(i):
    return 9090 if i == 1 else 9100 + i


class Watch(threading.Thread):
    """Whether the API port of the restarted node answers, every 2 s: when it went away and came back."""

    def __init__(self, node):
        super().__init__(daemon=True)
        self.node = node
        self.events = []
        self.up = None

    def run(self):
        while True:
            try:
                with socket.create_connection(("127.0.0.1", port_of(self.node)), timeout=2):
                    up = True
            except OSError:
                up = False
            if up != self.up:
                self.events.append({"t": time.time(), "up": up})
                print(f"  [watch] n{self.node} API {'up' if up else 'DOWN'}", flush=True)
                self.up = up
            time.sleep(2)

    def went_down(self):
        return any(not e["up"] for e in self.events)


class Net:
    def __init__(self, args):
        self.args = args
        self.run = Run(args.nodes, args.strict_api, args.via)
        self.nodes = args.nodes
        self.api = Client(port_of(args.via), 300)
        self.clients = {i: Client(port_of(i), 20) for i in range(1, args.nodes + 1)}
        self.facts = {"variant": VARIANT}
        self.calls = []          # (time, label, status) of every transaction sent
        self.contract = None
        self.reader = None

    # -- contract calls --
    def call(self, who, method, *params, label=None, ok=True):
        """A contract call signed by who.Account; ok=True checks it succeeded, ok="prefix" that it failed
        with that contract error prefix. Returns (status, value, message)."""
        label = label or f"{who.name}.{method}"
        s, r, m = self.run.invoke(who, self.contract, method, list(params), label)
        self.calls.append({"t": time.time(), "label": label, "status": s})
        if ok is True:
            self.run.check(s == 0, f"{label} succeeds")
        elif ok:
            self.run.check(s != 0, f"{label} fails")
            self.run.check(ok in (m or ""), f"{label}: the API reports the contract error '{ok}: ...' "
                                            f"(message {(m or '').strip()[:160]!r})", kind="info")
        return s, r, m

    def get(self, method, *params, node=None, tries=12):
        """A getter (TransactionFlow with forgetNewState) on node (default --via)."""
        c = self.api if node is None else self.clients[node]
        last = None
        for _ in range(tries):
            try:
                r = c.TransactionFlow(read_transaction(self.reader, self.contract, method, params))
                if r.status.code == 0 and r.smart_contract_result is not None:
                    return plain(r.smart_contract_result)
                last = r.status.message
            except Exception as e:  # a node coming back after the restart
                last = f"{type(e).__name__}: {e}"
            time.sleep(5)
        raise RuntimeError(f"getter {method} on node {node or self.args.via}: {last}")

    def getj(self, method, *params, node=None):
        return json.loads(self.get(method, *params, node=node))

    def dec(self, method, *params, node=None):
        return Decimal(str(self.get(method, *params, node=node)))

    def wait_for(self, what, fn, seconds=180):
        deadline = time.time() + seconds
        while True:
            try:
                v = fn()
            except Exception as e:
                v = None
                print(f"  wait {what}: {type(e).__name__}: {e}", flush=True)
            if v or time.time() >= deadline:
                return v
            time.sleep(5)

    # -- payments --
    def pay(self, who, amount_int, text, label):
        last = self.api.WalletTransactionsCountGet(who.pk).lastTransactionInnerId or 0
        who.next_inner_id = int(last) + 1
        r = self.api.call("TransactionFlow", transfer_with_text(who, self.contract, amount_int, text.encode()),
                          retry=False)
        value = plain(r.smart_contract_result) if r.smart_contract_result is not None else None
        print(f"  {label}: status {r.status.code} {(r.status.message or '').strip()[:160]!r}, returned {value!r}",
              flush=True)
        self.calls.append({"t": time.time(), "label": label, "status": r.status.code})
        return r.status.code, value, r.status.message or ""

    def accounts(self):
        """getAccounts with the ledger identities of §10 I5 (exact, with usdcDust) and I4 (sum of CS)."""
        a = self.getj("getAccounts")
        d = {k: Decimal(v) for k, v in a.items()}
        self.run.check(d["balances"] + d["bidEscrow"] + d["fund"] + d["usdcDust"] == d["supply"], f"I5 holds ({a})")
        cs = (d["csClaimable"] + d["asksEscrow"] + d["bidFilledCs"] + d["bonds"] + d["bondDeposits"] + d["reserve"]
              + d["rewards"] + d["dust"])
        self.run.check(cs == d["csLiabilities"], "I4: the CS accounts add up to csLiabilities")
        return d


def deploy_big(net, master, name, source):
    """contracts.deploy with the deploy fee of a large contract; waits longer for it to land."""
    c = net.api
    if len(source.encode()) > MAX_TRANSACTION_SIZE:
        # the API's Thrift protocol refuses a longer string and drops the connection (CI run 48632229939)
        net.facts["deploy"] = {"source_bytes": len(source.encode()), "limit": MAX_TRANSACTION_SIZE}
        net.run.check(False, f"{name}: the source alone ({len(source.encode())} bytes) is above the node's "
                             f"transaction size limit ({MAX_TRANSACTION_SIZE} bytes, Consensus::MaxTransactionSize): "
                             f"the API refuses SmartContractCompile and consensus would refuse the deploy")
        return None
    deadline = time.time() + 600
    while True:
        compiled = c.SmartContractCompile(source)
        if compiled.status.code == 0 or time.time() >= deadline or "socket" not in (compiled.status.message or ""):
            break
        print(f"compile {name}: executor not reachable yet ({compiled.status.message!r}), retrying", flush=True)
        time.sleep(10)
    if compiled.status.code != 0:
        sys.exit(f"compile {name} FAILED: {compiled.status.message}")
    last = c.WalletTransactionsCountGet(master.pk).lastTransactionInnerId or 0
    master.next_inner_id = int(last) + 1
    code = b"".join(bco.byteCode for bco in compiled.byteCodeObjects)
    address = hashlib.blake2s(master.pk + master.next_inner_id.to_bytes(6, "little") + code).digest()
    sci = invocation(deploy=api.SmartContractDeploy(sourceCode=source, byteCodeObjects=compiled.byteCodeObjects,
                                                    hashState="", tokenStandard=compiled.tokenStandard, lang=0))
    t = smart_transaction(master, address, sci, TT_DEPLOY, DEPLOY_MAX_FEE)
    size = len(serialize(t, TBinaryProtocolFactory()))
    before = exact_balance(c, master.pk)
    try:
        result = c.call("TransactionFlow", t, retry=False)
        status, message = result.status.code, result.status.message or ""
    except Exception as e:  # the API stopped waiting: the deploy may still land
        status, message = None, f"{type(e).__name__}: {e}"
    print(f"deploy {name} {b58(address)} ({size} bytes, {len(code)} of byte code, token standard "
          f"{compiled.tokenStandard}): status {status} {message[:200]!r}", flush=True)
    net.facts["deploy"] = {"address": b58(address), "transaction_bytes": size, "byte_code": len(code),
                           "token_standard": compiled.tokenStandard, "status": status, "message": message[:300]}
    if status not in (0, None):
        return None
    deadline = time.time() + 600
    while time.time() < deadline:
        if c.SmartContractGet(address).status.code == 0:
            net.facts["deploy"]["deployer_paid"] = str(before - exact_balance(c, master.pk))
            return address
        time.sleep(5)
    return None


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("work")
    parser.add_argument("nodes", type=int)
    parser.add_argument("--via", type=int, default=1)
    parser.add_argument("--json", default="")
    parser.add_argument("--strict-api", action="store_true")
    args = parser.parse_args()
    net = Net(args)
    run = net.run
    try:
        scenario(net, args)
    except Exception as e:  # report what ran, then fail
        import traceback
        traceback.print_exc()
        run.check(False, f"the scenario ran to its end ({type(e).__name__}: {e})")
    print(json.dumps(net.facts, indent=1, default=str), flush=True)
    print(f"\n{run.failures} failures, {len(run.findings)} findings", flush=True)
    for f in run.findings:
        print("  " + f)
    if args.json:
        with open(args.json, "w") as f:
            json.dump({"facts": net.facts, "checks": run.log, "calls": net.calls}, f, indent=1, default=str)
    sys.exit(1 if run.failures else 0)


def scenario(net, args):
    run = net.run
    facts = net.facts
    restart_node = int((os.environ.get("RESTART_NODES") or os.environ.get("TRUSTED_NODES") or str(args.nodes)).split()[0])
    watch = Watch(restart_node)
    watch.start()

    master = node_account(args.work, args.nodes)
    master.name = "master"
    print(f"deployer: the wallet of n{args.nodes}, {b58(master.pk)}", flush=True)

    def wallet(label):
        a = Account(hashlib.sha256(master.pk + b"bridge " + label.encode()).digest())
        a.name = label
        return a

    founders = [wallet(f"founder{i}") for i in range(3)]
    for i, f in enumerate(founders):
        f.csreturn = hashlib.sha256(master.pk + f"bridge founder{i} csreturn".encode()).digest()
        f.evm_wallet = EvmAccount.create()      # throwaway keys of this run
        f.evm_signer = EvmAccount.create()
        f.url = f"https://founder{i}.relayer.test"
        f.node_api = f"127.0.0.1:{9100 + i}"
    alice, bob, carol = wallet("alice"), wallet("bob"), wallet("carol")
    net.reader = master

    # ---- funding ---------------------------------------------------------------------------------
    funding = [(f, BOND + 200) for f in founders] + [(alice, 100), (bob, 700), (carol, 200)]
    master.next_inner_id = None
    for who, amount in funding:
        ok, message = send(net.api, master, who.pk, amount)
        print(f"fund {who.name} {b58(who.pk)[:8]} with {amount}: {'ok' if ok else 'FAILED ' + str(message)}",
              flush=True)
    funded = net.wait_for("funding", lambda: all(balance(net.api, w.pk) >= a for w, a in funding), 300)
    run.check(bool(funded), "3 founders and 3 users funded from the node wallet")

    # ---- deploy ------------------------------------------------------------------------------------
    with open(SOURCE) as f:
        source = variants.with_constants(f.read(), VARIANT)
    contract = deploy_big(net, master, "CsUsdcBridge", source)
    if contract is None:
        run.check(False, "CsUsdcBridge (network variant) deployed")
        return
    net.contract = contract
    facts["contract"] = b58(contract)
    sink = deploy(net.run.client(), master, "BridgeSink", SINK)
    facts["sink"] = b58(sink)
    run.check(net.get("getSymbol") == "csUSDC" and net.getj("getState")["state"] == "Bootstrap",
              "CsUsdcBridge answers on node --via: csUSDC, Bootstrap")

    # ---- bonds and applications --------------------------------------------------------------------
    print("bonds and applications", flush=True)
    for f in founders:
        s, r, m = net.pay(f, BOND, "bond", f"{f.name} pays its bond")
    paid = net.wait_for("bond deposits", lambda: Decimal(net.getj("getAccounts")["bondDeposits"]) == 3 * BOND)
    run.check(bool(paid), f"3 bond deposits of {BOND} CS recorded")
    for f in founders:
        nonce = int(net.get("getApplyNonce", V_str(b58(f.pk))))
        w, sg = f.evm_wallet.address.lower(), f.evm_signer.address.lower()
        msg = eip712.bind_message(f.pk, w, sg, f.csreturn, CHAIN_ID, contract, nonce)
        dom = eip712.bind_domain(CHAIN_ID)
        ref = "0x" + eip712.digest("Bind", msg, dom).hex()
        got = net.get("bindDigest", V_str(b58(f.pk)), V_str(w), V_str(sg), V_str(b58(f.csreturn)), V_long(nonce))
        run.check(got == ref, f"{f.name}: the contract's Bind digest is eth-account's (nonce {nonce})")
        wsig = "0x" + eip712.sign(f.evm_wallet.key, "Bind", msg, dom).hex()
        ssig = "0x" + eip712.sign(f.evm_signer.key, "Bind", msg, dom).hex()
        s, r, m = net.call(f, "applyRelayer", V_str(w), V_str(sg), V_str(b58(f.csreturn)), V_str(f.url),
                           V_str(f.node_api), V_str(VERSION), V_str(wsig), V_str(ssig), label=f"{f.name}.applyRelayer")
        f.id = r
    rels = net.getj("getRelayers")
    run.check(len(rels) == 3 and all(x["status"] == "Applied" for x in rels), "3 relayers Applied")
    ids = [f.id for f in founders]

    # ---- attestations, activateBootstrap, link, vault ---------------------------------------------
    print("attestations and activation", flush=True)
    today = int(net.get("getTime")) // DAY_MS
    for f in founders:
        net.call(f, "attest", V_long(today), V_str("conditions"), V_str(conditions_payload(ids, f.id)), V_str(VERSION),
                 label=f"{f.name} attests conditions")
    for f in founders:
        for chunk in participation_payloads(today - 1, [g.pk for g in founders]):
            net.call(f, "attest", V_long(today - 1), V_str("participation"), V_str(chunk), V_str(VERSION),
                     label=f"{f.name} attests participation")
    net.call(founders[0], "activateBootstrap")
    st = net.getj("getState")
    run.check(st["state"] == "AwaitingVault", f"activateBootstrap: AwaitingVault (got {st['state']})")
    set0 = net.getj("getSignerSet", V_long(0))
    rs = sorted(founders, key=lambda f: f.evm_signer.address.lower())
    ref = "0x" + eip712.signer_set_struct(0, [f.evm_signer.address.lower() for f in rs], [f.pk for f in rs],
                                          [f.evm_wallet.address.lower() for f in rs], [], False).hex()
    run.check(set0["hash"] == ref, "signer set 0 hash is eth-account's")
    payload = link_payload(set0["hash"])
    _, r0, _ = net.call(founders[0], "attest", V_long(0), V_str("link"), V_str(payload), V_str(VERSION),
                        label="founder0 attests link")
    _, r1, _ = net.call(founders[1], "attest", V_long(0), V_str("link"), V_str(payload), V_str(VERSION),
                        label="founder1 attests link")
    run.check((r0, r1) == ("pending 1", "accepted"), f"link accepted at 2 of 3 founders ({r0!r}, {r1!r})")
    run.check(net.getj("getState")["state"] == "Normal", "state Normal after the link")
    hour = int(net.get("getTime")) // HOUR_MS
    vp = vault_payload("100", 1)
    _, r0, _ = net.call(founders[0], "attest", V_long(hour), V_str("vault"), V_str(vp), V_str(VERSION),
                        label="founder0 attests the vault view")
    _, r1, _ = net.call(founders[1], "attest", V_long(hour), V_str("vault"), V_str(vp), V_str(VERSION),
                        label="founder1 attests the vault view")
    run.check(r1 == "accepted" and net.getj("getVaultView")["nextDepositId"] == 1,
              f"vault view accepted at T = 2 ({r0!r}, {r1!r})")

    # ---- an ask ------------------------------------------------------------------------------------
    s, r, m = net.pay(bob, 500, "ask|0.02", "bob asks 500 CS at 0.02")
    asks = net.wait_for("Bob's ask", lambda: [a for a in net.getj("getAsks", V_int(10)) if a["owner"] == b58(bob.pk)])
    run.check(bool(asks) and asks[0]["remaining"] == "500.000000", f"Bob's ask in the book ({asks})")
    ask_id = asks[0]["id"] if asks else -1
    net.accounts()

    # ---- the restart test ---------------------------------------------------------------------------
    restart_done = os.path.join(args.work, "restart-done")
    if os.path.exists(restart_done) or watch.went_down():
        print(f"n{restart_node} already restarted: the calls below are not part of its resync", flush=True)
        facts["restart_wait"] = "already restarted"
    else:
        print(f"waiting for the restart test to stop n{restart_node} (RESTART_AT)", flush=True)
        t0 = time.time()
        while not watch.went_down() and not os.path.exists(restart_done) and time.time() < t0 + 1800:
            time.sleep(2)
        facts["restart_wait"] = f"{time.time() - t0:.0f} s, n{restart_node} down: {watch.went_down()}"
    mint_from = time.time()

    # ---- deposit 0: two approvals, the conversion ---------------------------------------------------
    print("mint, deliver, buy, claim, burn", flush=True)
    tx0 = "0x" + "a0" * 32
    _, r0, _ = net.call(founders[0], "approveMint", V_long(0), V_str(b58(alice.pk)), V_dec("100"), V_dec("0"),
                        V_str(tx0), V_str(VERSION), label="founder0 approves deposit 0")
    _, r1, _ = net.call(founders[1], "approveMint", V_long(0), V_str(b58(alice.pk)), V_dec("100"), V_dec("0"),
                        V_str(tx0), V_str(VERSION), label="founder1 approves deposit 0")
    run.check((r0, r1) == ("pending 1", "minted"), f"deposit 0 minted at the second approval ({r0!r}, {r1!r})")
    # §16.1: 0.05 bridge fee, 1.999 converted at 0.020 (0.1 % swap fee)
    a_bal, a_cs, b_bal = net.dec("balanceOf", V_str(b58(alice.pk))), net.dec("getCsClaimable", V_str(b58(alice.pk))), \
        net.dec("balanceOf", V_str(b58(bob.pk)))
    run.check((a_bal, a_cs, b_bal) == (Decimal("97.951"), Decimal("99.8501"), Decimal("1.997002")),
              f"conversion at mint: Alice 97.951000 csUSDC and 99.850100 CS claimable, Bob 1.997002 "
              f"(got {a_bal}, {a_cs}, {b_bal})")

    # item 4: how the API reports a failed approveMint
    inner = net.api.WalletTransactionsCountGet(founders[2].pk).lastTransactionInnerId or 0
    s, r, m = net.call(founders[2], "approveMint", V_long(0), V_str(b58(alice.pk)), V_dec("100"), V_dec("0"),
                       V_str(tx0), V_str("v2"), label="founder2 approves with an unadmitted version", ok="version")
    time.sleep(10)
    after = net.api.WalletTransactionsCountGet(founders[2].pk).lastTransactionInnerId or 0
    facts["failed_approveMint"] = {"status": s, "message": (m or "")[:300], "returned": r,
                                   "inner_id_before": inner, "inner_id_after": after}
    s, r, m = net.call(founders[2], "approveMint", V_long(0), V_str(b58(alice.pk)), V_dec("100"), V_dec("0"),
                       V_str(tx0), V_str(VERSION), label="founder2 approves late")
    run.check(r == "done", f"a late approval answers done ({r!r})")

    # deliverCs by Carol for Alice (item 2)
    before = exact_balance(net.api, alice.pk)
    net.call(carol, "deliverCs", V_str(b58(alice.pk)), label="carol delivers Alice's CS")
    got = net.wait_for("Alice's CS", lambda: (exact_balance(net.api, alice.pk) - before) or None)
    delta = got or Decimal(0)
    facts["deliver_6_decimals"] = {"claim": "99.850100", "received": str(delta)}
    run.check(Decimal("99.850099") <= delta <= Decimal("99.8501"),
              f"deliverCs: Alice received the claim of 99.850100 CS through the double of sendTransaction, "
              f"never more, at most 0.000001 less (received {delta})")
    run.check(net.dec("getCsClaimable", V_str(b58(alice.pk))) == 0, "Alice's claim is spent")
    emitted = [t for t in (net.api.TransactionsGet(alice.pk, 0, 20).transactions or []) if t.trxn.source == contract]
    facts["deliver_transactions"] = [{"amount": str(amount_of(t.trxn.amount)), "type": t.trxn.type} for t in emitted]

    # buy, claimCs
    s, r, m = net.call(alice, "buy", V_dec("5"), V_dec("0"), label="alice buys CS for at most 5 csUSDC")
    bought = Decimal(str(r).split()[1]) if s == 0 and str(r).startswith("bought ") else Decimal(0)
    run.check(bought > 200 and net.dec("getCsClaimable", V_str(b58(alice.pk))) == bought,
              f"buy: {r!r}, the CS bought are claimable")
    before = exact_balance(net.api, alice.pk)
    net.call(alice, "claimCs", label="alice claims her CS")
    got = net.wait_for("Alice's bought CS", lambda: (exact_balance(net.api, alice.pk) - before) > bought - 1)
    run.check(bool(got) and net.dec("getCsClaimable", V_str(b58(alice.pk))) == 0,
              f"claimCs: Alice received {exact_balance(net.api, alice.pk) - before} CS (bought {bought}, less her fee)")

    # burnForEvm, and a failed one (item 4)
    supply = net.dec("totalSupply")
    s, wid, m = net.call(alice, "burnForEvm", V_dec("10"), V_str(ALICE_EVM), label="alice burns 10 for Polygon")
    w = net.getj("getWithdrawal", V_long(wid if wid is not None else 0))
    ref = "0x" + eip712.claim_struct(0, 0, ALICE_EVM, 9_950_000, bytes(32), "0x" + "00" * 20).hex()
    run.check(wid == 0 and w["amount"] == "9.950000" and w["hash"] == ref,
              f"withdrawal 0: 9.950000 net to {ALICE_EVM}, Claim hash as eth-account's ({w})")
    run.check(net.dec("totalSupply") == supply - Decimal("9.95"), "the net is burnt (the bridge fee to the fund)")
    inner = net.api.WalletTransactionsCountGet(alice.pk).lastTransactionInnerId or 0
    s, r, m = net.call(alice, "burnForEvm", V_dec("1"), V_str(ALICE_EVM), label="alice burns 1 (below the minimum)",
                       ok="amount")
    time.sleep(10)
    after = net.api.WalletTransactionsCountGet(alice.pk).lastTransactionInnerId or 0
    facts["failed_burnForEvm"] = {"status": s, "message": (m or "")[:300], "returned": r,
                                  "inner_id_before": inner, "inner_id_after": after}

    # a csUSDC transfer to a new holder
    s, r, m = net.call(alice, "transfer", V_str(b58(carol.pk)), V_dec("2"), label="alice -> carol 2 csUSDC")
    run.check(r is True and net.dec("balanceOf", V_str(b58(carol.pk))) == 2, "transfer to a new holder")

    # ---- a malformed payment -------------------------------------------------------------------------
    print("malformed payment", flush=True)
    c_before, k_before = exact_balance(net.api, carol.pk), exact_balance(net.api, contract)
    s, r, m = net.pay(carol, 20, "ask|x", "carol pays 20 CS with 'ask|x'")
    time.sleep(20)
    back = net.wait_for("Carol's CS back", lambda: exact_balance(net.api, carol.pk) > c_before - 1, 120)
    c_delta, k_delta = exact_balance(net.api, carol.pk) - c_before, exact_balance(net.api, contract) - k_before
    facts["malformed_payment"] = {"status": s, "message": m[:300], "carol_delta": str(c_delta),
                                  "contract_delta": str(k_delta)}
    run.check(bool(back) and k_delta == 0, f"payable throws on 'ask|x' and the 20 CS come back to Carol "
                                           f"(Carol {c_delta}, contract {k_delta})")

    # ---- deliverCs to a contract return address ------------------------------------------------------
    print("contract return address", flush=True)
    net.call(bob, "cancelAsk", V_long(ask_id), label="bob cancels his ask")
    bob_cs = net.dec("getCsClaimable", V_str(b58(bob.pk)))
    run.check(bob_cs > 100, f"Bob's unsold CS are claimable ({bob_cs})")
    net.call(bob, "setReturnAddress", V_str(b58(sink)), label="bob sets a contract as return address")
    k_before, sink_before = exact_balance(net.api, contract), exact_balance(net.api, sink)
    s, r, m = net.call(carol, "deliverCs", V_str(b58(bob.pk)), label="carol delivers Bob's CS to the contract",
                       ok=None)
    time.sleep(30)
    facts["deliver_to_contract"] = {"status": s, "message": (m or "")[:300],
                                    "contract_delta": str(exact_balance(net.api, contract) - k_before),
                                    "sink_delta": str(exact_balance(net.api, sink) - sink_before)}
    run.check(s != 0, f"deliverCs to a contract return address fails (status {s}, {(m or '').strip()[:120]!r})")
    run.check(net.dec("getCsClaimable", V_str(b58(bob.pk))) == bob_cs
              and exact_balance(net.api, sink) == sink_before and exact_balance(net.api, contract) == k_before,
              "Bob's CS stay claimable, nothing reached the contract wallet")
    acc = net.accounts()
    k_cs = exact_balance(net.api, contract)
    facts["contract_cs"] = {"wallet": str(k_cs), "csLiabilities": str(acc["csLiabilities"])}
    run.check(k_cs >= acc["csLiabilities"], f"the contract wallet holds its CS liabilities ({k_cs} >= "
                                            f"{acc['csLiabilities']})", kind="info")

    # ---- the token API (item 7) ----------------------------------------------------------------------
    print(f"token API on node {args.via}", flush=True)
    want = {who.name: net.dec("balanceOf", V_str(b58(who.pk))) for who in (alice, bob, carol)}
    supply = net.dec("totalSupply")

    def api_balances():
        out = {}
        for who in (alice, bob, carol):
            tb = net.api.TokenBalancesGet(who.pk)
            got = {bytes(x.token): x.balance for x in (tb.balances or [])}
            out[who.name] = got.get(contract)
        return out

    seen = net.wait_for("token cache", lambda: (lambda b: b if all(b[k] is not None and Decimal(b[k]) == want[k]
                                                                  for k in want) else None)(api_balances()), 120)
    seen = seen or api_balances()
    facts["token_api_balances"] = {k: str(v) for k, v in seen.items()}
    facts["balanceOf"] = {k: str(v) for k, v in want.items()}
    for k in want:
        run.check(seen[k] is not None and Decimal(seen[k]) == want[k],
                  f"TokenBalancesGet {k}: {seen[k]} = balanceOf {want[k]}", kind="api")
    info = net.api.TokenInfoGet(contract)
    if info.status.code == 0:
        t = info.token
        facts["token_info"] = {"name": t.name, "code": t.code, "standard": t.tokenStandard,
                               "totalSupply": t.totalSupply, "holders": t.holdersCount,
                               "transfers": t.transfersCount, "transactions": t.transactionsCount}
        run.check(t.totalSupply is not None and Decimal(t.totalSupply) == supply,
                  f"TokenInfoGet totalSupply {t.totalSupply} = totalSupply {supply}", kind="api")
    else:
        run.check(False, f"TokenInfoGet answers ({info.status.message!r})", kind="api")
    holders = net.api.TokenHoldersGet(contract, 0, 100, 0, True)
    facts["token_holders"] = [(b58(h.holder)[:8], h.balance) for h in (holders.holders or [])]

    # ---- the restart: wait for run.sh to let the calls after it go, then every node ------------------
    print("waiting for restart-done", flush=True)
    t0 = time.time()
    while not os.path.exists(restart_done) and time.time() < t0 + 1800:
        time.sleep(5)
    done_at = os.path.getmtime(restart_done) if os.path.exists(restart_done) else None
    downs = [e["t"] for e in watch.events if not e["up"]]
    down_at = downs[0] if downs else None
    in_resync = [c["label"] for c in net.calls if down_at and c["t"] >= down_at and (done_at is None or c["t"] <= done_at)]
    facts["restart"] = {"node": restart_node, "events": watch.events, "restart_done": done_at,
                        "calls_while_down_or_syncing": in_resync, "mint_phase_from": mint_from}
    run.check(bool(in_resync), f"calls landed while n{restart_node} was down or catching up ({len(in_resync)})",
              kind="info")

    # every node: same state, same balances
    time.sleep(30)
    states = {}
    deadline = time.time() + 300
    while True:
        for i in range(1, args.nodes + 1):
            try:
                got = net.clients[i].SmartContractGet(contract)
                states[i] = hashlib.sha256(got.smartContract.objectState).hexdigest()[:16] \
                    if got.status.code == 0 else "error"
            except Exception as e:
                states[i] = f"unreachable ({type(e).__name__})"
        if len(set(states.values())) == 1 or time.time() >= deadline:
            break
        time.sleep(10)
    facts["state_hash_per_node"] = states
    run.check(len(set(states.values())) == 1 and "error" not in states.values(),
              f"CsUsdcBridge state is the same on all {args.nodes} nodes ({states})")
    for who in (alice, bob, carol):
        per = {}
        for i in range(1, args.nodes + 1):
            try:
                per[i] = str(net.dec("balanceOf", V_str(b58(who.pk)), node=i))
            except Exception as e:
                per[i] = f"error ({e})"[:80]
        run.check(set(per.values()) == {str(want[who.name])}, f"balanceOf {who.name} = {want[who.name]} on every node "
                                                              f"({per})")


if __name__ == "__main__":
    main()
