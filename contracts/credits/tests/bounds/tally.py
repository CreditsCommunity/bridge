"""Bounds builder of CsUsdcTally (plan Task 31b; spec §5.9.2, §5.11, §12.1): every bounded structure a public call can reach,
at its bound, and the methods and getters timed at that state on both executors.

The state at the bounds ("max"), through public calls only:
- a copy of 64 members (genesis of 3 founders, their majority relaying the statuses of 48 of the future members and 16
  applicants, then SignerSet nonce 1 of the 64): the mirror holds 64 records (48 Active, 16 Applied with an open vote);
- 1,024 registered voters, the voters list of today and of yesterday attested by 7 members in 16 chunks of 64 (every voter
  eligible);
- the 16 applications: 100 voters vote yes on 4 of them, 48 members vote no on the first;
- the digests of the previous and the current hour from 48 members (40 the same hash, 8 different ones: 8 divergence marks);
- 16 versions (15 admitted, one retiring), the channel ends, two snapshots.
Not reachable through public calls at a reasonable cost (the synthetic StateBudgetTest holds them): 128 flags, 256
tombstones, 64 applications with 1,024 voter bits each, 4 closed epochs of digest participation.

Timed: `voteApplication` (a voter's, a member's), `submitVoters` completing a chunk at T, `submitDigest` (a repeat judged against T),
`registerVoter` at a full table, `relay RelayerStatus` with 64 signatures, `relay SignerSet` with 64, `relay Decision` (block,
admitVersion, retireVersion; 33 signatures), the first call after an epoch end + 10 minutes (it closes the digest participation,
one unit of the budget; saved state "epoch-end"); every getter.
"""
import os
import sys

import certs
import contract as cm
from bounds import Answer, Call, Refused

_here = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.join(_here, "..", "harness", "tally"))
sys.path.insert(0, os.path.join(_here, "..", "harness", "token"))
import tallyenv as te  # noqa: E402

SMALL = "--small" in sys.argv
N = 64
VOTERS = 70 if SMALL else 1024
VOTES = 5 if SMALL else 100
MEMBERS_ACTIVE = 48
APPLICANTS = 16
# the synthetic worst case of unit/tally/StateBudgetTest (328,580 B, Task 31b) with a little room
state_target = 335_000
RELAYER = cm.key("tb-relayer")
EPOCH = 7 * 86_400_000
_s = {}


def make(i):
    keys = certs.make_keys(1, f"tb-key-{i}")
    return keys[0], certs.Member(keys[0].address.lower(), cm.key(f"tb-node-{i}"),
                                 "0x" + certs.keccak(text=f"tb-evm-{i}")[:20].hex())


def group(first, n):
    ks, ms = zip(*(make(i) for i in range(first, first + n)))
    return list(ks), list(ms)


def signer(keys):
    return certs.TestSigner(keys, chain_id=137, bridge=te.REG, vault=te.VAULT)


K0, M0 = group(0, 3)
SET0 = "0x" + certs.struct_hash("SignerSet", certs.signer_set_values(0, M0, False)).hex()
consts = te.consts_for(SET0)


def args(cert):
    return cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs)


def relay(env, cert):
    return env.ok(RELAYER, "relay", *args(cert))


def voter(i):
    return cm.key(f"tb-voter-{i}")


def chunk(j, values):
    keys = sorted(voter(i) for i in range(VOTERS))
    count = (len(keys) + 63) // 64
    part = keys[j * 64:(j + 1) * 64]
    return f"{j}|{count}|" + ",".join(f"{cm.b58(k)}:{values}" for k in part), count


def h(i):
    return "0x" + (bytes([i]) * 32).hex()


