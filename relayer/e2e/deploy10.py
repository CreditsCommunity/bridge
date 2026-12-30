#!/usr/bin/env python3
"""Deploy the ten Credits contracts on a test network, for the end-to-end tests only (plan Task 38).

    python3 relayer/e2e/deploy10.py wave1 --api HOST:PORT --deployer-key FILE --consts USDC_TOKEN=0x... [K=V ...]
    python3 relayer/e2e/deploy10.py wave2 --api HOST:PORT --deployer-key FILE --consts USDC_TOKEN=0x... REGISTRY_KEY=B58

wave1 deploys Registry and Bonds; wave2, after activateBootstrap, the other eight, with SET0_HASH taken from Registry's
recorded set 0. The constants default to those of the test variant (CONSTS). Each contract is built with
contracts/credits/tools/build.py --deploy at --commit (default HEAD, whose gen/ must be what is built), deployed with the
pointer source (deploy_tx.py, never SmartContractCompile) and checked with verify_deploy.py. The addresses are printed as
JSON on stdout.

Before it reads the key or sends anything, in either wave, the node must show a test chain: SyncStateGet's lastBlock at
most TEST_CHAIN_MAX_BLOCK (a test network starts from 0, Credits mainnet is far above). It also refuses the Polygon
mainnet chain id, an API address that is not loopback or a private one and, by name, this host's mainnet node: never
point it at a mainnet node, which may well have a private address. The deployer's key is read from a file only (the format of the
node's NodePrivate.txt, mode 0600) and never printed. Needs $CREDITS_NODE (or node/), thriftpy2, pynacl and base58.
"""
import argparse
import contextlib
import ipaddress
import json
import os
import pathlib
import re
import stat
import subprocess
import sys
import tempfile
import time

CREDITS = pathlib.Path(__file__).resolve().parents[2] / "contracts" / "credits"
sys.path.insert(0, str(CREDITS / "tools"))

import assemble  # noqa: E402
import build  # noqa: E402
import deploy_tx  # noqa: E402

