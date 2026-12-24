"""Random sequences of calls on the ten contracts with the relay simulator, seeded and repeatable, the invariants after each step.

    STRESS_SEEDS=0-9 STRESS_STEPS=120 python3 -m pytest .../stress/test_random.py ...

After each step: I1 (userUsdc = supply + unclaimed withdrawals + in flight), I2, I5 (supply = balances + funds), I23, I4 (CS received =
CS emitted + CS owed), no withdrawal claimed twice, no refusal that is not one of the contracts' own (a raw Java exception is a fault).
At the end the faults of the relayers stop: every channel must align and a deposit, a buy and a burn must go through."""
import json
import os
import random
import re
from decimal import Decimal

import contract as cm
import pytest
from relay import invariants
from relay.world import World

U = 10 ** 6
EVM = "0x" + "22" * 20


def seeds():
    out = []
    for part in os.environ.get("STRESS_SEEDS", "0").split(","):
        a, _, b = part.partition("-")
        out += range(int(a), int(b or a) + 1)
    return out


STEPS = int(os.environ.get("STRESS_STEPS", "60"))
# what a contract may answer to a wrong call: "<reason>: <text>" (contract/lib Err), never a Java exception of its own
REASON = re.compile(r"^[a-z][A-Za-z-]*(: .*)?$", re.S)


