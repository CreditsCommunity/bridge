#!/usr/bin/env python3
"""Tests of the harness node (plan Task 38).

    python3 -m pytest relayer/e2e/harnessnode -q

The chain and the API handler run against a scripted engine and need only thriftpy2, pynacl, base58 and the Thrift IDL
of a CreditsCommunity/node checkout ($CREDITS_NODE, or node/ at the repository root). The tests on the real contracts also
need an executor: HARNESS_JAR=contract-executor.jar HARNESS_JDK=JDK_DIR. Without them they are skipped; with
HARNESS_REQUIRE_EXECUTOR=1 (CI) a missing one is a failure.
"""
import json
import os
import signal
import pathlib
import socket
import struct
import sys
import threading
import time

import nacl.signing
import pytest

HERE = pathlib.Path(__file__).resolve().parent
CREDITS = HERE.parents[2] / "contracts" / "credits"
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(CREDITS / "tools"))

import deploy_tx  # noqa: E402

import blocks  # noqa: E402
import meter  # noqa: E402
import server  # noqa: E402

CS = 10 ** 18
FEE = deploy_tx.encode_max_fee(0.1)
JAR, JDK = os.environ.get("HARNESS_JAR"), os.environ.get("HARNESS_JDK")


# ---- transactions, built the way relayer/internal/credits/tx.go builds them ----------------------------------------
class Wallet:
    def __init__(self, n):
        self.sk = nacl.signing.SigningKey(bytes([n]) * 32)
        self.pk = bytes(self.sk.verify_key)


MASTER, ALICE, BOB = Wallet(1), Wallet(2), Wallet(3)


def variant(**kw):
    return deploy_tx.thrift()[1].Variant(**kw)


def vs(s):
    return variant(v_string=s)


