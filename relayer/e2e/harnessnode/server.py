#!/usr/bin/env python3
"""The harness node: the part of a Credits node's API the relayer uses, over the contract executor (plan Task 38).

    python3 relayer/e2e/harnessnode/server.py --port P --jar NAME=contract-executor.jar --jdk JDK_DIR \
        [--block-ms 1260] [--fund B58=CS ...] [--history 200] [--trusted B58 ...] [--work DIR]

It needs the Thrift IDL and ci/contracts/executor_harness.py of a CreditsCommunity/node checkout ($CREDITS_NODE, or node/
at the repository root), thriftpy2, pynacl and base58. It is for tests: it listens on 127.0.0.1 unless told otherwise, has
no access control and keeps everything in memory.

Accepted transactions run in arrival order inside a block made every --block-ms; TransactionFlow answers when the block
that decides the transaction is sealed. What it answers follows the node's api/src/apihandler.cpp:
- a signed call or a payable that throws: status 1 "call to contract failed", no exception text, no fee reported (paid);
- a getter (forgetNewState): status 0 and the return value; for a method that throws, the exception's message is that
  value. A getter has no block, so reading the block time fails in it and the value is "Credits Node error: Failure: ",
  exactly the getters of plan Decision 31; sent as a signed call they answer and are charged.
"""
import argparse
import contextlib
import itertools
import json
import os
import pathlib
import signal
import socket
import sys
import tempfile
import threading
import time
import traceback

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parents[2] / "contracts" / "credits" / "tools"))

import deploy_tx  # noqa: E402

import blocks  # noqa: E402
import meter  # noqa: E402
import readers  # noqa: E402

FLOW_TIMEOUT_S = 90                   # then "Transaction in progress"
MAX_PAGE = 100                        # limitPage
BLOCKTIME_FAILURE = "Failure: "       # SetResponseStatus(FAILURE) of the node's APIEXEC GetDateTime


def types():
    return deploy_tx.thrift()


def status(code=0, message=""):
    return types()[1].APIResponse(code=code, message=message)


def amount(units):
    whole, fraction = divmod(units, blocks.UNIT)
    return types()[1].Amount(integral=whole, fraction=fraction)


def tx_id(pair):
    seq, index = pair or (0, 0)
    return types()[0].TransactionId(poolSeq=seq, index=index)


def clamp(limit):
    return max(0, min(limit, MAX_PAGE))


