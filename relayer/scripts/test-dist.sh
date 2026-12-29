#!/bin/bash
# The release archive (make dist): its layout, and the same bytes from two builds.
set -euo pipefail
cd "$(dirname "$0")/.."
version=0.0.0-test
top=credits-relayer-$version
archive=dist/$top-linux-amd64.tar.gz

make -s dist VERSION=$version
first=$(sha256sum "$archive")
touch config.example.toml packaging/*
(umask 077 && make -s dist VERSION=$version)
test "$(sha256sum "$archive")" = "$first" || { echo "two builds differ" >&2; exit 1; }

got=$(tar -tzvf "$archive" | awk '{print $1, $2, $6}')
want="drwxr-xr-x 0/0 $top/
-rw-r--r-- 0/0 $top/config.example.toml
-rw-r--r-- 0/0 $top/credits-relayer.service
-rwxr-xr-x 0/0 $top/relayer
-rw-r--r-- 0/0 $top/relayer-guide.it.md
-rw-r--r-- 0/0 $top/relayer-guide.md
-rwxr-xr-x 0/0 $top/relayer-tui"
test "$got" = "$want" || { printf 'archive:\n%s\nwant:\n%s\n' "$got" "$want" >&2; exit 1; }
echo "dist ok: $first"
