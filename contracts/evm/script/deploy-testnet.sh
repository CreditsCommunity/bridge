#!/usr/bin/env bash
# Deploy UsdcVault (and its four libraries, and MockUsdc unless USDC_ADDRESS is set) to Polygon Amoy (chainId 80002).
# The key never leaves the forge process environment. Extra arguments go to forge (e.g. --verify).
# Dry run by default: forge simulates against the RPC and writes deploy/dryrun-deployment.json.
# Only BROADCAST=1, exactly, sends the transactions and writes deploy/testnet-deployment.json.
set -euo pipefail
if [[ $- == *x* ]]; then { set +x; } 2>/dev/null; echo "refusing to run with xtrace on: it would print the key" >&2; exit 1; fi
{ set +x; } 2>/dev/null
cd "$(dirname "$0")/.."
# shellcheck source=script/keyfile.sh
. script/keyfile.sh
: "${DEPLOYER_KEY_FILE:?path to the deployer key file}"; : "${AMOY_RPC:?Polygon Amoy RPC URL}"
check_key_file "$DEPLOYER_KEY_FILE"
[ "$(cast chain-id --rpc-url "$AMOY_RPC")" = 80002 ] || { echo "RPC is not Polygon Amoy" >&2; exit 1; }
if [ -n "${POLYGONSCAN_API_KEY:-}" ]; then export ETHERSCAN_API_KEY="$POLYGONSCAN_API_KEY"; fi
if [ "${BROADCAST:-}" = 1 ]; then
  broadcast=(--broadcast)
  echo "BROADCAST=1: transactions will be sent to Polygon Amoy" >&2
else
  broadcast=()
  export DEPLOYMENT_FILE="${DEPLOYMENT_FILE:-deploy/dryrun-deployment.json}"
  echo "dry run (set BROADCAST=1 to send): nothing will be sent" >&2
fi
key="$(read_key "$DEPLOYER_KEY_FILE")"
GIT_COMMIT="$(git rev-parse HEAD)" DEPLOYER_PRIVATE_KEY="$key" \
  exec forge script script/Deploy.s.sol --rpc-url "$AMOY_RPC" "${broadcast[@]}" "$@"
