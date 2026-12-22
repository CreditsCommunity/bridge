"""The relay simulator of the multi-contract harness (plan Task 34; spec §7.10).

    sim = RelaySim(bridge, relayers, vault, transport=HarnessTransport(bridge, vault))
    log = sim.pump()            # read every source, sign every true fact, submit until the relays settle

`pump` reads each source contract's getters (and the vault model), builds every certificate whose fact is true in that
reading, signs it with the keys of the members of the *target's* copy (a copy that lags counts its own set), and submits
it to every target whose `getCertDone` says `none`, in the order of §7.10: the signer sets first (to the vault and the
copies), then the strict channels (`Burn`, `ExchangeDebits`) in order, then the superseding ones (statuses, flags) in
order of their sequence, then the rest. It loops until a round submits nothing. Derived facts are re-derived from the
sources: `BandDay` (certs.band_day, from Exchange's day sums and Gov's executed parameters), `BondClear` (Bonds' exits,
Custody's false claims and the vault model's paid claims), `VaultView` (the vault model).

Fault mode: `silent` (relayer indexes that sign nothing), `withhold` (types never submitted), `reorder`, `duplicate`
(every submission sent twice: the second must answer `done` or be counted once).

The transports: HarnessTransport here (a Contract per name); NetworkTransport is Task 37's.
"""
import dataclasses
import json
import pathlib
import sys
from decimal import Decimal

HARNESS = pathlib.Path(__file__).resolve().parent.parent / "harness"
sys.path.insert(0, str(HARNESS))

import certs  # noqa: E402
import contract as cm  # noqa: E402

HOUR = 3_600_000
DAY = 86_400_000
U = 10 ** 6
CHAIN = 137
COPIES = ("Token", "Mint", "Custody", "Bonds", "Exchange", "Attest", "Tally", "Rewards", "Gov")
ORDER_SET, ORDER_STRICT, ORDER_SUPERSEDING, ORDER_REST = 0, 1, 2, 3
# the targets of a Decision by Gov's `targets` names
DECISION_TARGETS = ("Token", "Custody", "Registry", "Attest", "Tally", "Bonds", "Mint", "Rewards")


T_TYPES = ("VaultView", "Mint", "MintOrder", "ExchangeDebits", "ConditionsDay", "Payees", "Payout")
TWO_THIRDS_TYPES = ("BondClear", "Decision")


