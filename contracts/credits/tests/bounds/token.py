"""Bounds builder of CsUsdcToken (plan Task 19; spec §5.5, §5.10, §5.11, §12.1): every bounded structure a public call
can reach, at its bound, and the methods and getters timed at that state on both executors.

The state at the bounds ("max"):
- a copy of 64 members (genesis of 3 founders; a rotation of 3-member sets, then SignerSet nonce N with the 64);
- HOLDER_CAP holders (22,000: a whale funded by one mint order, then a transfer of 1 csUSDC to each);
- 512 allowances (26 holders, up to 20 spenders each); 512 burn requests (the ring full);
- 1,024 open credits and 511 settled ones kept: 1,023 conversions of mint orders stay open; 512 more are each created and
  settled by one debit (ExchangeDebits, kind 1 to the whale); the 1,024th open credit is the last order of the window;
- the mint-order window of 256 over depositId with its first id unapplied (the other 255 applied);
- the flag table at its 128 entries (128 distinct node wallets, one unfounded pause each, rotated through 3-member sets),
  the cooldown table with 64 pausers of the full pause (state "paused": an open full episode of 63 pausers and 42
  unfounded approvals); the episode is then ended unfounded: 63 bans and 63 flags waiting for room;
- seven channel ends and two snapshots;
- one parked bucket (256 rows of 0.01, then the table refilled), and at "max" 256 more rows of 0.01, so every `relay`
  `relayMany` and `unpark` timed there also parks (not --small: the park needs 256 rows).
Not reachable through public calls: 8,192 roots and 4 lists (harness/token/test_parking.py splices them), 16 pending decisions of 1,280 characters, 256 decision subjects and 64 voided
ids need a shortfall, which needs a bug (spec §5.5.2): they are in the synthetic StateBudgetTest worst case and in the
harness builds that inject the bug, not here. The reachable pending decisions (a raise of each param) are left pending.
Derived states: "room" (one credit slot free, before the last order of the window) and "paused".

Timed: `relay MintOrder` with a conversion (a slot free at "room", folded into the net at "max"); `relay ExchangeDebits` of 64
debits; `toExchange` (at "room"; refused `limit` at "max"); `burnForEvm`; a transfer to a new holder at the cap and to an
existing one; `relay SignerSet` with 43 and 64 signatures; `relayMany` of 9 orders of 7 signatures and of one of 64; `unpark`; `pause` and `approveUnpause` (at "paused"); every getter.
"""
import os
import sys

import certs
import contract as cm
from bounds import Answer, Call, Refused

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "harness", "token"))
import tenv  # noqa: E402

SMALL = "--small" in sys.argv
N = 64
MAX_OPEN = 1024
HOLDERS = 40 if SMALL else 22_000                 # = HOLDER_CAP of the build (the manifest default, 22,000)
FLAGS = 6 if SMALL else 128
BURNS = 16 if SMALL else 512
ALLOWANCES = 60 if SMALL else 512
CHURN = 8 if SMALL else 512                       # credits created and settled (kept)
PARK = 256                                        # rows of one parking
OPEN = 40 if SMALL else MAX_OPEN                  # open credits at the end
DAY = 86_400_000
# the synthetic worst case of unit/token/StateBudgetTest (1,526,914 B with parking and the applied hashes, revision 9.22)
# with a little room
state_target = 1_528_000
EVM = "0x" + "11" * 20
RELAYER = cm.key("tb-relayer")
WHALE = cm.key("tb-whale")
_s = {}


def make(i):
    keys = certs.make_keys(1, f"tb-key-{i}")
    return keys[0], certs.Member(keys[0].address.lower(), cm.key(f"tb-node-{i}"),
                                 "0x" + certs.keccak(text=f"tb-evm-{i}")[:20].hex())


def group(first, n):
    ks, ms = zip(*(make(i) for i in range(first, first + n)))
    return list(ks), list(ms)


def signer(keys):
    return certs.TestSigner(keys, chain_id=137, bridge=tenv.REG, vault=tenv.VAULT)


