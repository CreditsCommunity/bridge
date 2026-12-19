"""Tally's `voters` attestation, the mirror of Registry's records and the getters on the executor (plan Task 29; spec
§5.9.2, §5.4): `submitVoters` (members of the copy, an admitted version, chunks of 64 sorted wallets, a value positive at T
and negative at a majority, the same chunk again re-judged, one payload per chunk), the RelayerStatus statuses and sets
channels, the genesis and the getters.

Fourteen members: T = 7, the majority 8. Relayer i is key i, node wallet t-node-i, relayer id 100 + i, mirror slot i.
"""
import json

import certs
import contract as cm
import tallyenv
from tallyenv import APPLIED, ACTIVE, Y, setup, voter_key, deploy_tally


def test_genesis_wrong_set0_hash_once_and_before_it(deploy, clock):
    """H6: another SET0_HASH refuses the genesis; once applied it is `done`; before it only Genesis, registerVoter and the
    getters are open."""
    keys, ms, h = tallyenv.set0(3)
    other = tallyenv.set0(3, "y-other")[2]
    c = deploy("CsUsdcTally", tallyenv.consts_for(other))
    s = certs.TestSigner(keys, chain_id=137, bridge=tallyenv.REG, vault=tallyenv.VAULT)
    who = cm.key("y-user")
    cert = tallyenv.genesis_cert(s, ms, h)
    args = (cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload), cm.S(cert.sigs))
    c.fails(who, "relay", *args, prefix="mismatch")
    c2 = deploy("CsUsdcTally", tallyenv.consts_for(h))
    c2.fails(who, "relay", cm.S(cert.type), cm.S(cert.fields), cm.S(cert.payload),
             cm.S(s.resign(cert, [0]).sigs), prefix="signature")
    st = s.cert("RelayerStatus", [1, 1, cm.key("n"), 1, cm.key("c"), 0, 0])
    c2.fails(who, "relay", cm.S(st.type), cm.S(st.fields), cm.S(st.payload), cm.S(st.sigs), prefix="state")
    assert json.loads(c2.get("getState")) == {"state": 0, "copyNonce": -1, "n": 0, "t": 0, "relayers": 0, "voters": 0,
                                              "blocked": False}
    assert c2.get("getApplication", cm.L(1)) == "" and c2.get("getVoteOutcome", cm.L(1)) == ""
    assert c2.get("getVoters", cm.I(0), cm.I(10)) == "[]" and c2.get("getVoter", cm.S(cm.b58(who))) == ""
    assert c2.relay(who, cert) == "applied"
    c2.fails(who, "relay", *args, prefix="done")
    assert json.loads(c2.get("getState")) == {"state": 3, "copyNonce": 0, "n": 3, "t": 2, "relayers": 0, "voters": 0,
                                              "blocked": False}
    assert c2.get("getCertDone", cm.S("Genesis"), cm.S("0")) == "applied" and c2.get("getGenesis") != ""
    r = c2.call(who, "payable", cm.D("1"), cm.v_bytes(b"x"))
    assert not r["ok"] and "state: payable" in r["error"]


def test_submit_voters_callers_versions_and_formats(deploy, clock):
    """A member of the copy with a recorded status, an admitted version, a canonical payload; period today or yesterday."""
    y = setup(deploy, clock, n=3, mirror=False)
    day = y.today
    y.register(voter_key(0))
    p = y.chunks({voter_key(0): "1"})[0][1]
    y.refused_submit(0, day, 0, p, "not relayer")                              # a member the mirror does not know yet
    assert y.relay_status(1, 100, y.node(0), ACTIVE) == "applied"
    assert y.relay_status(2, 101, y.node(1), ACTIVE) == "applied"
    y.refused_submit(0, day, 0, p, "not relayer", who=cm.key("y-stranger"))     # not a member
    y.refused_submit(0, day, 0, p, "version", version="9.9.9")
    y.refused_submit(0, day - 2, 0, p, "time")
    y.refused_submit(0, day + 1, 0, p, "time")
    y.refused_submit(0, day, 1, p, "mismatch")                                  # the chunk argument is the payload's index
    y.refused_submit(0, day, 0, "", "mismatch")
    y.refused_submit(0, day, 0, p + " ", "mismatch")
    for bad in ("0|1|" + cm.b58(voter_key(0)) + ":x", "0|1|" + cm.b58(voter_key(0)), "0|0|" + cm.b58(voter_key(0)) + ":1",
                "0|17|" + cm.b58(voter_key(0)) + ":1", "01|1|" + cm.b58(voter_key(0)) + ":1", "0|1|bad:1", "0|2|"):
        y.refused_submit(0, day, 0, bad, "mismatch")
    assert y.submit(0, day, 0, p) == "pending 1"
    assert y.submit(0, day, 0, p) == "pending 1"                                # the same payload again records nothing
    y.refused_submit(0, day, 0, p.replace(":1", ":0"), "limit")                 # another is refused
    assert y.submit(1, day, 0, p) == "accepted"                                 # T of 3 is 2
    assert y.voter(voter_key(0))["eligible"] == 1


