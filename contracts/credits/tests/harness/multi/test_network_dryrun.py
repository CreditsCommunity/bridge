"""A dry run of the network job's code path without a node (plan Task 37; CREDITS_DRYRUN=1, off in CI).

tests/network/bridge_contract_net.py main()'s pieces on a stand-in for the node API that runs the contracts on the executor of this
session: the deploys of build.py --deploy bytes, the wallet-signed transactions of tests/relay/network_transport.py (calls, getters
with forgetNewState, CS transfers with a user field for payable), the token API and TransactionsGet. What it cannot show is how the real
node answers; what it does show is that every line the network run executes outside the node (the keys, the funding, the deploy loop,
NetRaw, NetworkTransport, NetClock, NetEnv, the latency and fee bookkeeping) runs to its end on the same contracts.

    CREDITS_DRYRUN=1 python3 -m pytest contracts/credits/tests/harness/multi/test_network_dryrun.py -q -s --node NODE --jar JAR --jdk JDK
"""
import base58
import collections
import importlib
import os
import pathlib
import struct
import sys
import time
import types
from decimal import Decimal

import pytest

pytestmark = pytest.mark.skipif(os.environ.get("CREDITS_DRYRUN") != "1", reason="the node-less dry run of the network job (CREDITS_DRYRUN=1)")

HERE = pathlib.Path(__file__).resolve().parent
CREDITS = HERE.parent.parent.parent
sys.path.insert(0, str(CREDITS / "tests" / "network"))


class FakeNode:
    """The node API (the calls NodeApi and Run make) over the executor harness."""

    def __init__(self, h, ex, recorder, master_pk):
        self.h, self.ex, self.rec = h, ex, recorder
        self.api, self.general = h.api, h.general
        self.contracts = {}
        self.balances = collections.defaultdict(Decimal)
        self.balances[master_pk] = Decimal(60000)
        self.inner = collections.Counter()
        self.log = []
        self.skew = 0

    # -- helpers
    def status(self, code=0, message=""):
        return self.general.APIResponse(code=code, message=message)

    def variant(self, v):
        g = self.general
        if v is None:
            return None
        if isinstance(v, bool):
            return g.Variant(v_boolean=v)
        if isinstance(v, int):
            return g.Variant(v_long=v)
        return g.Variant(v_string=str(v))

    def set_time(self):
        self.h.BLOCK_TIME_MS = int(time.time() * 1000) + self.skew

    # -- the API
    def call(self, name, *args, retry=True):
        return getattr(self, name)(*args)

    def TransactionFlow(self, tx):
        self.set_time()
        src, dst = bytes(tx.source), bytes(tx.target)
        api, g = self.api, self.general
        fee = Decimal("0.05")
        if self.balances[src] < fee:
            return api.TransactionFlowResult(status=self.status(1, "not enough money"))
        sc = tx.smartContract
        if tx.type == 1:                                         # deploy
            d = sc.smartContractDeploy
            name = d.sourceCode.split()[1]
            c = self.h.Contract(self.ex, name, "", src, self.rec)
            c.address = dst
            c.bco = d.byteCodeObjects
            r = c.deploy()
            if not r or not r["ok"]:
                return api.TransactionFlowResult(status=self.status(1, str(r and r["error"])))
            self.contracts[dst] = c
            self.balances[src] -= Decimal("14.3")
            self.inner[src] = tx.id
            self.log.append(tx)
            return api.TransactionFlowResult(status=self.status())
        if dst in self.contracts and sc is not None:             # call or getter
            c = self.contracts[dst]
            params = list(sc.params or [])
            if sc.forgetNewState:
                r = c.get(sc.method, *params, initiator=src)
            else:
                r = c.call(src, sc.method, *params)
                if r.get("ok"):
                    self.balances[src] -= fee
                    self.inner[src] = tx.id
                    self.log.append(tx)
                    for _, to, i, f in r.get("emitted") or []:
                        self.balances[base58.b58decode(to)] += Decimal(i) + Decimal(f) / Decimal(10 ** 18)
            if not r["ok"]:
                return api.TransactionFlowResult(status=self.status(1, r["error"]))
            return api.TransactionFlowResult(status=self.status(), smart_contract_result=self.variant(r.get("ret")))
        amount = Decimal(tx.amount.integral) + Decimal(tx.amount.fraction) / Decimal(10 ** 18)
        if dst in self.contracts:                                # payable: a transfer with the user data as a string user field
            c = self.contracts[dst]
            n = struct.unpack("<I", tx.userFields[7:11])[0]
            text = tx.userFields[11:11 + n]
            r = c.call(src, "payable", self.h.v_dec(str(amount)), self.h.v_bytes(text))
            self.inner[src] = tx.id
            if r.get("ok"):
                self.balances[src] -= amount + fee
                self.balances[dst] += amount
                self.log.append(tx)
            return api.TransactionFlowResult(status=self.status())
        self.balances[src] -= amount + fee                       # a plain transfer
        self.balances[dst] += amount
        self.inner[src] = tx.id
        return api.TransactionFlowResult(status=self.status())

    def WalletTransactionsCountGet(self, pk):
        return self.api.WalletTransactionsCountGetResult(status=self.status(), lastTransactionInnerId=self.inner[bytes(pk)])

    def WalletBalanceGet(self, pk):
        b = self.balances[bytes(pk)]
        i = int(b)
        return self.api.WalletBalanceGetResult(status=self.status(), balance=self.general.Amount(integral=i, fraction=int((b - i) * 10 ** 18)))

    def SmartContractGet(self, address):
        c = self.contracts.get(bytes(address))
        if c is None:
            return self.api.SmartContractGetResult(status=self.status(1, "not a contract"))
        return self.api.SmartContractGetResult(status=self.status(), smartContract=self.api.SmartContract(
            address=bytes(address), objectState=c.state, smartContractDeploy=self.api.SmartContractDeploy(sourceCode="", byteCodeObjects=c.bco)))

    def TransactionsGet(self, address, offset, limit):
        txs = [self.api.SealedTransaction(trxn=t) for t in reversed(self.log) if bytes(t.target) == bytes(address)]
        return self.api.TransactionsGetResult(status=self.status(), result=True, total_trxns_count=len(txs), transactions=txs[offset:offset + limit])

    def _token(self):
        return next((a for a, c in self.contracts.items() if c.name == "CsUsdcToken"), None)

    def TokenBalancesGet(self, pk):
        a = self._token()
        c = self.contracts[a]
        v = c.get("balanceOf", self.h.v_str(base58.b58encode(bytes(pk)).decode()))["ret"]
        return self.api.TokenBalancesResult(status=self.status(), balances=[self.api.TokenBalance(token=a, code="csUSDC", name="x", balance=str(v))])

    def TokenInfoGet(self, address):
        c = self.contracts[bytes(address)]
        total = c.get("totalSupply")["ret"]
        return self.api.TokenInfoResult(status=self.status(), token=self.api.TokenInfo(address=bytes(address), code="csUSDC", name="Credits Bridged USDC",
                                                                                        totalSupply=str(total), holdersCount=3, transfersCount=0, tokenStandard=4))


