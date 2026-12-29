#!/usr/bin/env python3
"""The real deploy transaction of a Credits contract and its two sizes (plan Decision 4).

The deploy carries the byte code and a one-line pointer source (global constraints, rulings B2 and
S19): the node checks the source only for being non-empty and derives the address from the byte
code alone, blake2s(deployer || innerID 6 B LE || concat(byte code)) (knowledge note
platform/max-transaction-size). The executor's compile (SmartContractCompile) is never used.

    deploy_transaction(name, classes, pointer, token_standard, deployer_pk, inner_id) -> api.Transaction
    sizes(tx) -> {"api": int, "stream": int}
    pointer_source(name, commit, path, sha256_java, consts, jdk, command) -> str

The transaction (thriftpy2, IDL of a CreditsCommunity/node checkout: $CREDITS_NODE, or node/ at the
repository root as in CI) holds the pointer source, the ByteCodeObjects sorted by class name,
hashState "", lang 0 and the contract's token standard, in a SmartContractInvocation with every
non-optional field set (ci/testnet/contracts.py invocation()). Its signature is 64 zero bytes:
signed_payload(tx) gives the bytes a deployer signs (the legacy smart_transaction payload).

Two sizes; the gate ("deploy" in build.py) takes the larger:
- stream: exactly csdb::Transaction::to_byte_stream(), the size the node limits to
  Consensus::MaxTransactionSize = 102,400 B (the API's validator, csnode/src/itervalidator.cpp:530,
  answers "Transaction is too large."; consensus checks it again, solver/src/smartcontracts.cpp:1193
  and solver/src/states/trustedstage1state.cpp:222). It is the signed payload plus STREAM_EXTRA = 71 B:
  the user field's int32 id and char type (5 B), which the signed form leaves out, the 64-byte
  signature and the uint16 counted_fee (csdb/src/transaction.cpp put()). Calibrated on the private
  network by Task 3 (contracts/credits/README.md, Deploy).
- api: the Thrift-binary api.Transaction. The API limits each Thrift string separately
  (api/src/csconnector.cpp kStringLimit, the same 102,400 B), not the whole message, so this is only a
  conservative bound: it is about 78 B above stream and is kept in the gate for that margin.
"""
import hashlib
import os
import pathlib
import re
import struct

CREDITS = pathlib.Path(__file__).resolve().parent.parent
REPO = CREDITS.parent.parent

# The order of the constants in the pointer (global constraints): the bond constants are Bonds' (test
# variants, plan Task 12); PROBE_PAD is the test probe's.
CONST_ORDER = ("EVM_CHAIN_ID", "REGISTRY_KEY", "SET0_HASH", "USDC_TOKEN", "BOND_INITIAL", "MIN_BOND", "BOND_MIN_PAYMENT",
               "PROBE_PAD", "HOLDER_CAP", "WITHDRAWAL_BUCKET")
POINTER_MAX = 1024          # ruling B2
CURRENCY_CS = 1
TT_DEPLOY = 1               # api.TransactionType: contract deployment
SIGNATURE_BYTES = 64
# to_byte_stream() beyond the signed payload: user field id (int32) + type (char), signature, counted_fee
STREAM_EXTRA = 4 + 1 + SIGNATURE_BYTES + 2
DEPLOY_MAX_FEE = 9000.0     # CS; the legacy network deploy's (a large contract costs far more than 10 CS)

_thrift = {}


def node_dir():
    """The CreditsCommunity/node checkout holding the Thrift IDL: $CREDITS_NODE, else node/ at the repo root."""
    d = os.environ.get("CREDITS_NODE") or str(REPO / "node")
    idl = pathlib.Path(d) / "third-party" / "thrift-interface-definitions"
    if not (idl / "api.thrift").is_file():
        raise RuntimeError(f"no Thrift IDL at {idl}: set CREDITS_NODE to a CreditsCommunity/node checkout "
                           f"(git submodule update --init third-party/thrift-interface-definitions)")
    return idl


def thrift():
    """(api, general) thriftpy2 modules of the node's IDL, loaded once."""
    if not _thrift:
        import thriftpy2
        idl = str(node_dir())
        _thrift["general"] = thriftpy2.load(os.path.join(idl, "general.thrift"), module_name="general_thrift",
                                            include_dirs=[idl])
        _thrift["api"] = thriftpy2.load(os.path.join(idl, "api.thrift"), module_name="api_thrift",
                                        include_dirs=[idl])
    return _thrift["api"], _thrift["general"]


def encode_max_fee(value):
    """csdb::AmountCommission(double) as its uint16 bit pattern (node ci/testnet/fund.py)."""
    import math
    if value <= 0:
        return 0
    v = abs(value)
    expf = math.log10(v)
    expi = int(expf + 0.5) if expf >= 0 else int(expf - 0.5)
    v /= 10 ** expi
    if v >= 1.0:
        v *= 0.1
        expi += 1
    return (((expi + 18) & 0x1F) << 10) | (int(round(v * 1024)) & 0x3FF)


def contract_address(deployer_pk: bytes, inner_id: int, classes) -> bytes:
    """blake2s(deployer || innerID 6 B LE || concat(byte code in deploy order))."""
    code = b"".join(b for _, b in sorted(classes))
    return hashlib.blake2s(deployer_pk + inner_id.to_bytes(6, "little") + code).digest()