def test_eligibility_positive_at_t_negative_at_a_majority(deploy, clock):
    """A value is positive at T = 7 and negative at a majority = 8 of the 14; unlisted or unknown wallets and `u` set
    nothing; the latest decided day wins; a voter accepted true is eligible for 90 days."""
    y = setup(deploy, clock)
    a, b, c = (voter_key(i) for i in range(3))
    for k in (a, b, c):
        y.register(k)
    vals = {a: "1", b: "0", c: "u"}
    plist = y.chunks(vals)[0][1]
    unknown = voter_key(77)                                                     # a wallet that is no voter: skipped
    unknown_entry = f"{cm.b58(unknown)}:1"
    for i in range(6):
        assert y.submit(i, y.today, 0, plist) == "pending %d" % (i + 1)
    assert y.voter(a)["eligible"] == -1
    assert y.submit(6, y.today, 0, plist) == "pending 7"                        # a is true at 7; b not false yet
    assert y.voter(a)["eligible"] == 1 and y.voter(b)["eligible"] == -1
    assert y.submit(7, y.today, 0, plist) == "accepted"                         # b false at 8
    assert y.voter(b)["eligible"] == 0 and y.voter(c)["eligible"] == -1
    assert y.voter(a)["lastPositiveDay"] == y.today
    assert y.voters()[0]["eligible"] == 1 and len(y.voters()) == 3
    # yesterday's value, decided now, changes nothing (the latest decided day wins)
    plist2 = plist.replace(":0", ":1")
    for i in range(8):
        y.submit(i, y.today - 1, 0, plist2)
    assert y.voter(b)["eligible"] == 0
    # a wallet that is no voter is skipped, not an error
    assert y.submit(8, y.today, 0, "0|1|" + unknown_entry).startswith("pending")


def test_chunks_of_64_sorted_wallets(deploy, clock):
    """70 voters are two chunks (64 and 6) of the list sorted by raw key; a chunk is its own submission; a value
    opposite to one given for the same voter in another chunk is `mismatch`; a shorter first chunk is refused."""
    y = setup(deploy, clock)
    for i in range(70):
        y.register(voter_key(i))
    vals = {k: "1" for k in y.registered}
    ch = dict(y.chunks(vals))
    assert len(ch) == 2 and ch[0].count(":") == 64 and ch[1].count(":") == 6
    wallets = ch[0].split("|")[2].split(",")
    y.refused_submit(0, y.today, 0, "0|2|" + ",".join(wallets[:63]), "mismatch")       # a first chunk holds 64
    assert y.submit(0, y.today, 0, ch[0]) == "pending 1"
    opposite = "1|2|" + ",".join([wallets[0][:-1] + "0"] + ch[1].split("|")[2].split(","))
    y.refused_submit(0, y.today, 1, opposite, "mismatch")                           # 0 for a voter it said 1 in chunk 0
    assert y.submit(0, y.today, 1, ch[1]) == "pending 1"
    # unsorted
    y.refused_submit(1, y.today, 0, "0|2|" + ",".join(reversed(wallets)), "mismatch")
    for i in range(1, 7):
        for j in (0, 1):
            y.submit(i, y.today, j, ch[j])
    assert y.voter(sorted(y.registered)[0])["eligible"] == 1 and y.voter(sorted(y.registered)[69])["eligible"] == 1
    assert sum(1 for v in y.voters(0, 100) if v["eligible"] == 1) == 70


def test_statuses_sets_channels_and_getters(deploy, clock):
    """RelayerStatus at a majority of the copy: applied by the wallet's seq alone, an older one is counted and `received`
    then `done`; the `statuses` target end counts first receipts; getVoters lists by slot and caps count at 100."""
    y = setup(deploy, clock)
    assert y.c.channels()["statuses:target"][0] == 14
    newer = y.status_cert(2000, 100, y.node(0), ACTIVE, signers=y.maj())
    assert y.c.relay(y.relayer, newer) == "applied"
    older = y.status_cert(1990, 100, y.node(0), APPLIED, signers=y.maj())
    assert y.c.relay(y.relayer, older) == "received"                           # counted, not applied
    y.refused_cert(older, "done")
    assert y.c.channels()["statuses:target"][0] == 16                           # 14 + 2 first receipts
    node = cm.b58(y.node(0))
    assert y.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{node}:2000")) == "applied"
    assert y.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{node}:1990")) == "received"
    assert y.c.get("getCertDone", cm.S("RelayerStatus"), cm.S(f"{node}:2001")) == "none"
    y.refused_cert(y.status_cert(900, 100, y.node(0), ACTIVE, signers=y.maj()[:-1]), "signature")
    assert y.state()["relayers"] == 14
    for i in range(130):
        y.register(voter_key(i))
    r = y.c.contract.get("getVoter", cm.S("not-a-wallet"))
    assert not r["ok"] and "address:" in r["error"]
    assert len(y.voters(0, 1000)) == 100 and y.voters(0, 1000)[0]["slot"] == 0
    assert [v["slot"] for v in y.voters(120, 50)] == list(range(120, 130))
    assert y.voters(1030, 10) == []
    assert y.c.get("getApplication", cm.L(5)) == "" and y.application(100)["status"] == ACTIVE
    assert y.application(100)["voteStart"] == 0 and y.application(100)["decided"] == 0
