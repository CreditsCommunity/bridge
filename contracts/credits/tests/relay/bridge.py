"""The ten Credits contracts deployed together in one harness (plan Task 34; spec §5.14, §12.1).

    b = Bridge10(deploy, clock, n=7)
    b.deploy_first_wave()            # Registry (Bootstrap) and Bonds (REGISTRY_KEY = Registry's key)
    b.bootstrap()                    # the founders apply (Registry), bond and bind (Bonds), sign conditions, activate
    b.deploy_second_wave(b.set0_hash())      # Token, Mint, Custody, Exchange, Attest, Tally, Gov and Rewards (SET0_HASH)
    b.genesis()                      # one Genesis signed by every founder, relayed to the ten: {name: answer}

`Bridge10.up(deploy, clock, n)` does all four. Every contract is deployed through `deploy` (contract.deploy_contract,
with the official executor's constants-race retry). The address of each contract is the harness's, derived from its
class name, so a test that deploys the ten always gets the same ten addresses.

Nine contracts keep a signer-set copy: Token, Mint, Custody, Bonds, Exchange, Attest, Tally, Rewards and Gov (the
`CsUsdcRegistry` is the source of the sets). COPIES lists them; `genesis()` relays the Genesis to Registry and to them.
"""
import json
import pathlib
import sys

HARNESS = pathlib.Path(__file__).resolve().parent.parent / "harness"
for sub in ("", "token", "registry", "bonds", "gov", "attest", "custody"):
    p = str(HARNESS / sub) if sub else str(HARNESS)
    if p not in sys.path:
        sys.path.insert(0, p)

import certs  # noqa: E402
import contract as cm  # noqa: E402
import eip712  # noqa: E402
import renv  # noqa: E402
import tenv  # noqa: E402

CHAIN = 137
VAULT = tenv.VAULT
VERSION = tenv.VERSIONS
T0 = tenv.T0
CAP, DAILY, PRICE = tenv.CAP, tenv.DAILY, tenv.PRICE
BOND = "100000"
WAVE1 = ("Registry", "Bonds")
WAVE2 = ("Token", "Mint", "Custody", "Exchange", "Attest", "Tally", "Gov", "Rewards")
CONTRACTS = WAVE1 + WAVE2
COPIES = ("Token", "Mint", "Custody", "Bonds", "Exchange", "Attest", "Tally", "Rewards", "Gov")
# the nine addresses of the Genesis after Registry's key, in the type string's order
GENESIS_ORDER = ("Token", "Custody", "Exchange", "Attest", "Tally", "Gov", "Bonds", "Mint", "Rewards")
Relayer = renv.Relayer
# flag sources: contract, Flags.source, the reasons it raises
FLAG_SOURCES = (("Token", 1, (16,)), ("Attest", 5, (2,)), ("Tally", 6, (4,)), ("Mint", 9, (8,)), ("Rewards", 10, (1,)))


class Archive:
    """What a relayer stores at first sight: the records of superseding channels (statuses, flags), the signer sets and
    the band parameters, which their sources keep only in their latest form. The bridge fills it after every successful
    call to a source contract (a relayer polls every block)."""

    def __init__(self):
        self.statuses = {}            # (nodeWallet b58, seq) -> the status dict of Registry's getRelayerStatus
        self.sets = {}                # nonce -> (members [(signer, node b58, evm)], freeze)
        self.flags = {}               # (source, node b58, reason, seq) -> (on, at)
        self.band = {}                # parameter -> [(executedAt, value text)]


def class_name(name):
    return "CsUsdc" + name


