#!/usr/bin/env bash
# A private test network that stays up: five real Credits nodes, the ten contracts, three relayers and an Anvil
# "Polygon", on loopback only, for people and for the wallet's tests. Test networks only: its keys are public.
#
#   live.sh start                      builds, starts and returns once the network can trade (some 20 minutes)
#   live.sh status                     exit 0 only while it can trade; prints the deposit page's address
#   live.sh fund PUBLIC_KEY [CS]       test CS to a wallet
#   live.sh deposit PUBLIC_KEY AMOUNT  mints test USDC and deposits it; AMOUNT is before the bridge's fee
#   live.sh claim WITHDRAWAL_ID        collects a withdrawal on Anvil
#   live.sh stop                       ends every process it started
#
# LIVE_DIR (default ~/credits-live, a short path without spaces) holds everything, and live.json and
# wallet-testnet.json once the network is ready. start needs:
#   NODE_BIN       the node built with CREDITS_TESTNET=ON (the artifact of relayer.yml), its NODE_BIN.sha256 beside it
#   CREDITS_NODE   a checkout of CreditsCommunity/node at the release of that binary, with
#                  third-party/thrift-interface-definitions; it is only read
#   HARNESS_JAR    contract-executor.jar of the community executor
#   HARNESS_JDK    a JDK 11
# and, on the PATH, go, thrift 0.19.0, forge, anvil, node 20, cc, python3 with thriftpy2, base58 and pynacl.
# E2E_LIVE_HOURS (default 8, at most 72; 1.5 is 90 minutes) is how long it stays up: it always has a limit.
# E2E_ANVIL_PORT (8545) and E2E_CLAIM_PORT (8640) are the ports to tunnel, with the nodes' 9090 and 9401.
set -euo pipefail

