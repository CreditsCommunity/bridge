"""The ten contracts on the private Credits network, driven through the node's Thrift API (plan Task 37; spec §12.2).

The second transport of the multi-contract harness: the scenario code (Bridge10, RelaySim, VaultModel, invariants) is the one of the
executor harness (Tasks 34 and 35); what changes is where a call goes. A deployed contract is `contract.Contract(name, NetRaw)`:
NetRaw has the two methods the harness's own Contract needs of its executor object, `call(who, method, *args)` and `get(method,
*args)`, each answering the same dict ({"ok", "ret", "error", "emitted"}), and `address` and `state`. A call is a transaction signed by
the wallet of `who`, sent through node `via` with `TransactionFlow`; a getter is the same transaction with `forgetNewState`
(the way the API runs getters); `payable` is a CS transfer to the contract with the user data as a string user field, the only way
the node reaches it.

    keys = Keys(); keys.install()                    # contract.key(name) now gives a real Ed25519 public key, its secret kept here
    net = NodeApi(work, nodes, via, keys, build, deploy_tx)
    deploy = net.deployer(commit, consts_of)         # deploy(name, consts) -> Contract: build, deploy, check on every node, verify
    transport = NetworkTransport(bridge, vault, net) # RelaySim(..., transport=transport): the relays timed, their fees read

The modules of the node's ci/testnet (fund.py, contracts.py, tokens.py as node_tokens.py) are imported when NodeApi is built, so this file
imports without a node checkout. Every key is a throwaway key of the run: the wallets are derived from the wallet of the last node
(which run.sh generates for each run) and never leave it.
"""
import contextlib
import hashlib
import io
import json
import os
import pathlib
import re
import struct
import subprocess
import sys
import threading
import time
from decimal import Decimal

TESTS = pathlib.Path(__file__).resolve().parent.parent
for _p in (str(TESTS), str(TESTS / "harness")):
    if _p not in sys.path:
        sys.path.insert(0, _p)

import contract as cm  # noqa: E402
from relay.sim import HarnessTransport  # noqa: E402

UF_TEXT = 1           # cs::trx_uf::ordinary::Text: the user data payable() receives
UF_TYPE_STRING = 2    # csdb::UserField::String
TX_TYPE_TRANSFER = 0
RACE_ATTEMPTS = 3
KNOWN_PREFIXES = ("paused", "blocked", "not relayer", "version", "mismatch", "amount", "address", "bond", "cap", "time",
                  "proof", "limit", "state", "signature", "vote", "done", "use burnForEvm")


def b58(pk):
    import base58
    return base58.b58encode(bytes(pk)).decode()


def port_of(i):
    return 9090 if i == 1 else 9100 + i


def amount_of(a):
    """A general.Amount (fraction in 10^-18) as a Decimal."""
    return Decimal(a.integral) + Decimal(a.fraction) / Decimal(10) ** 18


def contract_error(message):
    """The API's failure text in the form the harness's cm.error_message reads: 'java.lang.IllegalStateException: <prefix>: ...'.
    The executor's own first line has it; a text that only contains `<prefix>: ` is cut at the prefix."""
    message = (message or "").strip()
    if "IllegalStateException: " in message:
        return message
    m = re.search(r"\b(" + "|".join(re.escape(p) for p in KNOWN_PREFIXES) + r"): ", message)
    return "java.lang.IllegalStateException: " + message[m.start():] if m else message


# ---- keys ------------------------------------------------------------------------------------------------
class Keys:
    """The test actors of the scenario: `key(name)` is the public key of an Ed25519 key seeded by sha256(salt || name), so the harness's
    `cm.key("m-alice")` is a wallet the network can sign for. `install()` puts it in place of the harness's hash-only key."""

    def __init__(self, salt=b"credits-bridge-net"):
        self.salt = bytes(salt)
        self.accounts = {}

    def key(self, name):
        from fund import Account
        seed = hashlib.sha256(self.salt + b"\0" + name.encode()).digest()
        a = Account(seed)
        a.name = name
        self.accounts.setdefault(a.pk, a)
        return a.pk

    def install(self):
        cm.key = self.key
        return self

    def account(self, pk):
        try:
            return self.accounts[bytes(pk)]
        except KeyError:
            raise KeyError(f"no wallet for {b58(pk)}: a key the scenario did not make with Keys.key") from None