class Walk:
    def __init__(self, deploy, clock, seed):
        self.r = random.Random(seed)
        self.clock = clock
        self.w = World(deploy, clock)
        self.wallets = [cm.key(f"rnd-{seed}-{i}") for i in range(12)]
        self.w.b.wallets = {cm.b58(k) for k in self.wallets}
        self.paused = 0
        self.asks = []                                     # (id, owner)
        self.cs_in = Decimal(0)
        self.cs_out = Decimal(0)
        self.paid = {}
        self.trail = []
        self.refused = {}
        for name in self.w.b.contracts:
            self._count(name)

    def _count(self, name):
        c = self.w[name]
        call = c.call

        def counted(who, method, *args):
            r = call(who, method, *args)
            if r["ok"]:
                if name == "Exchange":
                    self.cs_out += sum((Decimal(i) + Decimal(f) / 10 ** 18 for _, _, i, f in r.get("emitted") or []), Decimal(0))
            else:
                m = cm.error_message(r["error"])
                self.refused[m.split(":")[0]] = self.refused.get(m.split(":")[0], 0) + 1
                assert REASON.match(m), f"{name}.{method}: a raw exception: {r['error']}"
            return r
        c.call = counted

    # ---- the steps -----------------------------------------------------------------------------------------------------
    def who(self):
        return self.r.choice(self.wallets)

    def amount(self, top):
        """Amounts of every size: dust, round, the whole balance."""
        k = self.r.random()
        top = max(Decimal(top), Decimal("0.000001"))
        if k < .15:
            return Decimal(self.r.randint(1, 20)) / U
        if k < .3:
            return top
        return (top * self.r.randint(1, 1000) / 1000).quantize(Decimal("0.000001"))

    def s_deposit(self):
        room = self.w.vault.cap - self.w.vault.user_usdc
        a = self.r.choice([5, 5, 7, 20, 100, 499, 1000, 3000]) * U + self.r.randint(0, 999_999)
        if a > room:
            return "no room"
        to = self.who() if self.r.random() < .85 else self.w.b.key(self.r.choice(list(self.w.b.contracts)))
        price = self.r.choice([0, 0, "0.05", "0.06", "0.02", "1000"])
        return self.w.vault.deposit(to, Decimal(a) / U, max_cs_price=price)

    def s_ask(self):
        cs = self.r.choice([10, 11, 100, 1000, 20000]) + Decimal(self.r.randint(0, 999)) / 1000
        price = self.r.choice(["0.05", "0.049", "0.051", "0.045", "0.055", "0.03", "0.08"])
        k = self.who()
        r = self.w["Exchange"].pay(k, str(cs), f"ask|{price}")
        if r["ok"]:
            self.cs_in += cs
            self.asks.append((int(r["ret"].split(" ")[1]), k))
        return r["ok"]

    def s_cancel(self):
        if not self.asks:
            return "none"
        i, k = self.r.choice(self.asks)
        return self.w["Exchange"].call(k if self.r.random() < .9 else self.who(), "cancelAsk", cm.L(i))["ok"]

    def s_buy(self):
        k = self.who()
        return self.w["Token"].call(k, "toExchange", cm.D(str(self.amount(self.w.balance(k)))),
                                    cm.D(self.r.choice(["0", "0.05", "0.06", "0.01"])))["ok"]

    def s_burn(self):
        k = self.who()
        to = self.r.choice([EVM, EVM, "0x" + "0" * 40, "nonsense"])
        return self.w["Token"].call(k, "burnForEvm", cm.D(str(self.amount(self.w.balance(k)))), cm.S(to))["ok"]

    def s_transfer(self):
        k = self.who()
        to = cm.b58(self.who()) if self.r.random() < .9 else self.r.choice([self.w["Token"].address, "x", ""])
        return self.w["Token"].call(k, "transfer", cm.S(to), cm.D(str(self.amount(self.w.balance(k)))))["ok"]

    def s_allowance(self):
        a, b = self.who(), self.who()
        self.w["Token"].call(a, "approve", cm.S(cm.b58(b)), cm.D(str(self.amount(100))))
        return self.w["Token"].call(b, "transferFrom", cm.S(cm.b58(a)), cm.S(cm.b58(self.who())), cm.D(str(self.amount(100))))["ok"]

    def s_cs(self):
        if self.r.random() < .5:
            return self.w["Exchange"].call(self.who(), "claimCs")["ok"]
        return self.w["Exchange"].call(self.w.b.submitter, "deliverCs", cm.S(cm.b58(self.who())))["ok"]

    def s_claim(self):
        n = int(self.w["Custody"].get("getNextWithdrawalId"))
        open_ = [i for i in range(n) if i not in self.w.vault.claims and self.w["Custody"].get("getWithdrawal", cm.L(i))]
        if not open_:
            return "none"
        return self.w.vault.claim(self.r.choice(open_))["id"]

    def s_time(self):
        h = self.r.choice([0, 1, 3, 12, 24, 48])
        self.clock.advance(hours=h, minutes=self.r.randint(0, 59))
        return h

    def s_long_time(self):
        self.w.advance(days=self.r.choice([5, 8, 15]))
        return "advanced"

    def s_pause(self):
        t = self.w["Token"]
        nodes = [r.node for r in self.w.b.relayers]
        if self.r.random() < .4:
            return t.call(self.r.choice(nodes), "pause", cm.S("random"))["ok"]
        return self.unpause()

    def unpause(self):
        t = self.w["Token"]
        nonce = 0
        for n in range(1, 64):                             # the episode's number, found by its answer
            r = t.call(self.w.b.relayers[0].node, "approveUnpause", cm.L(n), cm.B(False))
            if r["ok"]:
                nonce = n
                break
        if nonce:
            for x in self.w.b.relayers[1:4]:
                t.call(x.node, "approveUnpause", cm.L(nonce), cm.B(False))
        return nonce

    def s_faults(self):
        s = self.w.sim
        s.silent = set(self.r.sample(range(5), self.r.choice([0, 0, 1, 2])))
        s.reorder, s.duplicate = self.r.random() < .5, self.r.random() < .4
        s.withhold = set(self.r.sample(["Mint", "MintOrder", "Burn", "ExchangeCredit", "ExchangeDebits", "BandDay", "VaultView"],
                                       self.r.choice([0, 0, 1, 2])))
        return f"silent {sorted(s.silent)} reorder {s.reorder} duplicate {s.duplicate} withhold {sorted(s.withhold)}"

    def s_noise(self):
        """A stranger's junk: a forged certificate, a method with wrong arguments, a payment nobody asked for."""
        name = self.r.choice(list(self.w.b.contracts))
        typ = self.r.choice(["MintOrder", "Burn", "ExchangeCredit", "ExchangeDebits", "SignerSet", "Decision", "Junk", ""])
        text = self.r.choice(["", "|", "0|0|0", "9" * 400, "a|b|c|d|e|f", "\u0000", "-1|-1"])
        r = self.w[name].call(self.who(), "relay", cm.S(typ), cm.S(text), cm.S(self.r.choice(["", text])), cm.S(self.r.choice(["", "0x00", text])))
        assert not r["ok"], f"{name} took junk: {typ} {text!r}"
        return name

    def s_pump(self):
        return len(self.w.sim.pump())

    STEPS = ((s_deposit, 14), (s_ask, 12), (s_cancel, 4), (s_buy, 14), (s_burn, 10), (s_transfer, 10), (s_allowance, 4), (s_cs, 6),
             (s_claim, 7), (s_time, 8), (s_long_time, 1), (s_pause, 3), (s_faults, 6), (s_noise, 4), (s_pump, 25))

    def step(self):
        f = self.r.choices([f for f, _ in self.STEPS], [n for _, n in self.STEPS])[0]
        out = f(self)
        self.trail.append(f"{f.__name__[2:]}: {out}")
        self.check()

    # ---- the invariants ------------------------------------------------------------------------------------------------
    def check(self, settled=False):
        self.w.check(settled=settled)
        escrow, claims, dust, pots = (Decimal(v) for v in self.w["Exchange"].get("getAccounts").split("|"))
        assert self.cs_in - self.cs_out == escrow + claims + dust + pots, \
            f"I4: received {self.cs_in} - emitted {self.cs_out} != {escrow} + {claims} + {dust} + {pots}"

    def finish(self):
        """The relayers are well again: everything aligns, and money moves on every path."""
        s = self.w.sim
        s.silent, s.withhold, s.reorder, s.duplicate = set(), set(), False, False
        self.unpause()
        self.w.advance(days=4, step_days=1)
        self.check(settled=True)
        k = cm.key("rnd-last")
        self.w.b.wallets.add(cm.b58(k))
        if self.w.vault.cap - self.w.vault.user_usdc < 300 * U:                        # room: the withdrawals are paid
            for i in range(int(self.w["Custody"].get("getNextWithdrawalId"))):
                if i not in self.w.vault.claims and self.w["Custody"].get("getWithdrawal", cm.L(i)):
                    self.w.vault.claim(i)
        room = min(200 * U, self.w.vault.cap - self.w.vault.user_usdc)
        assert room >= 20 * U, "no room left under the cap: a longer run needs more burns"
        self.w.vault.deposit(k, Decimal(room) / U)
        self.w.sim.pump()
        assert self.w.balance(k) > 0, "a deposit does not arrive"
        n = int(self.w["Custody"].get("getNextWithdrawalId"))
        self.w["Token"].ok(k, "burnForEvm", cm.D("6"), cm.S(EVM))
        c = self.w["Token"].ok(k, "toExchange", cm.D("6"), cm.D("0"))
        self.w.sim.pump()
        assert int(self.w["Custody"].get("getNextWithdrawalId")) > n, "a burn does not arrive"
        assert self.w["Exchange"].get("getCreditApplied", cm.L(c)), "a credit is not applied"
        self.check(settled=True)


