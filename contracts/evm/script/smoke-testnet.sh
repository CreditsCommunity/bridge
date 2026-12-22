#!/usr/bin/env bash
# Smoke run against the Amoy deployment in deploy/testnet-deployment.json: mint, deposits, claim, pause, unpause.
# Keys: DEPLOYER_KEY_FILE and SMOKE_KEYS_DIR/founder{1,2,3}.key. They never leave the forge process environment.
# Fees: GAS_PRICE_GWEI is the max fee (default 80) and the price the gas pool is funded for; PRIORITY_GWEI the tip
# (default 30; Amoy refuses less than 25).
# GAS_MULTIPLIER (default 200): forge simulates every call in one EVM context, with storage already warm, so its
# estimates for the later calls are too low on chain (a 130% limit ran out of gas on Amoy).
# Dry run by default; only BROADCAST=1, exactly, sends the transactions.
set -euo pipefail
if [[ $- == *x* ]]; then { set +x; } 2>/dev/null; echo "refusing to run with xtrace on: it would print the key" >&2; exit 1; fi
{ set +x; } 2>/dev/null
cd "$(dirname "$0")/.."
# shellcheck source=script/keyfile.sh
. script/keyfile.sh
: "${DEPLOYER_KEY_FILE:?path to the deployer key file}"; : "${SMOKE_KEYS_DIR:?directory of founder{1,2,3}.key}"
: "${AMOY_RPC:?Polygon Amoy RPC URL}"
gwei="${GAS_PRICE_GWEI:-80}"; tip="${PRIORITY_GWEI:-30}"; mult="${GAS_MULTIPLIER:-200}"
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
for f in "$DEPLOYER_KEY_FILE" "$SMOKE_KEYS_DIR"/founder1.key "$SMOKE_KEYS_DIR"/founder2.key "$SMOKE_KEYS_DIR"/founder3.key; do
  check_key_file "$f"
done
[ "$(cast chain-id --rpc-url "$AMOY_RPC")" = 80002 ] || { echo "RPC is not Polygon Amoy" >&2; exit 1; }
if [ "${BROADCAST:-}" = 1 ]; then
  broadcast=(--broadcast)
  echo "BROADCAST=1: transactions will be sent to Polygon Amoy" >&2
else
  broadcast=()
  echo "dry run (set BROADCAST=1 to send): nothing will be sent" >&2
fi
key="$(read_key "$DEPLOYER_KEY_FILE")"
k1="$(read_key "$SMOKE_KEYS_DIR/founder1.key")"
k2="$(read_key "$SMOKE_KEYS_DIR/founder2.key")"
k3="$(read_key "$SMOKE_KEYS_DIR/founder3.key")"
DEPLOYER_PRIVATE_KEY="$key" SMOKE_PK_1="$k1" SMOKE_PK_2="$k2" SMOKE_PK_3="$k3" SMOKE_GAS_PRICE_GWEI="$gwei" \
  exec forge script script/Smoke.s.sol --rpc-url "$AMOY_RPC" "${fees[@]}" "${broadcast[@]}" "$@"