class Handler:
    """The service api.API of the node, the methods the relayer and deploy10.py call."""

    def __init__(self, chain):
        self.chain = chain

    # ---- wallets ------------------------------------------------------------------------------------------------------
    def WalletTransactionsCountGet(self, address):
        api = types()[0]
        last = self.chain.last_inner(address)
        if last is None:
            return api.WalletTransactionsCountGetResult(status=status(3, "Not found: "), lastTransactionInnerId=0)
        return api.WalletTransactionsCountGetResult(status=status(0, "Success: "), lastTransactionInnerId=last)

    def _delegated(self, wallet):
        api = types()[0]
        donors, recipients = self.chain.delegated(wallet)
        if not donors and not recipients:
            return None

        def item(who, d, donor):
            # a recipient has its times only for a timed delegation, a donor always
            timed = donor or d.expiry > 0
            return api.DelegatedItem(wallet=who, sum=amount(d.units), validUntil=d.expiry if timed else None,
                                     fromTime=d.from_s if timed else None, coeff=d.coeff)

        return api.Delegated(incoming=amount(sum(d.units for d in donors)),
                             outgoing=amount(sum(d.units for d in recipients)),
                             donors=[item(d.source, d, True) for d in donors] or None,
                             recipients=[item(d.target, d, False) for d in recipients] or None)

    def WalletDataGet(self, address):
        api = types()[0]
        known = self.chain.exists(address)
        data = api.WalletData(walletId=1 if known else 0, balance=amount(self.chain.balance(address)),
                              lastTransactionId=self.chain.last_inner(address) or 0,
                              delegated=self._delegated(address))
        return api.WalletDataGetResult(status=status(0, "Success: " if known else ""), walletData=data)

    def WalletBalanceGet(self, address):
        api = types()[0]
        return api.WalletBalanceGetResult(status=status(0, "Success: " if self.chain.exists(address) else ""),
                                          balance=amount(self.chain.balance(address)),
                                          delegated=self._delegated(address))

    # ---- transactions -------------------------------------------------------------------------------------------------
    def _result(self, code, message, **kw):
        api = types()[0]
        fields = {"status": status(code, message), "roundNum": self.chain.head() + 1, "id": tx_id(None),
                  "fee": amount(0)}
        fields.update(kw)
        return api.TransactionFlowResult(**fields)

    def _flow(self, tx, code):
        """One line for every transaction answered, refused ones included: the load suite counts them. A call that
        carries certificates of one type names it, as contracts.CallEntries reads it: relay:Type, relayMany:Type."""
        import base58
        sci = tx.smartContract
        method = "transfer" if sci is None else sci.method or "deploy"
        if sci is not None and method in ("relay", "relayMany") and sci.params and sci.params[0].v_string:
            method += ":" + sci.params[0].v_string
        print(f"flow {base58.b58encode(bytes(tx.source)).decode()} {method} {code} {tx.id}\n", end="", flush=True)  # one write: the calls come together
        if method in ("attest", "submitDigest", "reportMintSigs", "mint"):
            # the first two arguments: a day and a kind, an hour and a digest, a deposit
            args = " ".join(str(v.v_long if v.v_string is None else v.v_string)[:66] for v in (sci.params or [])[:2])
            at = time.strftime("%Y-%m-%dT%H:%M", time.gmtime(self.chain.now_ms() / 1000))
            print(f"called {base58.b58encode(bytes(tx.source)).decode()} {method} {code} at {at} with {args}\n", end="", flush=True)

    def TransactionFlow(self, transaction):
        try:
            sci = transaction.smartContract
            if sci is not None and sci.forgetNewState:
                code, message, ret = self.chain.getter(transaction)
                if code:
                    return self._result(code, message)
                return self._result(0, "Success: ", smart_contract_result=ret)
            p = self.chain.submit(transaction)
        except blocks.Refused as e:
            self._flow(transaction, e.code)
            return self._result(e.code, e.message)
        except Exception as e:
            traceback.print_exc()
            self._flow(transaction, 1)
            return self._result(1, f"Failure: harness node: {type(e).__name__}: {e}")
        if not p.done.wait(FLOW_TIMEOUT_S):
            self._flow(transaction, 4)
            return self._result(4, "Transaction in progress: ")
        self._flow(transaction, p.code)
        if p.code:
            return self._result(p.code, p.message)
        return self._result(0, p.message, id=tx_id(p.id), stateId=tx_id(p.state_id) if p.state_id else None,
                            fee=amount(p.fee), extraFee=self._extra(p.extra) or None, smart_contract_result=p.ret)

    def _smart_info(self, t):
        """SmartTransInfo of a row (apihandler.cpp convertTransaction), None for a plain transfer."""
        api, general = types()
        outcome = {"state": t.state, "stateTransaction": tx_id(t.state_tx) if t.state_tx else None}
        if t.type == blocks.TT_DEPLOY:
            return api.SmartTransInfo(v_smartDeploy=api.SmartDeployTransInfo(**outcome))
        if t.type == blocks.TT_TOKEN_DEPLOY:
            return api.SmartTransInfo(v_tokenDeploy=api.TokenDeployTransInfo(
                name="", code="", tokenStandard=t.sci.smartContractDeploy.tokenStandard, **outcome))
        if t.type == blocks.TT_CALL:
            return api.SmartTransInfo(v_smartExecution=api.SmartExecutionTransInfo(
                method=t.sci.method, params=t.sci.params or [], **outcome))
        if t.type == blocks.TT_TOKEN_TRANSFER:
            import base58
            *names, value = t.sci.params
            keys = [base58.b58decode(p.v_string) for p in names]
            sender, receiver = keys if len(keys) == 2 else (t.source, keys[0])
            text = next((v for v in (value.v_string, value.v_big_decimal) if v is not None), "")
            return api.SmartTransInfo(v_tokenTransfer=api.TokenTransferTransInfo(
                code="", sender=sender, receiver=receiver, amount=text, **outcome))
        if t.type == blocks.TT_REPLENISH:
            return api.SmartTransInfo(v_smartExecution=api.SmartExecutionTransInfo(
                method="payable", params=[general.Variant(v_amount=amount(t.units))], **outcome))
        if t.type == blocks.TT_STATE:
            return api.SmartTransInfo(v_smartState=api.SmartStateTransInfo(
                success=t.success, executionFee=amount(t.execution_fee), returnValue=t.ret if t.success else None,
                startTransaction=tx_id(t.start)))
        if t.type == blocks.TT_EMITTED:
            return api.SmartTransInfo(v_smartState=api.SmartStateTransInfo(
                success=False, executionFee=amount(0), startTransaction=tx_id(t.start)))
        return None

    def _extra(self, extra):
        api = types()[0]
        return [api.ExtraFee(sum=amount(units), comment=comment, transactionId=tx_id(where))
                for comment, units, where in extra]

    def _sealed(self, t):
        api, general = types()
        fee = t.fee_bits - 0x10000 if t.fee_bits & 0x8000 else t.fee_bits
        trxn = api.Transaction(id=t.inner, source=t.source, target=t.target, amount=amount(t.units),
                               balance=general.Amount(integral=0, fraction=0), currency=1, signature=b"",
                               smartContract=t.sci, fee=api.AmountCommission(commission=fee), timeCreation=t.time_ms,
                               userFields=t.user_fields or None, type=t.type, smartInfo=self._smart_info(t),
                               extraFee=self._extra(t.extra) or None, poolNumber=t.seq)
        return api.SealedTransaction(id=tx_id((t.seq, t.index)), trxn=trxn)

    def TransactionsGet(self, address, offset, limit):
        api = types()[0]
        txs, total = self.chain.history(address, max(0, offset), clamp(limit))
        # as the node, `result` is never set
        return api.TransactionsGetResult(status=status(0, "Success: "), result=False, total_trxns_count=total,
                                         transactions=[self._sealed(t) for t in txs])

    def SmartContractGet(self, address):
        api = types()[0]
        c = self.chain.contract(address)
        if c is None:
            return api.SmartContractGetResult(status=status(1, "Failure: "),
                                              smartContract=api.SmartContract(address=b""))
        smart = api.SmartContract(address=address, deployer=c.deployer,
                                  smartContractDeploy=c.deploy.smartContractDeploy, objectState=c.state,
                                  createTime=c.created_ms, transactionsCount=self.chain.history(address, 0, 0)[1])
        code = (0, "Success: ") if c.state else (3, "Not found: ")
        return api.SmartContractGetResult(status=status(*code), smartContract=smart)

    # ---- blocks ---------------------------------------------------------------------------------------------------------
    def SyncStateGet(self):
        head = self.chain.head()
        return types()[0].SyncStateResult(status=status(0, "Success: "), currRound=head + 1, lastBlock=head)

    def _pool(self, b):
        return types()[0].Pool(hash=b.hash, prevHash=b.prev, time=b.time_ms, transactionsCount=len(b.txs),
                               poolNumber=b.seq, writer=b.writer, totalFee=amount(0), confidants=b.confidants,
                               realTrusted=b.real_trusted, numberTrusted=len(b.confidants), blockReward=[])

    def PoolInfoGet(self, sequence, index):
        api = types()[0]
        b = self.chain.block(sequence)
        return api.PoolInfoGetResult(status=status(0, "Success: "), isFound=b is not None,
                                     pool=self._pool(b) if b else api.Pool())

    def PoolListGetStable(self, sequence, limit):
        # as the node: `limit` sequences downwards from `sequence`, those it does not have are skipped; no status is set
        found = [self.chain.block(s) for s in range(sequence, sequence - clamp(limit), -1)] if sequence >= 0 else []
        pools = [self._pool(b) for b in found if b]
        return types()[0].PoolListGetResult(status=status(), result=False,
                                            count=pools[0].poolNumber + 1 if pools else 0, pools=pools)