def test_network_dryrun(ex, recorder, tmp_path, monkeypatch):
    import executor_harness as h
    node = os.environ.get("CREDITS_NODE") or str(pathlib.Path(__file__).resolve().parents[7] / "node")
    ci = pathlib.Path(node) / "ci" / "testnet"
    monkeypatch.syspath_prepend(str(ci))
    monkeypatch.syspath_prepend(str(CREDITS / "tools"))
    monkeypatch.setenv("CREDITS_CONTRACTS", str(CREDITS))     # as the job sets it
    monkeypatch.setenv("CREDITS_NODE", node)
    fund = importlib.import_module("fund")
    tokens = importlib.import_module("tokens")
    monkeypatch.setitem(sys.modules, "node_tokens", tokens)
    # a wallet for the last node, as run.sh makes: n5/NodePrivate.txt
    work = tmp_path / "work"
    (work / "n5").mkdir(parents=True)
    seed = os.urandom(32)
    (work / "n5" / "NodePrivate.txt").write_text(base58.b58encode(seed + bytes(32)).decode())
    (work / "restart-done").write_text("")
    master = fund.Account(seed)
    fake = FakeNode(h, ex, recorder, master.pk)
    monkeypatch.setattr(fund, "Client", lambda port, secs: fake)
    monkeypatch.setattr(tokens.Run, "client", lambda self, i=None: fake)
    import build
    import shutil
    from relay import network_transport as nt
    # the CI copies the scenario into the node's ci/testnet as tokens.py: run it from a directory of its own
    hook = tmp_path / "hook"
    hook.mkdir()
    shutil.copy(CREDITS / "tests" / "network" / "bridge_contract_net.py", hook / "bridge_contract_net.py")
    sys.modules.pop("bridge_contract_net", None)
    sys.path.remove(str(CREDITS / "tests" / "network"))
    monkeypatch.syspath_prepend(str(hook))
    scn = importlib.import_module("bridge_contract_net")
    assert pathlib.Path(scn.__file__).parent == hook
    monkeypatch.setattr(nt.NodeApi, "verify", lambda self, *a, **k: {"exit": 0, "output": "dry run"})
    monkeypatch.setattr(scn, "MIDNIGHT_WAIT_S", 0)

    def pause(self, seconds):
        fake.skew += seconds * 1000
        self.clock.sync()
    monkeypatch.setattr(scn.NetEnv, "pause", pause)
    out = tmp_path / "out.json"
    monkeypatch.setattr(sys, "argv", ["tokens.py", str(work), "5", "--via", "1", "--json", str(out)])
    try:
        with pytest.raises(SystemExit) as e:
            scn.main()
    finally:
        import contract as cm
        cm.key = h.key
    assert e.value.code == 0, "the scenario failed (see the checks above)"
    import json
    facts = json.load(open(out))["facts"]
    assert len(facts["deploys"]) == 10
    print(facts["deploy_fees"], facts["latency_all_s"], facts.get("post_readback"))