# wherever it is run from, and also through a link
repo=$(cd "$(dirname "$(readlink -f "$0")")/../.." && pwd)
dir=${LIVE_DIR:-$HOME/credits-live}
command=${1:-}
[ $# -eq 0 ] || shift

usage() {
  sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//' >&2
  exit 2
}
die() {
  echo "live.sh: $*" >&2
  exit 1
}

case $dir in
  /*) ;;
  *) die "LIVE_DIR must be an absolute path" ;;
esac
# the relayers' control sockets live below it, and a socket's path has 107 bytes at most
if [[ $dir == *[[:space:]]* ]] || [ ${#dir} -gt 70 ]; then die "LIVE_DIR: at most 70 characters and no spaces"; fi
bin=$dir/build/bin/relayer-e2e

live() {
  E2E_REPO=$repo "$bin" live -dir "$dir" "$@"
}

start() {
  : "${NODE_BIN:?}" "${CREDITS_NODE:?}" "${HARNESS_JAR:?}" "${HARNESS_JDK:?}"
  local hours=${E2E_LIVE_HOURS:-8} anvil_port=${E2E_ANVIL_PORT:-8545} claim_port=${E2E_CLAIM_PORT:-8640}
  [[ $hours =~ ^[0-9]+(\.[0-9]+)?$ ]] && awk -v h="$hours" 'BEGIN { exit !(h > 0 && h <= 72) }' ||
    die "E2E_LIVE_HOURS: a number of hours above 0, at most 72"
  for tool in go thrift forge anvil node cc python3; do
    command -v "$tool" >/dev/null || die "$tool is not on the PATH"
  done
  python3 -c 'import thriftpy2, base58, nacl' || die "python3 needs thriftpy2, base58 and pynacl"
  [ -f "$CREDITS_NODE/ci/testnet/run.sh" ] || die "$CREDITS_NODE holds no ci/testnet/run.sh"
  [ -f "$CREDITS_NODE/third-party/thrift-interface-definitions/api.thrift" ] ||
    die "$CREDITS_NODE: third-party/thrift-interface-definitions is not checked out"
  [ -f "$CREDITS_NODE/samples/contracts/Counter.java" ] || die "$CREDITS_NODE holds no samples/contracts"
  [ -f "$NODE_BIN.sha256" ] || die "$NODE_BIN.sha256 is not there"
  echo "$(cut -d' ' -f1 "$NODE_BIN.sha256")  $NODE_BIN" | sha256sum -c --quiet - || die "$NODE_BIN is not the build of its sha256"
  # only a test build reads the key that gets the genesis funds
  grep -q CS_TESTNET_GENESIS_KEY "$NODE_BIN" || die "$NODE_BIN is not a CREDITS_TESTNET=ON build"
  # another node on one of these ports would be taken for one of this network
  python3 - "$anvil_port" "$claim_port" <<'PY' || die "a port of the network is taken: nothing is started"
import socket
import sys
ports = [9090, int(sys.argv[1]), int(sys.argv[2])] + [base + i for base in (6000, 9200, 9300, 9400) for i in range(1, 6)]
ports += [9100 + i for i in range(2, 6)]
taken = []
for port in ports:
    s = socket.socket()
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    try:
        s.bind(("0.0.0.0", port))
    except OSError:
        taken.append(port)
    finally:
        s.close()
if taken:
    sys.exit(f"ports taken: {taken}")
PY

  if [ -e "$dir" ] && [ -n "$(ls -A "$dir")" ]; then
    [ -f "$dir/.credits-live" ] || die "$dir is not empty and not a live network's"
    [ ! -x "$bin" ] || live stop || die "the earlier network of $dir could not be stopped"
    rm -rf "$dir/build" "$dir/node" "$dir/net" "$dir/claim" "$dir/stop" "$dir/run.pid" "$dir/run.log" "$dir/loopback.so"
  fi
  mkdir -p "$dir"
  chmod 700 "$dir"
  touch "$dir/.credits-live"

  E2E_BUILD_ONLY=1 "$repo/relayer/e2e/run.sh" "$dir/build"
  # the node has no setting for the address of its APIs: it and its executors are bound on loopback by this
  cc -shared -fPIC -O2 -Wall -o "$dir/loopback.so" "$repo/relayer/e2e/loopback.c" -ldl
  # run.sh runs from a copy, with our hook in the place of its tokens.py: the checkout stays as it is
  mkdir -p "$dir/node/third-party" "$dir/node/build/client" "$dir/node/samples"
  cp -a "$CREDITS_NODE/ci" "$CREDITS_NODE/packaging" "$dir/node/"
  cp -a "$CREDITS_NODE/third-party/thrift-interface-definitions" "$dir/node/third-party/"
  cp -a "$CREDITS_NODE/samples/contracts" "$dir/node/samples/" # run.sh's contract scripts read them
  [ -f "$dir/node/ci/testnet/node_tokens.py" ] || cp "$dir/node/ci/testnet/tokens.py" "$dir/node/ci/testnet/node_tokens.py"
  cp "$repo/relayer/e2e/credits_hook.py" "$dir/node/ci/testnet/tokens.py"
  cp "$NODE_BIN" "$dir/node/build/client/node"
  chmod +x "$dir/node/build/client/node"

  # run.sh ends a run at its target sequence or after TIMEOUT_MIN: the target is never reached, and the timeout, with
  # the time of the setup, is the limit should the suite's own fail. Restart test off.
  local timeout
  timeout=$(awk -v h="$hours" 'BEGIN { printf "%d", h * 60 + 90 }')
  (
    cd "$dir/node"
    # setsid: the network is not ended with the shell that started it
    env E2E_LIVE_DIR="$dir" E2E_LIVE_HOURS="$hours" E2E_ANVIL_PORT="$anvil_port" E2E_CLAIM_PORT="$claim_port" \
      E2E_NET_SUITE=network-live E2E_RELAYERS=3 E2E_REPO="$repo" RELAYER_E2E_BIN="$bin" CREDITS_NODE="$dir/node" \
      EXECUTOR_JAR="$HARNESS_JAR" JAVA_HOME="$HARNESS_JDK" EXECUTOR_JAVA_OPTS=-Xmx256m LD_PRELOAD="$dir/loopback.so" \
      WORK="$dir/net" NODES=5 TARGET_SEQ=1000000000 TIMEOUT_MIN="$timeout" RESTART_AT=0 CONTRACTS=1 TOKENS=1 \
      TOKENS_VIA=1 FUND=1 LOAD_SECONDS=60 SAMPLE_SECONDS=0 \
      setsid ci/testnet/run.sh build/client/node </dev/null >"$dir/run.log" 2>&1 &
    echo $! >"$dir/run.pid"
  )
  local pid
  pid=$(cat "$dir/run.pid")
  echo "live.sh: started (log $dir/run.log); waiting until the network can trade"
  for _ in $(seq 1 540); do
    if [ -f "$dir/live.json" ]; then
      cat "$dir/live.json"
      live status
      echo "live.sh: ready; $dir/live.json and $dir/wallet-testnet.json"
      python3 -I -c 'import json, sys; print("live.sh: deposit page", json.load(open(sys.argv[1]))["depositPage"])' \
        "$dir/live.json"
      return
    fi
    kill -0 "$pid" 2>/dev/null || break
    sleep 5
  done
  tail -n 40 "$dir/run.log" "$dir/net/tokens.log" >&2 || true
  live stop || true
  die "the network did not become ready"
}

case $command in
  start)
    [ $# -eq 0 ] || usage
    start
    ;;
  status | stop | fund | deposit | claim | orders)
    if [ ! -x "$bin" ]; then
      [ "$command" = stop ] && exit 0 # nothing was ever started
      die "no network in $dir (live.sh start)"
    fi
    live "$command" "$@"
    ;;
  *) usage ;;
esac