# ---- the executor -------------------------------------------------------------------------------------------------------
def load_executor_harness():
    """The node's ci/contracts/executor_harness.py, its stub server without thriftpy2's 3 s client timeout (the executor
    keeps pooled connections to it)."""
    node = deploy_tx.node_dir().parent.parent
    sys.path.insert(0, str(node / "ci" / "contracts"))
    os.environ.setdefault("CREDITS_NODE", str(node))
    import executor_harness as h
    if not getattr(h.make_server, "_no_idle_timeout", False):
        make_server = h.make_server

        def no_idle_timeout(*args, **kw):
            return make_server(*args, **{**kw, "client_timeout": None})
        no_idle_timeout._no_idle_timeout = True
        h.make_server = no_idle_timeout
    return h


class ExecutorEngine:
    """blocks.Chain's engine on one executor process, driven as the node drives it."""

    def __init__(self, jar, jdk, work, java_opts=()):
        h = self.h = load_executor_harness()
        self.ex = h.Executor(jar, jdk, work, java_opts)
        self._ids = itertools.count(1000)
        times = self._times = {}                       # access id of a transaction -> its block time

        class BlockTimeStub(h.NodeStub):
            def GetDateTime(self, accessId):
                # the node knows a time only for the access id of a transaction in a block; a getter has none
                if accessId in times:
                    return h.apiexec.GetDateTimeResult(status=h.general.APIResponse(code=0, message=""),
                                                       timestamp=times[accessId])
                return h.apiexec.GetDateTimeResult(status=h.general.APIResponse(code=1, message=BLOCKTIME_FAILURE),
                                                   timestamp=0)

        self.ex.stub = BlockTimeStub()
        self._gate = threading.Condition()
        self._running, self._closed = 0, False
        self._runs, self._gets, self._get_seconds, self._base, self._restarts = 0, 0, 0.0, 0, 0

    def start(self):
        self.ex.start()

    @contextlib.contextmanager
    def _open(self):
        """A run of the executor: waits while it is being restarted."""
        with self._gate:
            self._gate.wait_for(lambda: not self._closed)
            self._running += 1
        try:
            yield
        finally:
            with self._gate:
                self._running -= 1
                self._gate.notify_all()

    def restart(self):
        """A new process of the same executor, between two runs: the runs asked meanwhile wait, none is lost. It holds no
        state, so nothing else changes. Returns the seconds it took."""
        began = time.monotonic()
        with self._gate:
            self._closed = True
            self._gate.wait_for(lambda: self._running == 0)
        try:
            self.ex.stop()
            self.ex.node_port, self.ex.port = self.h.free_port(), self.h.free_port()
            self.ex.start()
        finally:
            with self._gate:
                self._base, self._restarts = self._runs, self._restarts + 1
                self._closed = False
                self._gate.notify_all()
        return time.monotonic() - began

    def figures(self):
        """The runs and the getters so far, the seconds the getters took, the runs of the present process."""
        with self._gate:
            return {"runs": self._runs, "gets": self._gets, "getSeconds": round(self._get_seconds, 3),
                    "runsSinceStart": self._runs - self._base, "restarts": self._restarts}

    def stop(self):
        self.ex.stop()

    def set_balance(self, address, units):
        self.ex.stub.balances[address] = divmod(units, blocks.UNIT)

    def methods(self, bco):
        with self._open():
            c = self.ex.client()
            try:
                r = c.getContractMethods(bco, self.h.EXECUTOR_VERSION)
            finally:
                c.close()
        if r.status.code != 0:
            raise RuntimeError(f"getContractMethods: {self.h.first_line(r.status.message)}")
        out = {}
        for m in r.methods or []:
            out.setdefault(m.name, set()).add(len(m.arguments))
        return {name: sorted(counts) for name, counts in out.items()}

    def _run(self, caller, address, bco, state, headers, time_ms):
        with self._open():
            began = time.monotonic()
            try:
                return self._execute(caller, address, bco, state, headers, time_ms)
            finally:
                with self._gate:
                    self._runs += 1
                    if time_ms is None:                                  # a getter has no block
                        self._gets += 1
                        self._get_seconds += time.monotonic() - began

    def _execute(self, caller, address, bco, state, headers, time_ms):
        h = self.h
        access = next(self._ids)
        if time_ms is not None:
            self._times[access] = time_ms
        c = self.ex.client()
        try:
            binary = h.executor.SmartContractBinary(
                contractAddress=address, object=h.general.ClassObject(byteCodeObjects=bco, instance=state),
                stateCanModify=time_ms is not None)
            return c.executeByteCode(access, caller, binary, headers, h.EXECUTION_TIME, h.EXECUTOR_VERSION)
        finally:
            c.close()
            self._times.pop(access, None)

    def _outcome(self, r, address):
        if r.status.code != 0 or not r.results:
            return blocks.Outcome(False, error=self.h.first_line(r.status.message))
        res = r.results[0]
        if res.status.code != 0:
            return blocks.Outcome(False, ret=res.ret_val, error=self.h.first_line(res.status.message))
        return blocks.Outcome(True, ret=res.ret_val, state=(res.contractsState or {}).get(address),
                              emitted=[(t.source, t.target, t.amount.integral * blocks.UNIT + t.amount.fraction)
                                       for t in res.emittedTransactions or []])

    def deploy(self, deployer, address, bco, time_ms):
        return self._outcome(self._run(deployer, address, bco, b"", [], time_ms), address)

    def call(self, initiator, address, bco, state, method, params, time_ms):
        header = self.h.executor.MethodHeader(methodName=method, params=params)
        return self._outcome(self._run(initiator, address, bco, state, [header], time_ms), address)

    def get(self, initiator, address, bco, state, method, params):
        header = self.h.executor.MethodHeader(methodName=method, params=params)
        r = self._run(initiator, address, bco, state, [header], None)
        if r.status.code != 0:
            return r.status.code, r.status.message, None
        return 0, "", r.results[0].ret_val if r.results else None


