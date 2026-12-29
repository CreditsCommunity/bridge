"""The chain of the harness node: transactions checked the way the node checks them, a ledger (balances, fees, inner ids,
delegations, contract states) and hash-chained blocks. Contracts run on an engine given by the caller (server.py:
the executor), so everything here works without one.

Amounts are integers of 10^-18 CS. The node's sources the rules come from: api/src/apihandler.cpp (checkTransaction,
smartTransactionFlow, convertTransaction), csnode/src/itervalidator.cpp, fee.cpp, walletscache.cpp.

What is simplified against a real node: one producer, no fork or block removal; a contract's execution fee is a constant;
the state of a call executed in block N is recorded in block N+1; staking and rewards do not exist.
"""
import collections
import dataclasses
import hashlib
import struct
import threading
import time

import base58
import nacl.exceptions
import nacl.signing

import deploy_tx

UNIT = 10 ** 18                                  # units in 1 CS
DAY_MS = 86_400_000
MIN_FEE = 8_740_234_375_000_000                  # 0.008740234375 CS: the cheapest transaction and the state fee
EXECUTION_FEE = MIN_FEE // 100
MIN_DELEGATION = 5 * UNIT
NODE_STAKE = 500_000 * UNIT                      # incoming delegations that make a wallet a node in the consensus
MAX_CONFIDANTS = 63
TAIL = 1024                                      # inner ids the node remembers per wallet (TransactionsTail)
THREE_MONTHS_S = 7_862_400
# fee.cpp: (size below, fee of a deploy, fee of another transaction)
FEE_LEVELS = ((5 * 1024, 0.087402, 0.008740), (20 * 1024, 0.174805, 0.034961), (50 * 1024, 0.437500, 0.139648),
              (100 * 1024, 17.87109, 17.87109), (256 * 1024, 89.55078, 89.55078))
UF_TEXT, UF_DELEGATED = 1, 5
UF_INTEGER, UF_STRING, UF_AMOUNT = 1, 2, 3
DELEGATE, WITHDRAW, DELEGATE_MIN_UTC = 1, 2, 4
TT_TRANSFER, TT_DEPLOY, TT_CALL, TT_STATE, TT_REPLENISH, TT_TOKEN_DEPLOY, TT_TOKEN_TRANSFER = 0, 1, 2, 3, 4, 5, 6
TT_DELEGATION, TT_REVOKE_DELEGATION, TT_EMITTED = 7, 8, 16
SOS_PENDING, SOS_SUCCESS, SOS_FAILED = 0, 1, 2  # api.SmartOperationState

REJECTED = "Failure: transaction is rejected by consensus"


class Refused(Exception):
    """A transaction the API refuses: nothing happens and nothing is paid."""

    def __init__(self, message, code=1):
        super().__init__(message)
        self.message, self.code = message, code


@dataclasses.dataclass
class Outcome:
    """What the engine answers for a deploy or a call."""
    ok: bool
    ret: object = None                           # general.Variant
    state: bytes = None
    emitted: list = dataclasses.field(default_factory=list)   # [(source, target, units)]
    error: str = ""


class Pending:
    """A submitted transaction; `done` is set when the block that decides it is sealed."""

    def __init__(self, tx):
        self.tx = tx
        self.done = threading.Event()
        self.code, self.message, self.ret = 0, "", None
        self.id = None                            # (seq, index) of the transaction
        self.state_id = None
        self.fee = 0
        self.extra = []                           # [(comment, units, (seq, index))]

    def finish(self, code, message):
        self.code, self.message = code, message
        self.done.set()


@dataclasses.dataclass
class Sealed:
    """A transaction in a block, as TransactionsGet gives it."""
    seq: int
    index: int
    inner: int
    source: bytes
    target: bytes
    units: int
    fee_bits: int
    time_ms: int
    type: int
    sci: object = None
    user_fields: bytes = None                    # as the node gives them: the Text field, or the delegation re-encoded
    state: int = SOS_PENDING                     # of a deploy, call or payment to a contract
    state_tx: tuple = None                       # and where its new state is
    success: bool = False                        # of a state row
    start: tuple = None                          # the call of a state or emitted row
    ret: object = None                           # returned, of a successful state row
    execution_fee: int = 0                       # of a state row
    extra: list = dataclasses.field(default_factory=list)     # [(comment, units, (seq, index))]