K0, M0 = group(0, 3)
SET0 = "0x" + certs.struct_hash("SignerSet", certs.signer_set_values(0, M0, False)).hex()
consts = tenv.consts_for(SET0, HOLDER_CAP=str(HOLDERS)) if SMALL else tenv.consts_for(SET0)


def holder(i):
    return cm.key(f"tb-h-{i}")


def args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def relay(env, cert):
    return env.ok(RELAYER, "relay", *args(cert))


class Ctx:
    """The current copy: its keys, members, signer and nonce, and the counters of the build."""

    def __init__(self):
        self.keys, self.members, self.sg, self.nonce = K0, M0, signer(K0), 0
        self.oid = 0
        self.pn = 0
        self.debit = 0
        self.credit = 0

    def rotate(self, env, keys, members, signers=None):
        cert = self.sg.signer_set(self.nonce + 1, members, signers=signers)
        assert relay(env, cert) == "applied"
        self.keys, self.members, self.sg, self.nonce = keys, members, signer(keys), self.nonce + 1

    def order(self, env, to, net, fee=0, conv=0, signers=None, did=None):
        d = self.oid if did is None else did
        cert = self.sg.cert("MintOrder", [d, to, net, fee, conv, 0], signers=signers)
        assert relay(env, cert) == "applied"
        if did is None:
            self.oid += 1
        return d


