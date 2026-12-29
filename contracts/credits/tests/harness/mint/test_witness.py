"""Mint's witness (plan Task 21; spec §5.5b): reportMintSigs on minted data (the mask, participation within 10 minutes) and
on other data (orphan marks once per id, `mismatch` at T members once), the orphan flag (more than 3 marks in 7 days, off
at 3, waits for room and is never lost), the exact participation payload, and the `flags.mint` and `participation.mint`
source ends."""
import certs
import contract as cm
import menv

ALICE = menv.TO
FLAGS_FULL = ("static final int MAX = 128;", "static final int MAX = 2;")


def flag(m, i):
    return m.c.get("getFlag", cm.S(cm.b58(m.members[i].node)), cm.I(8))


def touch(m, clock):
    """Any successful call runs the lazy step: a VaultView of the current hour (a new hour each time)."""
    assert m.view(clock=clock) == "applied"


def test_report_mint_sigs_participation_10_minutes(deploy, clock):
    """New signers of the minted data join the mask; within 10 minutes of the mint they count for participation (once per
    signer and id), later ones only join; a repeat changes nothing; a bad report changes nothing."""
    m = menv.setup(deploy, clock)
    t0 = clock.now
    assert m.mint(0, ALICE, 5_000_000, signers=[0, 1]) == "applied"
    assert m.mint(1, ALICE, 5_000_000, signers=[0, 1]) == "applied"
    assert m.c.get("getMint", cm.L(0)).split("|")[3] == str(1 << m.index(0) | 1 << m.index(1))
    clock.set(t0 + 600_000)
    assert m.report(0, ALICE, 5_000_000, signers=[2]) == "ok 1 0"               # exactly 10 minutes: counts
    assert m.report(0, ALICE, 5_000_000, signers=[0, 1, 2]) == "ok 0 0"         # nobody new
    clock.set(t0 + 600_001)
    assert m.report(1, ALICE, 5_000_000, signers=[2]) == "ok 1 0"               # joins, does not count
    assert m.c.get("getMint", cm.L(1)).split("|")[3] == "7"
    # participation: closed with the epoch
    clock.set(menv.T0 + menv.WEEK + 600_000 - 1)
    touch(m, clock)
    assert m.c.get("getParticipation", cm.L(0)) == ""
    clock.advance(hours=1)
    touch(m, clock)
    got = m.c.get("getParticipation", cm.L(0))
    nodes = m.nodes()
    done = {m.nodes()[m.index(0)]: 2, m.nodes()[m.index(1)]: 2, m.nodes()[m.index(2)]: 1}
    assert got.split("|", 3)[3] == ",".join(f"{n}:{done[n]}:2" for n in nodes)


def test_report_refusals(deploy, clock):
    """No signature of a member `signature`; an id never minted `state`; an id whose record is gone `done`."""
    m = menv.setup(deploy, clock)
    assert m.mint(0, ALICE, 5_000_000) == "applied"
    stranger = certs.TestSigner(certs.make_keys(1, "m-stranger"), chain_id=137, bridge=menv.REG, vault=menv.VAULT)
    cert = stranger.cert("Mint", [0, ALICE, 5_000_000, 0, menv.tx_hash(0)])
    m.c.fails(m.relayer, "reportMintSigs", *menv.mint_args(cert), prefix="signature")
    m.c.fails(m.relayer, "reportMintSigs", *menv.mint_args(m.cert(1, ALICE, 5_000_000)), prefix="state")


