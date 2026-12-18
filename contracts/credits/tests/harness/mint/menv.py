"""Mint on the executor (plan Tasks 20-21): its genesis, a signer, deposits minted by certificate.

    m = setup(deploy, clock)                  # deployed, genesis applied (cap 20,000, dailyCap 4,000)
    m.mint(0, to, 100_000_000)                # `mint` of a Mint certificate at T of the copy; the order it records
    m.order(0)                                # getOrder(0) as the (net, fee, conversion, maxCsPrice) integers

Amounts in the certificates are 10^-6 units; `mint` takes decimals. The helpers of the Token tests (tenv) make the
genesis and the signer, so a Mint and a Token set up here share set 0.
"""
import dataclasses
import pathlib
import sys
from decimal import Decimal

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "token"))

import certs  # noqa: E402
import contract as cm  # noqa: E402
import tenv  # noqa: E402

REG, VAULT, T0, CAP, DAILY = tenv.REG, tenv.VAULT, tenv.T0, tenv.CAP, tenv.DAILY
set0, members, consts_for, genesis_cert, dec = tenv.set0, tenv.members, tenv.consts_for, tenv.genesis_cert, tenv.dec
# the nine addresses of the genesis (Registry's key and the eight others): a conversion to them is skipped (N8)
GENESIS_ADDRESSES = [REG] + [tenv.addr(n) for n in tenv.NAMES]
HOUR = 3_600_000
TO = cm.key("m-alice")


def tx_hash(did):
    return certs.keccak(text=f"m-tx-{did}")


def mint_args(cert):
    """The arguments of `mint` for a Mint certificate: depositId, to, amount, maxCsPrice, evmTxHash, sigs."""
    did, to, amount, price, tx = certs.parse_fields("Mint", cert.fields)
    return (cm.L(did), cm.S(cm.b58(to)), cm.D(dec(amount)), cm.D(dec(price)), cm.S("0x" + tx.hex()), cm.S(cert.sigs))


@dataclasses.dataclass
class M:
    c: cm.Contract
    signer: certs.TestSigner
    members: list
    consts: dict
    relayer: bytes = cm.key("m-relayer")

    def cert(self, did, to, units, price=0, tx=None, signers=None):
        return self.signer.cert("Mint", [did, to, units, price, tx or tx_hash(did)], signers=signers)

    def mint(self, did, to, units, price=0, tx=None, signers=None):
        return self.c.ok(self.relayer, "mint", *mint_args(self.cert(did, to, units, price, tx, signers)))

    def refused(self, cert, prefix):
        return self.c.fails(self.relayer, "mint", *mint_args(cert), prefix=prefix)

    def order(self, did):
        """getOrder(did) as (to, net, fee, conversion, maxCsPrice); None when not kept."""
        t = self.c.get("getOrder", cm.L(did))
        if not t:
            return None
        v = certs.parse_fields("MintOrder", t)
        assert v[0] == did
        return tuple(v[1:])

    def view(self, hour=None, next_deposit=0, withdraw_only=False, blocked_id=0, signers=None, clock=None):
        hour = clock.now // HOUR if hour is None else hour
        cert = self.signer.cert("VaultView", [hour, 0, next_deposit, CAP, DAILY, 0, withdraw_only, blocked_id],
                                signers=signers)
        return self.c.relay(self.relayer, cert)


def setup(deploy, clock, n=3, patch=None, **extra):
    keys, ms, h = set0(n)
    consts = consts_for(h, **extra)
    c = deploy("CsUsdcMint", consts, patch) if patch else deploy("CsUsdcMint", consts)
    signer = certs.TestSigner(keys, chain_id=137, bridge=REG, vault=VAULT)
    assert c.relay(cm.key("m-relayer"), genesis_cert(signer, ms, h)) == "applied"
    return M(c, signer, ms, consts)


def units(text):
    return int(Decimal(text) * 10 ** 6)
