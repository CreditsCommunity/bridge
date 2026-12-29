"""Cross-contract attacks on the ten contracts (plan Task 35; spec §3.3 items 25, 32, 38, §7.10, §5.6.4): Decision certificates that do
not carry the clock are refused by every target; a `prover` payout decided after the pooling date never leaves the reserve; a junk
reimburse proposal does not block a passed one."""
import json
from decimal import Decimal

import pytest

import certs
import contract as cm
from relay import invariants
from relay.sim import Fact, Faults
from relay.world import World

DAY = 86_400_000
HOUR = 3_600_000
ALICE = cm.key("m-alice")
PROVER = cm.key("m-prover")
BOB = cm.key("m-bob")
SELLER = cm.key("m-seller")
# a test of 14 or 15 founders lifts Registry's cap of 8 open applications (the bootstrap applies them all at once)
BIG = {"Registry": ("static final int MAX_APPLIED = 8;", "static final int MAX_APPLIED = 16;")}
U = 10 ** 6
EVM = "0x" + "22" * 20
EVIDENCE = "0x" + "ab" * 32
BLOCK_TARGETS = ("Token", "Registry", "Attest", "Tally", "Bonds", "Mint", "Rewards")


def decision_answer(w, target, pid, kind, key, value, executed_at, seq=1):
    f = Fact("Decision", [pid, kind, seq, certs.payload_hash(key), certs.payload_hash(value), executed_at], f"{key}|{value}",
             (target,), 3, (pid,))
    return w.sim.t.relay(target, w.sim.cert(f, target))


def emitted(r):
    return [(cm.b58(t) if isinstance(t, (bytes, bytearray)) else t, Decimal(i) + Decimal(f) / Decimal(10 ** 18))
            for _, t, i, f in r.get("emitted") or []]


def test_decision_with_future_executed_at_is_refused_by_every_target(deploy, clock):
    w = World(deploy, clock)
    w.settle()
    now = clock.now
    for i, t in enumerate(BLOCK_TARGETS):
        ans = decision_answer(w, t, 700 + i, 9, "", "", now + HOUR + 1)
        assert ans.startswith("error: time"), (t, ans)
    # nothing was recorded: no target is blocked, and a block with the clock still applies afterwards
    assert json_blocked(w) is False
    assert decision_answer(w, "Registry", 800, 9, "", "", now + HOUR) == "applied"


def test_stale_first_decision_answers_done(deploy, clock):
    """A first decision (an absent subject) whose executedAt is 14 days old or older is a replay of an evicted subject: `done`.
    Registry exempts `block` (one subject, never evicted, so a late block must still apply); its version subjects are judged
    like every other target's."""
    w = World(deploy, clock)
    w.settle()
    now = clock.now
    kinds = {"Token": (9, ""), "Bonds": (9, ""), "Mint": (9, ""), "Registry": (2, "2.0.0"), "Attest": (2, "2.0.0"),
             "Tally": (2, "2.0.0"), "Rewards": (2, "2.0.0")}
    for i, (t, (kind, key)) in enumerate(kinds.items()):
        ans = decision_answer(w, t, 710 + i, kind, key, "", now - 14 * DAY)
        assert ans.startswith("error: done"), (t, ans)
    assert json_blocked(w) is False
    assert decision_answer(w, "Registry", 719, 9, "", "", now - 20 * DAY) == "applied"          # the block exemption
    assert decision_answer(w, "Attest", 720, 2, "2.0.0", "", now - 14 * DAY + 1) == "applied"   # just inside the window
    w.check(settled=False)


def json_blocked(w):
    import json
    return json.loads(w["Registry"].get("getState"))["blocked"]


# ---- the reserve --------------------------------------------------------------------------------------------------

def slashed_world(deploy, clock):
    """Relayer 4's key signed a false claim and was proved; the slash is in Bonds (reserve 100,000 CS, the prover's 10,000 earmarked)."""
    import cenv
    w = World(deploy, clock)
    w.vault.deposit(ALICE, 200)
    w.settle()
    wid = w["Token"].ok(ALICE, "burnForEvm", cm.D("50"), cm.S(EVM))
    w.settle()
    clock.advance(seconds=200)
    r = w.b.relayers[4]
    sig = cenv.claim_sig(r.keys[0], wid, 0, EVM, 500 * 10 ** 6)
    w["Custody"].ok(PROVER, "proveFalseSignature", *cenv.prove_args(wid, 0, EVM, 500 * 10 ** 6, sig))
    log = w.settle()
    assert "Slashed 0 -> Gov: applied" in log
    assert w["Bonds"].get("getReserve").startswith("100000.000000|10000.000000")
    return w


def test_prover_payout_after_the_pooling_date_is_refused_and_the_cs_stays_in_the_reserve(deploy, clock):
    """Gov refuses a `0:p` it would execute on day 90 (the slash is pooled); a decision with executedAt on day 90 that a stale
    relayer still delivers is dropped by Bonds when applied: the reserve keeps the prover's share (for a reimburse)."""
    w = slashed_world(deploy, clock)
    t0 = clock.now
    nodes = [r.node for r in w.b.relayers]
    prv = w["Gov"].ok(nodes[1], "propose", cm.S("reserve"), cm.S("0:p"), cm.S("prover"))
    for i in range(4):
        w["Gov"].ok(nodes[i], "vote", cm.L(prv), cm.B(True))
    clock.set(t0 + 90 * DAY)
    w["Gov"].fails(w.b.submitter, "execute", cm.L(prv), prefix="state")            # Gov: pooled
    w["Gov"].fails(nodes[2], "propose", cm.S("reserve"), cm.S("0:r"), cm.S("return"), prefix="state")
    ans = decision_answer(w, "Bonds", 77, 12, "0:p", "prover", clock.now)
    assert ans.startswith("pending"), ans
    clock.advance(days=7)
    w["Bonds"].fails(w.b.submitter, "payReserve", cm.L(77), cm.I(0), prefix="state")
    assert w["Bonds"].get("getReserve").startswith("100000.000000|10000.000000")


def test_junk_reimburse_proposal_does_not_block_a_passed_one(deploy, clock):
    """Past the pooling date: an unvoted junk reimburse for `pool` sits beside the real one; the real one passes, executes, reaches Bonds
    through the relayers and pays its payee from the reserve."""
    w = slashed_world(deploy, clock)
    clock.advance(days=90)
    nodes = [r.node for r in w.b.relayers]
    w1 = cm.key("m-payee-1")
    real = f"{cm.b58(w1)}:30000.000000"
    junk = f"{cm.b58(cm.key('m-payee-junk'))}:99999.000000"

    def listing(text):
        return "reimburse|0x" + certs.payload_hash(text).hex()

    j = w["Gov"].ok(nodes[2], "propose", cm.S("reserve"), cm.S("pool"), cm.S(listing(junk)))
    pid = w.govern("reserve", "pool", listing(real), attach=real, proposer=0)
    assert pid != j
    log = w.sim.pump()
    assert any(x.startswith(f"Decision {pid} -> Bonds: pending") for x in log), log
    w.advance(days=7)
    res = w["Bonds"].call(w.b.submitter, "payReserve", cm.L(pid), cm.I(0))
    assert res["ok"] and emitted(res) == [(cm.b58(w1), Decimal(30000))], res.get("error")
    w["Bonds"].fails(w.b.submitter, "payReserve", cm.L(j), cm.I(0), prefix="state")        # the junk one never paid