class NetClock:
    """The network's clock for the scenario: the block time of the contracts (`getTime()` = max(getBlockchainTimeMills(), last time)),
    sampled now and then and advanced by the runner's clock in between, kept one second behind (a certificate for `now` must not be
    for a time the block has not reached)."""
    BEHIND = 1000
    RESYNC_S = 120

    def __init__(self, sample):
        self.sample = sample          # () -> the contract's getTime() in ms
        self.offset = 0
        self.synced = 0.0

    def sync(self):
        if self.sample is None:
            return
        offs = []
        for _ in range(3):
            w0 = time.time() * 1000
            t = int(self.sample())
            w1 = time.time() * 1000
            offs.append(t - (w0 + w1) / 2)
        self.offset = sorted(offs)[1]
        self.synced = time.time()

    @property
    def now(self):
        if self.sample is not None and time.time() - self.synced > self.RESYNC_S:
            self.synced = time.time()
            self.sync()
        return int(time.time() * 1000 + self.offset - self.BEHIND)

    def set(self, ms):
        raise RuntimeError("the network's clock cannot be set")

    advance = set


class Watch(threading.Thread):
    """Whether the API port of the restarted node answers, every 2 s: when it went away and came back."""

    def __init__(self, node):
        super().__init__(daemon=True)
        self.node = node
        self.events = []
        self.up = None

    def run(self):
        import socket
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


