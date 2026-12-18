"""Mint's rows of the certificate matrix (plan Task 20): Genesis (more than half of set 0, SET0_HASH, the cap rules),
SignerSet (T of the copy, the vault's rule), VaultView (T, a newer hour) and Mint (T, once, through `mint`).
Task 21 adds the Decision row of each Mint kind ("Mint(param)", "Mint(minDeposit)", "Mint(conflict)", "Mint(block)":
the contract after its genesis; for conflict one with an open mismatch).

Three founders: T and every majority are 2. Targets: "Mint" is the contract after its genesis; "Mint(unlinked)" a
fresh one, for the Genesis row (a row is one (type, target) pair). The Mint row is submitted with `mint`, not `relay`
(Row.method), so it declares only the checks of a certificate that needs no relay text.
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "mint"))

import certs  # noqa: E402
import contract as cm  # noqa: E402
import menv  # noqa: E402
from checks import Row  # noqa: E402


class Env:
    def __init__(self, deploy, clock):
        self.deploy = deploy
        self.clock = clock
        self.who = cm.key("m-matrix-relayer")
        self.keys, self.members, self.set_hash = menv.set0(3)
        self.signer = certs.TestSigner(self.keys, chain_id=137, bridge=menv.REG, vault=menv.VAULT)
        self._made = {}

    def fresh(self, target):
        return self.deploy("CsUsdcMint", menv.consts_for(self.set_hash))

    def contract(self, target):
        if target not in self._made:
            c = self.fresh(target)
            if target != "Mint(unlinked)":
                assert c.relay(self.who, menv.genesis_cert(self.signer, self.members, self.set_hash)) == "applied"
            if target == "Mint(conflict)":
                self.open_mismatch(c)
            self._made[target] = c
        return self._made[target]

    def open_mismatch(self, c):
        """A minted deposit 0 and another hash signed by T members: Mint is in `mismatch`."""
        cert = self.signer.cert("Mint", [0, cm.key("m-matrix-to"), 2_000_000, 70_000, menv.tx_hash(0)])
        c.ok(self.who, "mint", *menv.mint_args(cert))
        other = self.signer.cert("Mint", [0, cm.key("m-matrix-to"), 2_000_000, 70_000, certs.keccak(text="m-matrix-other")])
        assert c.ok(self.who, "reportMintSigs", *menv.mint_args(other)) == "mismatch"

    def need(self, row):
        return 2

    def state(self, c):
        return c.get("getState") + "#" + c.get("getSignerSet", cm.L(-1)) + "#" + c.get("getGenesis") + "#" + \
            c.get("getChannels") + "#" + c.get("getMintedBelow") + "#" + c.get("getVaultView")


def make_env(deploy, clock):
    return Env(deploy, clock)


def next_set(env):
    return env.signer.signer_set(1, menv.members(certs.make_keys(3, "m-member-next")))


def vault_view(env):
    return env.signer.cert("VaultView", [env.clock.now // 3_600_000, 1, 0, 0, 0, 0, False, 0])


def mint(env):
    return env.signer.cert("Mint", [0, cm.key("m-matrix-to"), 2_000_000, 70_000, menv.tx_hash(0)])


def decision(kind, key, value):
    def build(env):
        return env.signer.cert("Decision", [7, kind, 1, certs.payload_hash(key), certs.payload_hash(value),
                                            env.clock.now], f"{key}|{value}")
    return build


def conflict(env):
    h = env.contract("Mint(conflict)").get("getMismatch").split("|")[1]
    return decision(menv.K_CONFLICT, "0", h)(env)


CHECKS = {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}

ROWS = [
    Row("Genesis", "Mint(unlinked)", lambda env: menv.genesis_cert(env.signer, env.members, env.set_hash),
        {"threshold_edge", "replay", "replay_same_block", "noncanonical"}),
    Row("SignerSet", "Mint", next_set, CHECKS),
    Row("VaultView", "Mint", vault_view, CHECKS),
    Row("Mint", "Mint", mint, {"threshold_edge", "replay", "replay_same_block", "before_genesis"},
        method="mint", args=menv.mint_args),
    Row("Decision", "Mint(block)", decision(menv.K_BLOCK, "", ""), CHECKS),
    Row("Decision", "Mint(param)", decision(menv.K_PARAM, "bridgeFee", "0.1"), CHECKS),
    Row("Decision", "Mint(minDeposit)", decision(menv.K_MIN_DEPOSIT, "", "10"), CHECKS),
    Row("Decision", "Mint(conflict)", conflict, CHECKS),
]