# ---- plan Task 35b: the rest of the cross-contract attacks -------------------------------------------------------------------

def lag(w, channel):
    return invariants.alignment(w.b, w.vault)[channel]


def prove_junk(w, key, offset=64, units=7 * U, who=PROVER):
    """`who` proves that `key` signed a claim for a withdrawal id `offset` beyond Custody's next: no record can hold it, so it is false
    at once (spec §5.6.4); returns the falseId."""
    import cenv
    wid = int(w["Custody"].get("getNextWithdrawalId")) + offset
    sig = cenv.claim_sig(key, wid, 0, EVM, units)
    return w["Custody"].ok(who, "proveFalseSignature", *cenv.prove_args(wid, 0, EVM, units, sig))


def raw_relay(w, target, cert):
    return w.sim.t.relay(target, cert)


def test_majority_false_burn_records_differ_request_kept(deploy, clock):
    """§3.3 item 18: a majority (three of five) certifies a Burn that differs from Token's request of the same id (the same amount, the
    attacker's address): Custody records it first, so the user's withdrawal is destroyed (a theft bounded by the daily cap) and the
    true Burn answers `done`. The `burns` ends show the alarm; Token's request is kept (the reimbursement's evidence) and I1 holds."""
    w = World(deploy, clock)
    w.vault.deposit(ALICE, 200)
    w.settle()
    wid = w["Token"].ok(ALICE, "burnForEvm", cm.D("50"), cm.S(EVM))
    request = w["Token"].get("getBurn", cm.L(wid))
    values = certs.parse_fields("Burn", "|".join(request.split("|")[:7]))
    thief = "0x" + "66" * 20
    values[3] = thief
    fake = Fact("Burn", values, "", ("Custody",), 1, (wid,))
    assert raw_relay(w, "Custody", w.sim.cert(fake, "Custody")) == "applied"           # three signatures, the majority
    log = w.sim.pump()
    assert f"Burn {wid} -> Custody: error: done" in log or not any(x.startswith(f"Burn {wid} -> Custody: applied") for x in log), log
    rec = w["Custody"].get("getWithdrawal", cm.L(wid)).split("|")
    assert rec[3] == thief and Decimal(rec[6]) == Decimal("49.75")                      # Custody holds the false record
    assert w["Token"].get("getBurn", cm.L(wid)) == request and request.split("|")[3] == EVM       # Token's request is kept
    assert lag(w, "burns") == "alarm"
    w.vault.claim(wid)                                                                  # the vault pays Custody's record: the thief
    assert w.vault.paid_claims()[0]["to"] == thief
    w.settle(alarms=("burns",))                                                         # I1, I2, I5, I23 hold; only that channel alarms


def fake_credit(cid, kind, wallet, amount, price=0):
    text = f"{cid}|{kind}|0x{wallet.hex()}|{amount}|{price}"
    return Fact("ExchangeCredit", certs.parse_fields("ExchangeCredit", text), "", ("Exchange",), 3, (cid,))


def test_majority_false_credit_void_debits_no_shortfall(deploy, clock):
    """§3.3 item 17, item 36: a majority certifies a conversion credit (kind 1, the hard cap 100 csUSDC) that Token never recorded:
    Exchange sells its asks to it, the debits that pay the makers and return the rest name a credit Token does not hold, so Token
    voids them: no maker is paid, no csUSDC is consumed, no shortfall is created, I23 holds. The loss is the makers' CS."""
    w = World(deploy, clock)
    thief = cm.key("m-thief")
    w.ask(SELLER, 1000, "0.05")
    w.vault.deposit(ALICE, 100)
    w.settle()
    supply = w["Token"].get("getAccounts").split("|")[0]
    cs0 = Decimal(w["Exchange"].get("getCsClaimable", cm.S(cm.b58(thief))))
    paid0 = w.balance(SELLER)                                                           # ALICE's own conversion has paid the maker already
    assert raw_relay(w, "Exchange", w.sim.cert(fake_credit(200, 1, thief, 100 * U), "Exchange")) == "applied"
    log = w.settle(alarms=("credits",), wallets=[cm.b58(thief)])
    assert any(x.startswith("ExchangeDebits") and x.endswith("-> Token: applied") for x in log), log
    cs = Decimal(w["Exchange"].get("getCsClaimable", cm.S(cm.b58(thief)))) - cs0
    assert 0 < cs <= 1000                                                               # asks sold to a credit that does not exist
    assert w.balance(SELLER) == paid0 and w.balance(thief) == 0                         # the maker was not paid for the false credit
    assert w["Token"].get("getAccounts").split("|")[0] == supply
    d = [int(x) for x in w["Token"].get("getDebits").split("|")]
    assert d[1] == 2 and d[2] == 1, d                                                 # two void debits; the one paid is ALICE's own conversion
    assert w["Token"].get("getShortfalls").split("|")[0] == "0"
    assert lag(w, "credits") == "alarm"


def test_t_false_debits_bounded_by_exchange_balance(deploy, clock):
    """§3.3 item 17 (P3): T colluders sign ExchangeDebits Exchange never made. Token pays a debit only up to its credit's residual, so
    two open credits (Exchange never applied them) lose their in-flight csUSDC to the attacker, and not a unit more: the next debit is
    void, EXCHANGE reaches zero, I23 holds and no other balance moves."""
    w = World(deploy, clock, faults=Faults(withhold={"ExchangeCredit"}))
    thief = cm.key("m-thief")
    w.vault.deposit(ALICE, 100)
    w.vault.deposit(BOB, 100)
    w.settle(settled=False)                                  # each deposit's conversion is a credit (0 and 1), withheld too
    w["Token"].ok(ALICE, "toExchange", cm.D("20"), cm.D("0.06"))
    w["Token"].ok(BOB, "toExchange", cm.D("10"), cm.D("0.06"))
    res = [Decimal(w["Token"].get("getCredit", cm.L(i)).split("|")[-1]) / U for i in (2, 3)]    # the residual is in units
    a0 = w["Token"].get("getAccounts").split("|")
    held = Decimal(a0[1]) - sum(res)                                                    # the conversion credits' residuals
    assert held > 0 and sum(res) > 0                                                    # EXCHANGE holds exactly the residuals
    alice, bob = w.balance(ALICE), w.balance(BOB)

    def debits(rows):
        payload = ",".join(f"{d}:{c}:1:{cm.b58(thief)}:{u / U:.6f}" for d, c, u in rows)
        return Fact("ExchangeDebits", [rows[0][0], rows[-1][0], None], payload, ("Token",), 1, (rows[0][0],))

    take = [(0, 2, int(res[0] * U)), (1, 3, int(res[1] * U)), (2, 3, 1)]               # a third beyond credit 3's residual
    assert raw_relay(w, "Token", w.sim.cert(debits(take), "Token")) == "applied"
    assert w.balance(thief) == sum(res)                                                 # exactly the residuals
    a1 = w["Token"].get("getAccounts").split("|")
    assert Decimal(a1[1]) == held and Decimal(a1[4]) == held and a1[0] == a0[0]         # only the two credits' residuals left; supply the same
    d = [int(x) for x in w["Token"].get("getDebits").split("|")]
    assert d[1] == 1 and d[2] == 2, d                                                   # the extra unit: one void debit
    assert (w.balance(ALICE), w.balance(BOB)) == (alice, bob)                           # their csUSDC had already left for EXCHANGE
    w.settle(settled=False, wallets=[cm.b58(thief)])                                    # I1, I2, I5, I23
    assert lag(w, "debits") == "alarm"


