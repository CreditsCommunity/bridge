#!/usr/bin/env python3
"""The network suite of the relayer's end-to-end tests on the private network of CreditsCommunity/node, plan Task 40.

run.sh has no hook for outside scripts: .github/actions/credits-testnet puts this file in the place of ci/testnet/tokens.py,
so run.sh (CONTRACTS=1 TOKENS=1 FUND=1) runs it as

    tokens.py <work_dir> <nodes> [--via N] [--json OUT] [--strict-api]

It runs $RELAYER_E2E_BIN (relayer/e2e/run.sh with E2E_BUILD_ONLY=1 built it, and the relayers next to it) in the network
mode on that network and exits with its code; <work_dir>/e2e.json is its report. The environment is run.sh's:
RELAYER_E2E_BIN, E2E_REPO, CREDITS_NODE, HARNESS_JAR, HARNESS_JDK, E2E_USERS.
"""
import os
import pathlib
import shutil
import subprocess
import sys


def command(work, nodes, environ):
    """(argv, environment) of the run."""
    work = pathlib.Path(work).resolve()
    binary = environ["RELAYER_E2E_BIN"]
    env = dict(environ, E2E_NET_WORK=str(work), E2E_NET_NODES=str(nodes), E2E_BIN=os.path.dirname(binary))
    argv = [binary, "-mode", "network", "-work", str(work / "e2e"), "-relayers", "7", "-suite", "network",
            "-json", str(work / "e2e.json")]
    return argv, env


def main(args):
    argv, env = command(args[0], int(args[1]), os.environ)
    code = subprocess.run(argv, env=env).returncode
    out = next((args[i + 1] for i, a in enumerate(args[:-1]) if a == "--json"), None)
    report = pathlib.Path(args[0]) / "e2e.json"
    if out and report.exists():
        shutil.copy(report, out)
    if code:
        # run.sh would wait for its target sequence before it reports the failure: stop it now
        print(f"network suite failed ({code}): stopping run.sh", flush=True)
        subprocess.run(["pkill", "-TERM", "-f", "ci/testnet/run.sh"])
    return code


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