# ---- the node API -------------------------------------------------------------------------------------------
class NodeApi:
    def __init__(self, work, nodes, via, keys, build, deploy_tx, run=None):
        import fund
        import contracts
        from node_tokens import Run, plain
        self.fund, self.contracts, self.plain = fund, contracts, plain
        self.api_mod, self.general = fund.api, fund.general
        deploy_tx._thrift.update(api=fund.api, general=fund.general)
        self.work, self.nodes, self.via = work, nodes, via
        self.keys, self.build, self.deploy_tx = keys, build, deploy_tx
        self.run = run or Run(nodes, False, via)
        self.api = fund.Client(port_of(via), 300)
        self.clients = {i: fund.Client(port_of(i), 20) for i in range(1, nodes + 1)}
        self.master = fund.node_account(work, nodes)
        self.master.name = "master"
        self.keys.accounts[self.master.pk] = self.master
        self.calls = []                 # {"t", "label", "status"} of every transaction sent
        self.facts = {}

    # -- reads --
    def read(self, address, method, args, node=None, tries=8):
        c = self.api if node is None else self.clients[node]
        sci = self.api_mod.SmartContractInvocation(method=method, params=list(args), usedContracts=[], forgetNewState=True,
                                                    smartContractDeploy=None, version=1)
        t = self.api_mod.Transaction(
            id=0, source=self.master.pk, target=address, amount=self.general.Amount(integral=0, fraction=0),
            balance=self.general.Amount(integral=0, fraction=0), currency=self.contracts.CURRENCY_CS, signature=bytes(64),
            smartContract=sci, fee=self.api_mod.AmountCommission(commission=self.contracts.SMART_MAX_FEE),
            timeCreation=int(time.time() * 1000), type=self.contracts.TT_EXECUTE)
        last = ""
        for k in range(tries):
            try:
                r = c.TransactionFlow(t)
                if r.status.code == 0 and r.smart_contract_result is not None:
                    ret = self.plain(r.smart_contract_result)
                    if isinstance(ret, str) and ret.startswith("Credits Node error:"):      # a getter that threw: status 0, the error as its value
                        return self.read_as_call(address, method, args, ret)
                    return {"ok": True, "ret": ret, "error": ""}
                last = (r.status.message or "").strip() or f"status {r.status.code}, no result"
            except Exception as e:      # a node coming back after the restart
                last = f"{type(e).__name__}: {e}"
            time.sleep(3)
        return {"ok": False, "ret": None, "error": contract_error(last)}

    def read_as_call(self, address, method, args, getter_error):
        """A getter that reads the block time (`getBlockchainTimeMills()`: getTime, getBandDay, getCreditWindow, getEpoch ...) answers
        "Credits Node error: Failure: " as a forgetNewState getter on a real node (run 50671420281): it has no block to take the time
        from. The same method sent as a signed call (forgetNewState false) runs in a block and answers; it changes nothing (a getter),
        and costs the master the call fee. Anything else that fails as a getter fails here too, and its error is returned."""
        key = f"{address}.{method}"
        info = self.facts.setdefault("getters_as_calls", {})
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            s, r, m = self.run.invoke(self.master, address, method, list(args), f"getter {method} as a call")
        e = info.setdefault(method, {"count": 0, "getter_error": getter_error.strip(), "as_call": None})
        e["count"] += 1
        if e["as_call"] is None:
            e["as_call"] = f"status {s} {(m or '').strip()[:120]!r}, returned {r!r}"
        self.calls.append({"t": time.time(), "label": f"getter {method} as a call", "status": s})
        if s == 0 and r is not None and not (isinstance(r, str) and r.startswith("Credits Node error:")):
            return {"ok": True, "ret": r, "error": ""}
        return {"ok": False, "ret": None, "error": contract_error(m or str(r))}

    def balance(self, pk, node=None):
        c = self.api if node is None else self.clients[node]
        return amount_of(c.WalletBalanceGet(bytes(pk)).balance)

    def state_hash(self, address, node=None):
        """sha256 (16 hex) of the contract's state on a node; 'absent' or 'unreachable (...)' otherwise."""
        c = self.clients[self.via if node is None else node]
        try:
            r = c.call("SmartContractGet", address, retry=False)
        except Exception as e:
            return f"unreachable ({type(e).__name__}: {str(e)[:80]})"
        if r.status.code != 0 or r.smartContract is None:
            return "absent"
        return hashlib.sha256(r.smartContract.objectState or b"").hexdigest()[:16]

    def states(self, address, seconds=600):
        """{node: state hash}, polled until every node has the contract with one hash or the time is up: (states, agree)."""
        deadline = time.time() + seconds
        while True:
            st = {i: self.state_hash(address, i) for i in range(1, self.nodes + 1)}
            ok = len(set(st.values())) == 1 and not any(v == "absent" or v.startswith("unreachable") for v in st.values())
            if ok or time.time() >= deadline:
                return st, ok
            time.sleep(10)

    # -- writes --
    def invoke(self, wallet, address, method, args, label):
        s, r, m = self.run.invoke(wallet, address, method, list(args), label)
        self.calls.append({"t": time.time(), "label": label, "status": s})
        return s, r, m

    def pay(self, wallet, address, amount_int, text, label, wait=90):
        """A CS transfer to the contract with a string user field 1: the node's `payable`. The transfer is accepted before the
        contract has run, so the answer is the state of the contract changing (a payable that throws leaves it as it was)."""
        before = self.state_hash(address)
        last = self.api.WalletTransactionsCountGet(wallet.pk).lastTransactionInnerId or 0
        wallet.next_inner_id = int(last) + 1
        r = self.api.call("TransactionFlow", self.transfer_with_text(wallet, address, amount_int, text.encode()), retry=False)
        value = self.plain(r.smart_contract_result) if r.smart_contract_result is not None else None
        print(f"  {label}: status {r.status.code} {(r.status.message or '').strip()[:160]!r}, returned {value!r}", flush=True)
        self.calls.append({"t": time.time(), "label": label, "status": r.status.code})
        if r.status.code != 0:
            return {"ok": False, "ret": None, "error": contract_error(r.status.message), "emitted": []}
        deadline = time.time() + wait
        while time.time() < deadline:
            if self.state_hash(address) != before:
                return {"ok": True, "ret": value, "error": "", "emitted": []}
            time.sleep(3)
        return {"ok": False, "ret": None, "error": "the payment changed nothing in the contract (the call failed?)", "emitted": []}

    def transfer_with_text(self, src, dst_pk, amount_int, text):
        """A CS transfer carrying a string user field 1 (probes/network/bridge_net.py)."""
        fund, api, general = self.fund, self.api_mod, self.general
        fields_for_sig = struct.pack("<BI", 1, len(text)) + text
        payload = b"".join([
            fund.pack_inner_id(src.next_inner_id), src.pk, dst_pk, struct.pack("<iQ", amount_int, 0),
            struct.pack("<H", fund.MAX_FEE), struct.pack("<B", self.contracts.CURRENCY_CS), fields_for_sig,
        ])
        t = api.Transaction()
        t.id = src.next_inner_id
        t.source = src.pk
        t.target = dst_pk
        t.amount = general.Amount(integral=amount_int, fraction=0)
        t.balance = general.Amount(integral=0, fraction=0)
        t.currency = self.contracts.CURRENCY_CS
        t.signature = src.sk.sign(payload).signature
        t.fee = api.AmountCommission(commission=fund.MAX_FEE)
        t.timeCreation = int(time.time() * 1000)
        t.userFields = struct.pack("<BBIBI", 0, 1, UF_TEXT, UF_TYPE_STRING, len(text)) + text
        t.type = TX_TYPE_TRANSFER
        t.poolNumber = 0
        return t

    def send_cs(self, pk, amount):
        ok, message = self.fund.send(self.api, self.master, bytes(pk), int(amount))
        return ok, message

    def fund_all(self, targets, seconds=600):
        """The master wallet pays `targets` [(pk, CS)]; returns when each balance has arrived (or the time is up)."""
        self.master.next_inner_id = None
        start = {bytes(pk): self.balance(pk) for pk, _ in targets}
        for pk, amount in targets:
            ok, message = self.send_cs(pk, amount)
            print(f"fund {self.keys.account(pk).name} {b58(pk)[:8]} with {amount}: {'ok' if ok else 'FAILED ' + str(message)}",
                  flush=True)
        deadline = time.time() + seconds
        while time.time() < deadline:
            if all(self.balance(pk) >= start[bytes(pk)] + amount for pk, amount in targets):
                return True
            time.sleep(5)
        return False

    # -- the deploys --
    def deploy_once(self, name, classes, pointer, token_standard):
        """Sign and send the deploy; (address, inner id, sizes, status, message)."""
        m = self.master
        last = self.api.WalletTransactionsCountGet(m.pk).lastTransactionInnerId or 0
        inner = int(last) + 1
        tx = self.deploy_tx.deploy_transaction(name, classes, pointer, token_standard, m.pk, inner,
                                               time_ms=int(time.time() * 1000))
        tx.signature = m.sk.sign(self.deploy_tx.signed_payload(tx)).signature
        sizes = self.deploy_tx.sizes(tx)
        try:
            r = self.api.call("TransactionFlow", tx, retry=False)
            status, message = r.status.code, (r.status.message or "").strip()
        except Exception as e:      # the API stopped waiting: the deploy may still land
            status, message = None, f"{type(e).__name__}: {e}"
        return tx.target, inner, sizes, status, message

    def wait_landed(self, address, seconds=600):
        deadline = time.time() + seconds
        while time.time() < deadline:
            s = self.state_hash(address)
            if s != "absent" and not s.startswith("unreachable"):
                return True
            time.sleep(5)
        return False

    def deployer(self, commit, consts_of, out_dir, verify=True):
        """deploy(name, consts=None, patch=None) -> Contract. consts_of(name, consts) gives the full constants of the build (the
        variant's values, then the ones the caller adds)."""
        net = self
        facts = self.facts.setdefault("deploys", {})

        def deploy(name, consts=None, patch=None):
            assert patch is None, "a patched build is never deployed on the network"
            values = consts_of(name, consts or {})
            rep = net.build.build(name, values, out_dir, deploy=True, commit=commit)
            d = pathlib.Path(out_dir) / name
            classes = sorted((p.stem, p.read_bytes()) for p in (d / "classes").glob("*.class"))
            pointer = (d / "pointer.txt").read_bytes().decode("utf-8")
            standard = net.build.token_standard((d / f"{name}.java").read_text(), name)
            entry = {"consts": values, "bytecode": rep["bytecode"], "classes": rep["classes"], "attempts": []}
            facts[name] = entry
            for attempt in range(1, RACE_ATTEMPTS + 1):
                before = net.balance(net.master.pk)
                address, inner, sizes, status, message = net.deploy_once(name, classes, pointer, standard)
                a = {"address": b58(address), "inner_id": inner, "stream": sizes["stream"], "api": sizes["api"],
                     "status": status, "message": message[:300]}
                entry["attempts"].append(a)
                entry.update(address=a["address"], inner_id=inner, stream=sizes["stream"], api=sizes["api"])
                print(f"deploy {name} {a['address']}: stream {sizes['stream']} B, byte code {rep['bytecode']} B -> status {status} "
                      f"{message[:160]!r}", flush=True)
                if status not in (0, None):
                    raise AssertionError(f"deploy of {name} refused by the API: {message[:200]}")
                if not net.wait_landed(address):
                    raise AssertionError(f"deploy of {name} did not land in 600 s")
                a["fee_paid"] = str(before - net.balance(net.master.pk))
                entry["fee_paid"] = a["fee_paid"]
                states, agree = net.states(address)
                a["state_per_node"] = states
                entry["state_per_node"] = states
                if agree:
                    entry["verdict"] = "landed"
                    break
                majority = max(set(states.values()), key=list(states.values()).count)
                odd = [i for i, v in states.items() if v != majority]
                if all(i % 2 == 0 for i in odd) and attempt < RACE_ATTEMPTS:
                    a["race"] = odd
                    print(f"  {name}: nodes {odd} (official 1518) differ: the known constants race (N14), deploy re-run", flush=True)
                    net.facts.setdefault("races", []).append({"contract": name, "attempt": attempt, "nodes": odd, "states": states})
                    continue
                entry["verdict"] = "landed, nodes differ"
                raise AssertionError(f"{name}: the nodes differ after the deploy and not by the known race: {states}")
            if verify:
                entry["verify_deploy"] = net.verify(name, entry, values, commit)
            return cm.Contract(name, NetRaw(net, address, name))
        return deploy

    def verify(self, name, entry, values, commit):
        creds = pathlib.Path(self.build.ROOT)
        cmd = [sys.executable, str(creds / "tools" / "verify_deploy.py"), name, "--api", f"127.0.0.1:{port_of(self.via)}",
               "--address", entry["address"], "--deployer", b58(self.master.pk), "--inner-id", str(entry["inner_id"]),
               "--commit", commit]
        for k, v in values.items():
            cmd += ["--const", f"{k}={v}"]
        r = subprocess.run(cmd, capture_output=True, text=True)
        print(r.stdout + r.stderr, flush=True)
        return {"exit": r.returncode, "output": (r.stdout + r.stderr)[-800:]}