def test_vote_outcome_at_t_below_majority_refused(deploy, clock):
    """§5.4 liveness table: at fourteen relayers T = 7 and the majority is 8. A VoteOutcome with seven signatures (a harmful fact
    needs a majority) is refused `signature` by Registry; with eight the signatures pass (the fact itself is then judged). A fact at
    T (a VaultView with seven) is accepted by Token."""
    w = World(deploy, clock, n=14, patches=BIG)
    w.settle()
    f = Fact("VoteOutcome", [0, 0, True, clock.now], "", ("Registry",), 3, (0,))
    ans = raw_relay(w, "Registry", w.sim.cert(f, "Registry", count=7))
    assert ans.startswith("error: signature"), ans
    ans = raw_relay(w, "Registry", w.sim.cert(f, "Registry", count=8))
    assert not ans.startswith("error: signature"), ans
    clock.advance(hours=1)
    v = Fact("VaultView", w.vault.view(clock.now // 3_600_000), "", ("Token",), 3, (0,))
    assert raw_relay(w, "Token", w.sim.cert(v, "Token", count=7)) == "applied"
    w2 = Fact("VaultView", w.vault.view(clock.now // 3_600_000 + 1), "", ("Token",), 3, (0,))
    assert raw_relay(w, "Token", w.sim.cert(w2, "Token", count=6)).startswith("error: signature")


def test_slashed_without_slash_releases_bond_after_bond_clear(deploy, clock):
    """§3.3 item 25 (Slashed row of the liveness table), §5.6.3: a majority certifies a `Slashed` for relayer 4 that Bonds never made
    (no slash record: the `slashes` ends alarm). Registry marks it Slashed and drops it from the next set; the status reaches Bonds,
    which counts it as having left (no slash to confiscate): its bond is released by the ordinary BondClear after the 30 days."""
    w = World(deploy, clock)
    r = w.b.relayers[4]
    w.settle()
    node = certs.b58decode(r.b58)
    f = Fact("Slashed", [0, node, r.signer(0), clock.now, certs.b58decode(cm.b58(PROVER)), 100_000 * U], "", ("Registry",), 3, (0,))
    assert raw_relay(w, "Registry", w.sim.cert(f, "Registry")) == "applied"
    w.settle(alarms=("slashes",))
    reg = json.loads(w["Registry"].get("getRelayer", cm.L(w.rid_of(r))))
    assert reg["status"] == "Slashed"
    assert r.signer(0) not in json.loads(w["Registry"].get("getSignerSet", cm.L(-1)))["signers"]
    b = w.bond(r)
    assert b["slashId"] == "-1" and b["status"] == "5" and int(b["exitNonce"]) >= 1 and int(b["bondCs"].split(".")[0]) == 100_000
    w["Bonds"].fails(r.node, "withdrawBond", prefix="time")
    clock.advance(hours=1)
    w.settle(alarms=("slashes",))
    log = w.advance(days=30, hours=2)
    assert any(x.startswith(f"BondClear {r.b58}:") and x.endswith("-> Bonds: applied") for x in log), log[-4:]
    res = w["Bonds"].call(r.node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(r.ret), Decimal(100_000))]
    w.settle(alarms=("slashes",))


def second_wave_world(deploy, clock, n=5):
    from relay.bridge import Bridge10
    b = Bridge10(deploy, clock, n=n)
    b.deploy_first_wave()
    b.bootstrap()
    return b


def stranger_genesis(b, strangers, signers=None):
    """A Genesis whose set 0 is the strangers' own (their keys sign it), naming the real contracts and Registry."""
    from relay.bridge import GENESIS_ORDER, VAULT, CAP, DAILY, PRICE, T0, VERSION
    ms = [x.member() for x in strangers]
    h = certs.struct_hash("SignerSet", certs.signer_set_values(0, ms, False))
    vals = [b.key(n) for n in GENESIS_ORDER] + [VAULT, h, CAP, DAILY, PRICE, T0, certs.payload_hash(VERSION)]
    s = certs.TestSigner([x.keys[0] for x in strangers], chain_id=137, bridge=b.reg_key, vault=VAULT)
    return s.cert("Genesis", vals, certs.members_text(ms) + "|" + VERSION, signers=signers)


def raw(b, name, cert, who=None):
    r = b[name].call(who or b.submitter, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs))
    return r["ret"] if r["ok"] else "error: " + cm.error_message(r["error"])


def test_stranger_genesis_second_wave_refused(deploy, clock):
    """§3.3 item 21 (N6, D10, H6): the eight contracts deployed after `activateBootstrap` carry SET0_HASH. A stranger's genesis (its
    own set 0, signed by its own keys, naming the real contracts) is refused `mismatch` by every one of them, whoever submits it, before
    and after the real genesis; the real genesis is applied by Registry and the nine copies."""
    from relay.bridge import Relayer, WAVE2
    b = second_wave_world(deploy, clock)
    b.deploy_second_wave(b.set0_hash())
    strangers = [Relayer(f"s{i}") for i in range(3)]
    fake = stranger_genesis(b, strangers)
    for name in WAVE2:
        ans = raw(b, name, fake)
        assert ans.startswith("error: mismatch"), (name, ans)
        assert b[name].get("getGenesis") == ""
    out = b.genesis()
    assert set(out.values()) == {"applied"}, out
    for name in WAVE2:
        assert raw(b, name, fake).startswith("error: ")                    # a second genesis, too, never applies
    assert len({b[n].get("getGenesis") for n in ("Token", "Custody", "Exchange", "Gov")}) == 1


def test_hijacked_bonds_genesis_false_claim_and_signer_set(deploy, clock):
    """Review C-1 and N-1, spec 9.8 §3.3 item 21: a stranger links Bonds first with its own two bonds and a set 0 that also names a
    founder's real key and wallets. Bonds applies it and locks only the stranger's bonds; the real genesis reaches Registry and the
    eight others and Bonds answers `done`. A real FalseClaim for the founder's key (proved in Custody, certified by the founders) is
    refused `state: inert`, the stranger's own SignerSet naming every founder locks none of their bonds, and the founder's bond is
    untouched and withdrawable at once. The `genesis` hashes show the split (the project redeploys Bonds alone)."""
    from relay.bridge import Relayer, VAULT
    b = second_wave_world(deploy, clock)
    founder = b.founders[0]
    s = [Relayer(f"s{i}") for i in range(2)]
    for x in s:
        b.bond(x)
    ms = [x.member() for x in s] + [founder.member()]
    from relay.bridge import GENESIS_ORDER, CAP, DAILY, PRICE, T0, VERSION
    b.deploy_second_wave(b.set0_hash())
    h = certs.struct_hash("SignerSet", certs.signer_set_values(0, ms, False))
    vals = [b.key(n) for n in GENESIS_ORDER] + [VAULT, h, CAP, DAILY, PRICE, T0, certs.payload_hash(VERSION)]
    ss = certs.TestSigner([x.keys[0] for x in s] + [founder.keys[0]], chain_id=137, bridge=b.reg_key, vault=VAULT)
    hijack = ss.cert("Genesis", vals, certs.members_text(ms) + "|" + VERSION, signers=[0, 1])
    assert raw(b, "Bonds", hijack) == "applied"
    from relay.bridge import COPIES
    cert = b.genesis_cert()
    out = {n: raw(b, n, cert) for n in ("Registry",) + COPIES}
    assert out.pop("Bonds").startswith("error: done")
    assert set(out.values()) == {"applied"}, out
    b._observe_gov()
    assert b["Bonds"].get("getGenesis") != b["Token"].get("getGenesis")                 # the split the project redeploys Bonds for
    from relay.vault_model import VaultModel
    from relay.sim import RelaySim
    w = World.__new__(World)
    w.clock, w.b, w.vault = clock, b, VaultModel(clock)
    w.sim = RelaySim(b, b.relayers, w.vault)
    bond = w.bond
    assert [bond(x)["locked"] for x in s] == ["1", "1"] and all(bond(f)["locked"] == "0" for f in b.founders)
    unbonded = b["Bonds"].get("getState").split("|")[5]
    assert [x for x in unbonded.split(",") if x] == [founder.b58]       # of the copy's members only the founder has no locked bond
    # the stranger certifies a FalseClaim for the founder's key: refused `state: inert`; the founders' own certificates do not count
    # in Bonds' copy (its members are the stranger's keys), and the founder's bond is untouched
    fc = ss.cert("FalseClaim", [0, founder.signer(0), 3, b"\x11" * 32, PROVER, clock.now], signers=[0, 1])
    assert raw(b, "Bonds", fc) == "error: state: inert"
    clock.advance(seconds=200)
    prove_junk(w, founder.keys[0])
    log = w.sim.pump()
    assert any(x.startswith("FalseClaim 0 -> Bonds: error: signature") for x in log), [x for x in log if "Bonds" in x][:4]
    assert bond(founder)["slashId"] == "-1" and bond(founder)["bondCs"].startswith("100000")
    # the stranger's own set 1 names every founder: applied by its copy, locks nothing
    ms1 = [x.member() for x in s + b.founders]
    ss1 = ss.signer_set(1, ms1, signers=[0, 1])
    assert raw(b, "Bonds", ss1) == "applied"
    assert all(bond(f)["locked"] == "0" for f in b.founders)
    res = b["Bonds"].call(founder.node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(founder.ret), Decimal(100_000))]


def test_unbonded_member_listed(deploy, clock):
    """§3.3 item 24: T members attest `B` = 1 for an applicant that has no bond in Bonds; the community votes it in; Registry activates it
    and the new set reaches Bonds, which lists the applicant as `unbonded` (the watchdog pauses on it). Its bond-less key counts nowhere
    in Bonds (a FalseClaim for it is refused `state`)."""
    import aenv
    import test_admission as adm
    from relay.bridge import Relayer
    w = World(deploy, clock)
    w.settle()
    voter_keys = [cm.key(f"m-voter-{i}") for i in range(3)]
    for k in voter_keys:
        w["Tally"].ok(k, "registerVoter")
    clock.advance(seconds=1)
    adm.attest_voters(w, voter_keys)
    clock.advance(seconds=1)
    a = Relayer("no-bond")
    w.sim.watch(a)
    rid = w.b.reg_env.apply(a)
    assert w["Bonds"].get("getBond", cm.S(a.b58)) == ""                                 # no bond, no deposit
    w.settle()
    day = clock.now // DAY
    for r in w.b.relayers[:3]:                                                          # T of them attest B = 1 falsely
        w["Attest"].ok(r.node, "attest", cm.L(day), cm.S("conditions"), cm.S(f"{rid}:1111"), cm.S("1.0.0"))
    for k in voter_keys[:2]:
        w["Tally"].ok(k, "voteApplication", cm.L(rid), cm.B(True))
    for r in w.b.relayers[:2]:
        w["Tally"].ok(r.node, "voteApplication", cm.L(rid), cm.B(True))
    clock.advance(days=1)
    day = clock.now // DAY - 1
    w["Attest"].ok(w.b.relayers[0].node, "attest", cm.L(day), cm.S("participation"), cm.S(aenv.report(day, [1, 2])), cm.S("1.0.0"))
    log = w.sim.pump()
    assert any(x.startswith("ConditionsDay") and x.endswith("-> Registry: applied") for x in log), log
    assert w["Registry"].ok(cm.key("m-anyone"), "activate", cm.L(rid)) == "Active"
    w.settle()
    assert a.signer(0) in json.loads(w["Registry"].get("getSignerSet", cm.L(-1)))["signers"]
    assert w["Bonds"].get("getState").split("|")[5] == a.b58                            # listed `unbonded`
    assert w["Bonds"].get("getBond", cm.S(a.b58)) == ""


def rotate(w, r, key):
    """r rotates its signer key to `key` in Registry only (the Bind it signs there); returns the new bindNonce."""
    rid = w.rid_of(r)
    nonce = json.loads(w["Registry"].get("getRelayer", cm.L(rid)))["bindNonce"]
    ws, ss = w.b.reg_env.bind_sigs(r, key, nonce)
    w["Registry"].ok(r.node, "rotateSigner", cm.S(r.signer(key)), cm.S(ws), cm.S(ss))
    r.cur = key
    return nonce


def test_key_lives_and_rotations(deploy, clock):
    """P1 (spec §5.6.3, §5.6.4, M7): relayer 3 rotates twice (key 0 to 1 to 2), each Bind recorded in Bonds before its set; every key is
    bound to the node wallet in the key table (one life) and stays in Custody's signer history. The OLD key 0 signs a false claim and is
    proved: Bonds slashes the node wallet for it, the Slashed removes it from the next set and its current key no longer counts."""
    import cenv
    w = World(deploy, clock)
    r = w.b.relayers[3]
    w.settle()
    for key in (1, 2):
        rotate(w, r, key)
        w.settle()
    assert [w["Bonds"].get("getKey", cm.S(r.signer(k))).split("|")[0] for k in (0, 1, 2)] == [r.b58] * 3
    assert len({w["Bonds"].get("getKey", cm.S(r.signer(k))).split("|")[3] for k in (0, 1, 2)}) == 1       # one life
    cur = json.loads(w["Registry"].get("getSignerSet", cm.L(-1)))
    assert r.signer(2) in cur["signers"] and r.signer(0) not in cur["signers"] and cur["nonce"] >= 2
    clock.advance(seconds=200)
    fid = prove_junk(w, r.keys[0])                                                      # the key it no longer uses
    log = w.settle()
    assert f"FalseClaim {fid} -> Bonds: applied" in log
    assert w.bond(r)["slashId"] == "0"
    nxt = json.loads(w["Registry"].get("getSignerSet", cm.L(-1)))
    assert r.signer(2) not in nxt["signers"] and nxt["nonce"] > cur["nonce"]


def test_rotation_in_registry_only_relayed_before_set(deploy, clock):
    """H1 (spec §7.10): the rotation exists in Registry only. Before submitting the SignerSet that names the new key to Bonds the relayers
    record its Bind there (`bindUpdate`, read from Registry's getBind): no key is ever left unbound, nothing is listed `unboundKeys`,
    and every copy and the vault follow the set."""
    w = World(deploy, clock)
    r = w.b.relayers[2]
    w.settle()
    rotate(w, r, 1)
    log = w.settle()
    binds = [x for x in log + w.sim.log if x.startswith(f"Bind {r.signer(1)} -> Bonds")]
    assert binds, log
    assert w["Bonds"].get("getKey", cm.S(r.signer(1))).split("|")[0] == r.b58
    assert w["Bonds"].get("getState").split("|")[6] == ""                               # no unbound key
    s1 = json.loads(w["Registry"].get("getSignerSet", cm.L(-1)))
    assert r.signer(1) in s1["signers"] and w.vault.signer_nonce == s1["nonce"]


def test_unbound_key_slashed_after_7_days(deploy, clock):
    """§3.3 item 30 (N5): the Bind of a rotated key is never relayed to Bonds (the relayers' H1 duty off). Bonds applies the set that
    names the key and lists it `unboundKeys`; `slashUnbound` is refused `time` until 7 days after, then anyone slashes the relayer
    (no false-claim record: falseId -1), the Slashed reaches Registry and Gov and the next set drops it."""
    w = World(deploy, clock, faults=Faults(relay_binds=False))
    r = w.b.relayers[1]
    w.settle()
    rotate(w, r, 1)
    w.settle()
    st = w["Bonds"].get("getState").split("|")
    assert st[6] == r.b58 and w["Bonds"].get("getKey", cm.S(r.signer(1))) == ""
    t0 = clock.now
    clock.advance(days=6, hours=23)
    w["Bonds"].fails(PROVER, "slashUnbound", cm.S(r.b58), prefix="time")
    clock.set(t0 + 7 * DAY + 3_600_000)
    sid = w["Bonds"].ok(PROVER, "slashUnbound", cm.S(r.b58))
    assert sid == 0
    slash = w["Bonds"].get("getSlash", cm.L(0)).split("|")
    assert slash[1] == r.b58 and slash[9] == "-1" and slash[2] == r.signer(1)
    log = w.settle()
    assert "Slashed 0 -> Registry: applied" in log and "Slashed 0 -> Gov: applied" in log
    assert json.loads(w["Registry"].get("getRelayer", cm.L(w.rid_of(r))))["status"] == "Slashed"
    assert r.signer(1) not in json.loads(w["Registry"].get("getSignerSet", cm.L(-1)))["signers"]


def buy(w, who, amount="1"):
    return w["Token"].ok(who, "toExchange", cm.D(amount), cm.D("0.06"))


def test_undeliverable_claim_evicted_at_180_days(deploy, clock):
    """§3.3 item 29 (N8, P4, R4): CS owed in Exchange to a wallet whose deliveries fail (nobody delivers it: `deliverCs` would succeed
    for any key on this harness, so the failure is modelled by never calling it) stays untouched. With the table full (the test build
    holds 3 claims instead of 1,024) a newcomer's buy is skipped at 179 days (no claim is evictable: its csUSDC returns), and at 181 days
    the oldest claim goes to Exchange's CS dust and the newcomer gets its claim. BandDay is withheld so the band does not decay."""
    w = World(deploy, clock, faults=Faults(withhold={"BandDay"}),
              patches={"Exchange": ("static final int CLM = 48;\n        static final int MAX = 1024;",
                                    "static final int CLM = 48;\n        static final int MAX = 3;")})
    w.ask(SELLER, 1000, "0.05")
    buyers = [cm.key(f"m-buyer-{i}") for i in range(4)]
    for b in buyers:
        w.vault.deposit(b, 20)
    w.settle()
    t0 = clock.now
    for b in buyers[:3]:
        buy(w, b)
        clock.advance(seconds=10)
    w.settle(settled=False, wallets=[cm.b58(b) for b in buyers])
    cs = [Decimal(w["Exchange"].get("getCsClaimable", cm.S(cm.b58(b)))) for b in buyers]
    assert all(c > 0 for c in cs[:3]) and cs[3] == 0
    clock.set(t0 + 179 * DAY)
    w.settle(settled=False, wallets=[cm.b58(b) for b in buyers])
    bal = w.balance(buyers[3])
    buy(w, buyers[3])
    w.settle(settled=False, wallets=[cm.b58(b) for b in buyers])
    assert Decimal(w["Exchange"].get("getCsClaimable", cm.S(cm.b58(buyers[3])))) == 0         # no room: nothing bought
    assert w.balance(buyers[3]) == bal - Decimal("0.05")                                       # the swap fee only, the rest came back
    assert Decimal(w["Exchange"].get("getCsClaimable", cm.S(cm.b58(buyers[0])))) == cs[0]
    dust0 = w["Exchange"].get("getAccounts")
    clock.set(t0 + 181 * DAY)
    w.settle(settled=False, wallets=[cm.b58(b) for b in buyers])
    buy(w, buyers[3])
    w.settle(settled=False, wallets=[cm.b58(b) for b in buyers])
    assert Decimal(w["Exchange"].get("getCsClaimable", cm.S(cm.b58(buyers[0])))) == 0          # the oldest was evicted to the CS dust
    assert Decimal(w["Exchange"].get("getCsClaimable", cm.S(cm.b58(buyers[3])))) > 0
    assert Decimal(w["Exchange"].get("getCsClaimable", cm.S(cm.b58(buyers[1])))) == cs[1]
    assert w["Exchange"].get("getAccounts") != dust0


def test_void_shortfall_named_only(deploy, clock):
    """§3.3 item 28 (N3, Q9, P3): a bug leaves EXCHANGE one unit short of a conversion credit (the test build of tenv.SHORT_BUG), so the
    credit's two debits (two makers) are refused as a range `limit: shortfall 1` and the debit channel stops. A voidShortfall at two
    thirds naming a debit OUTSIDE the refused range is refused at Token (`state`); the one naming debit 1 applies 7 days after it
    arrives: debit 0 is paid in full, debit 1 gets what the backing covers, one unit is written off, and the channel runs again."""
    import tenv
    w = World(deploy, clock, patches={"Token": tenv.SHORT_BUG})
    s2 = cm.key("m-seller-2")
    w.ask(SELLER, 20, "0.05")
    w.ask(s2, 1000, "0.05")
    w.vault.deposit(ALICE, 100, max_cs_price="0.06")
    w.sim.pump()                       # no invariant check: the injected bug is a conservation break (I1, I23), which is its point
    assert w["Token"].get("getShortfalls").split("|")[0] == "1" and w["Token"].get("getDebits").split("|")[0] == "0"
    assert lag(w, "debits") == "lag 2" and w.balance(SELLER) == 0
    bad = w.govern("voidShortfall", "", "100")                                          # not in the refused range 0..63
    log = w.sim.pump()
    assert any(x.startswith(f"Decision {bad} -> Token: error: state") for x in log), [x for x in log if "Decision" in x]
    pid = w.govern("voidShortfall", "", "1")
    log = w.sim.pump()
    assert any(x.startswith(f"Decision {pid} -> Token: pending") for x in log), log
    assert w["Token"].get("getDebits").split("|")[0] == "0"
    w.advance(days=7)
    w.sim.pump()
    assert int(w["Token"].get("getDebits").split("|")[0]) > 2                           # the range applied and the channel runs on
    assert w.balance(SELLER) == Decimal("1.000000")                                     # debit 0, not named: whole
    assert w.balance(s2) == Decimal("0.988009")                                         # debit 1: its amount (100 less the 0.5 % fee, 2 % of it converted, less the swap fee and SELLER's 1) less the written-off unit
    sf = w["Token"].get("getShortfalls").split("|")
    assert sf[0] == "1" and Decimal(sf[4]) == Decimal("0.000001"), sf
    assert lag(w, "debits") == "aligned"


def test_small_burn_during_pause(deploy, clock):
    """§3.3 item 27 (M8): during a single-level pause of Token a burn below `delayThreshold` is recorded as usual and its Burn reaches
    Custody; a burn of 1,000 csUSDC or more is refused `paused`. While the Burn is withheld the burner holds Token's request only, and
    I1 counts it; released, Custody's record appears."""
    w = World(deploy, clock, faults=Faults(withhold={"Burn"}))
    w.vault.deposit(ALICE, 900)
    w.vault.deposit(ALICE, 400)
    w.settle()
    assert w["Token"].ok(w.b.relayers[0].node, "pause", cm.S("hold")) == "paused"
    w["Token"].fails(ALICE, "burnForEvm", cm.D("1006"), cm.S(EVM), prefix="paused")
    wid = w["Token"].ok(ALICE, "burnForEvm", cm.D("20"), cm.S(EVM))
    w.settle(settled=False)                                                             # I1: the request in Token counts
    assert w["Custody"].get("getWithdrawal", cm.L(wid)) == "" and lag(w, "burns") == "lag 1"
    w.sim.withhold = set()
    log = w.sim.pump()
    assert f"Burn {wid} -> Custody: applied" in log
    rec = w["Custody"].get("getWithdrawal", cm.L(wid)).split("|")
    assert rec[3] == EVM and Decimal(rec[6]) == Decimal("19.9")
    w.vault.claim(wid)
    w.check(settled=False)


def test_self_proof_slashes_without_share(deploy, clock):
    """§3.3 item 32 (the self-slash valve), §5.6.4: relayer 4's csReturn proves its own key's junk claim in Custody. The FalseClaim
    slashes the bond (the whole 100,000 CS to the reserve), but a prover that is the bond's own csReturn earns no share: nothing is
    earmarked, so the reserve is all free."""
    w = World(deploy, clock)
    r = w.b.relayers[4]
    w.settle()
    clock.advance(seconds=200)
    fid = prove_junk(w, r.keys[0], who=r.ret)
    log = w.settle()
    assert f"FalseClaim {fid} -> Bonds: applied" in log
    slash = w["Bonds"].get("getSlash", cm.L(0)).split("|")
    assert slash[1] == r.b58 and slash[4] == cm.b58(r.ret) and Decimal(slash[5]) == 100_000
    assert Decimal(slash[7]) == 0, slash                                                # the prover's share: none
    assert w["Bonds"].get("getReserve").startswith("100000.000000|0.000000")


def test_bond_clear_of_earlier_exit_refused(deploy, clock):
    """Spec §5.4, §5.6.3 item 4: a BondClear belongs to one exit (`exitNonce`): relayers 4 and 3 leave in turn (set 1, then set 2); a
    certificate carrying the earlier exit's nonce for the later leaver, or the later nonce for the earlier one, is refused `state`,
    each one's own clear is applied and releases only its own bond."""
    w = World(deploy, clock, faults=Faults(withhold={"BondClear"}))
    r4, r3 = w.b.relayers[4], w.b.relayers[3]
    w.settle()
    w.leave(r4)
    w.settle()
    clock.advance(hours=1)
    w.settle()
    w.leave(r3)
    w.settle()
    clock.advance(hours=1)
    w.settle()
    b4, b3 = w.bond(r4), w.bond(r3)
    assert (b4["exitNonce"], b3["exitNonce"]) == ("1", "2")
    w.advance(days=30, hours=3)
    for r, en in ((r3, 1), (r4, 2)):
        at = -(-(max(int(w.bond(r)["exitAt"]), int(w.bond(r)["removedAt"])) + 30 * DAY) // HOUR) * HOUR
        f = Fact("BondClear", [certs.b58decode(r.b58), en, at], "", ("Bonds",), 3, (r.b58, en))
        ans = raw_relay(w, "Bonds", w.sim.cert(f, "Bonds"))
        assert ans.startswith("error: state"), (r.b58, en, ans)
    w["Bonds"].fails(r3.node, "withdrawBond", prefix="state")
    w.sim.withhold = set()
    log = w.settle()
    assert f"BondClear {r4.b58}:1 -> Bonds: applied" in log and f"BondClear {r3.b58}:2 -> Bonds: applied" in log, log
    res = w["Bonds"].call(r4.node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(r4.ret), Decimal(100_000))]
    res = w["Bonds"].call(r3.node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(r3.ret), Decimal(100_000))]


