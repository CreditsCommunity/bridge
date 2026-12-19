"""Rewards on the executor (plan Task 31a): its genesis, a copy of n members, the mirror of their records, the Participation of
Attest, Tally and Mint, the Payees of the members, closeAccounting and the Payout parts.

    y = setup(deploy, clock)                  # deployed, genesis applied, 14 members, every member's status relayed
    y.epoch_end(0)                            # the clock at the end of epoch 0 (epochs are 7 days from the genesis t0)
    y.full()                                  # Attest, Mint and Tally's digests: every member 10 of 10
    y.close(0)                                # closeAccounting(0): "done"; y.payout_map(0) the shares in parts per 10^9

n = 14 members make T = 7 and the majority 8. Relayer i is key i of the genesis, node wallet cm.key("t-node-<i>"), relayer id
100 + i, mirror slot i (statuses relayed in that order, seq i + 1), csReturn cm.key("y-cs-<100 + i>"). The helpers of the
Token tests (tenv) make the genesis and the signer. The getters answer compact JSON.
"""
import dataclasses
import json
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "token"))

import certs  # noqa: E402
import contract as cm  # noqa: E402
import tenv  # noqa: E402

REG, VAULT, T0 = tenv.REG, tenv.VAULT, tenv.T0
set0, members, consts_for, genesis_cert = tenv.set0, tenv.members, tenv.consts_for, tenv.genesis_cert
VERSION = tenv.VERSIONS
DAY = 86_400_000
HOUR = 3_600_000
EPOCH = 7 * DAY
PPB = 1_000_000_000
K_PARAM, K_ADMIT, K_RETIRE, K_BLOCK = 1, 2, 3, 9
SRC_ATTEST, SRC_TALLY, SRC_MINT = 5, 6, 9
VOTE_MS = 14 * DAY
APPLIED, ACTIVE, INACTIVE, EXITING, EXITED, SLASHED, REJECTED, CANCELLED = range(8)
CHUNK = 64


def voter_key(i):
    return cm.key(f"y-voter-{i}")


