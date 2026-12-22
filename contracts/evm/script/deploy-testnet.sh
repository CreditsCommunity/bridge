#!/usr/bin/env bash
# Deploy UsdcVault (and its four libraries, and MockUsdc unless USDC_ADDRESS is set) to Polygon Amoy (chainId 80002).
# The key never leaves the forge process environment. Extra arguments go to forge (e.g. --verify, --slow).
# Dry run by default: forge simulates against the RPC and writes deploy/dryrun-deployment.json.
# Only BROADCAST=1, exactly, sends the transactions and writes deploy/testnet-deployment.json.
# FOUNDERS_FILE: the filled founders file (default deploy/amoy-founders.json; deploy/testnet-founders.json is the
# unfilled template and is refused by Deploy).
# Fees: GAS_PRICE_GWEI is the max fee (default 80), PRIORITY_GWEI the tip (default 30; Amoy refuses less than 25).
# GAS_MULTIPLIER (default 120) sets each gas limit as a percentage of forge's simulation.
set -euo pipefail
if [[ $- == *x* ]]; then { set +x; } 2>/dev/null; echo "refusing to run with xtrace on: it would print the key" >&2; exit 1; fi
{ set +x; } 2>/dev/null
cd "$(dirname "$0")/.."
# shellcheck source=script/keyfile.sh
. script/keyfile.sh
: "${DEPLOYER_KEY_FILE:?path to the deployer key file}"; : "${AMOY_RPC:?Polygon Amoy RPC URL}"
export FOUNDERS_FILE="${FOUNDERS_FILE:-deploy/amoy-founders.json}"
[ -f "$FOUNDERS_FILE" ] || { echo "founders file not found: $FOUNDERS_FILE" >&2; exit 1; }
gwei="${GAS_PRICE_GWEI:-80}"; tip="${PRIORITY_GWEI:-30}"; mult="${GAS_MULTIPLIER:-120}"
[[ "$gwei" =~ ^[1-9][0-9]{0,2}$ ]] || { echo "GAS_PRICE_GWEI must be an integer from 1 to 999" >&2; exit 1; }
[[ "$tip" =~ ^[1-9][0-9]{0,2}$ ]] || { echo "PRIORITY_GWEI must be an integer from 1 to 999" >&2; exit 1; }
[ "$tip" -le "$gwei" ] || { echo "PRIORITY_GWEI must not exceed GAS_PRICE_GWEI" >&2; exit 1; }
[[ "$mult" =~ ^[1-9][0-9]{2}$ ]] || { echo "GAS_MULTIPLIER must be a percentage from 100 to 999" >&2; exit 1; }
for a in "$@"; do
  case "$a" in
    --with-gas-price*|--priority-gas-price*|--gas-estimate-multiplier*|--legacy)
      echo "$a is set by this script: use GAS_PRICE_GWEI, PRIORITY_GWEI or GAS_MULTIPLIER" >&2; exit 1 ;;
  esac
done
fees=(--with-gas-price "${gwei}gwei" --priority-gas-price "${tip}gwei" --gas-estimate-multiplier "$mult")
echo "max fee ${gwei} gwei, priority fee ${tip} gwei, gas limit ${mult}% of the simulation" >&2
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
  exec forge script script/Deploy.s.sol --rpc-url "$AMOY_RPC" "${fees[@]}" "${broadcast[@]}" "$@"
