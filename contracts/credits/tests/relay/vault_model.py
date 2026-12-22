"""A model of the Polygon vault for the multi-contract harness (plan Task 34): what the relayers read from Polygon.

    v = VaultModel(clock)
    did = v.deposit(to, "100", max_cs_price="0.03")     # a deposit: userUsdc grows, the id is the next one
    v.claim(wid)                                         # the vault pays Custody's record of withdrawal wid
    v.view(hour)                                         # the VaultView fields after `bridge`
    v.paid_claims()                                      # [{"id", "kind", "to", "amount", "signers"}]

Arguments are csUSDC (an int, a Decimal or text); the model keeps 10^-6 units. Nothing here is checked by
a contract: the model is the relayers' reading of Polygon, finalized at once, and a test sets it up.
"""
import hashlib
from decimal import Decimal


def units(v):
    """csUSDC (an int, a Decimal or text: whole csUSDC with decimals) as 10^-6 units."""
    return int(Decimal(str(v)) * 10 ** 6)


class VaultModel:
    HOUR = 3_600_000

    def __init__(self, clock, cap=20_000_000_000, daily_cap=4_000_000_000):
        self.clock = clock
        self.cap, self.daily_cap = cap, daily_cap
        self.user_usdc = 0
        self.next_deposit_id = 0
        self.deposits = {}                 # id -> {"to", "amount", "max_cs_price", "tx", "time"}
        self.signer_nonce = 0
        self.withdraw_only = False
        self.blocked_deposit_id = 0
        self.custody = None                # a Contract: where claim reads Custody's record of the withdrawal
        self.claims = {}                   # withdrawal id -> {"id", "kind", "to", "amount", "signers"}

    # ---- deposits (relayers watch `Deposit` events at finality) --------------------------------------------
    def deposit(self, to, amount, max_cs_price=0) -> int:
        """to: 32 raw bytes; amount csUSDC; max_cs_price csUSDC per CS (0: none)."""
        assert not self.withdraw_only, "the vault accepts no deposit while withdrawOnly"
        did = self.next_deposit_id
        self.next_deposit_id += 1
        a = units(amount)
        self.user_usdc += a
        self.deposits[did] = {"to": bytes(to), "amount": a, "max_cs_price": units(max_cs_price),
                              "tx": hashlib.sha3_256(f"vault-tx-{did}".encode()).digest(), "time": self.clock.now}
        return did

    # ---- claims ---------------------------------------------------------------------------------------------
    def claim(self, withdrawal_id, signers=(), amount=None, kind=0, to=None):
        """The vault pays withdrawal_id: by default the data of Custody's record; `amount` and `to` give a forged claim
        (a claim that differs from Custody's record, signed by `signers`, signer addresses)."""
        assert withdrawal_id not in self.claims, "a withdrawal id is paid at most once"
        rec = None
        if self.custody is not None:
            t = self.custody.get("getWithdrawal", __import__("contract").L(withdrawal_id))
            if t:
                id_, k, frm, to_, ct, fb, amt, tm, h = t.split("|")
                rec = {"kind": int(k), "to": to_, "amount": units(amt)}
        c = {"id": withdrawal_id, "kind": kind if rec is None else rec["kind"],
             "to": to if to is not None else (rec or {}).get("to"),
             "amount": units(amount) if amount is not None else (rec or {}).get("amount", 0),
             "signers": tuple(s.lower() for s in signers)}
        self.claims[withdrawal_id] = c
        self.user_usdc -= c["amount"]
        assert self.user_usdc >= 0, "a claim above userUsdc"
        return c

    def paid_claims(self) -> list:
        return [self.claims[k] for k in sorted(self.claims)]

    # ---- the hourly view -------------------------------------------------------------------------------------
    def view(self, hour=None) -> list:
        """The VaultView fields after `bridge`: hour, userUsdc, nextDepositId, cap, dailyCap, signerNonce,
        withdrawOnly, blockedDepositId."""
        hour = self.clock.now // self.HOUR if hour is None else hour
        return [hour, self.user_usdc, self.next_deposit_id, self.cap, self.daily_cap, self.signer_nonce,
                self.withdraw_only, self.blocked_deposit_id]

    def update_signers(self, nonce) -> bool:
        """The vault applies SignerSet `nonce` when it is the next one (every copy follows the vault's history)."""
        if nonce == self.signer_nonce + 1:
            self.signer_nonce = nonce
            return True
        return nonce <= self.signer_nonce
