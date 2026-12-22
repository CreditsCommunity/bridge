"""The end of life across the ten contracts (plan Task 34; spec §5.5.4, §8.10, §3.3): Gov's `block` reaches seven targets, the
bridge stops charging and admitting; with the vault withdraw-only a `migration` decision is held 7 days in Token and then
`migrate` burns with a kind-1 request that Custody records.
(`bondRelease` needs 730 days after the block and is covered by Bonds' own harness.)"""
import json
from decimal import Decimal

import contract as cm
from relay.world import World

DAY = 86_400_000
ALICE = cm.key("m-alice")
NEW_TOKEN = cm.key("m-new-token")
NEW_ADDRESS = cm.key("m-new-address")
EVM = "0x" + "22" * 20
NEW_VAULT = "0x" + "ab" * 20


def test_block_migration_and_bond_release(deploy, clock):
    w = World(deploy, clock)
    w.vault.deposit(ALICE, 200)
    w.settle()
    pid = w.govern("block", wait=False)
    log = w.settle()
    assert sorted(x.split("-> ")[1].split(":")[0] for x in log if x.startswith(f"Decision {pid} ->")) == \
        ["Attest", "Bonds", "Mint", "Registry", "Rewards", "Tally", "Token"]
    assert json.loads(w["Gov"].get("getState"))["blocked"] is True
    assert w["Token"].get("getState").split("|")[1] == "1"
    assert json.loads(w["Registry"].get("getState"))["blocked"] is True
    assert w["Bonds"].get("getState").split("|")[1] == "1"
    # no bridge fee on a burn while blocked
    wid = w["Token"].ok(ALICE, "burnForEvm", cm.D("10"), cm.S(EVM))
    w.settle()
    assert Decimal(w["Custody"].get("getWithdrawal", cm.L(wid)).split("|")[6]) == 10
    # the vault goes withdraw-only, then the migration decision: held 7 days in Token
    w.vault.withdraw_only = True
    w.settle()
    mid = w.govern("migration", cm.b58(NEW_TOKEN), NEW_VAULT)
    t_dec = clock.now
    log = w.settle()
    assert [x for x in log if x.startswith(f"Decision {mid} -> Token: applied")]
    w["Token"].fails(ALICE, "migrate", cm.D("10"), cm.S(cm.b58(NEW_ADDRESS)), cm.S(EVM), prefix="time")
    w.advance(days=7)
    mw = w["Token"].ok(ALICE, "migrate", cm.D("10"), cm.S(cm.b58(NEW_ADDRESS)), cm.S(EVM))
    log = w.settle()
    assert f"Burn {mw} -> Custody: applied" in log
    rec = w["Custody"].get("getWithdrawal", cm.L(mw)).split("|")
    assert rec[1] == "1"                                              # a kind-1 request (migration)
