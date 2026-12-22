"""Exchange on the executor (plan Tasks 9-11): its genesis, a signer, and credit relays.

    x = setup(deploy, clock)           # deployed, genesis applied, band open at 0.05
    x.credit(1, kind, wallet, units, price)

Amounts and prices in the certificates are 10^-6 units; CS on the executor are decimals.
"""
import dataclasses
from decimal import Decimal

import certs
import contract as cm

REG = cm.key("exchange-registry")
VAULT = "0x" + "5a" * 20
VERSIONS = "1.0.0"
PRICE = 50_000                          # 0.05 csUSDC per CS: band [0.0475, 0.06]
T0 = cm.DEFAULT_TIME_MS - cm.DEFAULT_TIME_MS % 3_600_000


def members(keys):
    return [certs.Member(k.address.lower(), cm.key(f"x-node-{i}"), "0x" + certs.keccak(text=f"x-evm-{i}")[:20].hex())
            for i, k in enumerate(keys)]


def genesis_values(set_hash, price=PRICE):
    addrs = [cm.key(f"x-{n}") for n in ("token", "custody", "exchange", "attest", "tally", "gov", "bonds", "mint", "rewards")]
    return addrs + [VAULT, set_hash, 20_000_000_000, 4_000_000_000, price, T0, certs.payload_hash(VERSIONS)]


@dataclasses.dataclass
class X:
    c: cm.Contract
    signer: certs.TestSigner
    members: list
    consts: dict
    relayer: bytes = cm.key("x-relayer")

    def credit(self, cid, kind, wallet, units, price=0, signers=None):
        return self.c.relay(self.relayer, self.signer.cert("ExchangeCredit", [cid, kind, wallet, units, price],
                                                           signers=signers))

    def ask(self, who, cs, price):
        return self.c.ok(who, "payable", cm.D(str(cs)), cm.h.v_bytes(f"ask|{price}".encode()))

    def claimable(self, who):
        return Decimal(str(self.c.get("getCsClaimable", cm.S(cm.b58(who)))))


def set0(n=3, label="x-member"):
    keys = certs.make_keys(n, label)
    ms = members(keys)
    h = certs.struct_hash("SignerSet", certs.signer_set_values(0, ms, False))
    return keys, ms, "0x" + h.hex()


def consts_for(set_hash):
    return {"REGISTRY_KEY": cm.b58(REG), "SET0_HASH": set_hash}


def genesis_cert(signer, ms, set_hash, price=PRICE, signers=None):
    return signer.cert("Genesis", genesis_values(set_hash, price), certs.members_text(ms) + "|" + VERSIONS,
                       signers=signers)


def setup(deploy, clock, n=3, price=PRICE):
    keys, ms, h = set0(n)
    consts = consts_for(h)
    c = deploy("CsUsdcExchange", consts)
    signer = certs.TestSigner(keys, chain_id=137, bridge=REG, vault=VAULT)
    assert c.relay(cm.key("x-relayer"), genesis_cert(signer, ms, h, price)) == "applied"
    return X(c, signer, ms, consts)


def emitted_cs(r):
    """The CS of the call's emitted transfers, as (target, Decimal)."""
    return [(t, Decimal(i) + Decimal(f) / Decimal(10 ** 18)) for _, t, i, f in r["emitted"]]


def audit(x):
    """Counts the CS x's contract receives (asks placed by x.ask) and emits (every successful call), for I4
    (spec §10, §5.7.3): CS received − CS emitted = asks escrow + claims + dust + pots. x.i4() asserts it, and that
    getAccounts' escrow is the Σ remaining of the open asks (each ask placed, read with getAsk) and its claims the
    Σ of getClaims, paged by 100."""
    seen = {"in": Decimal(0), "out": Decimal(0), "asks": []}
    call, ask = x.c.call, x.ask

    def counted_call(who, method, *args):
        r = call(who, method, *args)
        if r["ok"]:
            seen["out"] += sum((cs for _, cs in emitted_cs(r)), Decimal(0))
        return r

    def counted_ask(who, cs, price):
        ret = ask(who, cs, price)
        seen["in"] += Decimal(str(cs))
        seen["asks"].append(int(ret.split(" ")[1]))
        return ret

    def i4():
        escrow, claims, dust, pots = (Decimal(v) for v in x.c.get("getAccounts").split("|"))
        open_asks = [x.c.get("getAsk", cm.L(i)) for i in seen["asks"]]
        assert escrow == sum((Decimal(a.split("|")[3]) for a in open_asks if a), Decimal(0)), "escrow != Σ asks"
        total, start = Decimal(0), 0
        while True:
            page = x.c.gett("getClaims", cm.I(start), cm.I(100))
            total += sum((Decimal(line.split("|")[1]) for line in page), Decimal(0))
            if len(page) < 100:
                break
            start += 100
        assert claims == total, f"claims {claims} != Σ getClaims {total}"
        held = escrow + claims + dust + pots
        assert seen["in"] - seen["out"] == held, f"I4: received {seen['in']} - emitted {seen['out']} != held {held}"
        return held

    x.c.call, x.ask, x.i4 = counted_call, counted_ask, i4
    return x