# ---- the server -----------------------------------------------------------------------------------------------------------
def produce_loop(chain, block_ms, stop):
    next_at = time.monotonic()
    while not stop.is_set():
        next_at = max(next_at + block_ms / 1000, time.monotonic())
        stop.wait(next_at - time.monotonic())
        if stop.is_set():
            return
        try:
            chain.produce()
        except Exception:                        # a bug here must be seen: the node without blocks is no node
            traceback.print_exc()
            os._exit(1)


class Node:
    """The Thrift server and the block producer."""

    def __init__(self, chain, port, block_ms=1260, host="127.0.0.1"):
        from thriftpy2.protocol import TBinaryProtocolFactory
        from thriftpy2.rpc import make_server
        from thriftpy2.transport import TBufferedTransportFactory
        self.host, self.port = host, port
        # no client timeout: the relayer keeps idle connections
        self.handler = Handler(chain)
        self.server = make_server(types()[0].API, self.handler, host, port, proto_factory=TBinaryProtocolFactory(),
                                  trans_factory=TBufferedTransportFactory(), client_timeout=None)
        self.server.daemon = True
        self._stop = threading.Event()
        self._threads = [threading.Thread(target=self.server.serve, daemon=True),
                         threading.Thread(target=produce_loop, args=(chain, block_ms, self._stop), daemon=True)]

    def start(self):
        for t in self._threads:
            t.start()
        for _ in range(100):
            try:
                socket.create_connection((self.host, self.port), timeout=1).close()
                return
            except OSError:
                time.sleep(0.05)
        raise RuntimeError(f"nothing listens on {self.host}:{self.port}")

    def stop(self):
        self._stop.set()
        self.server.close()


