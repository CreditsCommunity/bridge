"""Bounds builder of CsUsdcExchange (plan Task 11; spec §5.11, §12.1): every bounded structure at its bound through
public calls, and every method and getter timed at that state on both executors.

The state at the bounds: a copy of 64 members (a genesis of 16 founders, since a set 0 of 64 does not fit the 4,096 B
payload of Genesis, then SignerSet 1 with the 64); 768 claims of 1 CS and 256 payout claims (buys stop at 768, the last 256 slots are for rewards, I-2; kind-1 credits at
0.000001, one per wallet, each with one maker debit: 512 debit records kept, 256 applied credits, the 24-hour
window); a full book of 1,000 asks (999 of 10 CS at 0.000001 and the feeder ask at 0.000002, the worst); four open
epochs with slices in their pots and 256 payout entries (four parts of 64 wallets for epoch 0, paid into the 256 reserved
claim slots); three days of accumulators; four channel ends and two snapshots.

Timed (spec §5.11 bounds, the brief of Task 11): `relay ExchangeCredit` filling 50 asks at 0.000001; a slice of 25
fills; `relay Payout` of 64 wallets; `relay BandDay` with 33 and 64 signatures; `relay SignerSet` (nonce 2) with 43 and 64
signatures; `deliverCs` removing a claim (and `claimCs`); `payable ask` evicting the worst ask of the full book;
`cancelAsk`; every getter.
"""
import os
import sys

import certs
import contract as cm
from bounds import Answer, Call, Refused

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "harness", "exchange"))
import xenv  # noqa: E402

N = 64
MAJORITY = N // 2 + 1                       # 33
MAX_CLAIMS = 1024                           # CsClaims.MAX
MAX_ASKS = 1000                             # Book.MAX_ASKS
PER_WALLET = 20                             # Book.MAX_PER_WALLET
PENDING_PARTS = 4                           # 4 × 64 = Pots.MAX_PENDING
DAY = 86_400_000
EPOCH = 7 * DAY
# the synthetic worst case of unit/exchange/StateBudgetTest (202,828 B with the applied hashes, revision 9.22) with a
# little room
state_target = 204_000

FOUNDERS = 16
KEYS = certs.make_keys(N, "xb-member")
MEMBERS = xenv.members(KEYS)
SET0 = "0x" + certs.struct_hash("SignerSet", certs.signer_set_values(0, MEMBERS[:FOUNDERS], False)).hex()
consts = xenv.consts_for(SET0)
SIGNER0 = certs.TestSigner(KEYS[:FOUNDERS], chain_id=137, bridge=xenv.REG, vault=xenv.VAULT)
SIGNER = certs.TestSigner(KEYS, chain_id=137, bridge=xenv.REG, vault=xenv.VAULT)
RELAYER = cm.key("xb-relayer")
FIRST = list(range(MAJORITY))
_s = {}


def claim(i):
    return cm.key(f"xb-claim-{i}")


def maker(i):
    return cm.key(f"xb-maker-{i}")


def payee(i):
    return cm.key(f"xb-payee-{i}")


def args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def relay(env, cert):
    return env.ok(RELAYER, "relay", *args(cert))


def credit_cert(cid, kind, wallet, units, signers=FIRST):
    return SIGNER.cert("ExchangeCredit", [cid, kind, wallet, units, 0], signers=signers)


def payout_cert(epoch, part, wallets, signers=tuple(range(7))):
    p = ",".join(f"{cm.b58(w)}:1000000" for w in sorted(wallets))
    return SIGNER.cert("Payout", [epoch, part, None], p, signers=None if signers is None else list(signers))


def sizes(env):
    if env.small:
        return {"claims": 64, "asks": 100, "parts": 1}
    return {"claims": MAX_CLAIMS, "asks": MAX_ASKS, "parts": PENDING_PARTS}


