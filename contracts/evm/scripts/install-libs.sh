#!/usr/bin/env bash
# The two Solidity libraries, at their pinned tags, for CI. A download that hangs is stopped and tried again: a clone
# that stalled for nine minutes once ended a job at its time limit.
set -euo pipefail
cd "$(dirname "$0")/.."
for try in 1 2 3; do
    if timeout "${LIBS_TIMEOUT:-120}" forge install --no-git foundry-rs/forge-std@v1.9.4 OpenZeppelin/openzeppelin-contracts@v5.1.0; then
        exit 0
    fi
    echo "the libraries were not installed (attempt $try)" >&2
    rm -rf lib/forge-std lib/openzeppelin-contracts
done
exit 1