@dataclasses.dataclass
class Y:
    c: cm.Contract
    signer: certs.TestSigner
    members: list
    consts: dict
    clock: object
    relayer: bytes = cm.key("y-relayer")
    seq: int = 1000
    next_app: int = 0
    registered: dict = dataclasses.field(default_factory=dict)

    @property
    def n(self):
        return len(self.members)

    @property
    def today(self):
        return self.clock.now // DAY

    def node(self, i):
        return self.members[i].node

    # ---- statuses ----
    def status_cert(self, seq, rid, node, status, cs=None, vote_start=0, vote_end=0, signers=None):
        cs = cs if cs is not None else cm.key(f"y-cs-{rid}")
        return self.signer.cert("RelayerStatus", [seq, rid, node, status, cs, vote_start, vote_end], signers=signers)

    def maj(self):
        return list(range(self.n // 2 + 1))

    def relay_status(self, seq, rid, node, status, **kw):
        kw.setdefault("signers", self.maj())
        return self.c.relay(self.relayer, self.status_cert(seq, rid, node, status, **kw))

    def mirror_up(self, status=ACTIVE):
        """Every member's status: seq i + 1, relayer id 100 + i, in key order."""
        for i in range(self.n):
            assert self.relay_status(i + 1, 100 + i, self.node(i), status) == "applied"

    def apply(self, rid=None, vote_start=None, node=None):
        """An applicant record (Applied) whose vote window opens now (or at vote_start): returns its relayer id."""
        rid = 900 + self.next_app if rid is None else rid
        node = node if node is not None else cm.key(f"y-applicant-{rid}")
        vs = self.clock.now if vote_start is None else vote_start
        self.next_app += 1
        self.seq += 1
        assert self.relay_status(self.seq, rid, node, APPLIED, vote_start=vs, vote_end=vs + VOTE_MS) == "applied"
        return rid

    def set_status(self, rid, node, status, **kw):
        self.seq += 1
        return self.relay_status(self.seq, rid, node, status, **kw)

    def flag(self, i, reason=1):
        seq, on, at = (int(x) for x in self.c.get("getFlag", cm.S(cm.b58(self.node(i))), cm.I(reason)).split("|"))
        return {"seq": seq, "on": on, "at": at}

    def tick(self, label="y-tick"):
        """Any successful call: the lazy step of the contract runs at its start (flags, snapshot, due decisions)."""
        self.next_app += 1
        self.set_status(9000 + self.next_app, cm.key(f"{label}-{self.next_app}"), APPLIED)

    # ---- accounting ----
    def epoch_end(self, epoch=0, plus=0):
        """The clock at the end of `epoch` (plus ms): epoch e is [T0 + e x 7 days, T0 + (e + 1) x 7 days)."""
        self.clock.set(T0 + (epoch + 1) * EPOCH + plus)

    def part_payload(self, rows):
        """`node:done:expected,...` for rows {member index: (done, expected)}, sorted by the raw 32-byte key."""
        items = sorted((self.node(i), d, e) for i, (d, e) in rows.items())
        return ",".join(f"{cm.b58(n)}:{d}:{e}" for n, d, e in items)

    def part_cert(self, epoch, source, rows, signers=None, payload=None):
        p = self.part_payload(rows) if payload is None else payload
        return self.signer.cert("Participation", [epoch, source, certs.payload_hash(p)], p,
                                signers=self.maj() if signers is None else signers)

    def participate(self, epoch, source, rows, **kw):
        return self.c.relay(self.relayer, self.part_cert(epoch, source, rows, **kw))

    def full(self, epoch=0, sources=(SRC_ATTEST, SRC_MINT, SRC_TALLY), n=None):
        """The three sources: Attest and Mint, every member 10 of 10; Tally's digests nothing expected."""
        rows = {i: (10, 10) for i in range(self.n if n is None else n)}
        zero = {i: (0, 0) for i in rows}
        return [self.participate(epoch, s, zero if s == SRC_TALLY else rows) for s in sources]

    def payees_cert(self, epoch, i, entries, signers=None):
        """entries [(wallet key bytes, whole CS)] in the order given."""
        p = ",".join(f"{cm.b58(w)}:{a}" for w, a in entries)
        return self.signer.cert("Payees", [epoch, self.node(i), certs.payload_hash(p)], p,
                                signers=list(range(self.c.getj("getState")["t"])) if signers is None else signers)

    def payees(self, epoch, i, entries, **kw):
        return self.c.relay(self.relayer, self.payees_cert(epoch, i, entries, **kw))

    def close(self, epoch, who=None, early=False):
        """closeAccounting; unless early, first at the epoch end + 2 days (WAIT_MS: an early close waits for every eligible
        member's Payees, see test_early_close_waits_for_payees)."""
        if not early:
            self.clock.set(max(self.clock.now, T0 + (epoch + 1) * EPOCH + 2 * DAY))
        return self.c.ok(who or self.relayer, "closeAccounting", cm.L(epoch))

    def refused_close(self, epoch, prefix, who=None):
        return self.c.fails(who or self.relayer, "closeAccounting", cm.L(epoch), prefix=prefix)

    def accounting(self, epoch):
        return self.c.getj("getAccounting", cm.L(epoch))

    def payout(self, epoch, part):
        t = self.c.get("getPayout", cm.L(epoch), cm.I(part))
        return json.loads(t) if t else {}

    def payout_map(self, epoch):
        """{wallet b58: ppb} over every part of the epoch, each wallet once; the parts are at most 64 wallets."""
        out = {}
        for j in range(self.accounting(epoch)["parts"]):
            entries = [e.split(":") for e in self.payout(epoch, j)["payload"].split(",")]
            assert 1 <= len(entries) <= 64
            for w, v in entries:
                assert w not in out
                out[w] = int(v)
        return out

    def decision(self, pid, kind, key="", value="", seq=1, executed_at=None, signers=None):
        executed_at = self.clock.now if executed_at is None else executed_at
        return self.signer.cert("Decision", [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value),
                                             executed_at], f"{key}|{value}", signers=self.maj() if signers is None else signers)

    def decide(self, pid, kind, key="", value="", seq=1, **kw):
        return self.c.relay(self.relayer, self.decision(pid, kind, key, value, seq, **kw))

    def params(self):
        return self.c.getj("getParams")

    # ---- getters ----
    def state(self):
        return self.c.getj("getState")

    def refused_cert(self, cert, prefix):
        return self.c.fails(self.relayer, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload),
                            cm.S(cert.sigs), prefix=prefix)


def deploy_rewards(deploy, n=14, label="t-member", **extra):
    keys, ms, h = set0(n, label)
    consts = consts_for(h, **extra)
    return deploy("CsUsdcRewards", consts), keys, ms, h, consts


def setup(deploy, clock, n=14, mirror=True):
    c, keys, ms, h, consts = deploy_rewards(deploy, n)
    signer = certs.TestSigner(keys, chain_id=137, bridge=REG, vault=VAULT)
    assert c.relay(cm.key("y-relayer"), genesis_cert(signer, ms, h)) == "applied"
    y = Y(c, signer, ms, consts, clock)
    if mirror:
        y.mirror_up()
    return y