def build_max(env):
    clock = env.clock
    clock.set(max(clock.now, te.T0))
    sg0 = signer(K0)
    assert relay(env, te.genesis_cert(sg0, M0, SET0)) == "applied"
    ks, ms = group(1000, N)
    for i in range(MEMBERS_ACTIVE):
        cert = sg0.cert("RelayerStatus", [i + 1, 100 + i, ms[i].node, te.ACTIVE, cm.key(f"tb-cs-{i}"), 0, 0], signers=[0, 1])
        assert relay(env, cert) == "applied"
    assert relay(env, sg0.signer_set(1, ms, signers=[0, 1])) == "applied"
    sg = signer(ks)
    for i in range(VOTERS):
        env.ok(voter(i), "registerVoter")
    clock.advance(seconds=1)
    today = clock.now // te.DAY
    count = (VOTERS + 63) // 64
    for day in (today - 1, today):
        for j in range(count):
            p, _ = chunk(j, "1")
            for i in range(7):
                env.ok(ms[i].node, "submitVoters", cm.L(day), cm.I(j), cm.S(p), cm.S(te.VERSION))
    clock.advance(seconds=1)                              # the applications open after every voter registered
    now = clock.now
    for k in range(APPLICANTS):
        cert = sg.cert("RelayerStatus", [100 + k, 900 + k, cm.key(f"tb-applicant-{k}"), te.APPLIED, cm.key(f"tb-acs-{k}"),
                                          now, now + te.VOTE_MS], signers=list(range(N // 2 + 1)))
        assert relay(env, cert) == "applied"
    clock.advance(seconds=1)
    for k in range(4):                                  # voters vote yes on 4 applications
        for i in range(VOTES):
            env.ok(voter(i), "voteApplication", cm.L(900 + k), cm.B(True))
    for i in range(MEMBERS_ACTIVE):                      # every Active member votes no on the first
        env.ok(ms[i].node, "voteApplication", cm.L(900), cm.B(False))
    hour = clock.now // te.HOUR
    for per in (hour - 1, hour):
        for i in range(MEMBERS_ACTIVE):
            env.ok(ms[i].node, "submitDigest", cm.L(per), cm.S(h(1) if i < 40 else h(2 + i)), cm.S(te.VERSION))
    pid = [0]

    def decide(kind, key, seq=1):
        pid[0] += 1
        cert = sg.cert("Decision", [pid[0], kind, seq, certs.payload_hash(key), certs.payload_hash(""), env.clock.now],
                       f"{key}|", signers=list(range(N // 2 + 1)))
        return relay(env, cert)
    for v in range(15):
        assert decide(te.K_ADMIT, f"9.{v}.0") == "applied"
    assert decide(te.K_RETIRE, "9.0.0") == "applied"
    # a state to time the first call after an epoch end + 10 minutes (the digest participation closes)
    here = clock.now
    epoch = (here - te.T0) // EPOCH
    clock.set(te.T0 + (epoch + 1) * EPOCH + 600_000)
    env.save("epoch-end")
    clock.set(here)
    _s.update(sg=sg, ms=ms, ks=ks, pid=pid[0], today=today, epoch_end=te.T0 + (epoch + 1) * EPOCH + 600_000)


def calls(env):
    sg, ms, today = _s["sg"], _s["ms"], _s["today"]
    last = _s["pid"]
    count = (VOTERS + 63) // 64
    p0, _ = chunk(0, "1")
    out = [
        Call("voteApplication, a voter's yes", voter(VOTES), "voteApplication", (cm.L(904), cm.B(True)), Answer(0)),
        Call("voteApplication, a member's no", ms[MEMBERS_ACTIVE - 1].node, "voteApplication", (cm.L(901), cm.B(False)), Answer(0)),
        Call("submitVoters, a chunk already at T (a repeat of the 8th)", ms[7].node, "submitVoters",
             (cm.L(today), cm.I(0), cm.S(p0), cm.S(te.VERSION)), Answer("accepted")),
        Call("submitDigest, a repeat judged against T of now", ms[0].node, "submitDigest",
             (cm.L(env.clock.now // te.HOUR), cm.S(h(1)), cm.S(te.VERSION)), Answer("accepted")),
        Call("relay RelayerStatus, 64 signatures", RELAYER, "relay",
             args(sg.cert("RelayerStatus", [500, 100, ms[0].node, te.ACTIVE, cm.key("tb-cs-0"), 0, 0])), Answer("applied")),
        Call("relay SignerSet, 64 signatures", RELAYER, "relay", args(sg.signer_set(2, ms)), Answer("applied")),
        Call("registerVoter at a full table", cm.key("tb-newcomer"), "registerVoter", (),
             Answer(VOTERS) if VOTERS < 1024 else Refused("limit: voters")),
    ]
    for label, kind, key, want in (("block", te.K_BLOCK, "", "applied"), ("admitVersion", te.K_ADMIT, "8.8.8", None),
                                   ("retireVersion", te.K_RETIRE, "9.1.0", "applied")):
        cert = sg.cert("Decision", [last + 1, kind, 1, certs.payload_hash(key), certs.payload_hash(""), env.clock.now],
                       f"{key}|", signers=list(range(N // 2 + 1)))
        out.append(Call(f"relay Decision {label}, 33 signatures", RELAYER, "relay", args(cert),
                        Answer(want) if want else Refused("limit: versions")))
        last += 1
    out.append(Call("registerVoter, the first call after an epoch end + 10 minutes (closes the digest participation)",
                    cm.key("tb-newcomer2"), "registerVoter", (), Answer(VOTERS) if VOTERS < 1024 else Refused("limit: voters"),
                    state="epoch-end"))
    getters = [("getState", ()), ("getVoter", (env.S(cm.b58(voter(3))),)), ("getVoters", (env.I(0), env.I(100))),
               ("getApplication", (env.L(900),)), ("getVoteOutcome", (env.L(900),)), ("getDigests", ()),
               ("getFlag", (env.S(cm.b58(ms[1].node)), env.I(4))), ("getParticipation", (env.L(0),)), ("getParams", ()),
               ("getSignerSet", (env.L(-1),)), ("getGenesis", ()), ("getSnapshot", ()), ("getChannels", ()), ("getTime", ()),
               ("getCertDone", (env.S("RelayerStatus"), env.S(f"{cm.b58(ms[0].node)}:1"))),
               ("getCertDone", (env.S("Decision"), env.S("2"))), ("getCertDone", (env.S("Participation"), env.S("0:6")))]
    for g, a in getters:
        out.append(Call(g, None, g, a, Answer(env.get(g, *a))))
    return out