def quorum(type_, n) -> int:
    """The signatures a target needs of a copy of n members: T for the positive facts, a majority for the harmful ones
    (and BandDay), two thirds for BondClear and the decisions (the highest a Decision may need)."""
    if type_ == "Mint":
        return n                                  # every signer's signature counts for its participation (Witness)
    if type_ in T_TYPES:
        return max(2, min(n // 2 + 1, 7))
    if type_ in TWO_THIRDS_TYPES:
        return -(-2 * n // 3)
    return n // 2 + 1 if type_ else n


def float_free(text):
    return Decimal(str(text))


def units(text):
    return int(Decimal(str(text)) * U)


def b58_32(text):
    return certs.b58decode(text)


def hex_to_b32(text):
    return bytes.fromhex(text[2:])


@dataclasses.dataclass
class Fact:
    """A certificate the relayers can sign: type, relay values (after bridge), payload, the contracts it goes to."""
    type: str
    values: list
    payload: str
    targets: tuple
    order: int = ORDER_REST
    sort: tuple = ()

    @property
    def key(self):
        return certs.key(self.type, self.values)

    @property
    def ident(self):
        return (self.type, self.key)


class Transport:
    """What the simulator needs of the world; HarnessTransport drives Contract objects, NetworkTransport (Task 37) the node."""

    def read(self, contract, getter, *args) -> str:
        raise NotImplementedError

    def cert_done(self, contract, type_, key) -> str:
        raise NotImplementedError

    def relay(self, contract, cert) -> str:
        raise NotImplementedError

    def mint(self, cert, args) -> str:
        raise NotImplementedError

    def now(self) -> int:
        raise NotImplementedError


class HarnessTransport(Transport):
    def __init__(self, bridge, vault=None):
        self.bridge = bridge
        self.vault = vault
        self.submitter = bridge.submitter

    def read(self, contract, getter, *args):
        r = self.bridge[contract].contract.get(getter, *args)
        if not r["ok"]:
            raise RuntimeError(f"{contract}.{getter}: {r['error']}")
        return r["ret"]

    def cert_done(self, contract, type_, key):
        r = self.bridge[contract].contract.get("getCertDone", cm.S(type_), cm.S(key))
        return r["ret"] if r["ok"] else "unknown"

    def relay(self, contract, cert):
        r = self.bridge[contract].call(self.submitter, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload),
                                       cm.S(cert.sigs))
        return r["ret"] if r["ok"] else "error: " + cm.error_message(r["error"])

    def call(self, contract, who, method, *args):
        r = self.bridge[contract].call(who, method, *args)
        return r["ret"] if r["ok"] else "error: " + cm.error_message(r["error"])

    def mint(self, args):
        r = self.bridge["Mint"].call(self.submitter, "mint", *args)
        return r["ret"] if r["ok"] else "error: " + cm.error_message(r["error"])

    def now(self):
        return self.bridge.clock.now


@dataclasses.dataclass
class Faults:
    """The relayers' fault options (spec §12.1, §3.3 item 20): types never submitted (`withhold`), a delay in seconds before a type
    is submitted (`delay_s`), the order reversed (`reorder`), every certificate sent twice (`duplicate`), every applied certificate
    sent again after the round (`replay`), and colluders (relayer indexes) that sign none of the types in `collude_types`."""
    withhold: set = dataclasses.field(default_factory=set)
    delay_s: dict = dataclasses.field(default_factory=dict)
    reorder: bool = False
    duplicate: bool = False
    replay: bool = False
    colluders: list = dataclasses.field(default_factory=list)
    collude_types: tuple = ("FalseClaim",)
    withhold_to: set = dataclasses.field(default_factory=set)     # (type, target) or (type, target, key): never submitted there
    relay_binds: bool = True          # spec H1: the missing Bind of a rotated key is relayed to Bonds before the SignerSet that names it


class RelaySim:
    def __init__(self, bridge, relayers, vault, *, transport=None, mint_via_vault=True, faults=None):
        self.b = bridge
        self.relayers = list(relayers)
        self.vault = vault
        self.t = transport or HarnessTransport(bridge, vault)
        self.archive = bridge.archive
        self.silent = set()               # indexes of relayers that sign nothing
        self.withhold = set()             # certificate types that are never submitted
        self.duplicate = False
        self.reorder = False
        self.payees = {}                  # (epoch, node b58) -> [(wallet bytes, whole CS)]: the node API reading
        self.cursor = {}
        f = faults or Faults()
        self.withhold, self.reorder, self.duplicate = set(f.withhold), f.reorder, f.duplicate
        self.delay_s, self.replay = dict(f.delay_s), f.replay
        self.colluders, self.collude_types = list(f.colluders), tuple(f.collude_types)
        self.withhold_to = set(f.withhold_to)
        self.relay_binds = f.relay_binds
        self.replay_log = []              # (kind, ids) rebuilt from the call history
        self.texts = {}                   # (kind, id) -> the record text at first sight (the relayer's archive)
        from relay.replay import Replay
        self.history = Replay(bridge)
        self.first_seen = {}
        self.sent_certs = []              # (target, cert) of every applied certificate, for `replay`
        self.extra = []                   # injected facts (inject)
        self.slashed = set()              # node wallets (b58) Bonds has slashed: signed last
        self._failed = {}
        self._stale = set()
        self._applied = 0
        self.log = []
        self.known = {}                   # cached facts by ident (sources that keep only the last records)
        self.keyring = {}
        for r in self.relayers:
            for k in r.keys:
                self.keyring[k.address.lower()] = k
        self.signer = certs.TestSigner(list(self.keyring.values()), chain_id=CHAIN, bridge=bridge.reg_key,
                                       vault=_vault_address(bridge))
        self.index = {a: i for i, a in enumerate(self.signer.addresses())}
        self.node_of = {}
        for r in self.relayers:
            for k in r.keys:
                self.node_of[k.address.lower()] = r
        if vault is not None:
            vault.custody = bridge["Custody"]

    # ---- signing -----------------------------------------------------------------------------------------------
    def members_of(self, contract) -> list:
        """The signer addresses of the target's current copy (Registry: its latest recorded set)."""
        if contract == "Registry":
            return [s.lower() for s in json.loads(self.t.read("Registry", "getSignerSet", cm.L(-1)))["signers"]]
        t = self.t.read(contract, "getSignerSet", cm.L(-1))
        return [m.split(":")[0].lower() for m in t.split("|")[2].split(",")]

    def sigs_for(self, digest: bytes, contract, type_="", count=None, only=None) -> str:
        """The signatures of the first `quorum` non-silent members of the target's copy (every member's when none is
        silent and the quorum is not given): a relayer submits as soon as it has the signatures the threshold needs."""
        members = self.members_of(contract)
        q = quorum(type_, len(members)) if count is None else count
        if count is None and type_ == "Decision" and contract == "Bonds":
            q = len(members)                          # C-2: Bonds' two thirds count N + the ex-members at stake: every signature helps
        idx, last = [], []
        for a in members:
            r = self.node_of.get(a)
            if only is not None and (r is None or self.relayers.index(r) not in only):
                continue
            if a in self.index and r is not None and self.relayers.index(r) not in self.silent \
                    and not (only is None and type_ in self.collude_types and self.relayers.index(r) in self.colluders):
                (last if r.b58 in self.slashed else idx).append(self.index[a])     # Bonds ignores a slashed key's signature
        return self.signer.sign(digest, (idx + last)[:q])

    def cert(self, fact: Fact, contract, count=None, only=None) -> certs.Cert:
        """The certificate of fact for contract, signed by the quorum of the target's copy (`count` signatures when given, only
        by the relayer indexes `only` when given: a scenario that shows a threshold)."""
        if fact.type == "SignerSet":
            c0 = certs.Cert("SignerSet", certs.fields_text("SignerSet", list(fact.values)), fact.payload, "")
            return certs.Cert("SignerSet", c0.fields, c0.payload,
                              self.sigs_for(self.signer.digest_of(c0), contract, "SignerSet", count, only))
        full = self.signer.values(fact.type, list(fact.values), fact.payload)
        digest = certs.digest(fact.type, full, self.signer.domain(fact.type))
        return certs.Cert(fact.type, certs.fields_text(fact.type, full[1:]), fact.payload,
                          self.sigs_for(digest, contract, fact.type, count, only))

    # ---- reading the sources: the facts --------------------------------------------------------------------------
    def read(self, contract, getter, *args):
        return self.t.read(contract, getter, *args)

    def watch(self, *relayers):
        """Relayers outside the founders (applicants, later members): their keys sign, their statuses and flags are archived."""
        self.b.watch(*relayers)
        for r in relayers:
            if r not in self.relayers:
                self.relayers.append(r)
            for k in r.keys:
                self.keyring[k.address.lower()] = k
                self.node_of[k.address.lower()] = r
        self.signer = certs.TestSigner(list(self.keyring.values()), chain_id=CHAIN, bridge=self.b.reg_key,
                                       vault=_vault_address(self.b))
        self.index = {a: i for i, a in enumerate(self.signer.addresses())}

    def facts(self) -> list:
        out = []
        for fn in (self._f_mints, self._f_sets, self._f_burns, self._f_credits, self._f_orders, self._f_false_claims, self._f_slashes,
                   self._f_debits, self._f_statuses, self._f_flags, self._f_participation, self._f_conditions_days,
                   self._f_vote_outcomes, self._f_payouts, self._f_decisions, self._f_vault_view, self._f_band_day,
                   self._f_bond_clear, self._f_payees):
            out += fn()
        return out + list(self.extra)

    def _f_mints(self):
        """Mint of every finalized deposit of the vault model (to Mint's `mint`, not `relay`)."""
        if self.vault is None:
            return []
        out = []
        for did, d in sorted(self.vault.deposits.items()):
            out.append(Fact("Mint", [did, d["to"], d["amount"], d["max_cs_price"], d["tx"]], "", ("Mint",), ORDER_REST, (did,)))
        return out

    def _f_sets(self):
        out = []
        c = min(int(self.read(n, "getSignerSet", cm.L(-1)).split("|")[0]) for n in COPIES)
        latest = max(self.archive.sets, default=0)
        for n in range(c + 1, latest + 1):
            members, freeze = self.archive.sets[n]
            out.append(("SignerSet", n, members, freeze))
        facts = []
        for typ, n, members, freeze in out:
            ms = [certs.Member(s, b58_32(node), e) for s, node, e in members]
            facts.append(Fact("SignerSet", [n, freeze], certs.members_text(ms), COPIES, ORDER_SET, (n,)))
        return facts

    def rebuild(self, kind, ids):
        """The records of `ids` rebuilt from the call history (relay.replay): what a relayer does for a record its source evicted
        before it was archived."""
        got = self.history.rebuild(kind, sorted(ids))
        if ids:
            self.replay_log.append((kind, sorted(ids)))
        return got

    def _f_burns(self):
        nxt = int(self.read("Token", "getNextWithdrawalId"))
        for i in range(self.cursor.get("burn", 0), nxt, 100):
            t = self.read("Token", "getBurnsFrom", cm.L(i), cm.I(100))
            for line in t.splitlines() if t else []:
                self._see_burn(line)
        self.cursor["burn"] = max(self.cursor.get("burn", 0), nxt)
        gap = [i for i in range(nxt) if ("Burn", str(i)) not in self.known]
        for i, line in self.rebuild("Burn", gap).items():             # evicted before the first sight: the replay
            self._see_burn(line)
        return [f for (t, _), f in self.known.items() if t == "Burn"]

    def _see_burn(self, line):
        v = line.split("|")[:7]
        self.b.burn_units[int(v[0])] = int(v[4])
        self.texts.setdefault(("Burn", int(v[0])), v)
        self.known[("Burn", v[0])] = Fact("Burn", certs.parse_fields("Burn", "|".join(v)), "", ("Custody",), ORDER_STRICT,
                                          (int(v[0]),))

    def _f_credits(self):
        """ExchangeCredit records from Token (every kept one, from id 0; a record still open is read again next time)."""
        nxt = self.b["Token"].channels()["credits:source"][0]
        for i in range(0, nxt, 100):                  # a page holds only the kept ids of its 100: evicted ones leave it short
            t = self.read("Token", "getCreditsFrom", cm.L(i), cm.I(100))
            for line in t.splitlines() if t else []:
                self._see_credit(line)
        gap = [i for i in range(nxt) if ("ExchangeCredit", str(i)) not in self.known]
        for i, line in self.rebuild("ExchangeCredit", gap).items():
            self._see_credit(line)
        return [f for (t, _), f in self.known.items() if t == "ExchangeCredit"]

    def _see_credit(self, line):
        v = line.split("|")[:5]
        self.texts.setdefault(("ExchangeCredit", int(v[0])), v)
        self.known[("ExchangeCredit", v[0])] = Fact("ExchangeCredit", certs.parse_fields("ExchangeCredit", "|".join(v)),
                                                    "", ("Exchange",), ORDER_REST, (int(v[0]),))

    def _f_orders(self):
        mint = "Mint"
        nxt = self.b[mint].channels()["mintOrders:source"][0]
        for i in range(0, nxt, 100):
            t = self.read(mint, "getOrdersFrom", cm.L(i), cm.I(100))
            for line in t.splitlines() if t else []:
                self.known[("MintOrder", line.split("|")[0])] = Fact(
                    "MintOrder", certs.parse_fields("MintOrder", line), "", ("Token",), ORDER_REST, (int(line.split("|")[0]),))
        return [f for (t, _), f in self.known.items() if t == "MintOrder"]

    def _f_false_claims(self):
        nxt = self.b["Custody"].channels()["falseClaims:source"][0]
        for i in range(nxt):
            if ("FalseClaim", str(i)) in self.known:
                continue
            t = self.read("Custody", "getFalseClaim", cm.L(i))
            if not t:
                t = self.rebuild("FalseClaim", [i])[i]               # evicted before the first sight
            self._see_false_claim(i, t)
        return [f for (t, _), f in self.known.items() if t == "FalseClaim"]

    def _see_false_claim(self, i, t):
        self.texts.setdefault(("FalseClaim", i), t.split("|"))
        self.known[("FalseClaim", str(i))] = Fact("FalseClaim", certs.parse_fields("FalseClaim", t), "", ("Bonds",),
                                                  ORDER_REST, (i,))

    def _f_slashes(self):
        i = 0
        while True:
            t = self.read("Bonds", "getSlash", cm.L(i))
            if not t:
                break
            p = t.split("|")
            self.slashed.add(p[1])
            vals = [i, b58_32(p[1]), p[2], int(p[3]), b58_32(p[4]), units(p[5])]
            self.known[("Slashed", str(i))] = Fact("Slashed", vals, "", ("Registry", "Gov"), ORDER_REST, (i,))
            i += 1
        return [f for (t, _), f in self.known.items() if t == "Slashed"]

    def _f_debits(self):
        """ExchangeDebits: the debits of one credit, contiguous, as one range (at most 64), `fromId` the key."""
        nxt = int(self.read("Exchange", "getNextDebitId"))
        start = self.cursor.get("debit", 0)
        rows = {}
        for i in range(start, nxt, 100):
            t = self.read("Exchange", "getDebitsFrom", cm.L(i), cm.I(100))
            for line in t.splitlines() if t else []:
                d, cid, kind, wallet, amt, _ = line.split("|")
                rows[int(d)] = (int(d), int(cid), int(kind), wallet, amt)
                self.texts.setdefault(("Debit", int(d)), [d, cid, kind, wallet, amt])
        gap = [i for i in range(start, nxt) if i not in rows]
        for i, line in self.rebuild("Debit", gap).items():            # evicted before the first sight: the replay
            d, cid, kind, wallet, amt, _ = line.split("|")
            rows[i] = (int(d), int(cid), int(kind), wallet, amt)
            self.texts.setdefault(("Debit", i), [d, cid, kind, wallet, amt])
        rows = [rows[i] for i in sorted(rows)]
        ranges, cur = [], []
        for r in rows:
            if cur and (r[1] != cur[-1][1] or len(cur) >= 64 or r[0] != cur[-1][0] + 1):
                ranges.append(cur)
                cur = []
            cur.append(r)
        if cur:
            ranges.append(cur)
        for rg in ranges:
            payload = ",".join(f"{d}:{c}:{k}:{w}:{a}" for d, c, k, w, a in rg)
            self.known[("ExchangeDebits", str(rg[0][0]))] = Fact(
                "ExchangeDebits", [rg[0][0], rg[-1][0], None], payload, ("Token",), ORDER_STRICT, (rg[0][0],))
        self.cursor["debit"] = nxt
        return [f for (t, _), f in self.known.items() if t == "ExchangeDebits"]

    def _f_statuses(self):
        out = []
        for (node, seq), s in sorted(self.archive.statuses.items(), key=lambda kv: kv[0][1]):
            vals = [s["seq"], s["relayerId"], b58_32(s["nodeWallet"]), s["status"], b58_32(s["csReturn"]), s["voteStart"],
                    s["voteEnd"]]
            out.append(Fact("RelayerStatus", vals, "", ("Bonds", "Attest", "Tally", "Rewards"), ORDER_SUPERSEDING, (seq,)))
        return out

    def _f_flags(self):
        out = []
        for (source, node, reason, seq), (on, at) in sorted(self.archive.flags.items(), key=lambda kv: (kv[0][0], kv[0][3])):
            out.append(Fact("RelayerFlag", [source, seq, b58_32(node), reason, bool(on), at], "", ("Registry",),
                            ORDER_SUPERSEDING, (source, seq)))
        return out

    def _f_participation(self):
        out = []
        cur = (self.t.now() - self.b_t0()) // (7 * DAY)
        for name in ("Attest", "Mint", "Tally"):
            for e in range(max(0, cur - 4), cur + 1):
                t = self.read(name, "getParticipation", cm.L(e))
                if not t:
                    continue
                epoch, src, h, payload = t.split("|", 3)
                out.append(Fact("Participation", [int(epoch), int(src), hex_to_b32(h)], payload, ("Rewards",), ORDER_REST,
                                (int(epoch), int(src))))
        return out

    def b_t0(self):
        return int(self.read("Token", "getState").split("|")[5])

    def _f_conditions_days(self):
        out = []
        today = self.t.now() // DAY
        for d in range(today - 4, today + 1):
            t = self.read("Attest", "getConditionsDay", cm.L(d))
            if t:
                day, h, payload = t.split("|", 2)
                out.append(Fact("ConditionsDay", [int(day), None], payload, ("Registry",), ORDER_REST, (int(day),)))
        return out

    def _f_vote_outcomes(self):
        out = []
        ids = {s["relayerId"] for s in self.archive.statuses.values()}
        for rid in sorted(ids):
            t = self.read("Tally", "getVoteOutcome", cm.L(rid))
            if t:
                r, vs, passed, at = t.split("|")
                out.append(Fact("VoteOutcome", [int(r), int(vs), passed == "1", int(at)], "", ("Registry",), ORDER_REST,
                                (int(r), int(vs))))
        return out

    def _f_payouts(self):
        out = []
        cur = (self.t.now() - self.b_t0()) // (7 * DAY)
        for e in range(max(0, cur - 4), cur + 1):
            t = self.read("Rewards", "getAccounting", cm.L(e))
            if not t:
                continue
            acc = json.loads(t)
            for part in range(acc.get("parts", 0)):
                p = json.loads(self.read("Rewards", "getPayout", cm.L(e), cm.I(part)) or "{}")
                if p:
                    out.append(Fact("Payout", [e, part, hex_to_b32(p["payloadHash"])], p["payload"], ("Exchange",),
                                    ORDER_REST, (e, part)))
        return out

    def _f_decisions(self):
        out = []
        n = json.loads(self.read("Gov", "getState"))["nextId"]
        for pid in range(n):
            t = self.read("Gov", "getDecision", cm.L(pid))
            if not t:
                continue
            d = json.loads(t)
            targets = tuple(x for x in d["targets"]) if isinstance(d["targets"], list) else tuple(str(d["targets"]).split(","))
            out.append(Fact("Decision", [d["proposalId"], d["kind"], d["seq"], certs.payload_hash(d["key"]),
                                         certs.payload_hash(d["value"]), d["executedAt"]], f"{d['key']}|{d['value']}",
                            targets, ORDER_REST, (pid,)))
        return out

    def _f_vault_view(self):
        if self.vault is None:
            return []
        v = self.vault.view(self.t.now() // HOUR)
        return [Fact("VaultView", v, "", ("Token", "Mint", "Bonds"), ORDER_REST, (v[0],))]

    BAND_KEYS = ("bandDown", "bandUp", "bandMinTrade", "bandIdleDays")

    def band_params_at(self, t0):
        """Gov's band parameters as they count at t0 (00:00 UTC of the day): executed by t0, a risk-raising one (a larger
        bandDown or bandUp, a smaller bandMinTrade or bandIdleDays) only if executed by t0 - 7 days (spec §5.7.3, M-7)."""
        out = {}
        for k in self.BAND_KEYS:
            hist = self.archive.band[k]
            prior = hist[0]
            eff = prior
            for i in range(1, len(hist)):
                before = float_free(hist[i - 1][1])
                now_ = float_free(hist[i][1])
                raises = now_ > before if k in certs.RISK_UP else now_ < before
                if hist[i][0] <= (t0 - certs.WEEK_MS if raises else t0):
                    eff = hist[i]
            out[k] = eff[1]
        return {"bandDown": Decimal(out["bandDown"]), "bandUp": Decimal(out["bandUp"]),
                "bandMinTrade": int(Decimal(out["bandMinTrade"]) * U), "bandIdleDays": int(out["bandIdleDays"])}

    def _f_band_day(self):
        """BandDay for today when the held band is older: certs.band_day over Exchange's held band, its accumulator of
        yesterday at the threshold bandMinTrade and Gov's parameters as they stood at 00:00 UTC (a pure function)."""
        self.b._observe_gov()
        day = self.t.now() // DAY
        ref, floor, ceil, held_day = self.read("Exchange", "getMarket").split("|")[:4]
        if day <= int(held_day) or "bandDown" not in self.archive.band:
            return []
        p = self.band_params_at(day * DAY)
        idx = certs.BAND_THRESHOLDS.index(p["bandMinTrade"])
        sums = self.read("Exchange", "getBandDay", cm.L(day - 1)).split("|")
        o = 1 + 4 * idx
        cs, usdc, last = units(sums[o]), units(sums[o + 1]), int(sums[o + 3])
        blocked = json.loads(self.read("Gov", "getState"))["blocked"]
        params = {"previous": p, "current": p, "executedAt": 0}
        v = certs.band_day((int(held_day), units(ref)), (day, cs, usdc), last, params, blocked)
        return [Fact("BandDay", v, "", ("Exchange",), ORDER_REST, (day,))]

    BOND_FIELDS = ("nodeWallet evmWallet csReturn bindNonce bondCs status statusSeq locked exitNonce exitAt removedAt "
                   "clearedExitNonce excessReleaseAt slashId").split()

    def _f_bond_clear(self):
        """BondClear(node, exitNonce, at) of every former member whose bond waits: re-derived from Bonds' exits (the canonical
        `at`), the vault's signer nonce, Custody's false claims for any key the relayer had and the vault's paid claims."""
        out = []
        now = self.t.now()
        for r in self.relayers:
            t = self.read("Bonds", "getBond", cm.S(r.b58))
            if not t:
                continue
            b = dict(zip(self.BOND_FIELDS, t.split("|")))
            en = int(b["exitNonce"])
            if en < 0 or int(b["clearedExitNonce"]) == en or int(b["slashId"]) >= 0 or int(b["removedAt"]) <= 0:
                continue
            at = -(-(max(int(b["exitAt"]), int(b["removedAt"])) + 30 * DAY) // HOUR) * HOUR
            if at > now or (self.vault is not None and self.vault.signer_nonce < en):
                continue
            if any(self.read("Custody", "getFalseClaimOf", cm.S(k.address.lower())) for k in r.keys):
                continue
            if self.vault is not None and self._forged_claim_of(r):
                continue
            out.append(Fact("BondClear", [b58_32(r.b58), en, at], "", ("Bonds",), ORDER_REST, (r.b58, en)))
        return out

    def _forged_claim_of(self, r) -> bool:
        """A vault claim signed by a key of r that differs from Custody's record (a mismatch is proven in Custody first)."""
        mine = {k.address.lower() for k in r.keys}
        for c in self.vault.paid_claims():
            if not mine & set(c["signers"]):
                continue
            t = self.read("Custody", "getWithdrawal", cm.L(c["id"]))
            if not t:
                return True
            rec = t.split("|")
            if units(rec[6]) != c["amount"] or rec[3] != c["to"]:
                return True
        return False

    # ---- facts the world makes up (a fault the relayers' reading would refuse) ---------------------------------------
    def inject(self, fact: Fact):
        """A certificate for a fact no source shows (a fabricated false claim, a forged status): signed and submitted as any
        other, which is what a dishonest majority does."""
        self.extra.append(fact)

    def fabricated_slashes(self) -> list:
        """The reverse check of spec §3.3 item 38 (the watchdog's `fabricated-slash`): the slashes Bonds made whose false claim
        Custody does not hold. [slashId]."""
        out, i = [], 0
        while True:
            t = self.read("Bonds", "getSlash", cm.L(i))
            if not t:
                break
            p = t.split("|")
            fid, signer = int(p[9]), p[2]
            c = self.read("Custody", "getFalseClaim", cm.L(fid))
            if not c or c.split("|")[1].lower() != signer.lower():
                out.append(i)
            i += 1
        return out

    def _f_payees(self):
        out = []
        for (epoch, node), entries in sorted(self.payees.items()):
            p = ",".join(f"{cm.b58(w)}:{a}" for w, a in sorted(entries, key=lambda e: (-e[1], bytes(e[0]))))      # canonical: amount descending, then key
            out.append(Fact("Payees", [epoch, b58_32(node), certs.payload_hash(p)], p, ("Rewards",), ORDER_REST, (epoch, node)))
        return out

    # ---- submission ----------------------------------------------------------------------------------------------
    def _round(self) -> list:
        sent = []
        todo = []
        for f in self.facts():
            if f.type in self.withhold:
                continue
            for target in f.targets:
                if (f.type, target) in self.withhold_to or (f.type, target, f.key) in self.withhold_to:
                    continue
                todo.append((f.order, f.sort, f.type, target, f))
        todo.sort(key=lambda x: (x[0], x[2], x[1], x[3]))
        if self.reorder:
            todo.reverse()
        for order, _, typ, target, f in todo:
            if typ == "Mint":
                got = self.read("Mint", "getMint", cm.L(f.values[0]))
                if got and got.split("|")[1] != "0":
                    continue
                cert = self.cert(f, target)
                ans = self.t.mint(self.mint_args(f, cert))
                self._applied += 0 if ans.startswith("error") else 1
                sent.append(f"{typ} {f.key} -> {target}: {ans}")
                continue
            done = self.t.cert_done(target, typ, f.key)
            if done not in ("none", "unknown"):
                continue
            ident = (typ, f.key, target)
            if ident in self._stale:
                continue
            if typ in self.delay_s:
                seen = self.first_seen.setdefault(ident, self.t.now())
                if self.t.now() - seen < self.delay_s[typ] * 1000:
                    continue
            if self._failed.get(ident, -1) >= self._applied:
                continue                    # refused, and nothing has been applied since: not the same answer again
            if typ == "SignerSet" and target == "Bonds" and self.relay_binds:
                self._relay_binds(f.values[0])
            cert = self.cert(f, target)
            ans = self.t.relay(target, cert)
            if ans.startswith("error: done"):
                self._stale.add(ident)         # a replay the target will never take (a Decision older than 14 days, a closed epoch)
            if ans.startswith(("error", "limit")):             # `limit: shortfall n` is an answer, not a throw: the range is refused
                self._failed[ident] = self._applied
            else:
                self._applied += 1
                self.sent_certs.append((target, typ, f.key, cert))
            if self.duplicate:
                again = self.t.relay(target, cert)
                sent.append(f"{typ} {f.key} -> {target}: duplicate {again}")
            sent.append(f"{typ} {f.key} -> {target}: {ans}")
            if typ == "SignerSet" and ans == "applied" and self.vault is not None:
                self.vault.update_signers(f.values[0])
            if typ == "SignerSet":
                break                       # the copies' members changed: re-read before the next certificate
        return sent

    def _relay_binds(self, nonce):
        """H1 (spec §7.10): a SignerSet is submitted to Bonds only after the Bind of every member key it names is there: the
        missing ones are read from Registry's getBind and recorded with Bonds' bindUpdate (anyone may)."""
        members, _ = self.archive.sets[nonce]
        for signer, node, _evm in members:
            if self.read("Bonds", "getKey", cm.S(signer)):
                continue
            for rid in range(64):
                t = self.read("Registry", "getRelayer", cm.L(rid))
                if not t:
                    break
                if json.loads(t)["nodeWallet"] != node:
                    continue
                for k in range(json.loads(t).get("keys", 16)):
                    b = self.read("Registry", "getBind", cm.L(rid), cm.I(k))
                    if not b:
                        break
                    b = json.loads(b)
                    if b["evmSigner"].lower() == signer.lower():
                        ans = self.t.call("Bonds", self.t.submitter, "bindUpdate", cm.S(b["nodeWallet"]), cm.S(b["evmSigner"]),
                                          cm.S(b["csReturn"]), cm.L(b["nonce"]), cm.S(b["walletSig"]), cm.S(b["signerSig"]))
                        self.log.append(f"Bind {b['evmSigner']} -> Bonds: {ans}")
                        break

    @staticmethod
    def mint_args(f, cert):
        did, to, amount, price, tx = f.values
        dec = lambda u: f"{Decimal(u) / U:.6f}"
        return (cm.L(did), cm.S(cm.b58(to)), cm.D(dec(amount)), cm.D(dec(price)), cm.S("0x" + tx.hex()), cm.S(cert.sigs))

    def pump(self, max_rounds=60) -> list:
        """Rounds of read, sign and submit until a round submits nothing (or max_rounds); the submissions as text."""
        log = []
        self._failed = {}
        for _ in range(max_rounds):
            sent = self._round()
            log += sent
            if not [x for x in sent if ": error" not in x and ": limit" not in x]:
                break
        self.history.mark_all()
        if self.replay:
            for target, typ, key, cert in self.sent_certs:
                log.append(f"{typ} {key} -> {target}: replay {self.t.relay(target, cert)}")
        self.log += log
        return log


def _vault_address(bridge):
    from relay.bridge import VAULT
    return VAULT
