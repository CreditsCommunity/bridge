#!/usr/bin/env bash
# Deploy UsdcVault (and its four libraries, and MockUsdc unless USDC_ADDRESS is set) to Polygon Amoy (chainId 80002).
# The key never leaves the forge process environment. Extra arguments go to forge (e.g. --verify).
# DRY_RUN=1 simulates against the RPC without broadcasting and writes deploy/dryrun-deployment.json instead.
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=script/keyfile.sh
. script/keyfile.sh
: "${DEPLOYER_KEY_FILE:?path to the deployer key file}"; : "${AMOY_RPC:?Polygon Amoy RPC URL}"
check_key_file "$DEPLOYER_KEY_FILE"
[ "$(cast chain-id --rpc-url "$AMOY_RPC")" = 80002 ] || { echo "RPC is not Polygon Amoy" >&2; exit 1; }
if [ -n "${POLYGONSCAN_API_KEY:-}" ]; then export ETHERSCAN_API_KEY="$POLYGONSCAN_API_KEY"; fi
broadcast=(--broadcast)
if [ "${DRY_RUN:-0}" = 1 ]; then broadcast=(); export DEPLOYMENT_FILE="${DEPLOYMENT_FILE:-deploy/dryrun-deployment.json}"; fi
key="$(read_key "$DEPLOYER_KEY_FILE")"
GIT_COMMIT="$(git rev-parse HEAD)" DEPLOYER_PRIVATE_KEY="$key" \
  exec forge script script/Deploy.s.sol --rpc-url "$AMOY_RPC" "${broadcast[@]}" "$@"