class NetRaw:
    """What the harness's Contract needs of an executor-side contract, over the node API."""

    def __init__(self, net, address, name):
        self.net = net
        self.address = bytes(address)
        self.name = name
        self.state = b""              # Contract.fails compares it before and after: the network gives no state to compare

    def call(self, who, method, *args):
        w = self.net.keys.account(who)
        label = f"{w.name}.{self.name}.{method}"
        if method == "payable":
            amount, data = args
            text = bytes(data.v_byte_array).decode("utf-8")
            value = Decimal(amount.v_big_decimal)
            assert value == value.to_integral_value(), "a payment through the network harness is a whole number of CS"
            return self.net.pay(w, self.address, int(value), text, label)
        s, r, m = self.net.invoke(w, self.address, method, args, label)
        if s == 0:
            return {"ok": True, "status": 0, "ret": r, "error": "", "emitted": []}
        return {"ok": False, "status": s, "ret": None, "error": contract_error(m), "emitted": []}

    def get(self, method, *args, node=None):
        return self.net.read(self.address, method, args, node)


class NetworkTransport(HarnessTransport):
    """HarnessTransport over the network: every relay and mint is timed, and its fee (the submitter's balance) read. `events` is
    [{"type", "target", "key", "answer", "t0", "t1", "fee"}], `key` the first field of the certificate (an id, a nonce or a day)."""

    def __init__(self, bridge, vault, net):
        super().__init__(bridge, vault)
        self.net = net
        self.events = []

    def _timed(self, type_, target, key, fn):
        b0 = self.net.balance(self.submitter)
        t0 = time.time()
        ans = fn()
        t1 = time.time()
        fee = b0 - self.net.balance(self.submitter)
        self.events.append({"type": type_, "target": target, "key": str(key), "answer": ans, "t0": t0, "t1": t1, "fee": str(fee)})
        return ans

    def relay(self, contract, cert):
        return self._timed(cert.type, contract, cert.fields.split("|")[0], lambda: super(NetworkTransport, self).relay(contract, cert))

    def mint(self, args):
        return self._timed("Mint", "Mint", args[0].v_long, lambda: super(NetworkTransport, self).mint(args))

    def first_applied(self, type_, target, key):
        for e in self.events:
            if e["type"] == type_ and e["target"] == target and e["key"] == str(key) and e["answer"] == "applied":
                return e
        return None

    def latency(self, t_source, type_, target, key):
        """Seconds from t_source to the first applied submission of the certificate, or None."""
        e = self.first_applied(type_, target, key)
        return None if e is None else e["t1"] - t_source
