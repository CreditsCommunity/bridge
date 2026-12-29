#!/usr/bin/env bash
# Compile one group's generated contract against the API stubs with its unit tests, then run them.
# Usage: unit.sh lib|token|mint|custody|bonds|exchange|registry|attest|tally|rewards|gov [Class[.method] ...]
#   (no Class: every unit/<group>/*Test.java). lib tests the aggregate gen/CsUsdcLib.java.
# Compiles tests/stubs, gen/<Contract>.java, unit/common/*.java and unit/<group>/*.java.
set -euo pipefail
cd "$(dirname "$0")"
usage() {
  echo "usage: unit.sh lib|token|mint|custody|bonds|exchange|registry|attest|tally|rewards|gov [Class[.method] ...]" >&2
  exit 2
}
[ "$#" -ge 1 ] || usage
group=$1
shift
case "$group" in
  lib) gen=CsUsdcLib ;;
  token) gen=CsUsdcToken ;;
  mint) gen=CsUsdcMint ;;
  custody) gen=CsUsdcCustody ;;
  exchange) gen=CsUsdcExchange ;;
  bonds) gen=CsUsdcBonds ;;
  registry) gen=CsUsdcRegistry ;;
  attest) gen=CsUsdcAttest ;;
  tally) gen=CsUsdcTally ;;
  rewards) gen=CsUsdcRewards ;;
  gov) gen=CsUsdcGov ;;
  *) usage ;;
esac
[ -f "../gen/$gen.java" ] || { echo "unit.sh: ../gen/$gen.java missing (run tools/assemble.py)" >&2; exit 1; }
[ -d "unit/$group" ] || { echo "unit.sh: no tests in unit/$group" >&2; exit 1; }
OUT=$(mktemp -d "${TMPDIR:-/tmp}/csusdc-unit-$group.XXXXXX")
trap 'rm -rf "$OUT"' EXIT
mapfile -t stubs < <(find stubs -name '*.java' | sort)
javac --release 11 -encoding UTF-8 -Xlint:-options -d "$OUT" "${stubs[@]}" "../gen/$gen.java" \
  unit/common/*.java "unit/$group"/*.java
if [ "$#" -eq 0 ]; then
  set -- $(cd "unit/$group" && ls *Test.java | sed 's/\.java$//')
fi
java -cp "$OUT" UnitTests "$@"