def build_max(env):
    n = sizes(env)
    clock = env.clock
    clock.set(max(clock.now, xenv.T0))
    _s["g"] = clock.now // DAY
    relay(env, xenv.genesis_cert(SIGNER0, MEMBERS[:FOUNDERS], SET0, price=1))      # band [0.000001, 0.000002]
    assert relay(env, SIGNER0.signer_set(1, MEMBERS, signers=list(range(9)))) == "applied"
    # the feeder ask (the worst of the book, at 0.000002) owned by claim 0, then one claim of 1 CS per wallet
    env.ok(claim(0), "payable", env.D("100000"), env.h.v_bytes(b"ask|0.000002"))
    cid = 0
    for i in range(n["claims"]):
        relay(env, credit_cert(cid, 1, claim(i), 2))                   # 2 units at 0.000002: 1 CS, exempt
        cid += 1
    # the book: 999 asks of 10 CS at 0.000001 (20 per maker wallet)
    for i in range(n["asks"] - 1):
        env.ok(maker(i // PER_WALLET), "payable", env.D("10"), env.h.v_bytes(b"ask|0.000001"))
    # epochs 0..3 with a slice each; the parts of epoch 0 fill the reserved claim slots
    for e in range(4):
        clock.set(max(clock.now, xenv.T0 + e * EPOCH + DAY))
        relay(env, credit_cert(cid, 2, b"\0" * 32, 1))                  # 1 CS of the first ask into pot e
        cid += 1
        if e == 1:
            for part in range(n["parts"]):
                if part == n["parts"] - 1:
                    env.save("payout")
                    _s["payout"] = (part, [payee(64 * part + k) for k in range(64)])
                relay(env, payout_cert(0, part, [payee(64 * part + k) for k in range(64)]))
    _s["cid"] = cid
    _s["full"] = not env.small
    assert env.get("getBounds").split("|")[4] == "4/4"


def many_call(label, cs, expect, state="max"):
    text = "\n".join(f"{c.fields}#{c.sigs}" for c in cs)
    return Call(label, RELAYER, "relayMany", (cm.S("ExchangeCredit"), cm.S(text)), Answer("\n".join(expect)), state=state)


def batch_calls(env, out):
    """relayMany (spec §5.4), 64 signatures in one call. 16 entries of 4 signatures apply only on a copy of at most 7:
    the state "seven" is the state at the bounds after a SignerSet of seven. There 14 credits of 2 fills, one of 19 and
    one of 50: 97 fills, all applied."""
    cid = _s["cid"]
    out.append(many_call("relayMany ExchangeCredit, 1 entry of 64 signatures, 50 fills",
                         [credit_cert(cid, 0, claim(1), 1_000_000, signers=None)], ["applied"]))
    out.append(many_call("relayMany ExchangeCredit, 16 entries of 4 signatures, below the majority",
                         [credit_cert(cid + i, 1, claim(i), 10, signers=list(range(4))) for i in range(16)],
                         ["signature"] * 16))
    assert relay(env, SIGNER.signer_set(2, MEMBERS[:7], signers=FIRST)) == "applied"
    env.save("seven")
    seven = certs.TestSigner(KEYS[:7], chain_id=137, bridge=xenv.REG, vault=xenv.VAULT)
    amounts = [10] * 14 + [180, 500]
    out.append(many_call("relayMany ExchangeCredit, 16 entries of 4 signatures, 97 fills",
                         [seven.cert("ExchangeCredit", [cid + i, 1, claim(i), a, 0], signers=list(range(4)))
                          for i, a in enumerate(amounts)], ["applied"] * 16, state="seven"))


def calls(env):
    n = sizes(env)
    full = _s["full"]
    cid = _s["cid"]
    today = env.clock.now // DAY
    band = [today, 1, 1, 2]
    nxt = [m for m in MEMBERS]
    part, wallets = _s["payout"]
    getters = [("getState", ()), ("getBounds", ()), ("getAccounts", ()), ("getParams", ()), ("getMarket", ()), ("getBand", ()),
               ("getCreditWindow", ()), ("getSnapshot", ()), ("getChannels", ()), ("getGenesis", ()),
               ("getNextDebitId", ()), ("getEpoch", ()), ("getAsks", (env.I(100),)), ("getAsk", (env.L(500),)),
               ("getAsksFrom", (env.I(0), env.I(100))), ("getAsksFrom", (env.I(900), env.I(100))),
               ("getClaims", (env.I(924), env.I(100))), ("getCsClaimable", (env.S(cm.b58(claim(7))),)),
               ("getDebitsFrom", (env.L(cid - 150), env.I(100))), ("getDebit", (env.L(cid - 5),)),
               ("getCreditApplied", (env.L(cid - 5),)), ("getApplied", (env.L(cid - 256), env.I(256))), ("getPot", (env.L(0),)), ("getBandDay", (env.L(today),)),
               ("getSignerSet", (env.L(0),)), ("getCertDone", (env.S("Payout"), env.S("0:0"))),
               ("getCertDone", (env.S("BandDay"), env.S(str(today))))]
    out = [
        Call("relay ExchangeCredit, 50 fills at 0.000001", RELAYER, "relay",
             args(credit_cert(cid, 0, claim(1), 1_000_000)), Answer("applied")),
        Call("relay ExchangeCredit, a slice of 25 fills", RELAYER, "relay",
             args(credit_cert(cid, 2, b"\0" * 32, 1_000_000)), Answer("applied")),
        Call("relay ExchangeCredit, 64 signatures", RELAYER, "relay",
             args(credit_cert(cid, 0, claim(1), 1_000_000, signers=None)), Answer("applied")),
        Call("relay Payout, 64 wallets, 64 signatures", RELAYER, "relay", args(payout_cert(0, part, wallets, None)),
             Answer("applied"), state="payout"),
        Call("relay Payout, retry of 64 pending", RELAYER, "relay", args(payout_cert(0, 0, [payee(k) for k in range(64)])),
             Refused("done: part paid")),
        Call("relay BandDay, 33 signatures", RELAYER, "relay", args(SIGNER.cert("BandDay", band, signers=FIRST)),
             Answer("applied")),
        Call("relay BandDay, 64 signatures", RELAYER, "relay", args(SIGNER.cert("BandDay", band)), Answer("applied")),
        Call("relay SignerSet, 43 signatures", RELAYER, "relay", args(SIGNER.signer_set(2, nxt, signers=list(range(43)))),
             Answer("applied")),
        Call("relay SignerSet, 64 signatures", RELAYER, "relay", args(SIGNER.signer_set(2, nxt)), Answer("applied")),
        Call("deliverCs, the claim removed", RELAYER, "deliverCs", (env.S(cm.b58(claim(5))),), Answer(0)),
        Call("claimCs", claim(6), "claimCs", (), Answer(0)),
        Call("payable ask evicting the worst" if full else "payable ask", maker(999), "payable",
             (env.D("10"), env.h.v_bytes(b"ask|0.000001")), Answer(f"ask {n['asks'] + 1}")),
        Call("cancelAsk (the feeder, to its claim)", claim(0), "cancelAsk", (env.L(1),), Answer(0)),
        Call("relay ExchangeCredit, a new claim without a slot" if full else "relay ExchangeCredit, a new claim",
             RELAYER, "relay", args(credit_cert(cid, 0, cm.key("xb-new"), 1_000_000)), Answer("applied")),
    ]
    for g, a in getters:
        out.append(Call(f"{g}", None, g, a, Answer(env.get(g, *a))))
    hundred = env.S(",".join(str(cid - 1 - i) for i in range(min(100, cid))))
    keys = (env.S("ExchangeCredit"), hundred)
    out.append(Call("getCertsDone, 100 keys", None, "getCertsDone", keys, Answer(env.get("getCertsDone", *keys))))
    batch_calls(env, out)
    return out