def transaction(source, target, inner, *, amount=0, fee=FEE, sci=None, user_fields=None, kind=0):
    api, general = deploy_tx.thrift()
    t = api.Transaction()
    t.id = inner
    t.source = source
    t.target = target
    t.amount = general.Amount(integral=amount // CS, fraction=amount % CS)
    t.balance = general.Amount(integral=0, fraction=0)
    t.currency = 1
    t.signature = bytes(64)
    t.smartContract = sci
    t.fee = api.AmountCommission(commission=fee)
    t.timeCreation = int(time.time() * 1000)
    t.userFields = user_fields
    t.type = kind
    return t


def sign(t, wallet, fields=b"\x00"):
    msg = b"".join([t.id.to_bytes(6, "little"), t.source, t.target,
                    struct.pack("<iQ", t.amount.integral, t.amount.fraction),
                    struct.pack("<H", t.fee.commission & 0xFFFF), bytes([1]), fields])
    t.signature = wallet.sk.sign(msg).signature
    return t


def transfer(wallet, target, inner, amount, **kw):
    return sign(transaction(wallet.pk, target, inner, amount=amount, **kw), wallet)


def text_transfer(wallet, target, inner, amount, text, **kw):
    value = struct.pack("<I", len(text)) + text
    uf = b"\x00\x01" + struct.pack("<I", 1) + b"\x02" + value
    return sign(transaction(wallet.pk, target, inner, amount=amount, user_fields=uf, **kw), wallet, b"\x01" + value)


def delegation(wallet, target, inner, amount, expiry, **kw):
    value = struct.pack("<Q", expiry)
    uf = b"\x00\x01" + struct.pack("<I", 5) + b"\x01" + value
    return sign(transaction(wallet.pk, target, inner, amount=amount, user_fields=uf, **kw), wallet, b"\x01" + value)


def invocation(method, params=(), forget=False, deploy=None):
    api, _ = deploy_tx.thrift()
    return api.SmartContractInvocation(method=method, params=list(params), usedContracts=[], forgetNewState=forget,
                                       smartContractDeploy=deploy, version=1)


def call(wallet, contract, inner, method, params=(), **kw):
    sci = invocation(method, params)
    t = transaction(wallet.pk, contract, inner, sci=sci, kind=2, **kw)
    code = deploy_tx._serialize(sci)
    return sign(t, wallet, b"\x01" + struct.pack("<I", len(code)) + code)


def getter(wallet, contract, method, params=()):
    return transaction(wallet.pk, contract, 0, sci=invocation(method, params, forget=True), kind=2)


def deploy(wallet, inner, classes, source="// source", token_standard=0):
    api, general = deploy_tx.thrift()
    objs = [general.ByteCodeObject(name=n, byteCode=b) for n, b in classes]
    d = api.SmartContractDeploy(sourceCode=source, byteCodeObjects=objs, hashState="", tokenStandard=token_standard, lang=0)
    address = deploy_tx.contract_address(wallet.pk, inner, classes)
    sci = invocation("", deploy=d)
    t = transaction(wallet.pk, address, inner, sci=sci, kind=1, fee=deploy_tx.encode_max_fee(9000))
    code = deploy_tx._serialize(sci)
    return sign(t, wallet, b"\x01" + struct.pack("<I", len(code)) + code), address


# ---- a scripted engine ----------------------------------------------------------------------------------------------
class FakeEngine:
    """A contract whose state is the number of successful calls; `fail` throws, `pay` emits back to the caller."""

    def __init__(self):
        self.balances, self.seen = {}, []

    def methods(self, bco):
        return {"inc": [0], "fail": [0], "transfer": [2], "give": [1], "send": [2], "payable": [2], "get": [0], "getTime": [0]}

    def set_balance(self, address, units):
        self.balances[address] = units

    def deploy(self, deployer, address, bco, time_ms):
        return blocks.Outcome(True, state=b"\x00")

    def call(self, initiator, address, bco, state, method, params, time_ms):
        self.seen.append((method, [p for p in params], time_ms))
        if method == "fail" or method == "payable" and params[1].v_byte_array == b"bad":
            return blocks.Outcome(False, ret=vs("state: no"), error="state: no")
        out = blocks.Outcome(True, ret=vs("ok"), state=bytes([state[0] + 1]))
        if method == "give":
            out.emitted = [(address, initiator, int(params[0].v_long) * CS)]
        if method == "send":                                      # CS from the contract to any address
            out.emitted = [(address, params[0].v_byte_array, int(params[1].v_long) * CS)]
        return out

    def get(self, initiator, address, bco, state, method, params):
        if method == "fail":
            return 0, "", vs("state: no")
        return 0, "", vs(str(state[0]))


@pytest.fixture
def chain():
    c = blocks.Chain(FakeEngine(), funds={MASTER.pk: 10_000_000 * CS}, history=3)
    return c


def run(c, tx, n=2):
    p = c.submit(tx)
    for _ in range(n):
        c.produce()
    assert p.done.is_set()
    return p


def fund(c, *wallets, amount=1_000_000):
    for i, w in enumerate(wallets):
        inner = c.last_inner(MASTER.pk) + 1
        assert run(c, transfer(MASTER, w.pk, inner, amount * CS), 1).code == 0


def make_contract(c, inner=None):
    tx, address = deploy(MASTER, inner or c.last_inner(MASTER.pk) + 1, [("C", b"code")])
    assert run(c, tx).code == 0, "deploy"
    return address


COUNTER = """import com.credits.scapi.v0.SmartContract;

public class Counter extends SmartContract {
    private int count;

    public Counter() {
        super();
    }

    public void inc() {
        count++;
    }

    public int get() {
        return count;
    }
}
"""


def compiled_counter(engine):
    """The byte code of COUNTER as the executor of engine compiles it: [(name, code)]."""
    c = engine.ex.client()
    try:
        r = c.compileSourceCode(COUNTER, engine.h.EXECUTOR_VERSION)
    finally:
        c.close()
    assert r.status.code == 0, r.status.message
    return [(o.name, o.byteCode) for o in r.byteCodeObjects]


# ---- chain ------------------------------------------------------------------------------------------------------------
def test_blocks_chain_hashes(chain):
    for _ in range(5):
        chain.produce()
    head = chain.head()
    assert head == 2 + 5                                       # 3 blocks of history: 0, 1, 2
    h = server.Handler(chain)
    prev = None
    for seq in range(head + 1):
        r = h.PoolInfoGet(seq, 0)
        assert r.status.code == 0 and r.isFound and r.pool.poolNumber == seq
        assert len(r.pool.hash) == 32
        assert r.pool.prevHash == (prev or b"")
        prev = r.pool.hash
    assert not h.PoolInfoGet(head + 1, 0).isFound
    sync = h.SyncStateGet()
    assert (sync.lastBlock, sync.currRound) == (head, head + 1)


def test_pool_list_starts_at_the_block_newest_first_without_holes(chain):
    for _ in range(3):
        chain.produce()
    h = server.Handler(chain)
    head = chain.head()
    assert [p.poolNumber for p in h.PoolListGetStable(head, 4).pools] == [head, head - 1, head - 2, head - 3]
    assert [p.poolNumber for p in h.PoolListGetStable(1, 100).pools] == [1, 0]
    assert [p.poolNumber for p in h.PoolListGetStable(head + 2, 3).pools] == [head]
    assert h.PoolListGetStable(-1, 3).pools == []
    assert h.PoolListGetStable(head, 3).status.code == 0


def test_trusted_wallets_took_part_in_the_history():
    """A relayer attests `trusted` from the blocks of the 30 days before today: the harness node's history."""
    c = blocks.Chain(FakeEngine(), history=3, trusted=[ALICE.pk, BOB.pk])
    for seq in range(3):
        b = c.block(seq)
        assert set(b.confidants[1:]) == {ALICE.pk, BOB.pk}
        assert b.real_trusted == 2 ** len(b.confidants) - 1
    c.produce()
    assert c.block(3).confidants == [c.node_key]               # from then on, by delegation only


def test_history_is_dated_before_today(chain):
    midnight = chain.now_ms() // 86_400_000 * 86_400_000
    assert chain.block(2).time_ms < midnight <= chain.produce().time_ms


def test_signature_and_inner_id(chain):
    fund(chain, ALICE)
    assert chain.last_inner(ALICE.pk) is not None
    good = transfer(ALICE, BOB.pk, 5, CS)
    bad = transfer(ALICE, BOB.pk, 6, CS)
    bad.amount.integral = 2                                      # signed for 1 CS
    with pytest.raises(blocks.Refused, match="wrong signature"):
        chain.submit(bad)
    assert run(chain, good, 1).code == 0
    with pytest.raises(blocks.Refused, match="seen before"):     # the same transaction again
        chain.submit(good)
    again = run(chain, transfer(ALICE, BOB.pk, 5, 2 * CS), 1)    # a repeated inner id
    assert (again.code, again.message) == (1, "Failure: transaction is rejected by consensus")
    old = run(chain, transfer(ALICE, BOB.pk, 4, CS), 1)          # older than every id of the window
    assert old.code == 1
    assert run(chain, transfer(ALICE, BOB.pk, 7, CS), 1).code == 0
    assert chain.last_inner(ALICE.pk) == 7
    assert chain.balance(BOB.pk) == 2 * CS


def test_fees_are_charged_and_a_low_max_fee_refused(chain):
    fund(chain, ALICE, amount=10)
    with pytest.raises(blocks.Refused, match="max fee is not enough"):
        chain.submit(transfer(ALICE, BOB.pk, 1, CS, fee=deploy_tx.encode_max_fee(0.001)))
    p = run(chain, transfer(ALICE, BOB.pk, 1, CS), 1)
    assert p.fee == blocks.MIN_FEE
    assert chain.balance(ALICE.pk) == 9 * CS - blocks.MIN_FEE
    broke = run(chain, transfer(ALICE, BOB.pk, 2, 9 * CS), 1)
    assert broke.code == 1 and chain.balance(ALICE.pk) == 9 * CS - blocks.MIN_FEE


def test_unknown_wallet(chain):
    h = server.Handler(chain)
    r = h.WalletTransactionsCountGet(ALICE.pk)
    assert r.status.code == 3 and r.status.message.startswith("Not found")
    assert h.WalletBalanceGet(ALICE.pk).balance.integral == 0
    assert h.WalletDataGet(ALICE.pk).status.code == 0


def test_delegations(chain):
    fund(chain, ALICE)
    h = server.Handler(chain)
    year = int(chain.now_ms() / 1000) + 365 * 86_400
    assert run(chain, delegation(ALICE, BOB.pk, 1, 300_000 * CS, year), 1).code == 0
    assert run(chain, delegation(ALICE, BOB.pk, 2, 250_000 * CS, 1), 1).code == 0
    d = h.WalletDataGet(BOB.pk).walletData.delegated
    assert d.incoming.integral == 550_000
    timed, unlimited = sorted(d.donors, key=lambda x: x.validUntil, reverse=True)
    assert (timed.wallet, timed.sum.integral, timed.validUntil, timed.coeff) == (ALICE.pk, 300_000, year, 4)
    assert timed.fromTime > 0 and (unlimited.validUntil, unlimited.coeff) == (0, 0)
    assert chain.balance(ALICE.pk) == 450_000 * CS - 2 * blocks.MIN_FEE
    # a wallet with that stake is a node of the network: real trusted in every block
    b = chain.produce()
    assert BOB.pk in b.confidants and b.real_trusted >> b.confidants.index(BOB.pk) & 1
    assert run(chain, delegation(ALICE, BOB.pk, 3, 250_000 * CS, 2), 1).code == 0
    assert h.WalletDataGet(BOB.pk).walletData.delegated.incoming.integral == 300_000
    with pytest.raises(blocks.Refused, match="too low"):
        chain.submit(delegation(ALICE, BOB.pk, 4, CS, year))
    with pytest.raises(blocks.Refused, match="delegate"):
        chain.submit(delegation(ALICE, BOB.pk, 4, 100 * CS, 2))


def test_call_keeps_state_on_failure_and_reports_as_the_node(chain):
    contract = make_contract(chain)
    fund(chain, ALICE)
    h = server.Handler(chain)
    value = lambda: h.TransactionFlow(getter(ALICE, contract, "get")).smart_contract_result.v_string
    assert value() == "0"
    p = run(chain, call(ALICE, contract, 1, "inc"))
    assert (p.code, p.ret.v_string) == (0, "ok") and value() == "1"
    assert p.fee == blocks.MIN_FEE and [c for c, *_ in p.extra] == ["contract state fee", "contract execution fee"]
    assert p.state_id[0] > p.id[0]
    before = chain.balance(ALICE.pk)
    f = run(chain, call(ALICE, contract, 2, "fail"))
    # the node: a signed call that throws answers "call to contract failed", the exception text only as a getter
    assert (f.code, f.message, f.ret, f.fee) == (1, "call to contract failed", None, 0)
    assert value() == "1" and chain.balance(ALICE.pk) < before
    assert h.TransactionFlow(getter(ALICE, contract, "fail")).smart_contract_result.v_string == "state: no"
    with pytest.raises(blocks.Refused, match="no public method nope"):
        chain.submit(call(ALICE, contract, 3, "nope"))
    r = h.TransactionFlow(getter(ALICE, contract, "nope"))
    assert r.status.code == 1 and r.smart_contract_result is None


def test_payable_and_emitted_transfers(chain):
    contract = make_contract(chain)
    fund(chain, ALICE, amount=100)
    p = run(chain, text_transfer(ALICE, contract, 1, 10 * CS, b"bond"))
    assert p.code == 0 and chain.balance(contract) == 10 * CS
    method, params, _ = chain.engine.seen[-1]
    # the node's amount.to_string(): at least two decimals
    assert method == "payable" and params[0].v_big_decimal == "10.00" and params[1].v_byte_array == b"bond"
    before = chain.balance(ALICE.pk)
    p = run(chain, text_transfer(ALICE, contract, 2, 10 * CS, b"bad"))
    assert (p.code, p.message) == (1, "call to contract failed") and chain.balance(contract) == 10 * CS
    assert 0 < before - chain.balance(ALICE.pk) < CS // 10          # only the fees
    before = chain.balance(ALICE.pk)
    p = run(chain, call(ALICE, contract, 3, "give", [variant(v_long=4)]))
    assert p.code == 0 and chain.balance(contract) == 6 * CS
    assert [c for c, *_ in p.extra][-1] == "emitted trxs fee"
    assert 3 * CS < chain.balance(ALICE.pk) - before < 4 * CS


def test_emission_to_a_contract_fails_the_whole_call(chain):
    """G2 I-7: the network refuses CS from a contract to a contract, and the whole call with it (spec 13.1)."""
    contract, other = make_contract(chain), make_contract(chain)
    fund(chain, ALICE, BOB, amount=100)
    assert run(chain, text_transfer(ALICE, contract, 1, 10 * CS, b"bond")).code == 0
    h = server.Handler(chain)
    value = lambda: h.TransactionFlow(getter(ALICE, contract, "get")).smart_contract_result.v_string
    before = (value(), chain.balance(contract), chain.balance(other))
    for inner, target in ((2, other), (3, contract)):
        p = run(chain, call(ALICE, contract, inner, "send", [variant(v_byte_array=target), variant(v_long=4)]))
        assert (p.code, p.message) == (1, "call to contract failed")
        assert (value(), chain.balance(contract), chain.balance(other)) == before
    p = run(chain, call(ALICE, contract, 4, "send", [variant(v_byte_array=BOB.pk), variant(v_long=4)]))
    assert p.code == 0 and chain.balance(contract) == 6 * CS


def test_contract_history_newest_first(chain):
    contract = make_contract(chain)
    fund(chain, ALICE)
    run(chain, call(ALICE, contract, 1, "inc", []))
    h = server.Handler(chain)
    r = h.TransactionsGet(contract, 0, 100)
    assert r.status.code == 0 and r.total_trxns_count == 4            # deploy, its state, the call, its state
    state, execute = r.transactions[0], r.transactions[1]
    assert state.trxn.source == contract and state.trxn.smartContract is None
    assert execute.trxn.smartContract.method == "inc" and execute.trxn.source == ALICE.pk
    assert (execute.id.poolSeq, execute.id.index) < (state.id.poolSeq, state.id.index)
    assert execute.trxn.fee.commission and execute.trxn.timeCreation == chain.block(execute.id.poolSeq).time_ms
    assert [t.id for t in h.TransactionsGet(contract, 1, 1).transactions] == [execute.id]
    g = h.SmartContractGet(contract)
    assert g.status.code == 0 and g.smartContract.smartContractDeploy.sourceCode == "// source"
    assert h.SmartContractGet(BOB.pk).status.code == 1


# ---- what the node says of a contract's transactions (apihandler.cpp convertTransaction) ------------------------
TT = blocks
PENDING, SUCCESS, FAILED = 0, 1, 2


def rows(chain, address, offset=0, limit=100):
    return server.Handler(chain).TransactionsGet(address, offset, limit).transactions


def where(tx_id):
    return tx_id.poolSeq, tx_id.index


def test_call_row_is_pending_until_its_state_is_in_a_later_block(chain):
    contract = make_contract(chain)
    fund(chain, ALICE)
    p = chain.submit(call(ALICE, contract, 1, "inc"))
    chain.produce()
    info = rows(chain, contract)[0].trxn.smartInfo.v_smartExecution
    assert (info.method, info.params, info.state, info.stateTransaction) == ("inc", [], PENDING, None)
    chain.produce()
    state, execute = rows(chain, contract)[:2]
    info = execute.trxn.smartInfo.v_smartExecution
    assert execute.trxn.type == 2 and info.state == SUCCESS and where(info.stateTransaction) == where(state.id)
    assert state.id.poolSeq > execute.id.poolSeq and where(state.id) == p.state_id
    st = state.trxn.smartInfo.v_smartState
    assert state.trxn.type == 3 and state.trxn.source == state.trxn.target == contract
    assert st.success and where(st.startTransaction) == where(execute.id) and st.returnValue.v_string == "ok"
    assert st.executionFee.fraction == blocks.EXECUTION_FEE
    assert [e.comment for e in execute.trxn.extraFee] == ["contract state fee", "contract execution fee"]


def test_failed_call_payable_deploy_and_emitted_rows(chain):
    contract = make_contract(chain)
    fund(chain, ALICE, amount=100)
    deployed = rows(chain, contract)[-1]
    info = deployed.trxn.smartInfo.v_smartDeploy
    assert deployed.trxn.type == 1 and info.state == SUCCESS and info.stateTransaction.poolSeq > deployed.id.poolSeq

    run(chain, call(ALICE, contract, 1, "fail"))
    state, failed = rows(chain, contract)[:2]
    assert failed.trxn.smartInfo.v_smartExecution.state == FAILED
    assert where(failed.trxn.smartInfo.v_smartExecution.stateTransaction) == where(state.id)
    assert not state.trxn.smartInfo.v_smartState.success and state.trxn.smartInfo.v_smartState.returnValue is None

    run(chain, text_transfer(ALICE, contract, 2, 10 * CS, b"bond"))
    state, paid = rows(chain, contract)[:2]
    info = paid.trxn.smartInfo.v_smartExecution
    assert paid.trxn.type == 4 and paid.trxn.smartContract is None and paid.trxn.userFields == b"bond"
    assert (info.method, info.params[0].v_amount.integral, info.state) == ("payable", 10, SUCCESS)
    assert paid.trxn.amount.integral == 10 and where(info.stateTransaction) == where(state.id)

    run(chain, call(ALICE, contract, 3, "give", [variant(v_long=4)]))
    emitted, state, execute = rows(chain, contract)[:3]
    assert emitted.trxn.type == 16 and (emitted.trxn.source, emitted.trxn.target) == (contract, ALICE.pk)
    assert emitted.trxn.amount.integral == 4 and state.id.poolSeq == emitted.id.poolSeq
    assert where(emitted.trxn.smartInfo.v_smartState.startTransaction) == where(execute.id)
    # pages: newest first, the node's limit of 100, a negative offset is 0
    assert [t.id for t in rows(chain, contract, -5, 2)] == [emitted.id, state.id]
    assert [t.id for t in rows(chain, contract, 2, 1)] == [execute.id]
    assert rows(chain, contract, 0, 0) == []


def test_token_rows(chain):
    tx, token = deploy(MASTER, 1, [("T", b"code")], token_standard=3)
    assert run(chain, tx).code == 0
    fund(chain, ALICE)
    assert rows(chain, token)[-1].trxn.type == 5                    # TT_TokenDeploy
    assert rows(chain, token)[-1].trxn.smartInfo.v_tokenDeploy.state == SUCCESS
    run(chain, call(ALICE, token, 1, "transfer", [vs(deploy_tx_b58(BOB.pk)), vs("5")]))
    execute = rows(chain, token)[1]
    info = execute.trxn.smartInfo.v_tokenTransfer
    assert execute.trxn.type == 6 and execute.trxn.smartContract.method == "transfer"
    assert (info.sender, info.receiver, info.amount, info.state) == (ALICE.pk, BOB.pk, "5", SUCCESS)


def test_bad_deploy_address(chain):
    tx, _ = deploy(MASTER, 1, [("C", b"code")])
    tx.target = bytes(32)
    code = deploy_tx._serialize(tx.smartContract)
    sign(tx, MASTER, b"\x01" + struct.pack("<I", len(code)) + code)
    with pytest.raises(blocks.Refused, match="Bad smart contract address"):
        chain.submit(tx)


def test_over_thrift_with_block_producer(chain):
    """The server as the relayer reaches it: a connection that stays idle longer than thriftpy2's 3 s is kept."""
    from thriftpy2.protocol import TBinaryProtocolFactory
    from thriftpy2.rpc import make_client
    from thriftpy2.transport import TBufferedTransportFactory
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    node = server.Node(chain, port, block_ms=100)
    node.start()
    try:
        api, _ = deploy_tx.thrift()
        c = make_client(api.API, "127.0.0.1", port, proto_factory=TBinaryProtocolFactory(),
                        trans_factory=TBufferedTransportFactory(), timeout=20000)
        head = c.SyncStateGet().lastBlock
        time.sleep(3.5)
        assert c.SyncStateGet().lastBlock > head + 10
        r = c.TransactionFlow(transfer(MASTER, ALICE.pk, 1, CS))
        assert r.status.code == 0 and r.status.message.startswith("Success: ") and r.fee.fraction > 0
        r = c.TransactionFlow(transfer(MASTER, ALICE.pk, 1, 2 * CS))             # the same inner id again
        assert (r.status.code, r.status.message) == (1, "Failure: transaction is rejected by consensus")
        c.close()
    finally:
        node.stop()


# ---- the real contracts on the executor -------------------------------------------------------------------------------
@pytest.fixture(scope="module")
def real(tmp_path_factory):
    if not (JAR and JDK):
        assert os.environ.get("HARNESS_REQUIRE_EXECUTOR") != "1", "HARNESS_JAR and HARNESS_JDK are required"
        pytest.skip("no executor: set HARNESS_JAR and HARNESS_JDK")
    engine = server.ExecutorEngine(JAR, JDK, str(tmp_path_factory.mktemp("executor")))
    engine.start()
    chain = blocks.Chain(engine, funds={MASTER.pk: 10_000_000 * CS})
    stop = threading.Event()
    producer = threading.Thread(target=server.produce_loop, args=(chain, 200, stop), daemon=True)
    producer.start()
    yield server.Handler(chain)
    stop.set()
    producer.join(30)
    engine.stop()


def deploy_real(h, name, consts=None):
    sys.path.insert(0, str(CREDITS / "tests" / "harness"))
    import contract as cm
    classes = [(o.name, o.byteCode) for o in cm.load_classes(name, consts)]
    tx, address = deploy(MASTER, (h.chain.last_inner(MASTER.pk) or 0) + 1, classes)
    r = h.TransactionFlow(tx)
    assert r.status.code == 0, r.status.message
    return address


def signed(h, address, method, params=()):
    last = h.chain.last_inner(MASTER.pk) or 0
    return h.TransactionFlow(call(MASTER, address, last + 1, method, params))


@pytest.fixture(scope="module")
def registry(real):
    return deploy_real(real, "CsUsdcRegistry")


def test_execute_and_getter_on_registry(real, registry):
    r = real.TransactionFlow(getter(MASTER, registry, "getState"))
    assert r.status.code == 0 and r.smart_contract_result.v_string.startswith("{"), r.smart_contract_result
    r = signed(real, registry, "getApplyNonce", [vs(deploy_tx_b58(ALICE.pk))])
    assert r.status.code == 0, r.status.message
    v = r.smart_contract_result
    assert [x for x in (v.v_long, v.v_long_box) if x is not None] == [0], v
    newest = real.TransactionsGet(registry, 0, 10).transactions
    execute = next(t for t in newest if t.trxn.smartContract is not None and t.trxn.smartContract.method)
    assert execute.trxn.smartContract.method == "getApplyNonce"
    assert [p.v_string for p in execute.trxn.smartContract.params] == [deploy_tx_b58(ALICE.pk)]


def test_failed_call_message(real, registry, capfd):
    # the exception text is the value of a getter that throws: Registry carries no certificate of this type
    r = real.TransactionFlow(getter(MASTER, registry, "getCertDone", [vs("NoSuchType"), vs("")]))
    assert r.status.code == 0 and r.smart_contract_result.v_string.startswith("state"), r.smart_contract_result
    # relay reads the block time before it looks at the type: as a getter it fails there, as on the node
    params = [vs("NoSuchType"), vs(""), vs(""), vs("")]
    r = real.TransactionFlow(getter(MASTER, registry, "relay", params))
    assert r.status.code == 0 and r.smart_contract_result.v_string == "Credits Node error: Failure: "
    # as a signed call it throws and the node says only that; why is in the harness node's log
    capfd.readouterr()
    r = signed(real, registry, "relay", params)
    assert (r.status.code, r.status.message) == (1, "call to contract failed")
    assert "relay failed: java.lang.IllegalStateException: state" in capfd.readouterr().out


def test_timed_getter_fails_plain(real):
    token = deploy_real(real, "CsUsdcToken", {"REGISTRY_KEY": deploy_tx_b58(ALICE.pk), "SET0_HASH": "0x" + "11" * 32})
    plain = real.TransactionFlow(getter(MASTER, token, "getTime"))
    assert plain.status.code == 0, plain.status.message
    assert plain.smart_contract_result.v_string == "Credits Node error: Failure: "
    r = signed(real, token, "getTime")
    assert r.status.code == 0, r.status.message
    assert r.smart_contract_result.v_long >= 0 and r.fee.fraction > 0
    # getPause reads no block time (spec 9.30): a plain getter answers
    pause = real.TransactionFlow(getter(MASTER, token, "getPause"))
    assert pause.status.code == 0 and pause.smart_contract_result.v_string.startswith("0|")
    state = real.TransactionFlow(getter(MASTER, token, "getState"))
    assert state.status.code == 0 and "|" in state.smart_contract_result.v_string


def deploy_tx_b58(pk):
    import base58
    return base58.b58encode(pk).decode()


# ---- deploy10.py: what it refuses (what it deploys is proven by node_test.go) -----------------------------------------
def deploy10():
    sys.path.insert(0, str(HERE.parent))
    import deploy10 as module
    return module


@pytest.fixture
def key_file(tmp_path):
    import base58
    path = tmp_path / "deployer.key"
    path.write_text(base58.b58encode(bytes(MASTER.sk) + MASTER.pk).decode() + "\n")
    path.chmod(0o600)
    return path


@pytest.mark.parametrize("chain_id", ["137", "137L", "0137", "0x89", " 137"])
def test_deploy10_refuses_mainnet_chain_id(key_file, chain_id, capsys):
    with pytest.raises(SystemExit) as e:
        deploy10().main(["wave1", "--api", "127.0.0.1:1", "--deployer-key", str(key_file),
                         "--consts", f"EVM_CHAIN_ID={chain_id}", "USDC_TOKEN=0x" + "22" * 20])
    assert e.value.code and "EVM_CHAIN_ID" in str(e.value.code)


def test_deploy10_api_addresses():
    d = deploy10()
    for good in ("127.0.0.1:9090", "localhost:9090", "10.1.2.3:1", "172.31.0.2:9090", "192.168.1.1:9090", "[::1]:9090"):
        d.check_api(good)
    for bad in ("8.8.8.8:9090", "node.example.org:9090", "172.32.0.1:9090", "0.0.0.0:9090", "[2001:4860::1]:9090",
                "127.0.0.1", ":9090", "127.0.0.1:x"):
        with pytest.raises(SystemExit):
            d.check_api(bad)


def test_deploy10_key_file_only_and_never_printed(key_file, capsys, tmp_path):
    d = deploy10()
    assert bytes(d.load_key(str(key_file)).verify_key) == MASTER.pk
    secret = key_file.read_text().strip()
    key_file.chmod(0o644)
    with pytest.raises(SystemExit) as e:
        d.load_key(str(key_file))
    assert secret not in str(e.value.code)
    broken = tmp_path / "broken"
    broken.write_text(secret[:-5])
    broken.chmod(0o600)
    with pytest.raises(SystemExit) as e:
        d.load_key(str(broken))
    out = capsys.readouterr()
    assert secret[:-5] not in str(e.value.code) + out.out + out.err


class FakeNodeApi:
    """A node API that answers SyncStateGet only, and records what it was asked."""

    def __init__(self, last_block, code=0):
        self.last_block, self.code, self.asked = last_block, code, []

    def SyncStateGet(self):
        self.asked.append("SyncStateGet")
        api = deploy_tx.thrift()[0]
        return api.SyncStateResult(status=server.status(self.code, "x"), currRound=1, lastBlock=self.last_block)


@pytest.fixture
def fake_api():
    from thriftpy2.protocol import TBinaryProtocolFactory
    from thriftpy2.rpc import make_server
    from thriftpy2.transport import TBufferedTransportFactory
    servers = []

    def start(handler):
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        srv = make_server(deploy_tx.thrift()[0].API, handler, "127.0.0.1", port, proto_factory=TBinaryProtocolFactory(),
                          trans_factory=TBufferedTransportFactory())
        srv.daemon = True
        threading.Thread(target=srv.serve, daemon=True).start()
        servers.append(srv)
        for _ in range(100):
            try:
                socket.create_connection(("127.0.0.1", port), timeout=1).close()
                break
            except OSError:
                time.sleep(0.05)
        return f"127.0.0.1:{port}"
    yield start
    for srv in servers:
        srv.close()


class KeyRead(Exception):
    pass


def run_deploy10(monkeypatch, wave, api):
    """deploy10 up to the key file: KeyRead when it gets that far."""
    d = deploy10()

    def load_key(path):
        raise KeyRead(path)
    monkeypatch.setattr(d, "load_key", load_key)
    d.main([wave, "--api", api, "--deployer-key", "/nonexistent",
            "--consts", "USDC_TOKEN=0x" + "22" * 20, "REGISTRY_KEY=" + deploy_tx_b58(ALICE.pk)])


@pytest.mark.parametrize("wave", ["wave1", "wave2"])
@pytest.mark.parametrize("last_block, code", [(190_526_308, 0), (5_000_001, 0), (120, 1), (None, 0), (-1, 0)])
def test_deploy10_refuses_a_chain_not_proven_a_test_one(monkeypatch, fake_api, wave, last_block, code):
    node = FakeNodeApi(last_block, code)
    with pytest.raises(SystemExit) as e:                                 # not KeyRead: the key is not opened
        run_deploy10(monkeypatch, wave, fake_api(node))
    assert "test chain" in str(e.value.code)
    assert node.asked == ["SyncStateGet"]


@pytest.mark.parametrize("wave", ["wave1", "wave2"])
def test_deploy10_refuses_a_node_that_does_not_answer(monkeypatch, wave):
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        api = f"127.0.0.1:{s.getsockname()[1]}"
    with pytest.raises(SystemExit) as e:
        run_deploy10(monkeypatch, wave, api)
    assert "test chain" in str(e.value.code)


@pytest.mark.parametrize("wave", ["wave1", "wave2"])
def test_deploy10_goes_on_with_a_young_chain(monkeypatch, fake_api, wave):
    node = FakeNodeApi(120)
    with pytest.raises(KeyRead):
        run_deploy10(monkeypatch, wave, fake_api(node))
    assert node.asked == ["SyncStateGet"]


def test_deploy10_names_this_hosts_mainnet_node(monkeypatch):
    with pytest.raises(SystemExit) as e:                                 # refused by the address alone: no connection
        deploy10().check_api("172.17.0.2:9090")
    assert "172.17.0.2" in str(e.value.code) and "mainnet node" in str(e.value.code)


# ---- the meter (server.py --meter) ------------------------------------------------------------------------------------
def test_meter_measures_getters_on_the_state_of_then_and_of_now(chain):
    m = meter.Meter(chain.engine, freeze_s=0)
    chain.engine = m
    h = server.Handler(chain)
    m.watch(chain, h, 3600)
    address = make_contract(chain)
    h.TransactionFlow(getter(MASTER, address, "get"))
    name = f"{meter.short(address)} get"
    assert set(m.window(chain, 60)["probe_then_now_ms"]) == {name}
    assert run(chain, call(MASTER, address, chain.last_inner(MASTER.pk) + 1, "inc")).code == 0
    seen, get = [], m._engine.get
    m._engine.get = lambda *a: seen.append(a[3]) or get(*a)
    h.TransactionFlow(getter(MASTER, address, "get"))
    h.SyncStateGet()
    w = m.window(chain, 60)
    assert seen == [b"\x01", b"\x00", b"\x01"]                 # the call's, then the probe's: the kept state and the present
    assert w["gets"] == 1 and w["took"]["get " + name][0] == 1 and w["took"]["api SyncStateGet"][0] == 1
    assert w["states"] == {meter.short(address): 1} and w["lists"]["blocks"] == chain.head() + 1
    json.dumps(w)
    assert m.window(chain, 60)["gets"] == 0


def test_flow_names_the_type_of_a_batch(chain, capsys):
    h = server.Handler(chain)
    for method, params in (("relayMany", [vs("MintOrder"), vs("0|x#s")]), ("mintMany", [vs("0|x#s")])):
        t = transaction(MASTER.pk, BOB.pk, 1, sci=invocation(method, params))
        h._flow(t, 0)
    lines = [l.split() for l in capsys.readouterr().out.splitlines() if l.startswith("flow ")]
    assert [l[2] for l in lines] == ["relayMany:MintOrder", "mintMany"]


# ---- what the executor ran, and a fresh one ------------------------------------------------------------------------------
def test_the_two_signals_of_the_harness_count_and_restart(capsys):
    class Engine:
        restarts = 0

        def figures(self):
            return {"runs": 5, "gets": 3, "getSeconds": 0.25, "runsSinceStart": 5, "restarts": self.restarts}

        def restart(self):
            self.restarts += 1
            return 0.1

    engine = Engine()
    before = [(s, signal.getsignal(s)) for s in (signal.SIGUSR1, signal.SIGUSR2)]
    try:
        server.controls(engine)
        os.kill(os.getpid(), signal.SIGUSR1)
        out = ""
        for _ in range(100):
            time.sleep(0.05)
            out += capsys.readouterr().out
            if "EXECUTOR restarted" in out:
                break
        os.kill(os.getpid(), signal.SIGUSR2)
        for _ in range(100):
            time.sleep(0.05)
            out += capsys.readouterr().out
            if "EXECUTOR {" in out:
                break
    finally:
        [signal.signal(s, h) for s, h in before]
    said = [line for line in out.splitlines() if line.startswith("EXECUTOR ")]
    assert said[0].startswith("EXECUTOR restarted in ")
    assert json.loads(said[1][len("EXECUTOR "):]) == {"runs": 5, "gets": 3, "getSeconds": 0.25, "runsSinceStart": 5,
                                                    "restarts": 1}


def test_a_fresh_executor_loses_no_run_and_the_runs_are_counted(real, registry):
    engine = real.chain.engine
    pid, at_start = engine.ex.proc.pid, engine.figures()
    stop, answers = threading.Event(), []

    def ask():
        while not stop.is_set():
            answers.append(real.TransactionFlow(getter(MASTER, registry, "getState")).status.code)
    asking = [threading.Thread(target=ask) for _ in range(4)]
    [t.start() for t in asking]
    time.sleep(2)
    before = len(answers)
    engine.restart()
    time.sleep(2)
    stop.set()
    [t.join() for t in asking]
    now = engine.figures()
    assert engine.ex.proc.pid != pid and before > 0 and len(answers) > before and set(answers) == {0}
    # every getter asked is a run; the runs of the process begin again, those of the node do not
    assert now["gets"] - at_start["gets"] == len(answers) and now["runs"] - at_start["runs"] == len(answers)
    assert 0 < now["runsSinceStart"] <= len(answers) - before + 4 and now["restarts"] == at_start["restarts"] + 1
    assert now["getSeconds"] > at_start["getSeconds"]