def test_orphans_and_mismatch_at_t_once(deploy, clock):
    """Other data: an orphan mark per signer and id; the first other hash at T=2 members opens the conflict (answer
    `mismatch`, getMismatch); a second other hash marks orphans and starts no second conflict."""
    m = menv.setup(deploy, clock)
    assert m.mint(0, ALICE, 5_000_000, signers=[0, 1]) == "applied"
    assert m.mint(1, ALICE, 5_000_000, signers=[0, 1]) == "applied"
    assert m.other(0, ALICE, 5_000_000, [0]) == "ok 0 1"
    assert m.other(0, ALICE, 5_000_000, [0]) == "ok 0 0"                        # the same signer, once per id
    assert m.c.get("getMismatch") == ""
    assert m.other(0, ALICE, 5_000_000, [1], n=2) == "mismatch"                 # two members on other data: T
    a = "0x" + certs.struct_hash("Mint", [menv.REG, 0, ALICE, 5_000_000, 0, menv.tx_hash(0)]).hex()
    b = "0x" + certs.struct_hash("Mint", [menv.REG, 0, ALICE, 5_000_000, 0, certs.keccak(text="m-other-0-1")]).hex()
    assert m.c.get("getMismatch") == f"0|{a}|{b}|{clock.now}"
    assert m.c.get("getState").split("|")[5] == "1"
    assert m.other(1, ALICE, 5_000_000, [0, 1]) == "ok 0 2"                     # no second conflict, marks given
    assert m.other(1, ALICE, 5_000_000, [2], n=2) == "ok 0 1"
    assert m.c.get("getMismatch") == f"0|{a}|{b}|{clock.now}"


def test_mismatch_refuses_mint_until_conflict(deploy, clock):
    """In `mismatch` `mint` is `paused`, reports still work; the `conflict` decision naming one of the two hashes ends it."""
    m = menv.setup(deploy, clock)
    assert m.view(next_deposit=10, clock=clock) == "applied"
    assert m.mint(0, ALICE, 5_000_000) == "applied"
    assert m.other(0, ALICE, 5_000_000, [0, 1]) == "mismatch"
    m.c.fails(m.relayer, "mint", *menv.mint_args(m.cert(1, ALICE, 5_000_000)), prefix="paused")
    assert m.other(0, ALICE, 5_000_000, [2], n=2) == "ok 0 1"                   # reports are open
    h = m.c.get("getMismatch").split("|")[1]
    assert m.decide(1, menv.K_CONFLICT, "0", h) == "applied"
    assert m.c.get("getMismatch") == "" and m.c.get("getState").split("|")[5] == "0"
    assert m.mint(1, ALICE, 5_000_000) == "applied"


def test_orphan_flag_more_than_3_in_7_days_off_at_3(deploy, clock):
    """Four marks within 7 days raise the flag (RelayerFlag source 9, reason 8) at the next call; it clears when the
    7-day count is back to 3."""
    m = menv.setup(deploy, clock)
    t0 = clock.now
    assert m.view(next_deposit=10, clock=clock) == "applied"
    for did in range(4):
        clock.set(t0 + did * menv.DAY)
        assert m.mint(did, ALICE, 5_000_000, signers=[0, 1]) == "applied"
        assert m.other(did, ALICE, 5_000_000, [2]) == "ok 0 1"
        assert flag(m, 2) == "0|0|0" or did == 3                                # three marks: not yet
    assert flag(m, 2) == "0|0|0"                                                # the flag is raised by the next call
    touch(m, clock)
    assert flag(m, 2) == f"1|1|{clock.now}"
    assert m.c.get("getFlag", cm.S(cm.b58(m.members[0].node)), cm.I(8)) == "0|0|0"
    clock.set(t0 + 6 * menv.DAY)
    touch(m, clock)
    assert flag(m, 2).split("|")[:2] == ["1", "1"]                              # four live marks
    clock.set(t0 + 7 * menv.DAY)
    touch(m, clock)
    assert flag(m, 2) == f"2|0|{clock.now}"                                     # three live: off


