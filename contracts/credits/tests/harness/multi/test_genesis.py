"""Genesis of the ten contracts in two waves (spec §5.14): Registry and Bonds first, then the eight others, one Genesis
signed by every founder and relayed to the ten, and one getGenesis() hash on all of them."""
import json

import contract as cm
from relay import invariants
from relay.bridge import COPIES, CONTRACTS, WAVE1, WAVE2, Bridge10


def test_genesis_two_waves_same_get_genesis_hash(deploy, clock):
    b = Bridge10(deploy, clock, n=7)
    b.deploy_first_wave()
    assert tuple(b.contracts) == WAVE1
    b.bootstrap()
    assert json.loads(b["Registry"].get("getState"))["state"] == 2                 # AwaitingVault
    h = b.set0_hash()
    b.deploy_second_wave(h)
    assert tuple(b.contracts) == WAVE1 + WAVE2 and len(set(c.address for c in b.contracts.values())) == 10
    assert set(b.genesis().values()) == {"applied"}
    hashes = b.genesis_hashes()
    assert len(set(hashes.values())) == 1 and next(iter(hashes.values())).startswith("0x"), hashes
    assert json.loads(b["Registry"].get("getState"))["state"] == 3                 # Normal
    # nine copies, every one at nonce 0 with set 0's members (the hash of which is Registry's recorded hash)
    assert len(COPIES) == 9 and set(COPIES) | {"Registry"} == set(CONTRACTS)
    sets = {name: b[name].get("getSignerSet", cm.L(-1)) for name in COPIES}
    assert len(set(sets.values())) == 1, sets                                      # the same members, signers, nodes and EVM wallets
    assert next(iter(sets.values())).split("|")[0] == "0"
    # check (a): the hashStruct the producer computed (Registry's) is what every copy, Custody and Bonds included, recomputes
    invariants.check_copies(b, None)
    reg = json.loads(b["Registry"].get("getSignerSet", cm.L(0)))
    assert reg["hash"] == b.set0_hash()