@dataclasses.dataclass
class Block:
    seq: int
    hash: bytes
    prev: bytes
    time_ms: int
    writer: bytes
    confidants: list
    real_trusted: int
    txs: list


@dataclasses.dataclass
class Contract:
    bco: list
    state: bytes
    deploy: object                               # the invocation that deployed it
    deployer: bytes
    created_ms: int = 0

    @property
    def token_standard(self):
        """Of a token contract, 0 otherwise (the node asks the executor; here the deploy says it)."""
        return self.deploy.smartContractDeploy.tokenStandard or 0


@dataclasses.dataclass
class Delegation:
    source: bytes
    target: bytes
    units: int
    expiry: int                                  # Unix seconds, 0 for no limit
    from_s: int
    coeff: int


def fee_units(bits):
    """csdb::AmountCommission as units."""
    return (bits & 0x3FF) * 10 ** (bits >> 10 & 0x1F) // 1024      # exact: mantissa / 1024 * 10^(exp - 18) CS


def serialize(sci):
    return deploy_tx._serialize(sci)


def parse_user_fields(blob):
    """The user fields the node takes from api.Transaction.userFields: {id: (type, value)}."""
    if not blob:
        return {}
    if blob[0]:
        return {UF_TEXT: (UF_STRING, bytes(blob))}
    out, i = {}, 2
    try:
        for _ in range(blob[1]):
            field, kind = struct.unpack_from("<IB", blob, i)
            i += 5
            if kind == UF_INTEGER:
                out[field] = (kind, struct.unpack_from("<Q", blob, i)[0])
                i += 8
            elif kind == UF_STRING:
                size = struct.unpack_from("<I", blob, i)[0]
                i += 4
                if i + size > len(blob):
                    break
                out[field] = (kind, bytes(blob[i:i + size]))
                i += size
            elif kind == UF_AMOUNT:
                out[field] = (kind, struct.unpack_from("<iQ", blob, i))
                i += 12
            else:
                break
    except (struct.error, IndexError):
        pass
    return out


def signed_payload(tx, fields):
    """Transaction::to_byte_stream_for_sig of the node, source and target as public keys."""
    out = [(tx.id & (2 ** 48 - 1)).to_bytes(6, "little"), tx.source, tx.target,
           struct.pack("<iQ", tx.amount.integral, tx.amount.fraction),
           struct.pack("<HB", tx.fee.commission & 0xFFFF, 1), bytes([len(fields)])]
    for field in sorted(fields):
        kind, value = fields[field]
        if kind == UF_INTEGER:
            out.append(struct.pack("<Q", value))
        elif kind == UF_STRING:
            out.append(struct.pack("<I", len(value)) + value)
        else:
            out.append(struct.pack("<iQ", *value))
    return b"".join(out)


def amount_text(units):
    """csdb::Amount::to_string: at least two decimals, else no trailing zeros."""
    whole, fraction = divmod(units, UNIT)
    decimals = f"{fraction:018d}".rstrip("0")
    return f"{whole}.{decimals:0<2}"


def is_token_transfer(sci):
    """TokensMaster::isTransfer: transfer(to, amount) or transferFrom(from, to, amount) with the addresses as strings."""
    params = sci.params or []
    addresses = {"transfer": 1, "transferFrom": 2}.get(sci.method)
    return addresses is not None and len(params) == addresses + 1 and all(
        p.v_string is not None for p in params[:addresses])


def row_user_fields(fields):
    """userFields of a transfer as convertTransaction gives them."""
    if UF_DELEGATED in fields:
        return struct.pack("<BBIBQ", 0, 1, UF_DELEGATED, UF_INTEGER, fields[UF_DELEGATED][1])
    return fields.get(UF_TEXT, (None, None))[1]


