"""The relayer's replay of a source contract (spec §7.10 "Replay", review M-3; plan Task 35b).

A record Token, Exchange or Custody evicted before it was certified exists only in the call history. The simulator keeps, for each
of those contracts, every call made to it (the chain's call history: failed ones included, they change nothing) and checkpoints of
its state taken after each pump; `Replay.rebuild` puts a checkpoint back into the *same deployed bytes*, re-executes every call after
it at its block time, reads the record each call created and puts the live state and the clock back. Nothing of the contract's own
getters is trusted: the record is what its code produces from the call history.
"""
import dataclasses

import contract as cm

# kind -> (contract, next-id reader, text reader)
PROBES = {
    "Burn": ("Token", lambda c: int(c.get("getNextWithdrawalId")), lambda c, i: c.get("getBurn", cm.L(i))),
    "ExchangeCredit": ("Token", lambda c: c.channels()["credits:source"][0], lambda c, i: c.get("getCredit", cm.L(i))),
    "Debit": ("Exchange", lambda c: int(c.get("getNextDebitId")), lambda c, i: c.get("getDebit", cm.L(i))),
    "FalseClaim": ("Custody", lambda c: c.channels()["falseClaims:source"][0], lambda c, i: c.get("getFalseClaim", cm.L(i))),
}
WATCHED = ("Token", "Exchange", "Custody")


@dataclasses.dataclass
class Mark:
    index: int            # calls recorded before this checkpoint
    state: bytes
    now: int
    nexts: dict           # kind -> next id at the checkpoint


class Replay:
    def __init__(self, bridge):
        self.b = bridge
        self.calls = {n: [] for n in WATCHED}
        self.marks = {n: [] for n in WATCHED}
        for n in WATCHED:
            c = bridge[n]
            orig = c.call

            def record(who, method, *args, _o=orig, _n=n):
                t = bridge.clock.now
                r = _o(who, method, *args)
                self.calls[_n].append((who, method, args, t, bool(r.get("ok"))))
                return r
            c.call = record
            self.mark(n)

    def mark(self, name):
        """A checkpoint of the contract's state now (the calls after it are the history to replay)."""
        c = self.b[name]
        nexts = {k: p[1](c) for k, p in PROBES.items() if p[0] == name}
        ms = self.marks[name]
        if ms and ms[-1].index == len(self.calls[name]) and ms[-1].state == c.contract.state:
            return
        ms.append(Mark(len(self.calls[name]), c.contract.state, self.b.clock.now, nexts))

    def mark_all(self):
        for n in WATCHED:
            self.mark(n)

    def rebuild(self, kind, ids) -> dict:
        """{id: record text} of the wanted ids, from the latest checkpoint whose next id is at or below the lowest wanted one."""
        name, nxt, text = PROBES[kind]
        want = set(ids)
        if not want:
            return {}
        c = self.b[name]
        raw = c.contract
        mark = [m for m in self.marks[name] if m.nexts[kind] <= min(want)][-1]
        saved_state, saved_now = raw.state, self.b.clock.now
        out = {}
        raw.state = mark.state
        try:
            prev = mark.nexts[kind]
            for who, method, args, t, ok in self.calls[name][mark.index:]:
                if not ok:
                    continue
                self.b.clock.set(t)
                r = raw.call(who, method, *args)
                assert r["ok"], f"replay of {name}.{method} failed: {r['error']}"
                n = nxt(c)
                for i in range(prev, n):
                    if i in want:
                        out[i] = text(c, i)
                prev = n
                if len(out) == len(want):
                    break
        finally:
            raw.state = saved_state
            self.b.clock.set(saved_now)
        missing = want - set(out)
        assert not missing, f"replay could not rebuild {kind} {sorted(missing)[:5]}"
        return out