def deploy_transaction(name, classes, pointer, token_standard, deployer_pk, inner_id, *, time_ms=0):
    """The deploy api.Transaction of contract name: classes is [(class name, class bytes)], deployed
    sorted by name; pointer is the source; the signature is 64 zero bytes (sign signed_payload(tx))."""
    api, general = thrift()
    if not pointer:
        raise ValueError(f"{name}: empty source (the node refuses an empty deploy source)")
    if len(deployer_pk) != 32:
        raise ValueError("deployer_pk must be 32 bytes")
    objs = sorted(classes)
    if len({n for n, _ in objs}) != len(objs) or not objs:
        raise ValueError(f"{name}: class names must be unique and non-empty")
    deploy = api.SmartContractDeploy(sourceCode=pointer,
                                     byteCodeObjects=[general.ByteCodeObject(name=n, byteCode=b) for n, b in objs],
                                     hashState="", tokenStandard=int(token_standard), lang=0)
    sci = api.SmartContractInvocation(method="", params=[], usedContracts=[], forgetNewState=False,
                                      smartContractDeploy=deploy, version=1)
    fee = encode_max_fee(DEPLOY_MAX_FEE)
    t = api.Transaction()
    t.id = inner_id
    t.source = deployer_pk
    t.target = contract_address(deployer_pk, inner_id, objs)
    t.amount = general.Amount(integral=0, fraction=0)
    t.balance = general.Amount(integral=0, fraction=0)
    t.currency = CURRENCY_CS
    t.signature = bytes(SIGNATURE_BYTES)
    t.smartContract = sci
    t.fee = api.AmountCommission(commission=fee)
    t.timeCreation = int(time_ms)
    t.type = TT_DEPLOY
    return t


def _serialize(obj):
    from thriftpy2.protocol import TBinaryProtocolFactory
    from thriftpy2.utils import serialize
    return serialize(obj, TBinaryProtocolFactory())


def signed_payload(tx) -> bytes:
    """The bytes the deployer signs: Transaction::to_byte_stream_for_sig of a smart transaction with
    source and target as public keys (node ci/testnet/contracts.py smart_transaction)."""
    code = _serialize(tx.smartContract)
    return b"".join([
        tx.id.to_bytes(6, "little"), tx.source, tx.target,
        struct.pack("<iQ", tx.amount.integral, tx.amount.fraction),
        struct.pack("<H", tx.fee.commission), struct.pack("<B", tx.currency),
        struct.pack("<BI", 1, len(code)) + code,     # one user field: u32 size + bytes
    ])


def sizes(tx) -> dict:
    """{"api": Thrift-binary api.Transaction (a conservative bound), "stream": the node's
    to_byte_stream(), the size it limits to 102,400 B}. The deploy has one user field (id 0)."""
    return {"api": len(_serialize(tx)), "stream": len(signed_payload(tx)) + STREAM_EXTRA}


def const_text(value) -> str:
    """A constant's value as the pointer and the build command show it: a long without its L, a
    String without its quotes."""
    v = str(value).strip()
    if re.fullmatch(r"-?\d+L", v):
        return v[:-1]
    if len(v) >= 2 and v[0] == v[-1] == '"':
        return v[1:-1]
    return v


def ordered_consts(consts: dict) -> list:
    """[(NAME, value text)] in the fixed order; a name outside it is refused."""
    unknown = sorted(set(consts) - set(CONST_ORDER))
    if unknown:
        raise ValueError(f"unknown constants {unknown}; the pointer knows {' '.join(CONST_ORDER)}")
    out = []
    for k in CONST_ORDER:
        if k in consts:
            v = const_text(consts[k])
            if re.search(r"[\s;]", v):
                raise ValueError(f"{k}: {v!r} has a space or ';', which the one-line pointer cannot hold")
            out.append((k, v))
    return out


def build_command(name, consts: dict, commit=None, deploy=False, l6=False) -> str:
    """The build.py command that rebuilds these bytes, run from the repository root; --l6 records lever L6
    (javac -XDstringConcat=inline) for a contract whose manifest entry has "l6": true."""
    parts = ["python3 contracts/credits/tools/build.py", name]
    parts += [f"--const {k}={v}" for k, v in ordered_consts(consts)]
    if l6:
        parts.append("--l6")
    if deploy:
        parts.append("--deploy")
    if commit:
        parts.append(f"--commit {commit}")
    return " ".join(parts)


def pointer_source(name, commit, path, sha256_java, consts: dict, jdk, command) -> str:
    """The one-line deploy source (global constraints; B2: at most 1,024 B; S19: only the declared
    constants, in the fixed order; sha256 of the constants-applied .java that was compiled)."""
    if not re.fullmatch(r"[0-9a-f]{40}", commit or ""):
        raise ValueError(f"commit {commit!r} is not 40 lowercase hex")
    if not re.fullmatch(r"[0-9a-f]{64}", sha256_java or ""):
        raise ValueError(f"sha256 {sha256_java!r} is not 64 lowercase hex")
    consts_text = " ".join(f"{k}={v}" for k, v in ordered_consts(consts))
    p = (f"// {name} CreditsCommunity/bridge@{commit} {path} sha256={sha256_java}; consts: {consts_text}; "
         f"jdk: {jdk}; build: {command}")
    if "\n" in p or "\r" in p:
        raise ValueError("the pointer source must be one line")
    if len(p.encode("utf-8")) > POINTER_MAX:
        raise ValueError(f"pointer source of {len(p.encode('utf-8'))} B, above {POINTER_MAX} B (ruling B2)")
    return p
