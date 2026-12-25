"""One step beyond the bounds of eight contracts (Mint, Custody, Bonds, Registry, Gov, Rewards, Attest, Tally): the state at the bounds
is the one of tests/bounds/<contract>.py at full scale; every probe then asks for one more than the limit allows.

What must hold: a refusal is the contract's own (`<prefix>: <detail>`), leaves the state byte for byte as it was, and the contract still
does its ordinary work afterwards (never stuck). Every answer goes in the results, also when the limit makes room instead of refusing."""
import argparse
import importlib
import re

import certs
import contract as cm
import perf_bounds
import pytest

REFUSAL = re.compile(r"^[a-z][a-z -]*: ")
CONTRACTS = ["Mint", "Custody", "Bonds", "Registry", "Gov", "Rewards", "Attest", "Tally"]
SIG = 65                                                                       # bytes of one signature


class Probe:
    def __init__(self, env, contract, report):
        self.env, self.contract, self.report, self.answers = env, contract, report, {}

    @property
    def state(self):
        return self.env._run.pair.states()[0]

    def at(self, label):
        states, now = self.env._run.snap[label]
        self.env._run.pair.set_state(states)
        self.env.clock.set(now)

    def ask(self, label, who, method, *args, want=None, quiet=False):
        """want: the start of the answer that this probe is about ('limit: keys', 'ok'), None: only reported."""
        before = self.state
        r = self.env.call(who, method, *args)
        text = f"ok {r['ret']}" if r["ok"] else cm.error_message(r["error"])
        if not r["ok"]:
            assert REFUSAL.match(text), f"{self.contract}, {label}: not a refusal of the contract: {r['error'][:300]}"
            assert self.state == before, f"{self.contract}, {label}: a refused call changed the state"
        if not quiet:
            self.answers[label] = text[:120]
            self.report("beyond", contract=self.contract, probe=label, answer=text[:120], state=len(self.state))
        assert want is None or text.startswith(want), f"{self.contract}, {label}: {text[:200]}, expected {want}"
        return text

    def relay(self, label, cert, **kw):
        return self.ask(label, cm.key("beyond-relayer"), "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs), **kw)

    def subjects(self, sg, signers, kind=9, first=50_000):
        """New (kind, key) decision subjects until one is refused; then a known subject must still pass."""
        def d(i, seq):
            return sg.cert("Decision", [first + i * 10 + seq, kind, seq, certs.payload_hash(f"z{i}"), certs.payload_hash(""),
                                        self.env.clock.now], f"z{i}|", signers=signers)
        n, text = 0, ""
        while n <= 300:
            text = self.relay("a new decision subject", d(n, 1), quiet=True)
            if not text.startswith("ok"):
                break
            n += 1
        self.report("beyond", contract=self.contract, probe="decision subjects added before the refusal", answer=text, added=n)
        if n:
            self.relay("a known decision subject on a full table", d(0, 2), want="ok")
        return n, text

    def too_many_signatures(self, cert):
        """A 65th signature on a certificate that has 64."""
        cert = type(cert)(**{**cert.__dict__, "sigs": cert.sigs + cert.sigs[-len(cert.sigs) // 64:]})
        self.relay("65 signatures", cert, want="limit: more than 64")


def mint(p, b, env):
    c, menv = b._s["c"], b.menv
    T = b.t_signers(b.N)
    nxt, total = c.next, b._s["total"]
    who = b.RELAYER

    def m(did):
        return menv.mint_args(b.mint_cert(c.sg, did, T))
    p.ask("mint, id at the vault's next deposit id + 256", who, "mint", *m(nxt + 256), want="limit: window")
    p.ask("mint, the last id of the window", who, "mint", *m(nxt + 255), want="ok")
    p.ask("report on a mint older than the 256 kept", who, "reportMintSigs", *menv.mint_args(b.other_cert(c.sg, total - 300, 5, [20])))
    p.ask("the 129th orphan wallet", who, "reportMintSigs", *menv.mint_args(b.other_cert(c.sg, total - 20, 5, [30])))
    p.ask("a third hash on one mint", who, "reportMintSigs", *menv.mint_args(b.other_cert(c.sg, total - 20, 6, [31])))
    p.ask("a fourth hash on one mint", who, "reportMintSigs", *menv.mint_args(b.other_cert(c.sg, total - 20, 7, [32])))
    p.at("max")
    p.too_many_signatures(c.sg.signer_set(c.nonce + 1, c.members))
    p.subjects(c.sg, list(range(b.N // 2 + 1)))
    p.ask("the ordinary work after it", who, "mint", *m(nxt))


def custody(p, b, env):
    sg, last, n, cenv = b._s["sg"], b._s["last"], b._s["nclaims"], b.cenv
    burns = b.BURNS
    maj = list(range(33))

    def burn(w):
        return sg.cert("Burn", b.cenv.burn_values(w, b.ALICE, 1_000_000 + w), signers=maj)
    p.relay("a withdrawal id one too far", burn(burns + 1))
    unused = b._s["keysets"][-2]

    def claim(label, k, wid, units, **kw):
        sig = cenv.claim_sig(k, wid, 0, cenv.EVM, units)
        return p.ask(label, b.PROVER, "proveFalseSignature", *cenv.prove_args(wid, 0, cenv.EVM, units, sig, ""), **kw)
    claim("the 257th false claim (the ring drops the oldest)", unused[0], last, 9_600_000, want=f"ok {n}")
    claim("the same key again", unused[0], last, 9_600_001)
    fresh = certs.make_keys(64, "beyond-set")
    p.relay("a set of 64 keys beyond the 2,048 of the history", sg.signer_set(b._s["nonce"] + 1, cenv.members(fresh), signers=maj),
            want="ok")
    claim("a false claim by a key that the full history did not take", fresh[0], last, 9_700_000)
    p.at("max")
    p.too_many_signatures(sg.signer_set(b._s["nonce"] + 1, cenv.members(sg.keys)))
    p.subjects(sg, maj)
    p.relay("the ordinary work after it", burn(burns), want="ok")


def bonds(p, b, env):
    x = b.B(env)
    x.signer = b._s["signer"]
    maj = b.majority(b.N)
    everyone = list(range(b.N))
    p.at("lazy16")
    env.clock.advance(days=-1)                             # the 16 decisions are not due yet: the 17th
    # a release waits 7 days whatever its key: the founder below has none yet
    p.relay("the 17th pending decision", x.decision(9_001, b.benv.K_BOND_RELEASE, b._s["founders"][0].b58, "", signers=everyone))
    p.at("max")
    payees = [cm.key(f"beyond-{i}") for i in range(17)]
    p.relay("a list of 17 payees", x.decision(9_002, b.benv.K_RESERVE, "pool", b.reimburse(payees), seq=9, signers=everyone))
    p.relay("a fifth payout list", x.decision(9_003, b.benv.K_RESERVE, "pool", b.reimburse(payees[:16]), seq=9, signers=everyone))
    p.ask("bindUpdate, a 17th key", b._s["founders"][0].node, "bindUpdate", *x.update_args(b._s["founders"][0], 18, 18), want="limit: keys")
    p.relay("a status for the 2,049th wallet", x.signer.cert(
        "RelayerStatus", [9_000, 0, cm.key("beyond-wallet"), b.benv.RS_APPLIED, cm.key("beyond-ret"), 0, 0], signers=maj))
    p.relay("the ordinary work after it", x.signer.cert(
        "RelayerStatus", [9_001, 0, b._s["founders"][0].node, b.benv.RS_ACTIVE, b._s["founders"][0].ret, 0, 0], signers=maj), want="ok")
    p.at("max")
    p.too_many_signatures(x.signer.signer_set(3, b._s["ms2"]))
    p.subjects(x.signer, maj)


def registry(p, b, env):
    x = b._s["b"]
    a, nk = b._s["a"], b._s["nk"]

    def rotate(label, r, i, **kw):
        ws, ss = x.r.bind_sigs(r, i, x.nonce[r.label])
        return p.ask(label, r.node, "rotateSigner", cm.S(r.signer(i)), cm.S(ws), cm.S(ss), **kw)
    other = b.renv.Relayer(x.live[0].label, nkeys=nk + 1) if x.live[0].label else None
    new = x.new("beyond", 1)
    p.ask("the 65th record (64 members, none to displace)", new.node, "applyRelayer", *b._apply_args_at(env, new), want="limit: records")
    if other is not None:
        rotate("the 17th key of a record", other, nk, want="limit: keys of one record")
    rotate("the 2,048th key of the history", a, nk - 1, want="ok")
    x.nonce[a.label] += 1
    # the history is full: a member leaves, a newcomer passes the vote and its activation asks for the 2,049th key
    out = x.live[3]
    sg = x.sign_with(x.maj())
    x.leave(out)
    env.clock.advance(days=31)
    vs = env.clock.now
    rid = x.apply(new)
    assert x.outcome(rid, vs, True) == "applied"
    sg = x.sign_with(x.thr())
    x.r.relay(sg.cert("ConditionsDay", [x.r.day(), None], str(rid)))
    p.ask("the activation that needs the 2,049th key", b.CALLER, "activate", cm.L(rid), want="limit: signer-set keys")
    p.ask("the same after it", b.CALLER, "updateStatus", cm.L(rid))
    p.relay("the ordinary work after it", x.sign_with(x.maj()).cert(
        "RelayerFlag", [b.ATTEST, 1, x.live[5].node, 2, True, env.clock.now]), want="ok")
    p.at("max")
    b.back(env, x)
    # the eight slots of the applications (spec 14.2 item 4): held for 3 days by eight wallets without a bond
    gone = [x.live[i] for i in range(20, 29)]
    for r in gone:
        x.leave(r)
    env.clock.advance(days=31)
    for _ in range(8):
        x.apply(x.new("squat", 1))
    late = x.new("late", 1)
    p.ask("the ninth application at once", late.node, "applyRelayer", *b._apply_args_at(env, late), want="limit: applications")
    env.clock.advance(days=3)
    p.ask("the ninth application 3 days later", late.node, "applyRelayer", *b._apply_args_at(env, late), want="ok")
    p.at("max")
    b.back(env, x)
    p.too_many_signatures(x.sign_with(len(x.live)).cert("RelayerFlag", [b.ATTEST, 1, x.live[5].node, 2, True, env.clock.now]))
    assert sg


def gov(p, b, env):
    sg, node = b._s["sg"], [m.node for m in b._s["ms"]]
    maj = list(range(33))

    def propose(label, i, kind, key, value, **kw):
        return p.ask(label, node[i], "propose", cm.S(kind), cm.S(key), cm.S(value), **kw)
    propose("a fourth open proposal of one creator", 4, "param", "swapFee", "0.003", want="limit: per creator")
    propose("a general proposal in the reserved slots", 50, "param", "swapFee", "0.003", want="limit: open proposals")
    text, h = b.listing(77)
    propose("the 32nd open proposal", 60, "block", "", "", want="ok")
    propose("the 33rd open proposal", 61, "price", "", "0.010000", want="limit: open proposals")
    p.ask("the ordinary work after it", node[2], "vote", cm.L(b._s["opens"][5]), cm.B(True), want="ok")
    env.clock.advance(days=40)                                                # the open ones expire
    propose("40 days later a new proposal", 50, "param", "swapFee", "0.003", want="ok")
    p.at("max")
    p.too_many_signatures(sg.signer_set(2, b._s["ms"]))
    p.relay("the 65th slash", b.slashed_cert(sg, b._s["ms"], env.clock, 502, maj), want="limit: slashes")


def rewards(p, b, env):
    sg, ms, rw = b._s["sg"], b._s["ms"], b.rwenv
    maj = list(range(33))
    p.at("pre-close")
    env.clock.advance(days=7)                                                 # epoch 1 has ended: its lists are open

    def part(n):
        ks = [m.node for m in ms] + [cm.key(f"beyond-{i}") for i in range(n - 64)]
        text = ",".join(f"{cm.b58(k)}:1:1" for k in ks)
        return sg.cert("Participation", [1, rw.SRC_MINT, certs.payload_hash(text), ], text, signers=maj)

    def payees(n):
        text = ",".join(f"{cm.b58(b.wallet(i))}:{100 - i}" for i in range(n))
        return sg.cert("Payees", [1, ms[0].node, certs.payload_hash(text)], text, signers=list(range(7)))
    p.ask("the close of epoch 0 that opens epoch 1", b.RELAYER, "closeAccounting", cm.L(0))
    p.relay("a participation of 65 wallets", part(65))
    p.relay("a participation of 129 wallets", part(129))
    p.relay("a list of 17 payees", payees(17))
    p.relay("a list of 16 payees", payees(16))
    p.at("max")
    d = sg.cert("Decision", [9_000, rw.K_ADMIT, 1, certs.payload_hash("8.8.8"), certs.payload_hash(""), env.clock.now], "8.8.8|", signers=maj)
    p.relay("the 17th version", d, want="limit: versions")
    p.relay("the 65th relayer of the mirror", sg.cert("RelayerStatus", [9_000, 999, cm.key("beyond-r"), rw.ACTIVE, cm.key("beyond-c"), 0, 0],
                                                  signers=maj), want="limit: mirror")
    p.relay("a status of a known relayer after it", sg.cert("RelayerStatus", [9_001, 100, ms[0].node, rw.ACTIVE, cm.key("rb-cs-0"), 0, 0],
                                                        signers=maj), want="ok")
    p.too_many_signatures(sg.signer_set(2, ms))
    p.subjects(sg, maj)


def attest(p, b, env):
    sg, ms, ae, today = b._s["sg"], b._s["ms"], b.aenv, b._s["today"]
    maj = list(range(33))
    day = env.clock.now // ae.DAY

    def send(label, i, d, kind, text, **kw):
        return p.ask(label, ms[i].node, "attest", cm.L(d), cm.S(kind), cm.S(text), cm.S(ae.VERSION), **kw)
    send("a fifth list at the key of a chunk", 20, today - 2, "participation", b.chunk(today - 2, 0, b.wallets(2), 9))
    # today - 1 completes: one body fewer waits; two new days then bring the ninth
    for k, d in enumerate((today, day)):
        ws = b.wallets(k + 1)
        for i in range(7):
            text = send(f"chunk 0 of new day {k + 1}, submitter {i + 1}", i, d, "participation", b.chunk(d, 0, ws), quiet=i < 6)
    assert text
    far = list(range(5_000, 5_128))                                           # 128 wallets outside the 1,024
    c = [b.chunk(today - 25, j, far) for j in (0, 1)]
    for j in (0, 1):
        for i in range(7):
            send(f"the 1,025th wallet: chunk {j}, submitter {i + 1}", i, today - 25, "participation", c[j], quiet=i < 6)
    send("a chunk index beyond the count", 1, today - 3, "participation", b.chunk(today - 3, 0, b.wallets(3)).replace("|0|2|", "|2|2|"))
    send("conditions of 65 subjects", 5, day, "conditions", ",".join(f"{100 + s}:1111" for s in range(65)))
    d17 = sg.cert("Decision", [9_000, ae.K_ADMIT, 1, certs.payload_hash("8.8.8"), certs.payload_hash(""), env.clock.now], "8.8.8|", signers=maj)
    p.relay("the 17th version", d17, want="limit: versions")
    p.relay("the 65th relayer of the mirror", sg.cert("RelayerStatus", [9_000, 999, cm.key("beyond-r"), ae.ACTIVE, cm.key("beyond-c"), 0, 0],
                                                  signers=maj), want="limit: mirror")
    p.too_many_signatures(sg.signer_set(2, ms))
    p.at("max")
    p.subjects(sg, maj)
    send("the ordinary work after it", 6, today - 1, "participation", b.chunk(today - 1, 1, b.wallets(1)), want="ok accepted")


def tally(p, b, env):
    sg, ms, te, today = b._s["sg"], b._s["ms"], b.te, b._s["today"]
    maj = list(range(33))
    now = env.clock.now
    p.ask("the 1,025th voter", cm.key("beyond-voter"), "registerVoter", want="limit: voters")
    p.relay("the 17th application (65th relayer of the mirror)", sg.cert(
        "RelayerStatus", [9_000, 999, cm.key("beyond-r"), te.APPLIED, cm.key("beyond-c"), now, now + te.VOTE_MS], signers=maj),
        want="limit: mirror")
    hour = now // te.HOUR
    p.ask("a second digest of one relayer in an hour", ms[0].node, "submitDigest", cm.L(hour), cm.S(b.h(77)), cm.S(te.VERSION))
    p.ask("a second vote of a voter", b.voter(1), "voteApplication", cm.L(900), cm.B(True), want="vote: voted")
    text, _ = b.chunk(0, "1")
    p.ask("another list for a chunk already sent", ms[0].node, "submitVoters", cm.L(today), cm.I(0), cm.S(b.chunk(0, "0")[0]), cm.S(te.VERSION))
    p.ask("a chunk index beyond the count", ms[0].node, "submitVoters", cm.L(today), cm.I(16), cm.S("16|" + text.split("|", 1)[1]), cm.S(te.VERSION))
    p.ask("the ordinary work after it", b.voter(b.VOTES), "voteApplication", cm.L(904), cm.B(True), want="ok")
    p.too_many_signatures(sg.signer_set(2, ms))
    p.subjects(sg, maj)
    p.at("max")
    # 1,024 fake voters hold the table until the relayers attest them false: then a newcomer takes the slot of one
    env.clock.advance(days=1)
    p.ask("the 1,025th voter a day later, no new list", cm.key("beyond-voter"), "registerVoter", want="limit: voters")
    for i in range(33):                                    # a negative outcome needs more than half of the 64, not T (spec 3.1)
        p.ask(f"64 voters attested false, relayer {i + 1}", ms[i].node, "submitVoters", cm.L(today + 1), cm.I(0), cm.S(b.chunk(0, "0")[0]),
              cm.S(te.VERSION), quiet=i not in (6, 31, 32), want="ok accepted" if i == 32 else "ok pending")
        if i == 31:
            p.ask("the 1,025th voter after 32 of 64", cm.key("beyond-voter"), "registerVoter", want="limit: voters")
    p.ask("the 1,025th voter after it", cm.key("beyond-voter"), "registerVoter", want="ok")


@pytest.fixture(params=CONTRACTS)
def at_bounds(request, ex, report):
    import executor_harness as h
    name = request.param
    b = importlib.import_module("bounds." + name.lower())
    side = perf_bounds.Side.__new__(perf_bounds.Side)
    side.h, side.name, side.jar, side.ex = h, request.config.getoption("--executor"), "", ex
    side.rec, side.c, side.mark = h.Recorder(), None, 0
    side.rec.scenario = "beyond"
    a = argparse.Namespace(contract="CsUsdc" + name, small=False, sequential=True, reps=1)
    run = perf_bounds.Run(h, cm, b, [side], {"state": {}, "calls": [], "failures": []}, a)
    run.build()
    run.pair.check = lambda label: None                                       # one side: nothing to compare
    p = Probe(run.env, name, report)
    p.at("max")
    return p, b, run.env


def test_one_step_beyond(at_bounds):
    p, b, env = at_bounds
    globals()[p.contract.lower()](p, b, env)
