"""Token on the executor (plan Tasks 15-19): its genesis, a signer, mint orders and decisions.

    t = setup(deploy, clock)                  # deployed, genesis applied (cap 20,000, dailyCap 4,000)
    t.order(0, to, net, fee, conv, price)     # a MintOrder at T of the copy
    t.fund(who, "10")                         # a mint order of net 10 csUSDC to who (the next depositId)
    t.debits([(id, creditId, kind, wallet, units), ...])   # an ExchangeDebits range at T (Task 18)

Amounts in the certificates are 10^-6 units; csUSDC on the executor are decimals.
"""
import dataclasses
from decimal import Decimal

import certs
import contract as cm

REG = cm.key("token-registry")
VAULT = "0x" + "7c" * 20
VERSIONS = "1.0.0"
PRICE = 50_000
T0 = cm.DEFAULT_TIME_MS - cm.DEFAULT_TIME_MS % 3_600_000
CAP = 20_000_000_000
DAILY = 4_000_000_000
EXCHANGE = cm.b58(bytes(32))
NAMES = ("token", "custody", "exchange", "attest", "tally", "gov", "bonds", "mint", "rewards")
K_PARAM, K_BLOCK, K_MIGRATION, K_CONFLICT, K_VOID_SHORTFALL = 1, 9, 10, 11, 13
WEEK = 7 * 86_400_000
DAY = 86_400_000
# The injected bug of the shortfall tests (spec §5.5.2: a shortfall exists only after a bug): a mint order's
# conversion credits EXCHANGE one unit short of the credit it records.
SHORT_BUG = ("ledger.credit(Ledger.EXCHANGE, conv);", "ledger.credit(Ledger.EXCHANGE, conv - 1);")

# As SHORT_BUG, but three csUSDC short (a partial write-off clearly above dust).
SHORT_BUG_3 = (SHORT_BUG[0], "ledger.credit(Ledger.EXCHANGE, conv - 3_000_000L);")


def addr(name):
    return cm.key(f"t-{name}")


def members(keys):
    return [certs.Member(k.address.lower(), cm.key(f"t-node-{i}"), "0x" + certs.keccak(text=f"t-evm-{i}")[:20].hex())
            for i, k in enumerate(keys)]


def genesis_values(set_hash, cap=CAP, daily=DAILY, t0=T0):
    return [addr(n) for n in NAMES] + [VAULT, set_hash, cap, daily, PRICE, t0, certs.payload_hash(VERSIONS)]


def set0(n=3, label="t-member"):
    keys = certs.make_keys(n, label)
    ms = members(keys)
    h = certs.struct_hash("SignerSet", certs.signer_set_values(0, ms, False))
    return keys, ms, "0x" + h.hex()


def consts_for(set_hash, **extra):
    return {"REGISTRY_KEY": cm.b58(REG), "SET0_HASH": set_hash, **extra}


def genesis_cert(signer, ms, set_hash, signers=None, **kw):
    return signer.cert("Genesis", genesis_values(set_hash, **kw), certs.members_text(ms) + "|" + VERSIONS,
                       signers=signers)


def dec(units):
    return f"{Decimal(units) / 10 ** 6:.6f}"