def t_signers(n):
    return list(range(min(n // 2 + 1, 7)))


def pause_flags(env, c, n):
    """n unfounded pauses by n distinct node wallets (one flag each), rotated through 3-member sets."""
    done, first = 0, 3
    while done < n:
        ks, ms = (c.keys, c.members) if done == 0 else group(first, 3)
        if done:
            first += 3
            c.rotate(env, ks, ms, signers=[0, 1])
        for i in range(3):
            if done == n:
                break
            a, b, d = [ms[(i + j) % 3].node for j in range(3)]
            c.pn += 1
            assert env.ok(a, "pause", env.S("watchdog")) == "paused"
            assert env.ok(b, "approveUnpause", env.L(c.pn), env.B(True)) == "pending 1"
            assert env.ok(d, "approveUnpause", env.L(c.pn), env.B(True)) == "unfounded"
            done += 1


def shrink(env, first):
    """Holders first..first+255 send 0.99 back: 256 rows that may be parked (a transfer itself never parks)."""
    for i in range(first, first + PARK):
        env.ok(holder(i), "transfer", env.S(cm.b58(WHALE)), env.D("0.99"))


def proof(env, key):
    """unpark's arguments for key in bucket 0, from getParked."""
    rows = env.get("getParked", env.L(0)).split("\n")[1:]
    index = next(i for i, r in enumerate(rows) if r.startswith(cm.b58(key) + "|"))
    keys = {cm.b58(holder(i)): holder(i) for i in range(1000, 1000 + PARK)}
    level = [certs.keccak(keys[r.split("|")[0]] + int(r.split("|")[1].replace(".", "")).to_bytes(8, "big")) for r in rows]
    path, at = b"", index
    for _ in range(8):
        path += level[at ^ 1]
        level = [certs.keccak(level[i] + level[i + 1]) for i in range(0, len(level), 2)]
        at >>= 1
    return index, "0x" + path.hex()


def build_max(env):
    clock = env.clock
    clock.set(max(clock.now, tenv.T0))
    c = Ctx()
    _s["c"] = c
    assert relay(env, tenv.genesis_cert(c.sg, M0, SET0)) == "applied"
    # 1. the flag table: 128 node wallets, each with an unfounded pause; 31 days later every flag is off
    pause_flags(env, c, FLAGS)
    clock.advance(days=31)
    # 2. the whale (one mint order), the holders, the allowances and the burns
    c.order(env, WHALE, (HOLDERS + BURNS * 6 + 5000) * 10 ** 6)
    for i in range(HOLDERS - 1):
        env.ok(WHALE, "transfer", env.S(cm.b58(holder(i))), env.D("1"))
    if not env.small:                             # one bucket, then the table refilled
        shrink(env, 1000)
        env.ok(RELAYER, "register")
        assert env.get("getParkedInfo").startswith("1|")
        for i in range(PARK):
            env.ok(WHALE, "transfer", env.S(cm.b58(cm.key(f"tb-r-{i}"))), env.D("1"))
    owners = (ALLOWANCES + 19) // 20
    n = 0
    for i in range(owners):
        for j in range(20):
            if n == ALLOWANCES:
                break
            env.ok(holder(i), "approve", env.S(cm.b58(cm.key(f"tb-sp-{i}-{j}"))), env.D("1"))
            n += 1
    for _ in range(BURNS):
        env.ok(WHALE, "burnForEvm", env.D("5"), env.S(EVM))
    # 3. the copy of 64 (T = 7)
    ks, ms = group(1000, N)
    c.rotate(env, ks, ms, signers=[0, 1])
    T = t_signers(N)
    # 4. open credits: OPEN - 1 conversions stay open; CHURN more are created and settled by one debit each
    for i in range(OPEN - 1):
        c.order(env, holder(0), 0, 0, 1_000_000, signers=T)
        c.credit += 1
    for _ in range(CHURN):
        cid = c.credit
        c.order(env, holder(0), 0, 0, 1_000_000, signers=T)
        c.credit += 1
        cert = c.sg.cert("ExchangeDebits", [c.debit, c.debit, None],
                         f"{c.debit}:{cid}:1:{cm.b58(WHALE)}:1.000000", signers=T)
        assert relay(env, cert) == "applied"
        c.debit += 1
    # 5. the open full pause of 63 pausers and 42 approvals (unfounded), then its end
    clock.advance(hours=1)
    c.pn += 1
    for i in range(N - 1):
        env.ok(c.members[i].node, "pause", env.S("watchdog"))
    for i in range(42):
        env.ok(c.members[i].node, "approveUnpause", env.L(c.pn), env.B(True))
    env.save("paused")
    # unfounded: 63 bans and 63 flags waiting (the flag table is full of flags off for less than 30 days)
    assert env.ok(c.members[42].node, "approveUnpause", env.L(c.pn), env.B(True)) == "unfounded"
    # 6. the mint-order window: the first id unapplied, the other 255 applied; the last carries the final credit
    gap = c.oid
    c.oid += 1
    for k in range(1, 255):
        c.order(env, WHALE, 1_000_000, signers=T, did=gap + k)
    env.save("room")
    c.order(env, holder(0), 0, 0, 1_000_000, signers=T, did=gap + 255)
    c.credit += 1
    if not env.small:                             # the next relay parks
        shrink(env, 2000)
        assert env.get("getParkedInfo").startswith("1|")
    _s.update(gap=gap, full=not env.small)
    assert env.get("getBounds").split("|")[2] == f"{OPEN}/{MAX_OPEN}"


def calls(env):
    c = _s["c"]
    gap = _s["gap"]
    full = _s["full"]
    T = t_signers(N)
    sg = c.sg
    nodes = [m.node for m in c.members]
    nxt = c.members
    new_holder = cm.key("tb-new-holder")
    next_credit = c.credit                    # the next credit id at "max"
    cid0 = c.debit
    rows = ",".join(f"{cid0 + i}:{i}:1:{cm.b58(WHALE)}:1.000000" for i in range(64))
    debits = sg.cert("ExchangeDebits", [cid0, cid0 + 63, None], rows, signers=T)
    owner = cm.b58(holder(0))
    getters = [("getName", ()), ("getSymbol", ()), ("getDecimal", ()), ("totalSupply", ()),
               ("balanceOf", (env.S(owner),)), ("allowance", (env.S(owner), env.S(cm.b58(cm.key("tb-sp-0-0"))))),
               ("getState", ()), ("getDebits", ()), ("getShortfalls", ()), ("getBounds", ()), ("getAccounts", ()),
               ("getParams", ()), ("getSignerSet", (env.L(-1),)), ("getGenesis", ()), ("getSnapshot", ()),
               ("getChannels", ()), ("getCertDone", (env.S("MintOrder"), env.S(str(gap + 3)))),
               ("getCertDone", (env.S("ExchangeDebits"), env.S("5"))), ("getOrdersApplied", ()), ("getApplied", (env.L(gap), env.I(256))),
               ("getVaultView", ()), ("getBurn", (env.L(BURNS - 1),)), ("getBurnsFrom", (env.L(BURNS - 100), env.I(100))),
               ("getNextWithdrawalId", ()), ("getCredit", (env.L(next_credit - 3),)),
               ("getCreditsFrom", (env.L(next_credit - 100), env.I(100))), ("getOpenCredits", ()), ("getEpoch", ()),
               ("getPause", ()), ("getFlag", (env.S(cm.b58(cm.key("tb-node-4"))), env.I(16))),
               ("getCertsDone", (env.S("MintOrder"), env.S(",".join(str(gap + i) for i in range(100))))),
               ("getParkedInfo", ()), ("getParked", (env.L(0),))]
    out = [
        Call("relay MintOrder, a conversion into a free slot, 7 signatures", RELAYER, "relay",
             args(sg.cert("MintOrder", [gap + 255, holder(1), 0, 0, 1_000_000, 0], signers=T)), Answer("applied"),
             state="room"),
        Call("relay MintOrder, a conversion folded into the net, 64 signatures", RELAYER, "relay",
             args(sg.cert("MintOrder", [gap, holder(1), 0, 0, 1_000_000, 0])), Answer("applied")),
        Call("relay ExchangeDebits, 64 debits", RELAYER, "relay", args(debits), Answer("applied")),
        Call("toExchange, a slot free", holder(7), "toExchange", (env.D("1"), env.D("0")), Answer(next_credit - 1),
             state="room"),
        Call("toExchange, the table full", holder(7), "toExchange", (env.D("1"), env.D("0")),
             Refused("limit: open credits") if full else Answer(next_credit)),
        Call("burnForEvm", WHALE, "burnForEvm", (env.D("5"), env.S(EVM)), Answer(BURNS)),
        Call("transfer to a new holder at the cap", WHALE, "transfer", (env.S(cm.b58(new_holder)), env.D("1")),
             Refused("limit: holders")),
        Call("transfer to an existing holder", WHALE, "transfer", (env.S(cm.b58(holder(3))), env.D("1")), Answer(True)),
        Call("relay SignerSet, 43 signatures", RELAYER, "relay", args(sg.signer_set(c.nonce + 1, nxt, signers=list(range(43)))),
             Answer("applied")),
        Call("relay SignerSet, 64 signatures", RELAYER, "relay", args(sg.signer_set(c.nonce + 1, nxt)), Answer("applied")),
        Call("pause (renewing the full level)", nodes[63], "pause", (env.S("watchdog"),), Answer("full"), state="paused"),
        Call("approveUnpause, the 43rd approval, unfounded (63 pausers)", nodes[42], "approveUnpause",
             (env.L(c.pn), env.B(True)), Answer("unfounded"), state="paused"),
        Call("approveUnpause, the 43rd approval, founded", nodes[42], "approveUnpause", (env.L(c.pn), env.B(False)),
             Answer("unpaused"), state="paused"),
    ]
    orders = [sg.cert("MintOrder", [gap + (255 + i if i else 0), holder(1), 1_000_000, 0, 0, 0], signers=T)
              for i in range(9)]
    out.append(Call("relayMany, 9 mint orders of 7 signatures", RELAYER, "relayMany",
                    (env.S("MintOrder"), env.S("\n".join(f"{o.fields}#{o.sigs}" for o in orders))),
                    Answer("\n".join(["applied"] * 9))))
    o = sg.cert("MintOrder", [gap, holder(1), 0, 0, 1_000_000, 0])
    out.append(Call("relayMany, one mint order of 64 signatures", RELAYER, "relayMany",
                    (env.S("MintOrder"), env.S(f"{o.fields}#{o.sigs}")), Answer("applied")))
    if full:
        index, path = proof(env, holder(1000))
        out.append(Call("unpark, parking 256 rows first", RELAYER, "unpark", (env.S(cm.b58(holder(1000))), env.L(0), env.I(index),
                                                      env.D("0.01"), env.S(path), env.S("")), Answer(0)))              # void: the executor answers 0
    for g, a in getters:
        out.append(Call(g, None, g, a, Answer(env.get(g, *a))))
    return out
