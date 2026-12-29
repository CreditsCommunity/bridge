# shellcheck shell=bash
# Key file helpers for deploy-testnet.sh and smoke-testnet.sh. Sourced, never run.
# A key file is either a raw hex private key or a JSON object whose "key" field holds it.
# The key is never echoed: read_key writes it to stdout for a command substitution only.

# xtrace would print the key on every assignment that holds it: turn it off for the caller, and refuse in read_key.
{ set +x; } 2>/dev/null

# check_key_file FILE: mode 600 and outside the repository.
check_key_file() {
  local f="$1"
  [ -f "$f" ] || { echo "key file not found: $f" >&2; return 1; }
  [ "$(stat -c %a "$f")" = 600 ] || { echo "key file must have mode 600: $f" >&2; return 1; }
  case "$(realpath "$f")" in
    "$(git rev-parse --show-toplevel)"/*) echo "key file must be outside the repository: $f" >&2; return 1 ;;
  esac
}

# read_key FILE: prints the key as 0x + 64 hex digits, or fails with a message that never contains it.
read_key() {
  if [[ $- == *x* ]]; then { set +x; } 2>/dev/null; echo "refusing to read a key with xtrace on" >&2; return 1; fi
  python3 -I -c '
import json, re, sys
raw = open(sys.argv[1], encoding="utf-8").read().strip()
if raw.startswith("{"):
    try:
        raw = str(json.loads(raw).get("key", ""))
    except ValueError:
        sys.exit("key file: invalid JSON")
k = raw.strip().lower()
k = k[2:] if k.startswith("0x") else k
if not re.fullmatch(r"[0-9a-f]{64}", k):
    sys.exit("key file: not a 32-byte hex private key")
sys.stdout.write("0x" + k)
' "$1"
}