class Chain:
    def __init__(self, engine, *, funds=None, history=200, block_ms=1260, clock=None, node_key=None, trusted=()):
        self.engine = engine
        self.clock = clock or (lambda: int(time.time() * 1000))
        self.node_key = node_key or hashlib.sha256(b"harness node").digest()
        self.lock = threading.RLock()
        self._producing = threading.Lock()
        self.balances = dict(funds or {})
        self.used = collections.defaultdict(set)     # wallet -> inner ids
        self.delegations = []
        self.contracts = {}
        self.blocks = []
        self.txs_of = collections.defaultdict(list)  # address -> [Sealed], oldest first
        self._queue = []                             # submitted, not yet in a block
        self._running = []                           # (pending, Sealed) of the last block, to execute
        self._signatures = set()
        self._call_methods = {}
        # empty blocks dated just before today: the full-node check needs old blocks below the first block of the day
        midnight = self.clock() // DAY_MS * DAY_MS
        for i in range(history):
            self._seal(midnight - (history - i) * block_ms, [], trusted)
        if not history:
            self._seal(self.clock(), [])

    # ---- reads --------------------------------------------------------------------------------------------------------
    def now_ms(self):
        return self.clock()

    def head(self):
        with self.lock:
            return len(self.blocks) - 1

    def block(self, seq):
        with self.lock:
            return self.blocks[seq] if 0 <= seq < len(self.blocks) else None

    def exists(self, wallet):
        with self.lock:
            return wallet in self.balances

    def balance(self, wallet):
        with self.lock:
            return self.balances.get(wallet, 0)

    def last_inner(self, wallet):
        with self.lock:
            if wallet not in self.balances:
                return None
            return max(self.used.get(wallet) or (0,))

    def delegated(self, wallet):
        """(incoming, outgoing) delegations of wallet."""
        with self.lock:
            return ([dataclasses.replace(d) for d in self.delegations if d.target == wallet],
                    [dataclasses.replace(d) for d in self.delegations if d.source == wallet])

    def history(self, address, offset, limit):
        with self.lock:
            txs = self.txs_of.get(address, [])
            # copies: the outcome of a row is set when its state is recorded
            return [dataclasses.replace(t) for t in txs[::-1][offset:offset + limit]], len(txs)

    def contract(self, address):
        with self.lock:
            c = self.contracts.get(address)
            return dataclasses.replace(c) if c else None

    # ---- the API's checks ----------------------------------------------------------------------------------------------
    def methods(self, address, bco):
        if address not in self._call_methods:
            self._call_methods[address] = self.engine.methods(bco)
        return self._call_methods[address]

    def check_method(self, address, contract, sci):
        """api/src/callcheck.cpp, the name and the number of arguments."""
        counts = self.methods(address, contract.bco).get(sci.method)
        if counts is None:
            raise Refused(f"the contract has no public method {sci.method}(): the call would fail and its fee be paid")
        if len(sci.params or []) not in counts:
            raise Refused(f"{sci.method} takes {' or '.join(map(str, counts))} arguments, the call passes "
                          f"{len(sci.params or [])}: it would fail and its fee be paid")

    def getter(self, tx):
        """A transaction with forgetNewState: run on the last state, nothing checked, nothing kept, nothing paid."""
        contract = self.contract(tx.target)
        if contract is None:
            raise Refused("Failure: ")
        sci = tx.smartContract
        self.check_method(tx.target, contract, sci)
        return self.engine.get(tx.source, tx.target, contract.bco, contract.state, sci.method, list(sci.params or []))

    def _kind(self, tx, fields):
        sci = tx.smartContract
        if sci is not None:
            return TT_DEPLOY if not sci.method else TT_CALL
        if tx.target in self.contracts and UF_DELEGATED not in fields:
            return TT_REPLENISH
        return TT_TRANSFER

    def _fields(self, tx):
        sci = tx.smartContract
        if sci is None:
            return parse_user_fields(tx.userFields)
        fields = {0: (UF_STRING, serialize(sci))}
        if sci.method and tx.userFields and tx.userFields[0]:
            fields[UF_TEXT] = (UF_STRING, tx.userFields)
        return fields

    def _counted_bits(self, kind, fields, payload):
        size = len(payload) + deploy_tx.STREAM_EXTRA
        if not fields or (kind == TT_TRANSFER or kind == TT_REPLENISH) and size <= 152:
            return deploy_tx.encode_max_fee(0.008740234375)
        for limit, deploy, other in FEE_LEVELS:
            if size < limit:
                return deploy_tx.encode_max_fee(deploy if kind == TT_DEPLOY else other)
        return deploy_tx.encode_max_fee(FEE_LEVELS[-1][1])

    def submit(self, tx):
        """Check a transaction as the API does and queue it for the next block. Raises Refused."""
        with self.lock:
            sci = tx.smartContract
            if tx.amount.integral < 0 or tx.amount.fraction < 0:
                raise Refused("The amount of transaction is negative")
            units = tx.amount.integral * UNIT + tx.amount.fraction
            if len(tx.source or b"") != 32 or len(tx.target or b"") != 32:
                raise Refused("Failure: bad address")
            if tx.source not in self.balances:
                raise Refused("Transaction's source doesn't exist in blockchain.")
            if sci is not None and not sci.method:
                if sci.smartContractDeploy is None or not sci.smartContractDeploy.sourceCode:
                    raise Refused("Malformed contract deployment, source code is not provided")
            elif sci is not None and sci.smartContractDeploy is not None:
                raise Refused("Malformed contract execution, unnecessary info provided (smartContractDeploy)")
            fields = self._fields(tx)
            payload = signed_payload(tx, fields)
            kind = self._kind(tx, fields)
            counted = self._counted_bits(kind, fields, payload)
            need = fee_units(counted) + (MIN_FEE if kind != TT_TRANSFER else 0)
            if fee_units(tx.fee.commission & 0xFFFF) < need:
                raise Refused("Transaction's max fee is not enough to issue transaction. Counted fee will be "
                              f"{need / UNIT:.6f}.")
            if UF_DELEGATED in fields:
                self._check_delegation(tx, units, fields[UF_DELEGATED][1])
            try:
                nacl.signing.VerifyKey(bytes(tx.source)).verify(payload, bytes(tx.signature or b""))
            except (nacl.exceptions.BadSignatureError, ValueError):
                raise Refused("Transaction has wrong signature.")
            if kind in (TT_CALL, TT_REPLENISH):
                contract = self.contracts.get(tx.target)
                if contract is None:
                    raise Refused("Failure: ")
                if kind == TT_CALL:
                    self.check_method(tx.target, contract, sci)
                    if sci.method == "payable":              # consensus drops a direct call of payable()
                        raise Refused(REJECTED)
            if kind == TT_DEPLOY:
                code = b"".join(o.byteCode for o in sci.smartContractDeploy.byteCodeObjects)
                expected = hashlib.blake2s(tx.source + (tx.id & (2 ** 48 - 1)).to_bytes(6, "little") + code).digest()
                if expected != tx.target:
                    raise Refused(f"Bad smart contract address, expected {base58.b58encode(expected).decode()}")
            signature = bytes(tx.signature)
            if signature in self._signatures:
                raise Refused("This transaction has been seen before")
            self._signatures.add(signature)
            p = Pending(tx)
            p.kind, p.units, p.counted, p.fields, p.payload = kind, units, counted, fields, payload
            self._queue.append(p)
            return p

    def _check_delegation(self, tx, units, flag):
        if units < MIN_DELEGATION:
            raise Refused("The amount of transaction is too low")
        if flag != WITHDRAW:
            if flag != DELEGATE and flag < DELEGATE_MIN_UTC:
                raise Refused("Unknown reject reason.")
            if tx.target in self.contracts:
                raise Refused("Such kind of transactions is prohibited for this recipient")
            return
        d = self._unlimited(tx.source, tx.target)
        if d is None:
            raise Refused("No such delegate in your list")
        if d.units < units:
            raise Refused("Previously delegated amount is not as much as you demand to withdraw")

    def _unlimited(self, source, target):
        return next((d for d in self.delegations if d.source == source and d.target == target and not d.expiry), None)

    # ---- blocks ---------------------------------------------------------------------------------------------------------
    def produce(self):
        """One block: the states of the calls of the last block (executed now, at that block's time), then what was
        submitted meanwhile."""
        with self._producing:
            with self.lock:
                running, self._running = self._running, []
                queue, self._queue = self._queue, []
            done = self._execute(running)
            with self.lock:
                now = max(self.clock(), self.blocks[-1].time_ms + 1)
                seq = len(self.blocks)
                txs, waiters = [], []
                self._release(now // 1000)
                for p, sealed, outcome in done:
                    self._record_state(p, sealed, outcome, seq, now, txs)
                    waiters.append(p)
                for p in queue:
                    if self._record(p, seq, now, txs):
                        waiters.append(p)
                block = self._seal(now, txs)
            for p in waiters:
                p.done.set()
            return block

    def _execute(self, running):
        """Run the deploys and calls of the last block in their order; each sees the states of those before it."""
        states, done = {}, []
        with self.lock:
            balances = dict(self.balances)
        for p, sealed in running:
            tx, sci = p.tx, p.tx.smartContract
            address = tx.target
            try:
                for a in [address, *self.contracts]:
                    self.engine.set_balance(a, balances.get(a, 0))
                if p.kind == TT_DEPLOY:
                    outcome = self.engine.deploy(tx.source, address, sci.smartContractDeploy.byteCodeObjects,
                                                 sealed.time_ms)
                else:
                    contract = self.contracts[address]
                    method, params = "payable", None
                    if p.kind == TT_CALL:
                        method, params = sci.method, list(sci.params or [])
                    else:
                        general = deploy_tx.thrift()[1]
                        text = p.fields.get(UF_TEXT, (UF_STRING, b""))[1]
                        params = [general.Variant(v_big_decimal=amount_text(p.units)),
                                  general.Variant(v_byte_array=text)]
                    outcome = self.engine.call(tx.source, address, contract.bco, states.get(address, contract.state),
                                               method, params, sealed.time_ms)
            except Exception as e:                       # an executor failure is a failed call
                print(f"harness node: execution failed: {type(e).__name__}: {e}", flush=True)
                outcome = Outcome(False, error=str(e))
            if outcome.ok:
                spent = sum(u for s, _, u in outcome.emitted if s == address)
                if any(s != address or u < 0 for s, _, u in outcome.emitted) or spent > balances.get(address, 0):
                    outcome = Outcome(False, error="emitted transaction not allowed")
                # CS cannot move from a contract to a contract: the whole call fails (spec 13.1, contracts README)
                elif any(t in self.contracts for _, t, _ in outcome.emitted):
                    outcome = Outcome(False, error="emitted transaction to a contract")
            if not outcome.ok:                           # the API does not say why: the log does
                print(f"harness node: {sci.method if sci else 'payable'} failed: {outcome.error}", flush=True)
            if outcome.ok:
                states[address] = outcome.state if outcome.state else states.get(address)
                for source, target, units in outcome.emitted:
                    balances[source] = balances.get(source, 0) - units
                    balances[target] = balances.get(target, 0) + units
            elif p.units:
                balances[address] = balances.get(address, 0) - p.units
                balances[tx.source] = balances.get(tx.source, 0) + p.units
            done.append((p, sealed, outcome))
        return done

    def _allowed(self, wallet, inner):
        used = self.used.get(wallet)
        if not used:
            return True
        top = max(used)
        if inner > top:
            return True
        low = min(i for i in used if i > top - TAIL)
        return inner >= low and inner not in used

    def _add(self, txs, seq, now, **kw):
        sealed = Sealed(seq=seq, index=len(txs), time_ms=now, **kw)
        txs.append(sealed)
        self.txs_of[sealed.source].append(sealed)
        if sealed.target != sealed.source:
            self.txs_of[sealed.target].append(sealed)
        return sealed

    def _record(self, p, seq, now, txs):
        """Put a submitted transaction in the block; True when nothing more happens to it."""
        tx = p.tx
        inner = tx.id & (2 ** 48 - 1)
        fee = fee_units(p.counted)
        max_fee = fee_units(tx.fee.commission & 0xFFFF)
        if not self._allowed(tx.source, inner) or self.balances.get(tx.source, 0) < p.units + max_fee:
            p.code, p.message = 1, REJECTED
            return True
        used = self.used[tx.source]
        used.add(inner)
        if len(used) > 2 * TAIL:
            top = max(used)
            self.used[tx.source] = {i for i in used if i > top - TAIL}
        flag = p.fields.get(UF_DELEGATED, (None, None))[1]
        self.balances[tx.source] -= fee
        if flag is None:
            self.balances[tx.source] -= p.units
            self.balances[tx.target] = self.balances.get(tx.target, 0) + p.units
        else:
            self._delegate(tx.source, tx.target, p.units, flag, now // 1000)
        kind, user_fields = p.kind, None
        if kind == TT_TRANSFER and flag is not None:
            kind = TT_REVOKE_DELEGATION if flag == WITHDRAW else TT_DELEGATION
        if p.kind in (TT_TRANSFER, TT_REPLENISH):
            user_fields = row_user_fields(p.fields)
        elif p.kind == TT_CALL and self.contracts[tx.target].token_standard and is_token_transfer(tx.smartContract):
            kind = TT_TOKEN_TRANSFER
        sealed = self._add(txs, seq, now, inner=inner, source=tx.source, target=tx.target, units=p.units,
                           fee_bits=p.counted, type=kind, sci=tx.smartContract, user_fields=user_fields)
        p.id, p.fee = (seq, sealed.index), fee
        if p.kind == TT_TRANSFER:
            p.message = "Success: " + p.payload.hex()
            return True
        self._running.append((p, sealed))
        return False

    def _record_state(self, p, sealed, outcome, seq, now, txs):
        tx = p.tx
        address = tx.target
        caller = tx.source
        state_bits = deploy_tx.encode_max_fee(0.008740234375)
        state = self._add(txs, seq, now, inner=sealed.inner, source=address, target=address, units=0,
                          fee_bits=state_bits, type=TT_STATE)
        p.state_id = (seq, state.index)
        p.extra = [("contract state fee", fee_units(state_bits), p.state_id),
                   ("contract execution fee", EXECUTION_FEE, p.state_id)]
        sealed.state = SOS_SUCCESS if outcome.ok else SOS_FAILED
        sealed.state_tx = p.state_id
        state.success, state.start, state.execution_fee = outcome.ok, p.id, EXECUTION_FEE
        sealed.extra = state.extra = list(p.extra)
        self.balances[caller] -= fee_units(state_bits) + EXECUTION_FEE
        self.balances.setdefault(address, 0)
        if not outcome.ok:
            if p.units:
                self.balances[address] -= p.units
                self.balances[caller] += p.units
            op = "deployment of" if p.kind == TT_DEPLOY else "call to"
            p.code, p.message, p.fee, p.extra = 1, f"{op} contract failed", 0, []
            return
        if p.kind == TT_DEPLOY:
            d = tx.smartContract.smartContractDeploy
            self.contracts[address] = Contract(d.byteCodeObjects, outcome.state or b"", tx.smartContract, tx.source,
                                              sealed.time_ms)
            if self.contracts[address].token_standard:
                sealed.type = TT_TOKEN_DEPLOY
        else:
            if outcome.state:
                self.contracts[address].state = outcome.state
            p.ret = state.ret = outcome.ret
        for _, target, units in outcome.emitted:
            self.balances[address] -= units
            self.balances[target] = self.balances.get(target, 0) + units
            self.balances[caller] -= MIN_FEE
            emitted = self._add(txs, seq, now, inner=sealed.inner, source=address, target=target, units=units,
                                fee_bits=state_bits, type=TT_EMITTED, start=p.id)
            p.extra.append(("emitted trxs fee", MIN_FEE, (seq, emitted.index)))
            sealed.extra.append(p.extra[-1])
        p.message = "Success: " + p.payload.hex()

    def _delegate(self, source, target, units, flag, now_s):
        self.balances.setdefault(target, 0)
        if flag == WITHDRAW:
            d = self._unlimited(source, target)
            if d is None or d.units < units:
                return
            d.units -= units
            self.balances[source] += units
            if not d.units:
                self.delegations.remove(d)
            return
        self.balances[source] -= units
        expiry = 0 if flag == DELEGATE else flag
        coeff = min(4, max(0, expiry - now_s) // THREE_MONTHS_S) if expiry else 0
        d = self._unlimited(source, target) if not expiry else None
        if d:
            d.units += units
        else:
            self.delegations.append(Delegation(source, target, units, expiry, now_s, coeff))

    def _release(self, now_s):
        for d in [d for d in self.delegations if d.expiry and d.expiry <= now_s]:
            self.delegations.remove(d)
            self.balances[d.source] += d.units

    def _seal(self, time_ms, txs, trusted=()):
        seq = len(self.blocks)
        prev = self.blocks[-1].hash if self.blocks else b""
        stake = collections.Counter()
        for d in self.delegations:
            stake[d.target] += d.units
        nodes = {w for w, u in stake.items() if u >= NODE_STAKE} | set(trusted)
        confidants = [self.node_key] + sorted(nodes)[:MAX_CONFIDANTS - 1]
        digest = hashlib.blake2s(prev + struct.pack("<QQ", seq, time_ms))
        for t in txs:
            digest.update(t.source + t.target + struct.pack("<QQ", t.inner, t.units % 2 ** 64) + bytes([t.type]))
        block = Block(seq, digest.digest(), prev, time_ms, self.node_key, confidants, 2 ** len(confidants) - 1, txs)
        self.blocks.append(block)
        return block