def controls(engine):
    """The harness asks the chain's executor by signal, and reads the answer in the node's log: SIGUSR1 starts a fresh
    one, SIGUSR2 says what it has run."""
    def fresh():
        try:
            print(f"EXECUTOR restarted in {engine.restart():.1f} s\n", end="", flush=True)
        except Exception:                        # a node without an executor is no node
            traceback.print_exc()
            os._exit(1)

    def count():
        print("EXECUTOR " + json.dumps(engine.figures()) + "\n", end="", flush=True)

    for sig, f in ((signal.SIGUSR1, fresh), (signal.SIGUSR2, count)):
        # in a thread: the handler runs in the main one, and must not wait on a lock it may hold
        signal.signal(sig, lambda *_, f=f: threading.Thread(target=f, daemon=True).start())


def offset_clock(path):
    """The time in ms, ahead by the seconds in the file at path. The harness writes it atomically."""
    def now():
        with open(path) as f:
            return int((time.time() + int(f.read())) * 1000)
    return now


def arguments(argv):
    ap = argparse.ArgumentParser(description="The harness node (tests only)")
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--host", default="127.0.0.1")
    ap.add_argument("--jar", action="append", required=True, metavar="NAME=PATH")
    ap.add_argument("--jdk", required=True)
    ap.add_argument("--block-ms", type=int, default=1260)
    ap.add_argument("--fund", action="append", default=[], metavar="B58=CS", help="a wallet funded at the start")
    ap.add_argument("--history", type=int, default=200, help="empty blocks dated before today")
    ap.add_argument("--trusted", action="append", default=[], metavar="B58",
                    help="a wallet that was real trusted in the history blocks")
    ap.add_argument("--work", help="executor work directory (default: a temporary one)")
    ap.add_argument("--clock-offset", metavar="FILE",
                    help="seconds the node's clock runs ahead of the machine's, read at each use")
    ap.add_argument("--meter", type=int, metavar="SECONDS", help="print what the calls took, every so often (meter.py)")
    ap.add_argument("--reader", action="append", default=[], metavar="B58",
                    help="a wallet whose getters run on an executor of its own (readers.py)")
    ap.add_argument("--reader-heap", type=int, default=384, metavar="MB", help="the -Xmx of each of those executors")
    a = ap.parse_args(argv)
    if len(a.jar) != 1:
        ap.error("one --jar: every executor of a harness node runs the same")
    if "=" not in a.jar[0]:
        ap.error("--jar takes NAME=PATH")
    return a


