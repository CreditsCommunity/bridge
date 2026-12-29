"""Slashing and release across the ten contracts (plan Task 34; spec §3.3 items 25, 32 and 38, §5.6.3-§5.6.4, §8.8): a false
signature proved in Custody and its FalseClaim to Bonds, the Slashed to Registry and Gov, the appeal in Bonds; a fabricated
false claim caught by the reverse check; a leaver's bond released by BondClear."""
import json
from decimal import Decimal

import sys, pathlib
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "custody"))
import cenv
import contract as cm
from relay.world import World

DAY = 86_400_000
U = 10 ** 6
ALICE = cm.key("m-alice")
PROVER = cm.key("m-prover")
EVM = "0x" + "22" * 20
EVIDENCE = "0x" + "ab" * 32
BOND = Decimal(100_000)


def emitted(r):
    return [(cm.b58(t) if isinstance(t, (bytes, bytearray)) else t, Decimal(i) + Decimal(f) / Decimal(10 ** 18))
            for _, t, i, f in r.get("emitted") or []]


def withdrawal(w, amount=50):
    """Alice funded and burning `amount`: the withdrawal id once Custody holds its record."""
    w.vault.deposit(ALICE, 200)
    w.settle()
    wid = w["Token"].ok(ALICE, "burnForEvm", cm.D(str(amount)), cm.S(EVM))
    w.settle()
    w.clock.advance(seconds=200)                              # proofDepth: a claim against a younger record is not false yet
    return wid


def prove(w, who, key, wid, amount):
    """`who` proves that `key` signed a claim of `amount` csUSDC for withdrawal wid (Custody's record says otherwise)."""
    sig = cenv.claim_sig(key, wid, 0, EVM, amount * U)
    return w["Custody"].ok(who, "proveFalseSignature", *cenv.prove_args(wid, 0, EVM, amount * U, sig))


def rid_of(w, r):
    return next(i for i in range(len(w.b.relayers)) if json.loads(w["Registry"].get("getRelayer", cm.L(i)))["nodeWallet"] == r.b58)


def bond(w, r):
    t = w["Bonds"].get("getBond", cm.S(r.b58))
    return dict(zip(w.sim.BOND_FIELDS, t.split("|"))) if t else {}


def test_proof_false_claim_slash_then_slashed_to_registry_and_gov_appeal_in_bonds(deploy, clock):
    """§3.3 item 25: relayer 4's key signed a claim the withdrawal's record does not support; anyone proves it in Custody
    (the FalseClaim, public at once), the relayers carry it to Bonds at a majority (the bond moves into the reserve: one slash),
    the Slashed goes to Registry (status Slashed, out of the next set, relayed to the nine copies and the vault) and to Gov
    (the reserve record); the slashed operator appeals in Bonds and the members vote `uphold`: the bond is not returned."""
    w = World(deploy, clock)
    wid = withdrawal(w)
    r = w.b.relayers[4]
    fid = prove(w, PROVER, r.keys[0], wid, 500)
    assert w["Custody"].get("getFalseClaim", cm.L(fid)).split("|")[1] == r.signer(0)
    log = w.settle()
    assert f"FalseClaim {fid} -> Bonds: applied" in log
    assert "Slashed 0 -> Registry: applied" in log and "Slashed 0 -> Gov: applied" in log
    b = bond(w, r)
    assert b["slashId"] == "0"
    slash = dict(zip("slashId nodeWallet signer slashedAt prover reserveCs left share paid falseId appealAt evidence upheld".split(),
                     w["Bonds"].get("getSlash", cm.L(0)).split("|")))
    assert slash["nodeWallet"] == r.b58 and slash["prover"] == cm.b58(PROVER) and Decimal(slash["reserveCs"]) == BOND
    assert Decimal(slash["share"]) == Decimal(10_000)                       # the prover's 10 %, earmarked
    reg = json.loads(w["Registry"].get("getRelayer", cm.L(rid_of(w, r))))
    assert reg["status"] == "Slashed" and reg["slashId"] == 0
    assert r.signer(0) not in json.loads(w["Registry"].get("getSignerSet", cm.L(-1)))["signers"]
    assert json.loads(w["Registry"].get("getSignerSet", cm.L(-1)))["nonce"] == 1        # the next set, in every copy and the vault
    assert w.vault.signer_nonce == 1
    assert json.loads(w["Gov"].get("getSlash", cm.L(0)))["nodeWallet"] == r.b58
    # the appeal in Bonds (the slashed node wallet itself, within 30 days), then the vote: uphold
    w.advance(days=3)
    w["Bonds"].ok(r.node, "appeal", cm.L(0), cm.S(EVIDENCE))
    pid = w.govern("reserve", "0", "uphold", wait=True)
    log = w.settle()
    assert f"Decision {pid} -> Bonds: applied" in log
    assert w["Bonds"].get("getSlash", cm.L(0)).split("|")[12] == "1"                    # upheld
    w.advance(days=61)
    w.settle()
    w["Bonds"].fails(PROVER, "returnSlash", cm.L(0), prefix="state")


