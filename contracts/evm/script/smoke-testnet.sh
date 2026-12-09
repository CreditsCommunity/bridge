#!/usr/bin/env bash
# Smoke run against the Amoy deployment in deploy/testnet-deployment.json: mint, deposits, claim, pause, unpause.
# Keys: DEPLOYER_KEY_FILE and SMOKE_KEYS_DIR/founder{1,2,3}.key. They never leave the forge process environment.
# GAS_PRICE_GWEI (default 80) is both forge's --with-gas-price and the price the gas pool is funded for.
# Dry run by default; only BROADCAST=1, exactly, sends the transactions.
set -euo pipefail
if [[ $- == *x* ]]; then { set +x; } 2>/dev/null; echo "refusing to run with xtrace on: it would print the key" >&2; exit 1; fi
{ set +x; } 2>/dev/null
cd "$(dirname "$0")/.."
# shellcheck source=script/keyfile.sh
. script/keyfile.sh
: "${DEPLOYER_KEY_FILE:?path to the deployer key file}"; : "${SMOKE_KEYS_DIR:?directory of founder{1,2,3}.key}"
: "${AMOY_RPC:?Polygon Amoy RPC URL}"
gwei="${GAS_PRICE_GWEI:-80}"
[[ "$gwei" =~ ^[1-9][0-9]{0,2}$ ]] || { echo "GAS_PRICE_GWEI must be an integer from 1 to 999" >&2; exit 1; }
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
  exec forge script script/Smoke.s.sol --rpc-url "$AMOY_RPC" --with-gas-price "${gwei}gwei" "${broadcast[@]}" "$@"