class Bridge10:
    def __init__(self, deploy, clock, n=5, nkeys=6, label="m", patches=None):
        self.deploy = deploy
        self.clock = clock
        self.n = n
        self.patches = dict(patches or {})        # contract name -> (old, new): a test window shrunk (contract.load_classes)
        self.relayers = [Relayer(f"{label}{i}", nkeys=nkeys) for i in range(n)]
        self.contracts = {}
        self.reg_env = None
        self.founders = list(self.relayers)
        self.submitter = cm.key("m-submitter")
        self.archive = Archive()
        self.burn_units = {}                       # burn id -> net units, what the relayers saw (Custody compacts its old records)
        self.watched = list(self.relayers)         # the relayers whose statuses and flags the archive follows

    # ---- deploys ------------------------------------------------------------------------------------------
    @classmethod
    def up(cls, deploy, clock, n=5, **kw):
        b = cls(deploy, clock, n, **kw)
        b.deploy_first_wave()
        b.bootstrap()
        b.deploy_second_wave(b.set0_hash())
        b.genesis()
        return b

    @property
    def reg_key(self):
        return certs.b58decode(self.contracts["Registry"].address)

    def deploy_first_wave(self):
        patch = self.patches.get("Registry")      # a test of 14 or 15 founders lifts the cap of 8 open applications
        self.reg_env = renv.Env(self.deploy, self.clock, c=self.deploy("CsUsdcRegistry", patch=patch) if patch else None)
        self.contracts["Registry"] = self.reg_env.c
        self.contracts["Bonds"] = self.deploy(class_name("Bonds"), {"REGISTRY_KEY": cm.b58(self.reg_key)})
        self._hook("Registry", self._observe_registry)
        return self.contracts

    def deploy_second_wave(self, set0_hash):
        consts = {"REGISTRY_KEY": cm.b58(self.reg_key), "SET0_HASH": set0_hash}
        for name in WAVE2:
            patch = self.patches.get(name)
            self.contracts[name] = self.deploy(class_name(name), consts, patch) if patch else self.deploy(class_name(name), consts)
        for name, _, _ in FLAG_SOURCES:
            self._hook(name, lambda n=name: self._observe_flags(n))
        self._hook("Gov", self._observe_gov)
        return self.contracts

    def __getitem__(self, name):
        return self.contracts[name]

    def key(self, name) -> bytes:
        return certs.b58decode(self.contracts[name].address)

    # ---- bootstrap (spec §5.14 steps 2-4) ------------------------------------------------------------------
    def bind_args(self, r, key=0, nonce=0):
        """The arguments of Bonds' bindBond: the same Bind signatures as Registry's applyRelayer."""
        ws, ss = self.reg_env.bind_sigs(r, key, nonce)
        return (cm.S(r.b58), cm.S(r.evm), cm.S(r.signer(key)), cm.S(cm.b58(r.ret)), cm.L(nonce), cm.S(ws), cm.S(ss))

    def bond(self, r, key=0, nonce=0):
        """The node wallet pays its bond to Bonds and binds it with the same Bind it applies with in Registry."""
        bonds = self.contracts["Bonds"]
        bonds.ok(r.node, "payable", cm.D(BOND), cm.h.v_bytes(b"bond"))
        return bonds.ok(r.node, "bindBond", *self.bind_args(r, key, nonce))

    def bootstrap(self, founders=None):
        """Every founder applies in Registry and bonds in Bonds; all conditions true; the first activates (set 0)."""
        self.founders = list(founders or self.relayers)
        for x in self.founders:
            self.reg_env.apply(x)
            self.bond(x)
        self.reg_env.conditions(self.founders)
        self.contracts["Registry"].ok(self.founders[0].node, "activateBootstrap")

    def set0_hash(self):
        return self.reg_env.set_hash(0)

    # ---- genesis (spec §5.14 step 6) -----------------------------------------------------------------------
    def signer_over(self, rs, vault=VAULT):
        return certs.TestSigner([x.key for x in rs], chain_id=CHAIN, bridge=self.reg_key, vault=vault)

    def genesis_cert(self, signers=None, cap=CAP, daily=DAILY, price=PRICE, t0=T0, versions=VERSION):
        vals = [self.reg_key] + [self.key(n) for n in GENESIS_ORDER]
        vals = [self.key(n) for n in GENESIS_ORDER]
        vals += [VAULT, self.set0_hash(), cap, daily, price, t0, certs.payload_hash(versions)]
        s = self.signer_over(self.founders)
        return s.cert("Genesis", vals, certs.members_text([x.member() for x in self.founders]) + "|" + versions,
                      signers=signers)

    def genesis(self, signers=None, **kw) -> dict:
        """The Genesis relayed to Registry and the nine copies; {contract: answer}."""
        cert = self.genesis_cert(signers, **kw)
        out = {}
        for name in ("Registry",) + COPIES:
            out[name] = self.contracts[name].relay(self.submitter, cert)
        self._observe_gov()
        return out

    def genesis_hashes(self) -> dict:
        return {name: self.contracts[name].get("getGenesis") for name in CONTRACTS}

    def reg_set(self, nonce=-1):
        import json
        return json.loads(self.contracts["Registry"].get("getSignerSet", cm.L(nonce)))

    # ---- the archive (a relayer polls every block; the harness observes after each successful call to a source) ---------
    def _hook(self, name, fn):
        c = self.contracts[name]
        call = c.call

        def hooked(who, method, *args, _call=call, _fn=fn):
            r = _call(who, method, *args)
            if r.get("ok") and not method.startswith("get"):
                _fn()
            return r
        c.call = hooked

    def watch(self, *relayers):
        """Relayers beyond the founders (applicants, later members): the archive follows their statuses and flags."""
        for r in relayers:
            if r not in self.watched:
                self.watched.append(r)
        self._observe_registry()

    def _observe_registry(self):
        reg = self.contracts["Registry"]
        for r in self.watched:
            t = reg.get("getRelayerStatus", cm.S(r.b58))
            if t:
                s = json.loads(t)
                self.archive.statuses.setdefault((r.b58, s["seq"]), s)
        t = reg.get("getSignerSet", cm.L(-1))
        if t:
            s = json.loads(t)
            members = list(zip(s["signers"], s["nodeWallets"], s["evmWallets"]))
            self.archive.sets.setdefault(s["nonce"], (members, s["nonce"] > 0))

    def _observe_flags(self, name):
        src = next(s for s in FLAG_SOURCES if s[0] == name)
        c = self.contracts[name]
        for r in self.watched:
            for reason in src[2]:
                seq, on, at = (int(x) for x in c.get("getFlag", cm.S(r.b58), cm.I(reason)).split("|"))
                if seq:
                    self.archive.flags.setdefault((src[1], r.b58, reason, seq), (on, at))

    def _observe_gov(self):
        t = self.contracts["Gov"].get("getBandParams")
        if not t:
            return
        for k, v in json.loads(t).items():
            h = self.archive.band.setdefault(k, [])
            if not h or h[-1] != (v["executedAt"], v["value"]):
                h.append((v["executedAt"], v["value"]))
