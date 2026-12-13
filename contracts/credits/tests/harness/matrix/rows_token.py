"""Token's rows of the certificate matrix (plan Tasks 15, 18): Genesis (more than half of set 0, SET0_HASH, the cap
rules), SignerSet (T of the copy, the vault's rule), VaultView (T, a newer hour), MintOrder (T, window 256 over
depositId), ExchangeDebits (T, strict fromId, a void debit here), Decision of each Token kind (block, param, migration
at a majority; voidShortfall at two thirds), and Mint refused `state` (N15: Mint applies it, Token never does).

Three founders: every threshold is 2 (majority and ceil(2N/3) alike). Targets: "Token" is the contract after its
genesis; "Token(unlinked)" a fresh one, for the Genesis row; "Token(<kind>)" after the genesis, one per Decision kind
(a row is one (type, target) pair).
"""
import pathlib
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent.parent / "token"))

import certs  # noqa: E402
import contract as cm  # noqa: E402
import tenv  # noqa: E402
from checks import Row  # noqa: E402


class Env:
    def __init__(self, deploy, clock):
        self.deploy = deploy
        self.clock = clock
        self.who = cm.key("t-matrix-relayer")
        self.keys, self.members, self.set_hash = tenv.set0(3)
        self.signer = certs.TestSigner(self.keys, chain_id=137, bridge=tenv.REG, vault=tenv.VAULT)
        self._made = {}

    def fresh(self, target):
        return self.deploy("CsUsdcToken", tenv.consts_for(self.set_hash))

    def contract(self, target):
        if target not in self._made:
            c = self.fresh(target)
            if target != "Token(unlinked)":
                assert c.relay(self.who, tenv.genesis_cert(self.signer, self.members, self.set_hash)) == "applied"
            self._made[target] = c
        return self._made[target]

    def others(self, row):
        """Mint is never accepted by Token (N15)."""
        return [self.contract("Token")]

    def need(self, row):
        return 2

    def state(self, c):
        return c.get("getState") + "#" + c.get("getSignerSet", cm.L(-1)) + "#" + c.get("getGenesis") + "#" + \
            c.get("getChannels") + "#" + c.get("getAccounts") + "#" + c.get("getVaultView")


def make_env(deploy, clock):
    return Env(deploy, clock)


def next_set(env):
    return env.signer.signer_set(1, tenv.members(certs.make_keys(3, "t-member-next")))


def vault_view(env):
    return env.signer.cert("VaultView", [env.clock.now // 3_600_000, 1, 0, 0, 0, 0, False, 0])


def mint_order(env):
    return env.signer.cert("MintOrder", [0, cm.key("t-matrix-to"), 2_000_000, 50_000, 1_000_000, 70_000])


def mint(env):
    return env.signer.cert("Mint", [0, cm.key("t-matrix-to"), 2_000_000, 0, b"\x22" * 32])


def block(env):
    return env.signer.cert("Decision", [7, tenv.K_BLOCK, 1, certs.payload_hash(""), certs.payload_hash(""),
                                        env.clock.now], "|")


def decision(kind, key, value):
    def build(env):
        return env.signer.cert("Decision", [7, kind, 1, certs.payload_hash(key), certs.payload_hash(value),
                                            env.clock.now], f"{key}|{value}")
    return build


def debits(env):
    return env.signer.cert("ExchangeDebits", [0, 0, None], f"0:5:0:{cm.b58(cm.key('t-matrix-to'))}:1.000000")


CHECKS = {"threshold_edge", "replay", "replay_same_block", "noncanonical", "before_genesis"}

ROWS = [
    Row("Genesis", "Token(unlinked)", lambda env: tenv.genesis_cert(env.signer, env.members, env.set_hash),
        {"threshold_edge", "replay", "replay_same_block", "noncanonical"}),
    Row("SignerSet", "Token", next_set, CHECKS),
    Row("VaultView", "Token", vault_view, CHECKS),
    Row("MintOrder", "Token", mint_order, CHECKS),
    Row("ExchangeDebits", "Token", debits, CHECKS),
    Row("Decision", "Token(block)", block, CHECKS),
    Row("Decision", "Token(param)", decision(tenv.K_PARAM, "bridgeFee", "0.1"), CHECKS),
    Row("Decision", "Token(migration)", decision(tenv.K_MIGRATION, cm.b58(cm.key("t-new-token")), "0x" + "9e" * 20),
        CHECKS),
    Row("Decision", "Token(voidShortfall)", decision(tenv.K_VOID_SHORTFALL, "", "3,4"), CHECKS),
    Row("Mint", "Token", mint, {"wrong_target"}),
]