WAVE1 = ("Registry", "Bonds")
WAVE2 = ("Token", "Mint", "Custody", "Exchange", "Attest", "Tally", "Gov", "Rewards")
MAINNET_CHAIN_ID = 137
CONSTS = {"EVM_CHAIN_ID": "31337L", "BOND_INITIAL": "1000", "MIN_BOND": "500", "BOND_MIN_PAYMENT": "100"}
PRIVATE = [ipaddress.ip_network(n) for n in
           ("127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "::1/128", "fc00::/7")]
ATTEMPTS = 3                          # the official 1518 executor's constants race fails a deploy now and then
LANDED_S = 600
FAILED_DEPLOY = "deployment of contract failed"
TEST_CHAIN_MAX_BLOCK = 5_000_000      # a chain above this is a live one (mainnet: about 190 million)
MAINNET_NODE = "172.17.0.2"           # this host's mainnet node (CLAUDE.md of the workspace)


def say(text):
    print(f"deploy10: {text}", file=sys.stderr, flush=True)


def check_api(api):
    """(host, port) of a loopback or private address given as a literal (no name but localhost is looked up)."""
    host, _, port = api.rpartition(":")
    host = host.strip("[]")
    if host == MAINNET_NODE:
        sys.exit(f"deploy10: --api {api!r}: {MAINNET_NODE} is this host's mainnet node, never a target")
    try:
        address = ipaddress.ip_address("127.0.0.1" if host == "localhost" else host)
    except ValueError:
        address = None
    if address is None or not any(address in n for n in PRIVATE) or not port.isdigit():
        sys.exit(f"deploy10: --api {api!r}: only HOST:PORT with a loopback or private address (tests only)")
    return host, int(port)


def check_consts(items):
    consts = dict(CONSTS)
    for item in items:
        name, eq, value = item.partition("=")
        if not eq:
            sys.exit(f"deploy10: --consts takes K=V, not {item!r}")
        consts[name] = value
    chain = consts["EVM_CHAIN_ID"]
    if not re.fullmatch(r"[0-9]+L?", chain) or int(chain.rstrip("L")) == MAINNET_CHAIN_ID:
        sys.exit(f"deploy10: EVM_CHAIN_ID {chain!r}: a decimal number other than Polygon's {MAINNET_CHAIN_ID}")
    return consts


def load_key(path):
    """The ed25519 signing key of a NodePrivate.txt-format file only its owner can read. Nothing of it is shown."""
    import base58
    import nacl.signing
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    except OSError as e:
        sys.exit(f"deploy10: --deployer-key: {e.strerror}: {path}")
    with os.fdopen(fd, "rb") as f:
        info = os.fstat(f.fileno())
        if not stat.S_ISREG(info.st_mode) or info.st_mode & 0o077:
            sys.exit(f"deploy10: --deployer-key {path}: a regular file with no access for group or others")
        text = f.read(256).strip()
    try:
        raw = base58.b58decode(text)
        key = nacl.signing.SigningKey(raw[:32])
        good = len(raw) == 64 and bytes(key.verify_key) == raw[32:]
    except Exception:                 # the decoder's message would quote the key
        good = False
    if not good:
        sys.exit(f"deploy10: --deployer-key {path}: not a base58 ed25519 secret key of 64 bytes")
    return key


def check_test_chain(host, port):
    """Exit unless the node proves a test chain: the address alone does not, a mainnet node can be a private one."""
    from thriftpy2.protocol import TBinaryProtocolFactory
    from thriftpy2.rpc import make_client
    from thriftpy2.transport import TBufferedTransportFactory
    why = None
    try:
        client = make_client(deploy_tx.thrift()[0].API, host=host, port=port, proto_factory=TBinaryProtocolFactory(),
                             trans_factory=TBufferedTransportFactory(), timeout=30_000)
        try:
            r = client.SyncStateGet()
        finally:
            client.close()
        last = r.lastBlock
        if r.status is None or r.status.code != 0:
            why = f"SyncStateGet failed: {r.status}"
        elif last is None or last < 0:
            why = f"SyncStateGet gives no last block ({last})"
        elif last > TEST_CHAIN_MAX_BLOCK:
            why = f"its last block is {last}, above {TEST_CHAIN_MAX_BLOCK}: a live chain"
    except Exception as e:
        why = f"SyncStateGet failed: {type(e).__name__}: {e}"
    if why:
        sys.exit(f"deploy10: {host}:{port} is not shown to be a test chain, nothing done: {why}")


class Deployer:
    def __init__(self, host, port, key, commit, out):
        self.api, self.general = deploy_tx.thrift()
        self.host, self.port, self.client = host, port, None
        self.connect()
        self.address = f"[{host}]:{port}" if ":" in host else f"{host}:{port}"
        self.key, self.pk, self.commit, self.out = key, bytes(key.verify_key), commit, out

    def connect(self):
        """A new connection: a node ends one that is idle for 30 s, and a build can take longer."""
        from thriftpy2.protocol import TBinaryProtocolFactory
        from thriftpy2.rpc import make_client
        from thriftpy2.transport import TBufferedTransportFactory
        if self.client:
            self.client.close()
        self.client = make_client(self.api.API, host=self.host, port=self.port, proto_factory=TBinaryProtocolFactory(),
                                  trans_factory=TBufferedTransportFactory(), timeout=150_000)

    def build(self, name, consts):
        """(classes, pointer, token standard) of the deploy build of name."""
        build.build(name, consts, self.out, deploy=True, commit=self.commit)
        d = pathlib.Path(self.out) / name
        classes = sorted((p.stem, p.read_bytes()) for p in (d / "classes").glob("*.class"))
        pointer = (d / "pointer.txt").read_bytes().decode("utf-8")
        return classes, pointer, build.token_standard((d / f"{name}.java").read_text(), name)

    def send(self, name, classes, pointer, standard):
        """(address, inner id, status) of one deploy transaction."""
        count = self.client.WalletTransactionsCountGet(self.pk)
        if count.status.code != 0:
            sys.exit(f"deploy10: the node does not know the deployer's wallet: {count.status.message}")
        inner = count.lastTransactionInnerId + 1
        tx = deploy_tx.deploy_transaction(name, classes, pointer, standard, self.pk, inner,
                                          time_ms=int(time.time() * 1000))
        tx.signature = self.key.sign(deploy_tx.signed_payload(tx)).signature
        return tx.target, inner, self.client.TransactionFlow(tx).status

    def deploy(self, name, consts):
        """Build, deploy and verify contract name; its base58 address."""
        import base58
        classes, pointer, standard = self.build(name, consts)
        self.connect()
        for attempt in range(1, ATTEMPTS + 1):
            address, inner, status = self.send(name, classes, pointer, standard)
            if status.message != FAILED_DEPLOY or attempt == ATTEMPTS:
                break
            say(f"{name}: {status.message}, again (attempt {attempt + 1})")
        if status.code not in (0, 4):
            sys.exit(f"deploy10: deploy of {name} refused: status {status.code}: {status.message}")
        deadline = time.time() + LANDED_S
        while self.client.SmartContractGet(address).status.code != 0:
            if time.time() > deadline:
                sys.exit(f"deploy10: deploy of {name} did not land in {LANDED_S} s")
            time.sleep(2)
        b58 = base58.b58encode(address).decode()
        cmd = [sys.executable, str(CREDITS / "tools" / "verify_deploy.py"), name, "--api", self.address,
               "--address", b58, "--deployer", base58.b58encode(self.pk).decode(), "--inner-id", str(inner),
               "--commit", self.commit]
        for k, v in consts.items():
            cmd += ["--const", f"{k}={v}"]
        r = subprocess.run(cmd, capture_output=True, text=True)
        print(r.stdout + r.stderr, file=sys.stderr, end="", flush=True)
        if r.returncode != 0:
            sys.exit(f"deploy10: verify_deploy.py failed for {name} at {b58}")
        return b58

    def set0_hash(self, registry):
        """The hash of Registry's recorded signer set 0, by its plain getter getSignerSet."""
        import base58
        target = base58.b58decode(registry)
        sci = self.api.SmartContractInvocation(method="getSignerSet", params=[self.general.Variant(v_long=0)],
                                               usedContracts=[], forgetNewState=True, version=1)
        zero = self.general.Amount(integral=0, fraction=0)
        r = self.client.TransactionFlow(self.api.Transaction(
            id=0, source=self.pk, target=target, amount=zero, balance=zero, currency=1, signature=bytes(64),
            smartContract=sci, fee=self.api.AmountCommission(commission=deploy_tx.encode_max_fee(10)),
            timeCreation=int(time.time() * 1000), type=2))
        value = r.smart_contract_result.v_string if r.status.code == 0 and r.smart_contract_result else None
        try:
            return "0x" + json.loads(value)["hash"][2:]
        except (TypeError, ValueError, KeyError):
            sys.exit(f"deploy10: Registry has no signer set 0 yet (status {r.status.code} {r.status.message!r}, "
                     f"answer {value!r}): run wave2 after activateBootstrap")


def contract_consts(name, consts):
    """The constants the manifest declares for name, from those given."""
    declared = assemble.load_manifest()[1][name]["consts"]
    return {k: consts[k] for k in declared if k in consts}


def main(argv):
    ap = argparse.ArgumentParser(description="Deploy the ten Credits contracts on a test network")
    ap.add_argument("wave", choices=["wave1", "wave2"])
    ap.add_argument("--api", required=True, metavar="HOST:PORT")
    ap.add_argument("--deployer-key", required=True, metavar="FILE")
    ap.add_argument("--consts", nargs="+", action="extend", default=[], metavar="K=V")
    ap.add_argument("--commit", help="the commit the pointer sources name (default: HEAD)")
    ap.add_argument("--out", help="build directory (default: a temporary one)")
    a = ap.parse_args(argv)
    consts = check_consts(a.consts)
    host, port = check_api(a.api)
    known = assemble.load_manifest()[0]
    unknown = sorted(set(consts) - set(known))
    if unknown:
        sys.exit(f"deploy10: unknown constants {' '.join(unknown)} (manifest.json)")
    wanted = ["USDC_TOKEN"] + (["REGISTRY_KEY"] if a.wave == "wave2" else [])
    missing = [k for k in wanted if not consts.get(k)]
    if missing:
        sys.exit(f"deploy10: --consts needs {' '.join(missing)}")
    check_test_chain(host, port)                 # before the key is read and before anything is sent
    key = load_key(a.deployer_key)

    with tempfile.TemporaryDirectory() as tmp:
        d = Deployer(host, port, key, a.commit or build.head_commit(), a.out or tmp)
        out = {}
        try:
            with contextlib.redirect_stdout(sys.stderr):      # stdout carries the addresses only
                if a.wave == "wave2":
                    consts["SET0_HASH"] = d.set0_hash(consts["REGISTRY_KEY"])
                for short in WAVE1 if a.wave == "wave1" else WAVE2:
                    name = "CsUsdc" + short
                    out[short] = d.deploy(name, contract_consts(name, consts))
                    say(f"{name} at {out[short]}")
                    if short == "Registry":
                        consts["REGISTRY_KEY"] = out[short]
        except build.Fail as e:
            sys.exit(f"deploy10: {e}")
    print(json.dumps(out))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
