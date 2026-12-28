#!/usr/bin/env python3
"""Real getter answers and relay calls of the ten contracts, for the Go tests of relayer/internal/contracts.

    python3 relayer/scripts/gen_fixtures.py --node NODE_CHECKOUT --jar contract-executor.jar --jdk JDK11_DIR \
        --executor official|community --out relayer/internal/contracts/testdata

It brings the bridge up on the executor harness of contracts/credits/tests (Bridge10, RelaySim, HarnessTransport),
drives it until every getter of the ten contracts has a non-empty answer, and writes what the executor answered. Nothing
under contracts/ is edited. Every value is a fixed test seed and the block time is the harness clock, so two runs give
identical files.

testdata/<contract>/<getter>.txt   one JSON object per line: {"args":[...],"type":...,"ret":...} or {"args":[...],"error":...}
testdata/common/relay_<Type>.json  one relay (Mint: `mint`) call per certificate type, as sent, with its answer
testdata/common/answers.json       one relay call per distinct answer word, thrown words included
The "error" of a thrown call is the executor's text. It is NOT visible through a node, which answers status 1
`call to contract failed` and nothing else: the entry says "visible_through_node": false.
testdata/common/pause.json         the pause getter after each step of a pause
testdata/common/records.json       every record the sources gave the relayer simulator, as the relay texts of the
                                   certificate that carries it: the channel accumulators are recomputed from them
testdata/common/post.json          Registry's answer to post for every certificate type, other names and bad keys
testdata/common/digest.json        certs.digest_words over the last getSnapshot answers, for fixed vault values
"""
import argparse
import json
import os
import pathlib
import shutil
import sys
import traceback

ROOT = pathlib.Path(__file__).resolve().parents[2]
TESTS = ROOT / "contracts" / "credits" / "tests"
DAY = 86_400_000
EPOCH = 7 * DAY
EVM = "0x" + "22" * 20
VERSION = "1.0.0"
NAMES = ("Registry", "Bonds", "Token", "Mint", "Custody", "Exchange", "Attest", "Tally", "Gov", "Rewards")
NONE_ID = 999_999


class Capture:
    """Every getter answer, once per (contract, getter, arguments, answer), and every relay and mint call."""

    def __init__(self):
        self.getters = {}          # (contract, getter) -> [line], in first-seen order
        self.relays = []           # dicts
        self.pause = []
        self.posts = []
        self.records = set()       # (type, fields text, payload) of every fact the simulator derived
        self.bridge = b""
        self.digests = []
        self.ends = {}             # contract -> its last getChannels, to see that a call changed an end

    def facts(self, sim):
        """Records every fact sim derives from the sources; the derived ones without a channel are left out by the test."""
        import certs
        facts = sim.facts

        def recorded():
            out = facts()
            for f in out:
                if f.type == "Mint":
                    continue                # `mints` has no source end
                values = list(f.values)
                if f.type != "SignerSet":
                    values = sim.signer.values(f.type, values, f.payload)[1:]
                self.records.add((f.type, certs.fields_text(f.type, values), f.payload))
            return out
        sim.facts = recorded

    def participation(self, b, name):
        """The Participation records of a source. It keeps the 4 latest closed epochs, and the scenario's clock jumps past
        more than that between two readings of the simulator, so they are read after every call that moved a channel."""
        import contract as cm
        ends = b[name].contract.get("getChannels")
        if not ends["ok"] or ends["ret"] == self.ends.get(name):
            return
        self.ends[name] = ends["ret"]
        for epoch in range(64):             # the scenario stays well below
            r = b[name].contract.get("getParticipation", cm.L(epoch))
            if r["ok"] and r["ret"]:
                e, source, digest, payload = r["ret"].split("|", 3)
                self.records.add(("Participation", "|".join((e, source, digest)), payload))

    def get(self, b, contract, getter, *args):
        import contract as cm
        r = b[contract].contract.get(getter, *args)
        line = {"args": [cm.h.variant_value(a) for a in args]}
        if r["ok"]:
            t = r["ret"]
            line["type"] = {bool: "bool", int: "int", str: "string"}.get(type(t), type(t).__name__)
            line["ret"] = t
        else:
            line["error"] = r["error"]
        text = json.dumps(line, separators=(",", ":"), ensure_ascii=True)
        lines = self.getters.setdefault((contract, getter), [])
        if text not in lines:
            lines.append(text)
        return r.get("ret")

    def hook(self, b, name):
        """Records the relay and mint calls made on contract name."""
        import contract as cm
        c = b[name]
        call = c.call

        def hooked(who, method, *args, _call=call):
            r = _call(who, method, *args)
            if name in ("Attest", "Mint", "Tally"):
                self.participation(b, name)
            if method in ("relay", "mint"):
                vals = [cm.h.variant_value(a) for a in args]
                entry = {"contract": name, "method": method, "params": vals}
                if r["ok"]:
                    entry["answer"] = r["ret"]
                else:
                    # the executor's own text: a real node answers status 1 `call to contract failed` without it (Decision 36)
                    entry["error"] = r["error"]
                    entry["visible_through_node"] = False
                self.relays.append(entry)
            return r
        c.call = hooked

    def write(self, out: pathlib.Path):
        if out.exists():
            shutil.rmtree(out)
        for (contract, getter), lines in sorted(self.getters.items()):
            d = out / contract.lower()
            d.mkdir(parents=True, exist_ok=True)
            (d / f"{getter}.txt").write_text("\n".join(lines) + "\n")
        common = out / "common"
        common.mkdir(parents=True, exist_ok=True)

        def dump(name, value):
            (common / name).write_text(json.dumps(value, indent=1, ensure_ascii=True) + "\n")

        types = {}
        answers = {}
        for e in self.relays:
            typ = "Mint" if e["method"] == "mint" else e["params"][0]["v_string"]
            # the first applied call of a type stands for it, else the first call
            if typ not in types or (types[typ].get("answer") != "applied" and e.get("answer") == "applied"):
                types[typ] = e
            answers.setdefault(word(e), e)
        for typ, e in sorted(types.items()):
            dump(f"relay_{typ}.json", e)
        dump("answers.json", {k: answers[k] for k in sorted(answers)})
        dump("pause.json", self.pause)
        dump("post.json", self.posts)
        dump("records.json", {"bridge": "0x" + self.bridge.hex(),
                              "records": [{"type": t, "fields": f, "payload": p} for t, f, p in sorted(self.records)]})
        dump("digest.json", {"digests": self.digests})


