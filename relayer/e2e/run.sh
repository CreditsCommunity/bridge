#!/usr/bin/env bash
# The end-to-end tests of the relayer (plan Task 38), on this machine only: a local Anvil, the harness node, fixed test
# keys, no public RPC and no live node.
#
#   HARNESS_JAR=contract-executor.jar HARNESS_JDK=JDK_DIR CREDITS_NODE=node-checkout \
#     relayer/e2e/run.sh WORK_DIR [SUITE]
#
# HARNESS_JAR is the community executor (executor-community-4 or later, started in its module form). WORK_DIR must be
# new or empty; its logs/ holds what each process printed and e2e.json the result. Needs go, thrift 0.19.0, forge and
# anvil (with contracts/evm's libraries installed), node 20, python3 with thriftpy2, pynacl and base58.
# E2E_RELEASE=1 runs the relayers as released, built with no tags (no fault switches): for the suites that switch no
# fault on and jump no clock (smoke).
# E2E_READERS=1 (harness) runs an executor of its own for each relayer's reads (-Xmx of E2E_READER_HEAP MB), and ends
# the run rather than let the machine swap. E2E_SUBMIT_TURN is the relayers' submit_turn (5s), E2E_RELAYER_METER the
# seconds between two reports of their loop times. Every run records the machine's load (logs/machine.jsonl) and sums
# it up in e2e.json and summary.txt.
# E2E_USERS=a,b,c runs each relayer as its own OS user (sudo -n), so that the key isolation check is the real one.
set -euo pipefail

work=${1:?usage: run.sh WORK_DIR [SUITE]}
suite=${2:-smoke}
repo=$(cd "$(dirname "$0")/../.." && pwd)
mode=${E2E_MODE:-harness}
relayers=${E2E_RELAYERS:-3}
if [ "$mode" != harness ]; then
  echo "run.sh: mode $mode is not written yet: only harness" >&2
  exit 2
fi
: "${HARNESS_JAR:?}" "${HARNESS_JDK:?}" "${CREDITS_NODE:?}"

mkdir -p "$work"
work=$(cd "$work" && pwd)
if [ -n "$(ls -A "$work")" ]; then
  echo "run.sh: $work is not empty" >&2
  exit 2
fi
chmod 755 "$work"
bin=$work/bin
mkdir -p "$bin"

make -C "$repo/relayer" gen
(
  cd "$repo/relayer"
  version=github.com/CreditsCommunity/bridge/relayer/internal/version
  tags=faults
  [ -z "${E2E_RELEASE:-}" ] || tags=
  build() {
    CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-X $version.Tag=$2" -tags "$tags" -o "$bin/$1" ./cmd/relayer
  }
  build relayer e2e
  build relayer-unadmitted e2e-other
  # a release run that got the faults build would prove nothing about the release
  if [ -z "$tags" ] && go version -m "$bin/relayer" | grep -q -- '-tags=.*faults'; then
    echo "run.sh: the release build holds the fault switches" >&2
    exit 1
  fi
  CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$bin/relayer-e2e" ./e2e/cmd/relayer-e2e
)
chmod -R a+rX "$bin"
forge build --root "$repo/contracts/evm" --skip test --skip script
# the network job builds here and runs the binaries from credits_hook.py
[ -z "${E2E_BUILD_ONLY:-}" ] || exit 0

export E2E_REPO=$repo E2E_BIN=$bin
exec "$bin/relayer-e2e" -mode "$mode" -work "$work" -relayers "$relayers" -suite "$suite" -json "$work/e2e.json"