def test_fabricated_false_claim_reverse_check_and_return_after_60_days(deploy, clock):
    """§3.3 item 38: a majority certifies a FalseClaim Custody never recorded (the harm is bounded by the reserve): the reverse
    check finds a slash with no record in Custody, the honest members never vote `uphold`, the victim appeals in Bonds and 60
    days after the appeal anyone returns the whole bond to its csReturn."""
    from relay.sim import Fact
    w = World(deploy, clock)
    victim = w.b.relayers[4]
    assert w.sim.fabricated_slashes() == []
    w.sim.inject(Fact("FalseClaim", [0, victim.signer(0), 0, b"\x11" * 32, PROVER, clock.now], "", ("Bonds",)))
    log = w.settle(alarms=("falseClaims",))                  # Bonds holds a false claim Custody does not: the alarm is the point
    assert "FalseClaim 0 -> Bonds: applied" in log and "Slashed 0 -> Registry: applied" in log
    assert w["Custody"].get("getFalseClaim", cm.L(0)) == ""                              # Custody holds no such record
    assert w.sim.fabricated_slashes() == [0]
    t0 = clock.now
    w.advance(days=2)
    w["Bonds"].ok(victim.node, "appeal", cm.L(0), cm.S(EVIDENCE))
    appeal_at = clock.now
    w["Bonds"].fails(PROVER, "returnSlash", cm.L(0), prefix="time")
    w.advance(days=59)
    clock.set(appeal_at + 60 * DAY - 1)
    w["Bonds"].fails(PROVER, "returnSlash", cm.L(0), prefix="time")
    clock.advance(ms=1)
    res = w["Bonds"].call(PROVER, "returnSlash", cm.L(0))
    assert res["ok"] and emitted(res) == [(cm.b58(victim.ret), BOND)]
    w.settle(alarms=("falseClaims",))


def test_leaver_bond_by_bond_clear(deploy, clock):
    """§3.3 item 32: relayer 4 leaves (Registry `leave` and Bonds `leaveBond`, one Leave signature); the next set drops it in the
    nine copies and the vault, the vault view shows it, and 30 days later the relayers' reading signs the BondClear at two
    thirds; before it `withdrawBond` is refused, after it the bond goes to its csReturn."""
    w = World(deploy, clock)
    r = w.b.relayers[4]
    rid = rid_of(w, r)
    nonce = json.loads(w["Registry"].get("getRelayer", cm.L(rid)))["bindNonce"]
    sig = w.b.reg_env.leave_sig(r, nonce)
    w["Registry"].ok(r.node, "leave", cm.S(sig))
    w["Bonds"].ok(w.b.submitter, "leaveBond", cm.S(r.b58), cm.L(nonce), cm.S(sig))
    log = w.settle()
    assert "SignerSet 1 -> Bonds: applied" in log and w.vault.signer_nonce == 1
    clock.advance(hours=1)
    log = w.settle()                                         # the vault view shows signerNonce 1: removedFromVaultAt
    assert int(bond(w, r)["removedAt"]) > 0 and bond(w, r)["exitNonce"] == "1"
    assert not any(x.startswith("BondClear") for x in log)
    w["Bonds"].fails(r.node, "withdrawBond", prefix="time")
    log = w.advance(days=29)
    assert not any(x.startswith("BondClear") for x in log)                              # `at` is not yet reached
    log = w.advance(days=1, hours=2)
    assert f"BondClear {r.b58}:1 -> Bonds: applied" in log
    w.settle()
    res = w["Bonds"].call(r.node, "withdrawBond")
    assert res["ok"] and emitted(res) == [(cm.b58(r.ret), BOND)]
    w.settle()