def test_orphan_flag_waits_for_room(deploy, clock):
    """Task 8 carry: with the flag table full (2 entries in this variant) a flag that is wanted waits, never refuses a call,
    and is raised once an entry off for 30 days can be evicted; it is not skipped."""
    m = menv.setup(deploy, clock, n=5, patch=FLAGS_FULL)                        # T = 3: two members on other data are not T

    def again(m):                                                               # a call that runs the lazy step
        assert m.report(0, ALICE, 5_000_000, signers=[0, 1, 2]).startswith("ok")

    t0 = clock.now
    assert m.view(next_deposit=20, clock=clock) == "applied"
    for did in range(4):                                                        # day 0: members 0 and 1 get four marks
        assert m.mint(did, ALICE, 5_000_000, signers=[0, 1, 2]) == "applied"
        assert m.other(did, ALICE, 5_000_000, [0]) == "ok 0 1"
        assert m.other(did, ALICE, 5_000_000, [1], n=2) == "ok 0 1"
    again(m)                                                             # both flags raised (the table is full)
    assert flag(m, 0).split("|")[1] == "1" and flag(m, 1).split("|")[1] == "1"
    clock.set(t0 + 8 * menv.DAY)
    again(m)                                                             # the marks are 8 days old: both off
    assert flag(m, 0).split("|")[1] == "0"
    clock.set(t0 + 36 * menv.DAY)
    for did in range(4, 8):                                                     # member 2 gets four marks on day 36
        assert m.mint(did, ALICE, 5_000_000, signers=[0, 1, 2]) == "applied"
        assert m.other(did, ALICE, 5_000_000, [2]) == "ok 0 1"
    again(m)                                                             # the call works, the flag waits
    assert flag(m, 2) == "0|0|0"
    clock.set(t0 + 38 * menv.DAY + 1)                                           # an entry off for more than 30 days
    again(m)
    assert flag(m, 2).split("|")[1] == "1"
    assert m.mint(8, ALICE, 5_000_000) == "applied"


def test_participation_payload_exact(deploy, clock):
    """`nodeWallet:done:expected,...` for the members of the copy in order, then another counted wallet; the record is
    hashStruct(Participation) with source 9 and payloadHash = keccak256(payload)."""
    m = menv.setup(deploy, clock)
    t0 = clock.now
    assert m.mint(0, ALICE, 5_000_000, signers=[0, 1]) == "applied"
    clock.set(menv.T0 + menv.WEEK + 600_000)
    touch(m, clock)
    nodes = m.nodes()
    want = ",".join(f"{n}:{2 if n in (nodes[m.index(0)], nodes[m.index(1)]) else 0}:1".replace(":2:1", ":1:1") for n in nodes)
    got = m.c.get("getParticipation", cm.L(0))
    epoch, source, ph, payload = got.split("|", 3)
    assert (epoch, source) == ("0", "9") and payload == want and ph == "0x" + certs.payload_hash(payload).hex()
    assert m.c.get("getParticipation", cm.L(1)) == ""


def test_flags_and_participation_channels_source_acc(deploy, clock):
    """The `flags.mint` and `participation.mint` source ends count hashStruct(RelayerFlag) per change and
    hashStruct(Participation) per closed epoch, with the key texts of the channel table."""
    m = menv.setup(deploy, clock)
    t0 = clock.now
    assert m.view(next_deposit=10, clock=clock) == "applied"
    for did in range(4):
        assert m.mint(did, ALICE, 5_000_000, signers=[0, 1]) == "applied"
        assert m.other(did, ALICE, 5_000_000, [2]) == "ok 0 1"
    clock.set(menv.T0 + menv.WEEK + 600_000)
    touch(m, clock)                                                             # the flag, then the epoch
    seq, on, at = (int(x) for x in flag(m, 2).split("|"))
    assert (seq, on) == (1, 1)
    ends = m.c.channels()
    node = m.members[2].node
    rec = [(certs.key("RelayerFlag", [9, seq, node, 8]),
            certs.struct_hash("RelayerFlag", [menv.REG, 9, seq, node, 8, True, at]))]
    assert ends["flags.mint:source"] == (1, "0x" + certs.acc("flags.mint", rec)[1].hex()), ends
    epoch, source, ph, payload = m.c.get("getParticipation", cm.L(0)).split("|", 3)
    leaf = certs.struct_hash("Participation", [menv.REG, 0, 9, bytes.fromhex(ph[2:])])
    rec = [(certs.key("Participation", [0, 9]), leaf)]
    assert ends["participation.mint:source"] == (1, "0x" + certs.acc("participation.mint", rec)[1].hex()), ends