@dataclasses.dataclass
class T:
    c: cm.Contract
    signer: certs.TestSigner
    members: list
    consts: dict
    relayer: bytes = cm.key("t-relayer")
    next_id: int = 0
    clock: object = None

    def order_cert(self, did, to, net, fee=0, conv=0, price=0, signers=None):
        return self.signer.cert("MintOrder", [did, to, net, fee, conv, price], signers=signers)

    def order(self, did, to, net, fee=0, conv=0, price=0, signers=None):
        return self.c.relay(self.relayer, self.order_cert(did, to, net, fee, conv, price, signers))

    def refused(self, cert, prefix):
        return self.c.fails(self.relayer, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload),
                            cm.S(cert.sigs), prefix=prefix)

    def fund(self, who, amount):
        """A mint order of net `amount` csUSDC (text) to who, at the next free depositId."""
        did = self.next_id
        self.next_id += 1
        assert self.order(did, who, int(Decimal(amount) * 10 ** 6)) == "applied"
        return did

    def decision(self, pid, kind, key="", value="", seq=1, executed_at=None, signers=None):
        executed_at = self.clock.now if executed_at is None else executed_at     # the time Gov executed it: now
        return self.signer.cert("Decision", [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value),
                                             executed_at], f"{key}|{value}", signers=signers)

    def decide(self, pid, kind, key="", value="", seq=1, executed_at=None, signers=None):
        return self.c.relay(self.relayer, self.decision(pid, kind, key, value, seq, executed_at, signers))

    def debits_cert(self, rows, signers=None, from_id=None, to_id=None):
        """ExchangeDebits of rows (debitId, creditId, kind, wallet bytes, units): payload
        debitId:creditId:kind:wallet:amount (base58, 6 decimals), fromId and toId from the rows unless given."""
        payload = ",".join(f"{d}:{c}:{k}:{cm.b58(w)}:{dec(u)}" for d, c, k, w, u in rows)
        f = rows[0][0] if from_id is None else from_id
        to = rows[-1][0] if to_id is None else to_id
        return self.signer.cert("ExchangeDebits", [f, to, None], payload, signers=signers)

    def debits(self, rows, **kw):
        return self.c.relay(self.relayer, self.debits_cert(rows, **kw))

    def counters(self):
        """getDebits as (next, void, paid)."""
        return tuple(int(v) for v in self.c.get("getDebits").split("|"))

    def balance(self, who):
        return Decimal(str(self.c.get("balanceOf", cm.S(cm.b58(who) if isinstance(who, bytes) else who))))

    def allowance(self, owner, spender):
        return Decimal(str(self.c.get("allowance", cm.S(cm.b58(owner)), cm.S(cm.b58(spender)))))

    def accounts(self):
        """getAccounts as {supply, exchange, dust, fund, residuals, parked} Decimals."""
        return dict(zip(("supply", "exchange", "dust", "fund", "residuals", "parked"),
                        (Decimal(v) for v in self.c.get("getAccounts").split("|"))))

    def withdraw_only(self, clock):
        """A VaultView of the current hour with withdrawOnly set (cap and dailyCap as at the genesis): a migration
        decision needs it (Task 18 fix round 1)."""
        cert = self.signer.cert("VaultView", [clock.now // 3_600_000, 0, 0, CAP, DAILY, 0, True, 0])
        assert self.c.relay(self.relayer, cert) == "applied"

    def transfer(self, who, to, amount):
        return self.c.ok(who, "transfer", cm.S(cm.b58(to) if isinstance(to, bytes) else to), cm.D(amount))


def short(deploy, clock, n=3):
    """Token with SHORT_BUG, credit 0 (kind 1, BOB's 1 csUSDC, EXCHANGE one unit short) and range 0..1 refused at debit 1
    (0.4 to CAROL as maker, 0.6 to BOB): returns (t, rows)."""
    t = setup(deploy, clock, n=n, patch=SHORT_BUG)
    bob, carol = cm.key("t-bob"), cm.key("t-carol")
    assert t.order(t.next_id, bob, 1_000_000, 0, 1_000_000, 0) == "applied"
    t.next_id += 1
    rows = [(0, 0, 1, carol, 400_000), (1, 0, 0, bob, 600_000)]
    assert t.debits(rows) == "limit: shortfall 1"
    return t, rows


def setup(deploy, clock, n=3, patch=None, **extra):
    keys, ms, h = set0(n)
    consts = consts_for(h, **extra)
    c = deploy("CsUsdcToken", consts, patch) if patch else deploy("CsUsdcToken", consts)
    signer = certs.TestSigner(keys, chain_id=137, bridge=REG, vault=VAULT)
    assert c.relay(cm.key("t-relayer"), genesis_cert(signer, ms, h)) == "applied"
    return T(c, signer, ms, consts, clock=clock)
