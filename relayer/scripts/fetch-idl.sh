#!/usr/bin/env bash
# Fetch the Credits Thrift IDL at the pinned commit into relayer/.idl (git-ignored).
# Usage: scripts/fetch-idl.sh   (run from anywhere; it works relative to relayer/)
#
# If the Go generator rejects an IDL identifier, rename it in the .idl/ copy
# only, in the "patch" section below (binary encoding uses field ids, so the
# wire format is unchanged), and record the patch in README.md.
set -euo pipefail

REPO_URL="https://github.com/CreditsCommunity/thrift-interface-definitions.git"
COMMIT="0b6e6d0d357af8c38ea39256593bfee73187846c"

cd "$(dirname "$0")/.."
IDL=.idl

if [ ! -d "$IDL/.git" ] || [ "$(git -C "$IDL" rev-parse HEAD 2>/dev/null || true)" != "$COMMIT" ]; then
  # .idl is a disposable, git-ignored checkout: start it afresh
  if [ -d "$IDL" ]; then
    mv "$IDL" "$IDL.old.$$"
    rm -r "$IDL.old.$$"
  fi
  mkdir "$IDL"
  git -C "$IDL" init -q
  git -C "$IDL" remote add origin "$REPO_URL"
  git -C "$IDL" fetch -q --depth 1 origin "$COMMIT"
  git -C "$IDL" checkout -q --detach FETCH_HEAD
fi

HEAD="$(git -C "$IDL" rev-parse HEAD)"
if [ "$HEAD" != "$COMMIT" ]; then
  echo "fetch-idl: IDL at $HEAD, expected $COMMIT" >&2
  exit 1
fi

# --- patch: what the Go generator gets wrong ---
# Restore the pristine files first so the patch is idempotent.
git -C "$IDL" checkout -q -- .
# (add sed -i renames here, in .idl/ only)
# a map keyed by the typedef general.Address (binary) is generated as a map of string that is assigned an
# Address and does not compile; binary is the same on the wire
sed -i 's/map<general\.Address, binary>/map<binary, binary>/' "$IDL/executor.thrift"

echo "fetch-idl: IDL ready at $COMMIT"