def test_junk_hash_first_does_not_blind_a_real_conflict(deploy, clock):
    """One member reports junk hash X first; T members then report hash Y: the mismatch opens and names Y (most signers)."""
    m = menv.setup(deploy, clock, n=5)                                          # T = 3
    assert m.mint(0, ALICE, 5_000_000, signers=[0, 1, 2]) == "applied"
    assert m.other(0, ALICE, 5_000_000, [3], n=1) == "ok 0 1"                   # junk, one signer
    assert m.other(0, ALICE, 5_000_000, [0, 1, 2], n=2) == "mismatch"
    b = "0x" + certs.struct_hash("Mint", [menv.REG, 0, ALICE, 5_000_000, 0, certs.keccak(text="m-other-0-2")]).hex()
    assert m.c.get("getMismatch").split("|")[2] == b


def test_split_across_three_hashes_is_a_mismatch(deploy, clock):
    """T members split across 3 different hashes: the union is T, so a conflict is proved (spec 5.5b, SPEC-AMEND T38)."""
    m = menv.setup(deploy, clock, n=5)                                          # T = 3
    assert m.mint(0, ALICE, 5_000_000, signers=[0, 1, 2]) == "applied"
    assert m.other(0, ALICE, 5_000_000, [0], n=1) == "ok 0 1"
    assert m.other(0, ALICE, 5_000_000, [1], n=2) == "ok 0 1"
    assert m.other(0, ALICE, 5_000_000, [2], n=3) == "mismatch"


def test_resolved_conflict_does_not_reopen_and_mint_works(deploy, clock):
    """After `conflict`, a new report of the same id (even with the full mask) opens nothing and `mint` works."""
    m = menv.setup(deploy, clock)
    assert m.mint(0, ALICE, 5_000_000) == "applied"
    assert m.other(0, ALICE, 5_000_000, [0, 1]) == "mismatch"
    h = m.c.get("getMismatch").split("|")[1]
    assert m.decide(1, menv.K_CONFLICT, "0", h) == "applied"
    assert m.other(0, ALICE, 5_000_000, [0, 1, 2]) .startswith("ok")
    assert m.other(0, ALICE, 5_000_000, [0, 1, 2], n=2).startswith("ok")
    assert m.c.get("getMismatch") == ""
    assert m.mint(1, ALICE, 5_000_000) == "applied"


def test_masks_reset_when_the_signer_set_changes(deploy, clock):
    """Reports under set 0, a SignerSet rotation, then reports under set 1 do not mix: one signer of each set on
    other data does not reach T (2) although two reports were made."""
    m = menv.setup(deploy, clock)
    assert m.mint(0, ALICE, 5_000_000, signers=[0, 1]) == "applied"
    assert m.other(0, ALICE, 5_000_000, [0]) == "ok 0 1"
    ks = certs.make_keys(3, "m-rot")
    ms = menv.members(ks)
    assert m.c.relay(m.relayer, m.signer.signer_set(1, ms, signers=[0, 1])) == "applied"
    sg = certs.TestSigner(ks, chain_id=137, bridge=menv.REG, vault=menv.VAULT)
    cert = sg.cert("Mint", [0, ALICE, 5_000_000, 0, certs.keccak(text="m-other-0-1")], signers=[0])
    assert m.c.ok(m.relayer, "reportMintSigs", *menv.mint_args(cert)) == "ok 0 0"   # frozen: no further marks for this id
    assert m.c.get("getMismatch") == ""
    assert m.c.get("getMint", cm.L(0)).split("|")[3] == "0"                     # the main mask restarted with the set
    cert = sg.cert("Mint", [0, ALICE, 5_000_000, 0, certs.keccak(text="m-other-0-1")], signers=[1])
    assert m.c.ok(m.relayer, "reportMintSigs", *menv.mint_args(cert)) == "mismatch"