def main(argv):
    import base58
    a = arguments(argv)
    name, _, path = a.jar[0].partition("=")
    funds = {}
    for item in a.fund:
        wallet, _, cs = item.partition("=")
        funds[base58.b58decode(wallet)] = int(cs) * blocks.UNIT

    with tempfile.TemporaryDirectory() as tmp:
        engine = ExecutorEngine(path, a.jdk, os.path.join(a.work or tmp, "executor"))
        done = threading.Event()
        for sig in (signal.SIGINT, signal.SIGTERM):
            signal.signal(sig, lambda *_: done.set())
        own = {}
        try:
            engine.start()
            controls(engine)
            chain = blocks.Chain(engine, funds=funds, history=a.history, block_ms=a.block_ms,
                                 trusted=[base58.b58decode(w) for w in a.trusted],
                                 clock=offset_clock(a.clock_offset) if a.clock_offset else None)
            if a.meter:
                engine = meter.Meter(engine, a.jdk)
                chain.engine = engine
            node = Node(chain, a.port, a.block_ms, a.host)
            if a.reader:
                for i, wallet in enumerate(a.reader):
                    reader = ExecutorEngine(path, a.jdk, os.path.join(a.work or tmp, f"reader-{i + 1}"),
                                            [f"-Xmx{a.reader_heap}m", f"-Dharness.reader={i + 1}"])
                    own[base58.b58decode(wallet)] = reader
                    reader.start()
                pool = readers.Readers(own)
                pool.attach(chain)
                pool.watch(10)
                print(f"harness node: {len(own)} executors for reads, -Xmx{a.reader_heap}m each", flush=True)
            if a.meter:
                engine.watch(chain, node.handler, a.meter)
            node.start()
            print(f"harness node: executor {name}, listening on {a.host}:{a.port}", flush=True)
            done.wait()
            node.stop()
        finally:
            for reader in own.values():
                reader.stop()
            engine.stop()
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
