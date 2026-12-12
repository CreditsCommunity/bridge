"""Bonds on the executor (plan Tasks 12-14): relayers with their Bind signatures, deposits, the wave-1 genesis.

    b = Env(deploy, clock)                     # a deployed Bonds, no genesis
    f = b.founders(3)                          # three relayers, bonded and bound with key 0
    b.genesis(f)                               # every founder signs; b.genesis(f, signers=[0, 1]) two of them
    b.status(f[0], seq, status)                # a RelayerStatus at a majority of the copy

Amounts on the executor are CS decimals; getBond shows 6 decimals.
"""
import dataclasses
from decimal import Decimal

import certs
import contract as cm
import eip712

REG = cm.key("bonds-registry")
VAULT = "0x" + "6b" * 20
VERSIONS = "1.0.0"
CHAIN = 137
AMOUNT = "100000"
T0 = cm.DEFAULT_TIME_MS - cm.DEFAULT_TIME_MS % 3_600_000
DAY = 86_400_000
RS_APPLIED, RS_ACTIVE, RS_INACTIVE, RS_EXITING, RS_EXITED, RS_SLASHED, RS_REJECTED, RS_CANCELLED = range(8)


def sig(account, digest):
    return "0x" + bytes(account.unsafe_sign_hash(digest).signature).hex()


class Relayer:
    """A relayer: its node wallet, Polygon wallet, signer keys (key i) and csReturn; nonce is Registry's next."""

    def __init__(self, label, nkeys=20):
        self.label = label
        self.node = cm.key(f"b-node-{label}")
        self.wallet = certs.make_keys(1, f"b-wallet-{label}")[0]
        self.keys = certs.make_keys(nkeys, f"b-signer-{label}")
        self.ret = cm.key(f"b-ret-{label}")

    @property
    def evm(self):
        return self.wallet.address.lower()

    @property
    def b58(self):
        return cm.b58(self.node)

    def signer(self, i=0):
        return self.keys[i].address.lower()

    def member(self, i=0):
        return certs.Member(self.signer(i), self.node, self.evm)

    def bind_sigs(self, key, nonce, ret=None):
        d = eip712.bind_digest(self.node, self.evm, self.signer(key), ret or self.ret, CHAIN, REG, nonce)
        return sig(self.wallet, d), sig(self.keys[key], d)

    def leave_sig(self, nonce):
        return sig(self.wallet, eip712.leave_digest(self.node, CHAIN, REG, nonce))


def emitted(r):
    """The call's emitted transfers as [(target base58, Decimal CS)]."""
    return [(cm.b58(t) if isinstance(t, (bytes, bytearray)) else t, Decimal(i) + Decimal(f) / Decimal(10 ** 18))
            for _, t, i, f in r["emitted"]]


