#!/usr/bin/env python3
"""The network suite of the relayer's end-to-end tests on the private network of CreditsCommunity/node, plan Task 40.

run.sh has no hook for outside scripts: .github/actions/credits-testnet puts this file in the place of ci/testnet/tokens.py,
so run.sh (CONTRACTS=1 TOKENS=1 FUND=1) runs it as

    tokens.py <work_dir> <nodes> [--via N] [--json OUT] [--strict-api]

It runs $RELAYER_E2E_BIN (relayer/e2e/run.sh with E2E_BUILD_ONLY=1 built it, and the relayers next to it) in the network
mode on that network and exits with its code; <work_dir>/e2e.json is its report. The environment is run.sh's:
RELAYER_E2E_BIN, E2E_REPO, CREDITS_NODE, HARNESS_JAR, HARNESS_JDK, E2E_USERS and, when not 7, E2E_RELAYERS.

A network that stays up (live.sh, suite network-live) sets E2E_LIVE_DIR: the hook then ends run.sh when the suite ends,
by the process id live.sh wrote there.
"""
import json
import os
import pathlib
import shutil
import signal
import subprocess
import sys


def command(work, nodes, environ):
    """(argv, environment) of the run."""
    work = pathlib.Path(work).resolve()
    binary = environ["RELAYER_E2E_BIN"]
    env = dict(environ, E2E_NET_WORK=str(work), E2E_NET_NODES=str(nodes), E2E_BIN=os.path.dirname(binary))
    argv = [binary, "-mode", "network", "-work", str(work / "e2e"), "-relayers", environ.get("E2E_RELAYERS") or "7", "-suite", environ.get("E2E_NET_SUITE") or "network",
            "-json", str(work / "e2e.json")]
    return argv, env


def node_info(node_dir):
    """What the diagnostic API of node 1 says of itself, and whether its id is its public key (spec 13.2 item 9)."""
    import thriftpy2
    from thriftpy2.protocol import TBinaryProtocolFactory
    from thriftpy2.rpc import make_client
    from thriftpy2.transport import TBufferedTransportFactory
    idl = os.path.join(node_dir, "third-party", "thrift-interface-definitions")
    diag = thriftpy2.load(os.path.join(idl, "apidiag.thrift"), module_name="apidiag_thrift", include_dirs=[idl])
    client = make_client(diag.API_DIAG, host="127.0.0.1", port=9401, proto_factory=TBinaryProtocolFactory(),
                         trans_factory=TBufferedTransportFactory(), timeout=30_000)
    try:
        return client.GetNodeInfo(diag.NodeInfoRequest(session=False, state=False, grayListContent=False,
                                                       blackListContent=False)).info
    finally:
        client.close()


def add_node_info(work, node_dir):
    """Adds facts.node_info to e2e.json; a failure is recorded there, never a reason to fail the run."""
    report = pathlib.Path(work) / "e2e.json"
    if not report.exists():
        return
    try:
        info = node_info(node_dir)
        public = (pathlib.Path(work) / "n1" / "NodePublic.txt").read_text().strip()
        got = {"id_is_node_public_key": info.id == public, "version": info.version,
               "communityVersion": info.communityVersion}
    except Exception as e:
        got = {"error": f"{type(e).__name__}: {e}"}
    data = json.loads(report.read_text())
    data.setdefault("facts", {})["node_info"] = got
    report.write_text(json.dumps(data, indent=2) + "\n")


def end_network(environ, code):
    """Ends run.sh, which would wait for its target sequence, a network that stays up never reaches."""
    live = environ.get("E2E_LIVE_DIR")
    if not live:
        if code:
            print(f"network suite failed ({code}): stopping run.sh", flush=True)
            subprocess.run(["pkill", "-TERM", "-f", "ci/testnet/run.sh"])
        return
    # only the run.sh of this network: a process id used again does not carry its mark
    try:
        pid = int((pathlib.Path(live) / "run.pid").read_text())
        if f"E2E_LIVE_DIR={live}".encode() in pathlib.Path(f"/proc/{pid}/environ").read_bytes().split(b"\0"):
            print(f"the network of {live} ends (suite exit {code}): stopping run.sh", flush=True)
            os.kill(pid, signal.SIGTERM)
    except (OSError, ValueError) as e:
        print(f"run.sh of {live} is not there: {e}", flush=True)


def main(args):
    argv, env = command(args[0], int(args[1]), os.environ)
    code = subprocess.run(argv, env=env).returncode
    add_node_info(args[0], env.get("CREDITS_NODE"))
    out = next((args[i + 1] for i, a in enumerate(args[:-1]) if a == "--json"), None)
    report = pathlib.Path(args[0]) / "e2e.json"
    if out and report.exists():
        shutil.copy(report, out)
    end_network(env, code)
    return code


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
