#!/usr/bin/env bash
# Smoke run against the Amoy deployment in deploy/testnet-deployment.json: mint, deposit, claim, pause, unpause.
# Keys: DEPLOYER_KEY_FILE and SMOKE_KEYS_DIR/founder{1,2,3}.key. They never leave the forge process environment.
# DRY_RUN=1 simulates against the RPC without broadcasting.
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=script/keyfile.sh
. script/keyfile.sh
: "${DEPLOYER_KEY_FILE:?path to the deployer key file}"; : "${SMOKE_KEYS_DIR:?directory of founder{1,2,3}.key}"
: "${AMOY_RPC:?Polygon Amoy RPC URL}"
for f in "$DEPLOYER_KEY_FILE" "$SMOKE_KEYS_DIR"/founder1.key "$SMOKE_KEYS_DIR"/founder2.key "$SMOKE_KEYS_DIR"/founder3.key; do
  check_key_file "$f"
done
[ "$(cast chain-id --rpc-url "$AMOY_RPC")" = 80002 ] || { echo "RPC is not Polygon Amoy" >&2; exit 1; }
key="$(read_key "$DEPLOYER_KEY_FILE")"
k1="$(read_key "$SMOKE_KEYS_DIR/founder1.key")"
k2="$(read_key "$SMOKE_KEYS_DIR/founder2.key")"
k3="$(read_key "$SMOKE_KEYS_DIR/founder3.key")"
broadcast=(--broadcast)
if [ "${DRY_RUN:-0}" = 1 ]; then broadcast=(); fi
DEPLOYER_PRIVATE_KEY="$key" SMOKE_PK_1="$k1" SMOKE_PK_2="$k2" SMOKE_PK_3="$k3" \
  exec forge script script/Smoke.s.sol --rpc-url "$AMOY_RPC" "${broadcast[@]}" "$@"
