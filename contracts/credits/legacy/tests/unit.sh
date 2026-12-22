#!/usr/bin/env bash
# Compile the contract against the API stubs with the unit tests, then run them.
# Usage: unit.sh [Class[.method] ...]   (no argument: every unit/*Test.java)
set -euo pipefail
cd "$(dirname "$0")"
OUT=${TMPDIR:-/tmp}/csusdc-unit
rm -rf "$OUT"
mkdir -p "$OUT"
mapfile -t stubs < <(find stubs -name '*.java' | sort)
javac --release 11 -Xlint:-options -d "$OUT" "${stubs[@]}" ../CsUsdcBridge.java unit/*.java
if [ "$#" -eq 0 ]; then
  set -- $(cd unit && ls *Test.java | sed 's/\.java$//')
fi
exec java -cp "$OUT" UnitTests "$@"