def test_majority_band_day_within_ratchet_applied_beyond_refused(deploy, clock):
    """§3.3 item 34: a majority certifies a BandDay no trade supports. Exchange applies it inside the on-chain ratchet (the reference up to
    x2 or down to 0.8 per elapsed day, floor and ceiling inside) and refuses `cap` beyond it and `signature` below a majority; the
    governed -5 % / +20 % is not an input of Exchange."""
    w = World(deploy, clock, faults=Faults(withhold={"BandDay"}))
    w.settle()
    clock.advance(days=1)
    day = clock.now // DAY
    ref0 = int(Decimal(w["Exchange"].get("getMarket").split("|")[0]) * U)

    def ans(count, values):
        f = Fact("BandDay", values, "", ("Exchange",), 3, (values[0],))
        return raw_relay(w, "Exchange", w.sim.cert(f, "Exchange", count=count))

    assert ans(2, [day, 90_000, 72_000, 180_000]).startswith("error: signature")          # below a majority (3 of 5)
    assert ans(3, [day, 2 * ref0 + 1, 2 * ref0 + 1, 4 * ref0 + 2]).startswith("error: cap")  # above x2
    assert ans(3, [day, ref0 * 79 // 100, ref0 * 79 // 100, ref0]).startswith("error: cap")     # below x0.8
    assert ans(3, [day, 90_000, 72_000, 180_000]) == "applied"                              # x1.8: inside the ratchet, no trade at all
    ref, floor, ceil, held = w["Exchange"].get("getMarket").split("|")[:4]
    assert (Decimal(ref), Decimal(floor), Decimal(ceil), int(held)) == (Decimal("0.09"), Decimal("0.072"), Decimal("0.18"), day)
    clock.advance(days=1)
    assert ans(3, [day + 1, 190_000, 190_000, 200_000]).startswith("error: cap")           # x2.1 of 0.09 in a day
    assert ans(3, [day + 1, 180_000, 180_000, 190_000]) == "applied"                        # x2 exactly
    w.check(settled=False)


def test_mint_conflict_stops_orders_relayers_pause_token(deploy, clock):
    """§3.3 item 33 (D16): a second Mint hash for a minted deposit reaches T members (`reportMintSigs`): Mint enters `mismatch`, refuses
    `paused` the next mint and issues no order. Token no longer pauses by itself: two distinct relayers pause it fully (small burns stop)
    for 72 hours, each at most once per 7 days, and a third distinct relayer renews it after the 72 hours."""
    w = World(deploy, clock)
    did = w.vault.deposit(ALICE, 100)
    w.vault.deposit(ALICE, 300)
    w.settle()
    assert w["Mint"].get("getMismatch") == ""
    other = Fact("Mint", [did, ALICE, 250 * U, 0, w.vault.deposits[did]["tx"]], "", ("Mint",), 0, (did,))
    cert = w.sim.cert(other, "Mint", count=3)                                          # T = 3 members sign other data
    assert w["Mint"].ok(w.b.submitter, "reportMintSigs", *w.sim.mint_args(other, cert)) == "mismatch"
    assert w["Mint"].get("getMismatch").startswith(f"{did}|")
    late = w.vault.deposit(BOB, 100)
    log = w.settle(settled=False)
    assert any(x.startswith(f"Mint {late} -> Mint: error: paused") for x in log), log
    assert w["Mint"].get("getOrder", cm.L(late)) == "" and w.balance(BOB) == 0
    nodes = [r.node for r in w.b.relayers]
    assert w["Token"].ok(nodes[0], "pause", cm.S("mint-mismatch")) == "paused"
    w["Token"].ok(ALICE, "burnForEvm", cm.D("10"), cm.S(EVM))                          # single level: small burns go on
    t0 = clock.now
    assert w["Token"].ok(nodes[1], "pause", cm.S("confirmed")) == "full"
    w["Token"].fails(ALICE, "burnForEvm", cm.D("10"), cm.S(EVM), prefix="paused")      # full: they stop
    w["Token"].fails(nodes[0], "pause", cm.S("again"), prefix="state")                  # once per episode
    clock.advance(hours=72)
    assert w["Token"].get("getPause").split("|")[0] == "2"                              # expired, no call since: as at the last
    w["Token"].ok(ALICE, "burnForEvm", cm.D("10"), cm.S(EVM))                          # the full level expired
    assert w["Token"].get("getPause").split("|")[0] == "1"
    assert w["Token"].ok(nodes[2], "pause", cm.S("renew")) == "full"                    # a third distinct relayer renews it
    assert int(w["Token"].get("getPause").split("|")[5]) == clock.now + 72 * HOUR
    w["Token"].fails(ALICE, "burnForEvm", cm.D("10"), cm.S(EVM), prefix="paused")
    assert w["Mint"].get("getMismatch") != "" and w["Mint"].get("getOrder", cm.L(late)) == ""   # mints still stopped
    w.settle(settled=False)


def coalition_world(deploy, clock, n, colluders):
    w = World(deploy, clock, n=n, faults=Faults(colluders=list(colluders)), patches=BIG if n > 8 else None)
    w.settle()
    clock.advance(seconds=200)
    return w


def test_coalition_withholds_false_claim_n7_bonds_frozen(deploy, clock):
    """§3.3 item 25 (table row N = 7): four of seven (T) sign false claims, which anyone proves in Custody, and withhold the FalseClaim: the
    three honest relayers are one short of the majority of four, so no bond is confiscated, and Custody keeps the records. The leaver of
    the coalition cannot release its bond: the honest relayers sign no BondClear (Custody holds a false-claim record of its key), and the
    coalition members left in the copy (3 of 6, `ceil(2N/3)` = 4; 4 of the original 7 against 5) are below two thirds."""
    w = coalition_world(deploy, clock, 7, range(4))
    coal = w.b.relayers[:4]
    for i, r in enumerate(coal):
        prove_junk(w, r.keys[0], offset=64 + i)
    log = w.settle(settled=False)
    assert [x for x in log if x.startswith("FalseClaim") and "error: signature" in x], log
    assert not [x for x in log if x.startswith("FalseClaim") and x.endswith(": applied")]
    assert all(w.bond(r)["slashId"] == "-1" for r in coal) and lag(w, "falseClaims") == "lag 4"
    assert all(w["Custody"].get("getFalseClaimOf", cm.S(r.signer(0))) != "" for r in coal)      # the record stays public
    assert 4 < -(-2 * 7 // 3) == 5
    leaver = coal[0]
    w.leave(leaver)
    w.settle(settled=False)
    clock.advance(hours=1)
    w.settle(settled=False)
    log = w.advance(days=30, hours=2)
    assert not any(x.startswith("BondClear") for x in log), [x for x in log if x.startswith("BondClear")]   # honest relayers sign none
    f = Fact("BondClear", [certs.b58decode(leaver.b58), 1,
                           -(-(max(int(w.bond(leaver)["exitAt"]), int(w.bond(leaver)["removedAt"])) + 30 * DAY) // HOUR) * HOUR],
             "", ("Bonds",), 3, (leaver.b58, 1))
    ans = raw_relay(w, "Bonds", w.sim.cert(f, "Bonds", only=[1, 2, 3]))                  # all the coalition left in the copy
    assert ans.startswith("error: signature"), ans
    w["Bonds"].fails(leaver.node, "withdrawBond", prefix="state")
    assert w.bond(leaver)["bondCs"].startswith("100000")


def test_coalition_n15_honest_majority_applies_false_claim(deploy, clock):
    """§3.3 item 25 (table row N = 15): seven colluders (T) withhold their FalseClaim, but the eight honest relayers are the majority
    of fifteen: Bonds slashes the key's wallet, the Slashed reaches Registry and Gov."""
    w = coalition_world(deploy, clock, 15, range(7))
    r = w.b.relayers[0]
    prove_junk(w, r.keys[0])
    log = w.settle()
    assert "FalseClaim 0 -> Bonds: applied" in log and "Slashed 0 -> Registry: applied" in log, log[-6:]
    assert w.bond(r)["slashId"] == "0"


def test_false_claim_n14_gap(deploy, clock):
    """§3.3 item 25 (table row N = 14, the one gap): seven colluders withhold, the seven honest relayers are below the majority of
    eight and the FalseClaim is refused `signature`; one signature more (a single defector) and it applies. Facts at T = 7 still flow."""
    w = coalition_world(deploy, clock, 14, range(7))
    r = w.b.relayers[0]
    prove_junk(w, r.keys[0])
    log = w.settle(settled=False)
    assert any(x.startswith("FalseClaim 0 -> Bonds: error: signature") for x in log), log
    assert w.bond(r)["slashId"] == "-1" and lag(w, "falseClaims") == "lag 1"
    clock.advance(hours=1)
    assert any(x.startswith("VaultView") and x.endswith(": applied") for x in w.sim.pump())     # T = 7: the honest seven reach it
    f = w.sim.known[("FalseClaim", "0")]
    assert raw_relay(w, "Bonds", w.sim.cert(f, "Bonds", only=list(range(6, 14)))) == "applied"     # one colluder defects: 7 + 1 = 8
    assert w.bond(r)["slashId"] == "0"


def fabricated_world(deploy, clock, n, colluders):
    """A world where only the colluders sign (the honest relayers are silent) and a FalseClaim for the last relayer's key, which Custody
    never recorded, is certified, slashed, relayed to Registry and Gov, and appealed by the victim."""
    w = World(deploy, clock, n=n)
    w.sim.silent = set(range(n)) - set(colluders)
    w.settle()
    victim = w.b.relayers[n - 1]
    w.sim.inject(Fact("FalseClaim", [0, victim.signer(0), 0, b"\x11" * 32, PROVER, clock.now], "", ("Bonds",)))
    log = w.settle(alarms=("falseClaims",))
    assert "FalseClaim 0 -> Bonds: applied" in log and w.sim.fabricated_slashes() == [0]
    w.advance(days=2)
    w["Bonds"].ok(victim.node, "appeal", cm.L(0), cm.S(EVIDENCE))
    return w, victim, clock.now


def uphold_vote(w, colluders):
    gov = w["Gov"]
    n = len(w.b.relayers)
    assert json.loads(gov.get("getState"))["n"] == n - 1, "Gov's copy kept the victim: the vote would pass or fail vacuously"
    nodes = [r.node for r in w.b.relayers]
    pid = gov.ok(nodes[0], "propose", cm.S("reserve"), cm.S("0"), cm.S("uphold"))
    for i in colluders:
        gov.ok(nodes[i], "vote", cm.L(pid), cm.B(True))
    w.advance(hours=14 * 24)
    return pid


@pytest.mark.parametrize("n", [3, 7])
def test_majority_fabricated_false_claim_two_thirds_upholds_bounded_by_reserve(n, deploy, clock):
    """§3.3 item 38 (H-1, option (b)): a colluding majority certifies a FalseClaim Custody never recorded and the victim appeals. At
    N = 3 two colluders are the two thirds: they uphold the slash and, past the pooling date, pay themselves a reimburse, at most what the
    reserve holds (a list of 150,000 CS pays at most the reserve). At N = 7 four colluders are a majority but below five: the `uphold`
    does not pass and 60 days after the appeal anyone returns the whole bond."""
    if n == 3:                                                                         # the coalition is the two thirds
        n3(deploy, clock)
    else:
        n7(deploy, clock)


def n3(deploy, clock):
    w, victim, appeal_at = fabricated_world(deploy, clock, 3, [0, 1])
    pid = uphold_vote(w, [0, 1])
    assert w["Gov"].ok(w.b.submitter, "execute", cm.L(pid)) == "executed"
    up_at = clock.now
    w.sim.pump()
    assert w["Bonds"].get("getSlash", cm.L(0)).split("|")[12] == "1"                    # upheld
    clock.set(up_at + 91 * DAY)                                                        # 90 days after the uphold: pooled
    w.sim.pump()
    thief = cm.key("m-thief")

    def reimburse(amount):
        payee = f"{cm.b58(thief)}:{amount}.000000"
        listing = "reimburse|0x" + certs.payload_hash(payee).hex()
        rid = w.govern("reserve", "pool", listing, attach=payee, proposer=0, votes=2)
        return rid, [x for x in w.sim.pump() if x.startswith(f"Decision {rid} -> Bonds")]

    # a list above the free reserve (the 100,000 CS less the prover's unpaid tenth) is refused when it arrives
    over, lines = reimburse(100_000)
    assert lines == [f"Decision {over} -> Bonds: error: cap: reserve"], lines
    w.advance(days=21, hours=2)                                                        # the `pool` key stays locked 21 d + 1 h after a pass
    rid, lines = reimburse(90_000)                                                     # the whole free reserve is the most it can take
    assert lines and not any("error" in x for x in lines), lines
    w.advance(days=7)
    w.sim.pump()
    res = w["Bonds"].call(w.b.submitter, "payReserve", cm.L(rid), cm.I(0))
    assert res["ok"], res.get("error")
    assert emitted(res) == [(cm.b58(thief), Decimal(90_000))]
    w.advance(days=21, hours=2)
    rid2, lines = reimburse(1)                                                         # and then nothing is free
    assert lines == [f"Decision {rid2} -> Bonds: error: cap: reserve"], lines


def n7(deploy, clock):
    w, victim, appeal_at = fabricated_world(deploy, clock, 7, [0, 1, 2, 3])
    pid = uphold_vote(w, [0, 1, 2, 3])
    res = w["Gov"].call(w.b.submitter, "execute", cm.L(pid))
    assert not res["ok"], "four of seven reached the two thirds of the uphold"
    assert w["Bonds"].get("getSlash", cm.L(0)).split("|")[12] == "0"
    clock.set(appeal_at + 60 * DAY - 1)
    w["Bonds"].fails(PROVER, "returnSlash", cm.L(0), prefix="time")
    clock.advance(ms=1)
    res = w["Bonds"].call(PROVER, "returnSlash", cm.L(0))
    assert res["ok"] and emitted(res) == [(cm.b58(victim.ret), Decimal(100_000))]


def test_delayed_two_thirds_attack_over_the_shrunk_copy_is_refused(deploy, clock):
    """Final review C-2 (closes the parked delayed attack): four of seven colluders certify a fabricated FalseClaim, Registry drops the
    victim and every copy (Bonds' too: N = 6) follows, the victim appeals within a week, and the four sign the kind-12 `uphold` certificate
    themselves (Bonds counts only its own copy and Gov is not asked). Two thirds of 6 is four, which they hold; Bonds now counts the
    slashed ex-member whose bond it still holds, so the bar is two thirds of 7 = five: refused `signature`, the slash stays under appeal
    and the whole bond returns 60 days after the appeal. With a fifth signature (an honest relayer defecting) it applies."""
    w, victim, appeal_at = fabricated_world(deploy, clock, 7, [0, 1, 2, 3])
    assert w["Bonds"].get("getSignerSet", cm.L(-1)).split("|")[0] != "0" and w.bond(victim)["slashId"] == "0"
    w.advance(days=5)
    f = Fact("Decision", [900, 12, 1, certs.payload_hash("0"), certs.payload_hash("uphold"), clock.now], "0|uphold", ("Bonds",), 3, (900,))
    ans = raw_relay(w, "Bonds", w.sim.cert(f, "Bonds", only=[0, 1, 2, 3]))
    assert ans.startswith("error: signature"), ans
    assert w["Bonds"].get("getSlash", cm.L(0)).split("|")[12] == "0"
    clock.set(appeal_at + 60 * DAY)
    res = w["Bonds"].call(PROVER, "returnSlash", cm.L(0))
    assert res["ok"] and emitted(res) == [(cm.b58(victim.ret), Decimal(100_000))]


def test_t_signers_cannot_install_their_own_signer_set_in_a_copy(deploy, clock):
    """Final review C-3: with 14 relayers T is 7 but a majority is 8. Seven colluders sign a SignerSet nonce + 1 that lists only themselves
    and relay it to Bonds' copy and to Token's: both refuse `signature`, the copies keep their 14 members. Eight (a majority) are accepted."""
    w = coalition_world(deploy, clock, 14, [])
    colluders = w.b.relayers[:7]
    ms = [r.member() for r in colluders]
    for target in ("Bonds", "Token"):
        nonce = int(w[target].get("getSignerSet", cm.L(-1)).split("|")[0]) + 1
        f = Fact("SignerSet", [nonce, True], certs.members_text(ms), (target,), 0, (nonce,))
        ans = raw_relay(w, target, w.sim.cert(f, target, count=7, only=range(7)))
        assert ans.startswith("error: signature"), (target, ans)
        assert w[target].get("getSignerSet", cm.L(-1)).split("|")[0] == str(nonce - 1)
        assert len(w[target].get("getSignerSet", cm.L(-1)).split("|")[2].split(",")) == 14
    f = Fact("SignerSet", [nonce, True], certs.members_text(ms), ("Token",), 0, (nonce,))
    ans = raw_relay(w, "Token", w.sim.cert(f, "Token", count=8, only=range(8)))
    assert ans == "applied", ans