@dataclasses.dataclass
class Env:
    deploy: object
    clock: object
    c: cm.Contract = None
    signer: certs.TestSigner = None
    relayer: bytes = cm.key("b-relayer")

    def __post_init__(self):
        if self.c is None:
            self.c = self.deploy("CsUsdcBonds", consts())

    # ---- bonds ----
    def pay(self, r, amount=AMOUNT):
        return self.c.ok(r.node, "payable", cm.D(str(amount)), cm.h.v_bytes(b"bond"))

    def bind_args(self, r, key=0, nonce=0, ret=None, wallet_sig=None, signer_sig=None):
        ws, ss = r.bind_sigs(key, nonce, ret)
        return (cm.S(r.b58), cm.S(r.evm), cm.S(r.signer(key)), cm.S(cm.b58(ret or r.ret)), cm.L(nonce),
                cm.S(ws if wallet_sig is None else wallet_sig), cm.S(ss if signer_sig is None else signer_sig))

    def bind(self, r, key=0, nonce=0, ret=None):
        """bindBond by the node wallet itself (security review of Task 12: nobody else may bind its deposit)."""
        return self.c.ok(r.node, "bindBond", *self.bind_args(r, key, nonce, ret))

    def update_args(self, r, key, nonce, ret=None, wallet_only=False):
        ws, ss = r.bind_sigs(key, nonce, ret)
        return (cm.S(r.b58), cm.S(r.signer(key)), cm.S(cm.b58(ret or r.ret)), cm.L(nonce), cm.S(ws),
                cm.S("" if wallet_only else ss))

    def update(self, r, key, nonce, ret=None, wallet_only=False, who=None):
        """bindUpdate by the node wallet itself, or by who (a third party records keys only)."""
        return self.c.ok(who or r.node, "bindUpdate", *self.update_args(r, key, nonce, ret, wallet_only))

    def bonded(self, r, key=0, nonce=0):
        self.pay(r)
        self.bind(r, key, nonce)
        return r

    def founders(self, n=3, label="f"):
        return [self.bonded(Relayer(f"{label}{i}")) for i in range(n)]

    def bond(self, r):
        """getBond as a dict of its fields."""
        t = self.c.get("getBond", cm.S(r.b58))
        names = ("nodeWallet evmWallet csReturn bindNonce bondCs status statusSeq locked exitNonce exitAt removedAt "
                 "clearedExitNonce excessReleaseAt slashId").split()
        return dict(zip(names, t.split("|"))) if t else {}

    def state(self):
        """getState as a dict; unbonded and unboundKeys as lists of base58 node wallets."""
        f = self.c.get("getState").split("|")
        return {"state": int(f[0]), "blocked": int(f[1]), "nonce": int(f[2]), "bonds": int(f[3]), "deposits": int(f[4]),
                "unbonded": [x for x in f[5].split(",") if x], "unboundKeys": [x for x in f[6].split(",") if x]}

    # ---- certificates ----
    def genesis_cert(self, set0, signers=None, accounts=None):
        """The genesis of set0 (Relayers with their key 0, or Members with accounts), signed by the indexes signers."""
        ms = [r.member() for r in set0] if accounts is None else set0
        accts = [r.keys[0] for r in set0] if accounts is None else accounts
        h = certs.struct_hash("SignerSet", certs.signer_set_values(0, ms, False))
        addrs = [cm.key(f"b-{n}") for n in ("token", "custody", "exchange", "attest", "tally", "gov", "bonds", "mint")]
        values = addrs + [VAULT, h, 20_000_000_000, 4_000_000_000, 50_000, T0, certs.payload_hash(VERSIONS)]
        s = certs.TestSigner(accts, chain_id=CHAIN, bridge=REG, vault=VAULT)
        return s, s.cert("Genesis", values, certs.members_text(ms) + "|" + VERSIONS, signers=signers)

    def genesis(self, set0, signers=None, accounts=None):
        self.signer, cert = self.genesis_cert(set0, signers, accounts)
        assert self.c.relay(self.relayer, cert) == "applied"
        return cert

    def signer_set(self, nonce, members, accounts):
        """SignerSet nonce of members, signed by the current signer; the signer becomes accounts (the new set's keys)."""
        cert = self.signer.signer_set(nonce, members)
        r = self.c.relay(self.relayer, cert)
        self.signer = certs.TestSigner(accounts, chain_id=CHAIN, bridge=REG, vault=VAULT)
        return r, cert

    def status_cert(self, r, seq, status, ret=None, signers=None):
        return self.signer.cert("RelayerStatus", [seq, 0, r.node, status, ret or r.ret, 0, 0], signers=signers)

    def status(self, r, seq, status, ret=None):
        return self.c.relay(self.relayer, self.status_cert(r, seq, status, ret))

    def refused(self, cert, prefix):
        return self.c.fails(self.relayer, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload),
                            cm.S(cert.sigs), prefix=prefix)

    def false_claim(self, signer, fid=0):
        return self.signer.cert("FalseClaim", [fid, signer, 0, b"\x11" * 32, cm.key("b-prover"), self.clock.now])


def consts():
    return {"REGISTRY_KEY": cm.b58(REG)}
