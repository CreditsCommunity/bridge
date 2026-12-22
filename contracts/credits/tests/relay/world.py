"""One call for a scenario: the ten contracts up, a vault model, a relay simulator (plan Task 34).

    w = World(deploy, clock)             # Bridge10.up, VaultModel, RelaySim over the founders
    log = w.settle()                     # pump, then invariants.check (every scenario calls it after every pump)
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "harness"))

import contract as cm  # noqa: E402

from . import invariants  # noqa: E402
from .bridge import Bridge10  # noqa: E402
from .sim import RelaySim  # noqa: E402
from .vault_model import VaultModel  # noqa: E402


class World:
    def __init__(self, deploy, clock, n=5, faults=None, **kw):
        self.clock = clock
        self.b = Bridge10.up(deploy, clock, n=n, **kw)
        self.vault = VaultModel(clock)
        self.sim = RelaySim(self.b, self.b.relayers, self.vault, faults=faults)

    def __getitem__(self, name):
        return self.b[name]

    def settle(self, settled=True, **kw):
        log = self.sim.pump()
        self.last_log = log
        invariants.check(self.b, self.vault, settled, **kw)
        return log

    def advance(self, days=0, hours=0, step_days=3):
        """The clock moves by days and hours in steps of at most `step_days`, the relayers working in each (the participation
        of an epoch is certified in its window: a jump over several epochs would skip them)."""
        left = days * 24 + hours
        log = []
        while left > 0:
            h = min(left, step_days * 24)
            self.clock.advance(hours=h)
            left -= h
            log += self.sim.pump()
        self.last_log = log
        return log

    def check(self, settled=True, **kw):
        """The invariants without a pump (what a scenario asserts between two relays)."""
        invariants.check(self.b, self.vault, settled, **kw)

    def ask(self, who, cs, price):
        """A sell ask in Exchange: `who` (a Credits key) pays `cs` CS with the user data `ask|<price>`."""
        r = self.b["Exchange"].pay(who, str(cs), f"ask|{price}")
        assert r["ok"], r["error"]
        return r["ret"]

    def balance(self, who):
        from decimal import Decimal
        return Decimal(str(self.b["Token"].get("balanceOf", cm.S(cm.b58(who)))))

    # ---- Gov: a proposal passed by the members and executed ---------------------------------------------------------
    VOTING = 14 * 86_400_000

    def two_thirds(self):
        n = self.b.n
        return -(-2 * n // 3)

    def govern(self, kind, key="", value="", votes=None, wait=True, proposer=0, attach=None):
        """Member `proposer` proposes, `votes` members vote yes (default two thirds, enough for every kind), the clock moves
        to the end of the vote unless the kind executes at once (wait=False), anyone executes: the proposal id."""
        gov = self.b["Gov"]
        nodes = [r.node for r in self.b.relayers]
        pid = gov.ok(nodes[proposer], "propose", cm.S(kind), cm.S(key), cm.S(value))
        if attach is not None:
            gov.ok(self.b.submitter, "attachReserveList", cm.L(pid), cm.S(attach))
        for i in range(votes if votes is not None else self.two_thirds()):
            gov.ok(nodes[i], "vote", cm.L(pid), cm.B(True))
        if wait:
            self.advance(hours=self.VOTING // 3_600_000)
        assert gov.ok(self.b.submitter, "execute", cm.L(pid)) == "executed"
        return pid

    # ---- scenario helpers (plan Task 35b) --------------------------------------------------------------------------------
    def rid_of(self, r):
        """Registry's relayer id of r."""
        import json
        for i in range(64):
            t = self["Registry"].get("getRelayer", cm.L(i))
            if t and json.loads(t)["nodeWallet"] == r.b58:
                return i
        raise AssertionError(f"{r.b58} is not in Registry")

    def leave(self, r):
        """r leaves: Registry's `leave` and Bonds' `leaveBond`, one Leave signature (spec §5.6.3 item 4)."""
        import json
        nonce = json.loads(self["Registry"].get("getRelayer", cm.L(self.rid_of(r))))["bindNonce"]
        sig = self.b.reg_env.leave_sig(r, nonce)
        self["Registry"].ok(r.node, "leave", cm.S(sig))
        self["Bonds"].ok(self.b.submitter, "leaveBond", cm.S(r.b58), cm.L(nonce), cm.S(sig))

    def bond(self, r):
        """Bonds' record of r as a dict (empty when none)."""
        t = self["Bonds"].get("getBond", cm.S(r.b58))
        return dict(zip(self.sim.BOND_FIELDS, t.split("|"))) if t else {}