def word(e):
    """The kind of a relay's outcome: the answer's first word, or `thrown <prefix>`."""
    if "answer" in e:
        a = e["answer"]
        return "limit: shortfall" if a.startswith("limit: shortfall") else a.split(" ")[0]
    m = e["error"].split("IllegalStateException: ", 1)[-1]
    return "thrown " + m.split(":", 1)[0]


# ---------------------------------------------------------------------------------------------------------------------
class Stages:
    """The scenario, a step at a time; a step that fails is reported at the end (all the failures of one run are seen)."""

    def __init__(self):
        self.failed = []

    def run(self, name, fn):
        print(f"== {name}", flush=True)
        try:
            fn()
        except Exception:
            traceback.print_exc()
            self.failed.append(name)


def scenario(deploy_factory, clock, cap: Capture, stages: Stages):
    import certs
    import contract as cm
    import cenv
    import tenv
    import aenv
    from relay.bridge import Bridge10, Relayer, T0
    from relay.sim import RelaySim
    from relay.vault_model import VaultModel
    from relay.world import World

    alice, bob, seller = cm.key("m-alice"), cm.key("m-bob"), cm.key("m-seller")
    prover, carol = cm.key("m-prover"), cm.key("m-carol")
    voters = [cm.key(f"m-voter-{i}") for i in range(3)]
    applicant = Relayer("applicant")

    # Custody with buckets of 2 records, so that a bucket root exists after a few withdrawals
    def deploy(name, consts=None, patch=None):
        if name == "CsUsdcCustody":
            consts = {**(consts or {}), "WITHDRAWAL_BUCKET": 2}
        return deploy_factory(name, consts, patch)

    b = Bridge10(deploy, clock, n=5)
    b.deploy_first_wave()
    for name in ("Registry", "Bonds"):
        cap.hook(b, name)
    # Bridge10.bootstrap, with getBootstrap read before the activation empties it
    b.founders = list(b.relayers)
    for x in b.founders:
        b.reg_env.apply(x)
        b.bond(x)
    b.reg_env.conditions(b.founders)
    cap.get(b, "Registry", "getBootstrap", cm.L(clock.now // DAY))
    b["Registry"].ok(b.founders[0].node, "activateBootstrap")
    b.deploy_second_wave(b.set0_hash())
    for name in NAMES[2:]:
        cap.hook(b, name)

    def get(contract, getter, *args):
        return cap.get(b, contract, getter, *args)

    def key58(k):
        return cm.S(cm.b58(k))

    def common(names=NAMES):
        for n in names:
            for nonce in (-1, 0, 99):
                get(n, "getSignerSet", cm.L(nonce))
            get(n, "getGenesis")
            get(n, "getSnapshot")
            get(n, "getChannels")
            get(n, "getTime")

    nodes = [r.node for r in b.relayers]
    everyone = b.relayers + [applicant]

    def token_state():
        for n in ("getName", "getSymbol", "getDecimal", "totalSupply", "getState", "getDebits", "getShortfalls",
                  "getBounds", "getAccounts", "getParams", "getPause", "getOrdersApplied", "getVaultView",
                  "getNextWithdrawalId", "getOpenCredits", "getEpoch"):
            get("Token", n)
        for w in (alice, bob, seller):
            get("Token", "balanceOf", key58(w))
        get("Token", "allowance", key58(alice), key58(bob))
        for i in (0, 1, 2, NONE_ID):
            get("Token", "getBurn", cm.L(i))
            get("Token", "getCredit", cm.L(i))
        get("Token", "getBurnsFrom", cm.L(0), cm.I(2))
        get("Token", "getCreditsFrom", cm.L(0), cm.I(2))
        get("Token", "getBurnsFrom", cm.L(NONE_ID), cm.I(2))
        for r in b.relayers[:2]:
            get("Token", "getFlag", cm.S(r.b58), cm.I(16))

    def mint_state():
        for n in ("getState", "getParams", "getMintedBelow", "getMismatch", "getVaultView"):
            get("Mint", n)
        for i in (0, 1, 2, NONE_ID):
            get("Mint", "getMint", cm.L(i))
            get("Mint", "getOrder", cm.L(i))
        get("Mint", "getOrdersFrom", cm.L(0), cm.I(2))
        get("Mint", "getOrdersFrom", cm.L(NONE_ID), cm.I(2))
        for r in b.relayers[:2]:
            get("Mint", "getFlag", cm.S(r.b58), cm.I(8))
        for e in (0, 1):
            get("Mint", "getParticipation", cm.L(e))

    def custody_state():
        for n in ("getState", "getParams", "getNextWithdrawalId", "getHistoryInfo"):
            get("Custody", n)
        for i in (0, 1, 2, 3, NONE_ID):
            get("Custody", "getWithdrawal", cm.L(i))
            get("Custody", "getFalseClaim", cm.L(i))
        get("Custody", "getWithdrawalsFrom", cm.L(0), cm.I(4))
        get("Custody", "getWithdrawalsFrom", cm.L(NONE_ID), cm.I(4))
        for i in (0, 1, NONE_ID):
            get("Custody", "getWithdrawalRoot", cm.L(i))
            get("Custody", "getWithdrawalFoldRoot", cm.L(i))
        for r in b.relayers[:2]:
            get("Custody", "getFalseClaimOf", cm.S(r.signer(0)))
        get("Custody", "getSignerHistory", cm.I(0), cm.I(3))
        get("Custody", "getSignerHistory", cm.I(NONE_ID), cm.I(3))
        get("Custody", "claimHash", cm.L(0), cm.I(0), cm.S(EVM), cm.D("49.950000"), cm.S(""), cm.S(""))

    def bonds_state():
        for n in ("getState", "getBounds", "getAccounts", "getParams", "getReserve", "getVaultView"):
            get("Bonds", n)
        for r in everyone:
            get("Bonds", "getBond", cm.S(r.b58))
            get("Bonds", "getBondDeposit", cm.S(r.b58))
            get("Bonds", "getKey", cm.S(r.signer(0)))
            get("Bonds", "getRelease", cm.S(r.b58))
        get("Bonds", "getBondDeposit", key58(carol))
        get("Bonds", "getBond", key58(carol))
        get("Bonds", "getKey", cm.S(EVM))
        get("Bonds", "getRelease", cm.S("final"))
        for i in (0, 1, NONE_ID):
            get("Bonds", "getSlash", cm.L(i))

    def exchange_state():
        for n in ("getState", "getBounds", "getAccounts", "getParams", "getMarket", "getBand", "getNextDebitId",
                  "getCreditWindow", "getEpoch"):
            get("Exchange", n)
        get("Exchange", "getAsks", cm.I(3))
        for start, count in ((0, 3), (1, 100), (NONE_ID, 3)):
            get("Exchange", "getAsksFrom", cm.I(start), cm.I(count))
        for i in (0, 1, 2, NONE_ID):
            get("Exchange", "getAsk", cm.L(i))
            get("Exchange", "getDebit", cm.L(i))
            get("Exchange", "getCreditApplied", cm.L(i))
        get("Exchange", "getDebitsFrom", cm.L(0), cm.I(2))
        get("Exchange", "getDebitsFrom", cm.L(NONE_ID), cm.I(2))
        for w in (alice, bob):
            get("Exchange", "getCsClaimable", key58(w))
        get("Exchange", "getClaims", cm.I(0), cm.I(3))
        get("Exchange", "getClaims", cm.I(NONE_ID), cm.I(3))
        today = clock.now // DAY
        for d in (today, today - 1, today - 10):
            get("Exchange", "getBandDay", cm.L(d))
        for e in (0, 1, NONE_ID):
            get("Exchange", "getPot", cm.L(e))

    def registry_state():
        for n in ("getState", "getRelayers", "getVersions"):
            get("Registry", n)
        for i in (0, 5, NONE_ID):
            get("Registry", "getRelayer", cm.L(i))
            get("Registry", "getBind", cm.L(i), cm.I(0))
        for r in (b.relayers[0], applicant):
            get("Registry", "getRelayerStatus", cm.S(r.b58))
            get("Registry", "getApplyNonce", cm.S(r.b58))
        get("Registry", "getRelayerStatus", key58(carol))
        today = clock.now // DAY
        for d in (today, today - 1):
            get("Registry", "getBootstrap", cm.L(d))

    def attest_state():
        for n in ("getState", "getParams", "getVersions", "getReportDays"):
            get("Attest", n)
        for i in (0, 5, NONE_ID):
            get("Attest", "getConditions", cm.L(i))
        today = clock.now // DAY
        for d in (today, today - 1):
            for kind in ("conditions", "participation"):
                get("Attest", "getAttestation", cm.S(kind), cm.L(d), cm.I(0))
            get("Attest", "getConditionsDay", cm.L(d))
        for w in (b.relayers[0].node, carol):
            get("Attest", "getTrust", key58(w))
        get("Attest", "getFlag", cm.S(b.relayers[0].b58), cm.I(2))
        for e in (0, 1):
            get("Attest", "getParticipation", cm.L(e))

    def tally_state():
        for n in ("getState", "getDigests", "getParams"):
            get("Tally", n)
        for k in (voters[0], carol):
            get("Tally", "getVoter", key58(k))
        get("Tally", "getVoters", cm.I(0), cm.I(3))
        for i in (0, 5, NONE_ID):
            get("Tally", "getApplication", cm.L(i))
            get("Tally", "getVoteOutcome", cm.L(i))
        get("Tally", "getFlag", cm.S(b.relayers[0].b58), cm.I(4))
        for e in (0, 1):
            get("Tally", "getParticipation", cm.L(e))

    def rewards_state():
        for n in ("getState", "getParams"):
            get("Rewards", n)
        for e in (0, 1):
            get("Rewards", "getAccounting", cm.L(e))
            get("Rewards", "getPayout", cm.L(e), cm.I(0))
        get("Rewards", "getFlag", cm.S(b.relayers[4].b58), cm.I(1))

    def gov_state():
        for n in ("getState", "getApproved", "getBandParams"):
            get("Gov", n)
        state = json.loads(b["Gov"].get("getState"))
        for i in list(range(state["nextId"])) + [NONE_ID]:
            get("Gov", "getProposal", cm.L(i))
            get("Gov", "getDecision", cm.L(i))
        for i in (0, 1, NONE_ID):
            get("Gov", "getSlash", cm.L(i))

    def everything():
        common()
        token_state()
        mint_state()
        custody_state()
        bonds_state()
        exchange_state()
        registry_state()
        attest_state()
        tally_state()
        rewards_state()
        gov_state()

    # ---- the empty answers, before the genesis ----------------------------------------------------------------
    stages.run("before the genesis", everything)
    b.genesis()
    vault = VaultModel(clock)
    sim = RelaySim(b, b.relayers, vault)
    sim.duplicate = True            # every certificate twice: the second answers done, stale, applied or late
    cap.bridge = bytes(b.reg_key)
    cap.facts(sim)
    w = World.__new__(World)
    w.b, w.vault, w.sim, w.clock = b, vault, sim, clock

    def done_keys():
        """getCertDone of every certificate relayed so far (the answers are deduplicated)."""
        for e in cap.relays:
            if e["method"] != "relay" or "answer" not in e:
                continue
            typ = e["params"][0]["v_string"]
            try:
                key = certs.key(typ, certs.parse_fields(typ, e["params"][1]["v_string"]))
            except Exception:
                continue
            get(e["contract"], "getCertDone", cm.S(typ), cm.S(key))
        for n in NAMES:
            if n != "Registry":
                get(n, "getCertDone", cm.S("Genesis"), cm.S("0"))
        get("Token", "getCertDone", cm.S("Burn"), cm.S(str(NONE_ID)))
        get("Exchange", "getCertDone", cm.S("BandDay"), cm.S("1"))

    stages.run("the founders' statuses reach the copies", w.sim.pump)

    def members():
        """The node wallets of Gov's copy now (a slashed or gone member is not in it)."""
        held = b["Gov"].get("getSignerSet", cm.L(-1)).split("|")[2].split(",")
        wallets = {m.split(":")[1] for m in held}
        return [r.node for r in everyone if r.b58 in wallets]

    def decide(kind, key="", value="", wait=True):
        """World.govern by the members of now: all of them vote yes."""
        gov, voting = b["Gov"], members()
        pid = gov.ok(voting[0], "propose", cm.S(kind), cm.S(key), cm.S(value))
        for node in voting:
            gov.ok(node, "vote", cm.L(pid), cm.B(True))
        if wait:
            w.advance(hours=w.VOTING // 3_600_000)
        assert gov.ok(b.submitter, "execute", cm.L(pid)) == "executed"
        return pid

    def trading():
        w.ask(seller, 1000, "0.05")
        w.ask(seller, 500, "0.055")
        vault.deposit(alice, 400, max_cs_price="0.06")
        vault.deposit(bob, 100)
        w.sim.pump()
        for i in range(4):
            b["Token"].ok(alice, "burnForEvm", cm.D("20"), cm.S(EVM))
        b["Token"].ok(alice, "toExchange", cm.D("10"), cm.D("0.06"))
        w.sim.pump()
        vault.claim(0)
        w.sim.pump()
        b["Exchange"].ok(seller, "cancelAsk", cm.L(1))
        w.ask(seller, 500, "0.055")
        everything()
        done_keys()

    stages.run("trading and withdrawals", trading)

    def admission():
        for k in voters:
            b["Tally"].ok(k, "registerVoter")
        clock.advance(seconds=1)
        day = clock.now // DAY
        payload = "0|1|" + ",".join(f"{cm.b58(k)}:1" for k in sorted(voters))
        for r in b.relayers[:3]:
            b["Tally"].ok(r.node, "submitVoters", cm.L(day), cm.I(0), cm.S(payload), cm.S(VERSION))
        clock.advance(seconds=1)
        w.sim.watch(applicant)
        rid = b.reg_env.apply(applicant)
        b.bond(applicant)
        b["Bonds"].ok(applicant.node, "lockBond")
        w.sim.pump()
        day = clock.now // DAY
        b["Attest"].ok(b.relayers[0].node, "attest", cm.L(day), cm.S("conditions"), cm.S(f"{rid}:1111"), cm.S(VERSION))
        attest_state()          # one submission of T: pending
        for r in b.relayers[1:3]:
            b["Attest"].ok(r.node, "attest", cm.L(day), cm.S("conditions"), cm.S(f"{rid}:1111"), cm.S(VERSION))
        for k in voters[:2]:
            b["Tally"].ok(k, "voteApplication", cm.L(rid), cm.B(True))
        for r in b.relayers[:2]:
            b["Tally"].ok(r.node, "voteApplication", cm.L(rid), cm.B(True))
        tally_state()
        clock.advance(days=1)
        day = clock.now // DAY - 1
        b["Attest"].ok(b.relayers[0].node, "attest", cm.L(day), cm.S("participation"), cm.S(aenv.report(day, [1, 2])),
                       cm.S(VERSION))
        w.sim.pump()
        b["Registry"].ok(cm.key("m-anyone"), "activate", cm.L(rid))
        w.sim.pump()
        everything()
        done_keys()

    stages.run("admission", admission)

    def late_status():
        """An older record of a superseding channel relayed after a newer one: received, late or stale."""
        w.sim.withhold = {"RelayerStatus"}
        r = Relayer("late-applicant")
        w.sim.watch(r)
        b.reg_env.apply(r)
        clock.advance(days=8)
        b["Registry"].ok(r.node, "cancelApplication")
        facts = [f for f in w.sim.facts() if f.type == "RelayerStatus" and f.values[2] == r.node]
        for f in sorted(facts, key=lambda f: -f.values[0]):
            for target in ("Attest", "Tally", "Rewards", "Bonds"):
                w.sim.t.relay(target, w.sim.cert(f, target))
        w.sim.withhold = set()
        w.sim.pump()
        done_keys()

    stages.run("an older status after a newer one", late_status)

    def pausing():
        b["Token"].ok(nodes[0], "pause", cm.S("fixture"))
        cap.pause.append(get("Token", "getPause"))
        vault.deposit(bob, 20)
        w.sim.pump()                 # the order is refused while paused
        b["Token"].ok(nodes[1], "pause", cm.S("fixture two"))
        cap.pause.append(get("Token", "getPause"))
        need = max(2, -(-2 * len(b.relayers) // 3))
        for i in range(need):
            b["Token"].ok(nodes[i], "approveUnpause", cm.L(1), cm.B(False))
            get("Token", "getPause")
        cap.pause.append(get("Token", "getPause"))
        token_state()
        w.sim.pump()
        everything()
        done_keys()

    stages.run("pause", pausing)

    def digests():
        period = clock.now // 3_600_000 - 1
        for r in b.relayers[:4]:
            b["Tally"].ok(r.node, "submitDigest", cm.L(period), cm.S("0x" + "cd" * 32), cm.S(VERSION))
        b["Tally"].ok(b.relayers[4].node, "submitDigest", cm.L(period), cm.S("0x" + "ef" * 32), cm.S(VERSION))
        tally_state()
        w.sim.pump()

    stages.run("digests", digests)

    def governance():
        w.sim.duplicate = True
        w.sim.withhold = {"Decision"}
        old = w.govern("param", "bridgeFee", "0.1")
        new = w.govern("param", "bridgeFee", "0.2")
        w.sim.withhold = set()
        facts = {f.values[0]: f for f in w.sim.facts() if f.type == "Decision"}
        for pid in (new, old):                   # the older after the newer: done: decision seq not newer
            for target in facts[pid].targets:
                w.sim.t.relay(target, w.sim.cert(facts[pid], target))
        get("Token", "getCertDone", cm.S("Decision"), cm.S(str(old)))
        get("Token", "getCertDone", cm.S("Decision"), cm.S(str(new)))
        w.govern("cap", "", "90.000000|9.000000")
        w.govern("price", "", "0.06")
        w.govern("minDeposit", "", "6")
        w.govern("gasParams", "", "1|2|3|4|5")
        w.govern("param", "bandUp", "0.25")
        w.govern("admitVersion", "2.0.0")
        b["Gov"].ok(nodes[0], "propose", cm.S("param"), cm.S("swapFee"), cm.S("0.002"))      # one still open
        w.sim.pump()
        everything()
        done_keys()

    stages.run("governance", governance)

    def epochs():
        # to the end of the current epoch, then a whole epoch of daily reports
        e = (clock.now - T0) // EPOCH + 1
        w.advance(hours=(T0 + e * EPOCH + 3_600_000 - clock.now) // 3_600_000 + 1)
        ref, floor, ceil = b["Exchange"].get("getMarket").split("|")[:3]
        w.ask(seller, 1000, ceil)
        for i in range(3):
            vault.deposit(cm.key(f"m-user-{i}"), 100, max_cs_price=ceil)
        w.sim.pump()
        rid = w.rid_of(applicant)
        while clock.now < T0 + (e + 1) * EPOCH:
            w.advance(days=1)
            day = clock.now // DAY - 1
            for r in b.relayers:
                b["Attest"].ok(r.node, "attest", cm.L(day + 1), cm.S("conditions"), cm.S(f"{rid}:1111"), cm.S(VERSION))
                b["Attest"].ok(r.node, "attest", cm.L(day), cm.S("participation"), cm.S(aenv.report(day, [1, 2, 3])),
                               cm.S(VERSION))
        day = clock.now // DAY - 1
        b["Attest"].ok(nodes[0], "attest", cm.L(day), cm.S("participation"), cm.S(aenv.report(day, [1, 2, 3])),
                       cm.S(VERSION))
        b["Tally"].ok(cm.key("m-voter-tick"), "registerVoter")
        w.sim.pump()
        for i, r in enumerate(b.relayers):
            w.sim.payees[(e, r.b58)] = [(cm.key(f"m-payee-{i}-{k}"), 10 * (k + 1)) for k in range(2)]
        w.advance(days=2)
        b["Rewards"].ok(cm.key("m-anyone"), "closeAccounting", cm.L(e))
        for n in ("getAccounting",):
            get("Rewards", n, cm.L(e))
        get("Rewards", "getPayout", cm.L(e), cm.I(0))
        w.sim.pump()
        get("Exchange", "getPot", cm.L(e))
        for n in ("Attest", "Mint", "Tally"):
            get(n, "getParticipation", cm.L(e))
        everything()
        done_keys()

    stages.run("an epoch", epochs)

    def slashing():
        vault.deposit(alice, 200)
        w.sim.pump()
        wid = int(b["Token"].ok(alice, "burnForEvm", cm.D("50"), cm.S(EVM)))
        w.sim.pump()
        clock.advance(seconds=200)
        r = b.relayers[1]
        sig = cenv.claim_sig(r.keys[0], wid, 0, EVM, 50 * 10 ** 6)
        b["Custody"].ok(prover, "proveFalseSignature", *cenv.prove_args(wid, 0, EVM, 50 * 10 ** 6, sig))
        w.sim.pump()
        get("Gov", "getSlash", cm.L(0))
        w.advance(days=3)
        b["Bonds"].ok(r.node, "appeal", cm.L(0), cm.S("0x" + "ab" * 32))
        bonds_state()
        decide("reserve", "0", "uphold")
        w.sim.pump()
        everything()
        done_keys()

    stages.run("slashing", slashing)

    def leaving():
        r = b.relayers[4]
        w.leave(r)
        w.sim.pump()
        clock.advance(hours=1)
        w.sim.pump()
        bonds_state()
        w.advance(days=31)
        w.sim.pump()
        bonds_state()
        everything()
        done_keys()

    stages.run("leaving", leaving)

    def extras():
        # a bond paid and not bound: an unbound deposit
        b["Bonds"].ok(carol, "payable", cm.D("100000"), cm.h.v_bytes(b"bond"))
        bonds_state()
        # a mint conflict: T members report other data for a minted id
        did = vault.deposit(bob, 30)
        w.sim.pump()
        f = next(x for x in w.sim._f_mints() if x.values[0] == did)
        other = type(f)("Mint", [f.values[0], f.values[1], f.values[2] + 1, f.values[3], f.values[4]], "", ("Mint",))
        c = w.sim.cert(other, "Mint")
        args = list(w.sim.mint_args(other, c))
        b["Mint"].ok(b.submitter, "reportMintSigs", *args)
        get("Mint", "getMismatch")
        mint_state()

    stages.run("bond deposit and mint conflict", extras)

    def shortfall():
        t = tenv.setup(deploy_factory, clock, n=3, patch=tenv.SHORT_BUG)
        bb, cc = cm.key("t-bob"), cm.key("t-carol")
        holder = {"Token": t.c}
        cap.hook(holder, "Token")
        assert t.order(t.next_id, bb, 1_000_000, 0, 1_000_000, 0) == "applied"
        t.next_id += 1
        assert t.debits([(0, 0, 1, cc, 400_000), (1, 0, 0, bb, 600_000)]) == "limit: shortfall 1"
        cap.get(holder, "Token", "getShortfalls")

    stages.run("shortfall (patched Token)", shortfall)

    def unfounded_pause():
        # late: the flag makes the pausers Inactive. A pause declared unfounded raises the flag (reason 16)
        b["Token"].ok(nodes[2], "pause", cm.S("unfounded"))
        nonce = int(b["Token"].get("getPause").split("|")[1])
        for node in members():
            if b["Token"].get("getPause").split("|")[0] == "0":
                break
            b["Token"].ok(node, "approveUnpause", cm.L(nonce), cm.B(True))
        w.sim.pump()
        token_state()
        done_keys()

    stages.run("an unfounded pause", unfounded_pause)

    def blocked():
        w.sim.withhold = set()
        decide("block", wait=False)
        w.sim.pump()
        clock.advance(days=1)
        everything()
        done_keys()

    stages.run("block", blocked)

    def references():
        """The records of the last state, the last getChannels and getSnapshot, and the reference digests."""
        w.sim.facts()
        common()
        snapshots = {n: get(n, "getSnapshot") for n in NAMES}
        # The zero words of a contract without a snapshot are as many as its snapshot has (spec 7.6). The reference's
        # table should say the same; a difference is printed and the snapshot's count is used.
        for n in NAMES:
            words = len(certs.snapshot_lines(snapshots[n])[-1][1])
            if certs.DIGEST_ZERO_WORDS[n] != words:
                print(f"certs.DIGEST_ZERO_WORDS[{n!r}] = {certs.DIGEST_ZERO_WORDS[n]}, the snapshot has {words} words")
                certs.DIGEST_ZERO_WORDS[n] = words
        newest = max(p for raw in snapshots.values() for p, _ in certs.snapshot_lines(raw))
        for period, vault_values in ((newest, [123_000_000, 7, 20_000_000_000, 4_000_000_000, 3, True, False]),
                                     (newest - 1, [5, 4, 3, 2, 1, False, True]),
                                     (0, [0, 0, 0, 0, 0, False, True])):
            names = ("userUsdc", "nextDepositId", "cap", "dailyCap", "signerNonce", "withdrawOnly", "invariantOk")
            cap.digests.append({"period": period, "vault": dict(zip(names, vault_values)),
                                "words": "0x" + certs.digest_words(snapshots, vault_values, period).hex()})

    stages.run("references", references)

    def posting():
        """post answers for the simulator's drift check: every certificate type, names that are none, bad keys."""
        sig = "0x" + "11" * 65
        names = (*certs.NAMES, "Nonsense", "x", "A" * 32, "", "A" * 33, "Mint1", "Mint ", " Mint", "Mint(", "M\u00efnt")
        calls = [(t, "7") for t in names] + [("Mint", k) for k in ("", "k" * 128, "k" * 129, "a b")]
        for typ, key in calls:
            r = b["Registry"].call(nodes[0], "post", cm.S(typ), cm.S(key), cm.S(sig))
            answer = {"ok": True} if r["ok"] else {"ok": False, "error": r["error"]}
            cap.posts.append({"type": typ, "key": key, **answer})

    stages.run("posting", posting)


def check(cap: Capture):
    """Every getter has an answer that is not empty."""
    empty = []
    for (contract, getter), lines in sorted(cap.getters.items()):
        ok = False
        for line in lines:
            x = json.loads(line)
            ok = ok or x.get("ret") not in (None, "", "-1", -1, "[]")
        if not ok:
            empty.append(f"{contract}.{getter}")
    return empty


def main():
    p = argparse.ArgumentParser()
    p.add_argument("--node", required=True)
    p.add_argument("--jar", required=True)
    p.add_argument("--jdk", required=True)
    p.add_argument("--executor", default="official", choices=["official", "community"])
    p.add_argument("--work", default="fixtures-run")
    p.add_argument("--out", default=str(ROOT / "relayer" / "internal" / "contracts" / "testdata"))
    a = p.parse_args()

    node = os.path.abspath(a.node)
    os.environ.setdefault("CREDITS_NODE", node)
    for d in (os.path.join(node, "ci", "contracts"), str(TESTS), str(TESTS / "harness")):
        sys.path.insert(0, d)
    for sub in ("token", "registry", "bonds", "gov", "attest", "custody"):
        sys.path.insert(0, str(TESTS / "harness" / sub))
    import executor_harness as h
    make_server = h.make_server
    h.make_server = lambda *args, **kw: make_server(*args, **{**kw, "client_timeout": None})
    import contract as cm

    ex = h.Executor(a.jar, a.jdk, os.path.join(os.path.abspath(a.work), "executor"))
    ex.start()
    clock = cm.Clock()
    clock.set(cm.DEFAULT_TIME_MS)
    recorder = h.Recorder()

    def deploy(name, consts=None, patch=None):
        return cm.deploy_contract(ex, recorder, name, consts, a.executor, patch=patch)

    cap, stages = Capture(), Stages()
    try:
        scenario(deploy, clock, cap, stages)
    finally:
        ex.stop()
    cap.write(pathlib.Path(a.out))
    empty = check(cap)
    print("getters with only empty answers: " + (", ".join(empty) or "none"))
    print("answers: " + ", ".join(sorted({word(e) for e in cap.relays})))
    print("types relayed: " + ", ".join(sorted({"Mint" if e["method"] == "mint" else e["params"][0]["v_string"]
                                                for e in cap.relays})))
    if stages.failed:
        sys.exit("failed steps: " + ", ".join(stages.failed))


if __name__ == "__main__":
    main()
