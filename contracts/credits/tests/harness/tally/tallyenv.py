"""Tally on the executor (plan Task 29): its genesis, a copy of n members, the mirror of their records, voters and votes.

    y = setup(deploy, clock)                  # deployed, genesis applied, 14 members, every member's status relayed
    y.register(voter_key)                     # registerVoter() by a wallet
    y.eligible({key: "1"})                    # the members attest values for the voters (the voters list, in chunks)
    rid = y.apply()                           # a relayer record Applied with a 14-day vote window (relayer id 900 + k)
    y.vote(voter_key, rid, True)

n = 14 members make T = 7 and the majority 8. Relayer i is key i of the genesis, node wallet cm.key("t-node-<i>"),
relayer id 100 + i, mirror slot i (statuses relayed in that order, seq i + 1). The helpers of the Token tests (tenv) make
the genesis and the signer. The getters answer compact JSON.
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
VOTE_MS = 14 * DAY
K_ADMIT, K_RETIRE, K_BLOCK = 2, 3, 9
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

    # ---- voters ----
    def register(self, key):
        r = self.c.ok(key, "registerVoter")
        self.registered[key] = r
        return r

    def submit(self, i, day, chunk, payload, version=VERSION):
        return self.c.ok(self.node(i), "submitVoters", cm.L(day), cm.I(chunk), cm.S(payload), cm.S(version))

    def refused_submit(self, i, day, chunk, payload, prefix, version=VERSION, who=None):
        return self.c.fails(who or self.node(i), "submitVoters", cm.L(day), cm.I(chunk), cm.S(payload), cm.S(version),
                            prefix=prefix)

    def chunks(self, values):
        """The payloads of the voters list with the given values ({key: "1"|"0"}, others `u`): the registered wallets
        sorted by raw key, 64 per chunk; only the chunks that carry a definite value. Returns [(index, payload)]."""
        keys = sorted(self.registered)
        count = max(1, (len(keys) + CHUNK - 1) // CHUNK)
        out = []
        for j in range(count):
            part = keys[j * CHUNK:(j + 1) * CHUNK]
            if any(k in values for k in part):
                out.append((j, f"{j}|{count}|" + ",".join(f"{cm.b58(k)}:{values.get(k, 'u')}" for k in part)))
        return out

    def eligible(self, values, members=None, day=None):
        """`members` (default T = 7 of them, or a majority for a 0) attest `values` for day (default today)."""
        day = self.today if day is None else day
        need = 7 if members is None else members
        res = None
        for i in range(need):
            for j, p in self.chunks(values):
                res = self.submit(i, day, j, p)
        return res

    def not_eligible(self, values, day=None):
        return self.eligible(values, members=self.n // 2 + 1, day=day)

    # ---- votes ----
    def vote(self, who, rid, yes=True):
        return self.c.ok(who, "voteApplication", cm.L(rid), cm.B(yes))

    def refused_vote(self, who, rid, prefix, yes=True):
        return self.c.fails(who, "voteApplication", cm.L(rid), cm.B(yes), prefix=prefix)

    # ---- decisions and the digests' participation ----
    def decision(self, pid, kind, key="", value="", seq=1, executed_at=None, signers=None):
        executed_at = self.clock.now if executed_at is None else executed_at
        return self.signer.cert("Decision", [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value), executed_at],
                                f"{key}|{value}", signers=self.maj() if signers is None else signers)

    def decide(self, pid, kind, key="", value="", seq=1, executed_at=None, signers=None):
        return self.c.relay(self.relayer, self.decision(pid, kind, key, value, seq, executed_at, signers))

    # ---- digests ----
    @property
    def hour(self):
        return self.clock.now // HOUR

    def digest(self, i, period, h, version=VERSION, who=None):
        return self.c.ok(who or self.node(i), "submitDigest", cm.L(period), cm.S(h), cm.S(version))

    def refused_digest(self, i, period, h, prefix, version=VERSION, who=None):
        return self.c.fails(who or self.node(i), "submitDigest", cm.L(period), cm.S(h), cm.S(version), prefix=prefix)

    def digests(self):
        """getDigests as the dicts of the old JSON: [{"period","accepted","hashes":[{"hash","count","slots"}],"marked"}]."""
        out = []
        for line in self.c.get("getDigests").split("\n") if self.c.get("getDigests") else []:
            p, acc, marked, hs = line.split("|")
            slots = lambda t: [int(x) for x in t.split(".")] if t else []
            hashes = []
            for h in hs.split(",") if hs else []:
                hh, cnt, sl = h.split("/")
                hashes.append({"hash": hh, "count": int(cnt), "slots": slots(sl)})
            out.append({"period": int(p), "accepted": acc, "hashes": hashes, "marked": slots(marked)})
        return out

    def flag(self, i, reason=4):
        seq, on, at = (int(x) for x in self.c.get("getFlag", cm.S(cm.b58(self.node(i))), cm.I(reason)).split("|"))
        return {"seq": seq, "on": on, "at": at}

    def tick(self, label="y-tick"):
        """Any successful call: the lazy step of the contract runs at its start (flags, snapshot)."""
        self.c.ok(cm.key(f"{label}-{self.clock.now}"), "registerVoter")

    # ---- getters (compact text, parsed here into the shapes the tests use) ----
    def state(self):
        f = self.c.get("getState").split("|")
        k = ("state", "copyNonce", "n", "t", "relayers", "voters", "blocked")
        d = {n: int(v) for n, v in zip(k, f)}
        d["blocked"] = bool(d["blocked"])
        return d

    @staticmethod
    def _voter(line):
        f = line.split("|")
        d = {"slot": int(f[0]), "wallet": f[1], "registeredAt": int(f[2]), "eligible": int(f[3])}
        if len(f) > 4:
            d["lastPositiveDay"] = int(f[4])
        return d

    def voter(self, key):
        t = self.c.get("getVoter", cm.S(cm.b58(key)))
        return self._voter(t) if t else {}

    def voters(self, frm=0, count=100):
        t = self.c.get("getVoters", cm.I(frm), cm.I(count))
        return [self._voter(x) for x in t.split("\n")] if t else []

    def application(self, rid):
        t = self.c.get("getApplication", cm.L(rid))
        if not t:
            return {}
        k = ("id", "status", "voteStart", "voteEnd", "passedAt", "decided", "votesYesVoters", "votesNo", "yesRelayers", "n",
             "yesTotal", "e", "needRelayers", "needTotal", "passes")
        d = {n: int(v) for n, v in zip(k, t.split("|"))}
        d["passes"] = bool(d["passes"])
        return d

    def outcome(self, rid):
        t = self.c.get("getVoteOutcome", cm.L(rid))
        if not t:
            return {}
        f = t.split("|")
        return {"relayerId": int(f[0]), "voteStart": int(f[1]), "passed": f[2] == "1", "passedAt": int(f[3])}

    def params(self):
        b, v = self.c.get("getParams").split("|")
        return {"blocked": b == "1", "versions": v.split(",") if v else []}

    def outcome_cert(self, o):
        """The VoteOutcome certificate (struct hash) of a getVoteOutcome answer."""
        return certs.struct_hash("VoteOutcome", [REG, o["relayerId"], o["voteStart"], o["passed"], o["passedAt"]])

    def refused_cert(self, cert, prefix):
        return self.c.fails(self.relayer, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload),
                            cm.S(cert.sigs), prefix=prefix)


def deploy_tally(deploy, n=14, label="t-member", **extra):
    keys, ms, h = set0(n, label)
    consts = consts_for(h, **extra)
    return deploy("CsUsdcTally", consts), keys, ms, h, consts


def setup(deploy, clock, n=14, mirror=True):
    c, keys, ms, h, consts = deploy_tally(deploy, n)
    signer = certs.TestSigner(keys, chain_id=137, bridge=REG, vault=VAULT)
    assert c.relay(cm.key("y-relayer"), genesis_cert(signer, ms, h)) == "applied"
    y = Y(c, signer, ms, consts, clock)
    if mirror:
        y.mirror_up()
    return y