@pytest.mark.parametrize("seed", seeds())
def test_random_walk(deploy, clock, report, seed):
    x = Walk(deploy, clock, seed)
    try:
        for _ in range(STEPS):
            x.step()
        x.finish()
    except BaseException:
        print(f"SEED {seed}, the last of {len(x.trail)} steps:\n  " + "\n  ".join(x.trail[-40:]))
        print("alignment:", json.dumps({k: v for k, v in invariants.alignment(x.w.b, x.w.vault).items() if v != "aligned"}))
        print("last pump:", [y for y in x.w.sim.log[-30:]])
        raise
    report("random-walk", seed=seed, steps=STEPS, deposits=x.w.vault.next_deposit_id, claims=len(x.w.vault.claims),
           debits=x.w["Exchange"].get("getNextDebitId"), burns=x.w["Token"].get("getNextWithdrawalId"), refused=x.refused)


def test_the_walk_sees_a_broken_ledger(deploy, clock):
    """The mutation check: a vault that pays one unit too much, or a CS payment nobody recorded, fails the invariants."""
    x = Walk(deploy, clock, 0)
    for _ in range(12):
        x.step()
    x.w.vault.user_usdc -= 1
    with pytest.raises(AssertionError, match="I1"):
        x.check()
    x.w.vault.user_usdc += 1
    x.check()
    x.cs_out += Decimal("0.001")
    with pytest.raises(AssertionError, match="I4"):
        x.check()
