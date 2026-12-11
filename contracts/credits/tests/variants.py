#!/usr/bin/env python3
"""A contract source with other compile-time constants (plan Decision 3; copied from the legacy
tests/variants.py, with the shape checks of the bridge constants added).

    from variants import with_constants
    src = with_constants(source, {"EVM_CHAIN_ID": "31337L", "USDC_TOKEN": '"0x…"'})

tools/build.py applies the constants of a build with it. CLI:

    python3 variants.py SRC NAME=literal ... > OUT

Each NAME must be declared exactly once as `static final long NAME = ...;` or
`static final String NAME = "...";` on one line, or the call fails. A long literal may omit the L,
a String literal its quotes (a shell strips them).

The bridge constants must have their shape, or be "" (the placeholder of gen/, Decision 3):
USDC_TOKEN a Polygon address (0x + 40 lowercase hex), REGISTRY_KEY a Credits key (base58 of 32
bytes), SET0_HASH a hash (0x + 64 lowercase hex).
"""
import re
import sys

_LONG = re.compile(r"-?\d+L?")
_STRING = re.compile(r'"[^"\\\n]*"')
_B58 = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"


def _base58_32(s):
    """True when s is the base58 of exactly 32 bytes."""
    if not s or any(ch not in _B58 for ch in s):
        return False
    n = 0
    for ch in s:
        n = n * 58 + _B58.index(ch)
    zeros = len(s) - len(s.lstrip("1"))
    return zeros + (n.bit_length() + 7) // 8 == 32 and len(s) == len(_base58_encode(n, zeros))


def _base58_encode(n, zeros):
    out = ""
    while n:
        n, r = divmod(n, 58)
        out = _B58[r] + out
    return "1" * zeros + out


SHAPES = {
    "USDC_TOKEN": ("a Polygon address, 0x + 40 lowercase hex", lambda v: re.fullmatch(r"0x[0-9a-f]{40}", v)),
    "SET0_HASH": ("a hash, 0x + 64 lowercase hex", lambda v: re.fullmatch(r"0x[0-9a-f]{64}", v)),
    "REGISTRY_KEY": ("a Credits key, base58 of 32 bytes", _base58_32),
}


def _literal(kind, name, literal):
    literal = literal.strip()
    if kind == "long":
        if not _LONG.fullmatch(literal):
            raise ValueError(f"{name}: {literal!r} is not a long literal")
        return literal if literal.endswith("L") else literal + "L"
    if not literal.startswith('"'):
        literal = f'"{literal}"'
    if not _STRING.fullmatch(literal):
        raise ValueError(f"{name}: {literal!r} is not a simple String literal")
    value = literal[1:-1]
    if name in SHAPES and value != "" and not SHAPES[name][1](value):
        raise ValueError(f"{name}: {value!r} is not {SHAPES[name][0]}")
    return literal


def with_constants(source: str, constants: dict) -> str:
    for name, literal in constants.items():
        if not re.fullmatch(r"[A-Z][A-Z0-9_]*", name):
            raise ValueError(f"{name!r} is not a constant name")
        pattern = re.compile(r"^(\s*(?:(?:private|public|protected)\s+)?static\s+final\s+(long|String)\s+"
                             + name + r"\s*=\s*)([^;\n]+)(;)", re.MULTILINE)
        found = pattern.findall(source)
        if len(found) != 1:
            raise ValueError(f"{name}: found {len(found)} declarations, expected exactly 1")
        kind = found[0][1]
        value = _literal(kind, name, literal)
        source = pattern.sub(lambda m: m.group(1) + value + m.group(4), source)
    return source


def main(argv):
    if len(argv) < 2:
        print("usage: variants.py SRC NAME=literal ... > OUT", file=sys.stderr)
        return 2
    constants = {}
    for arg in argv[2:]:
        name, sep, literal = arg.partition("=")
        if not sep:
            print(f"variants.py: {arg!r} is not NAME=literal", file=sys.stderr)
            return 2
        constants[name] = literal
    with open(argv[1]) as f:
        source = f.read()
    try:
        sys.stdout.write(with_constants(source, constants))
    except ValueError as e:
        print(f"variants.py: {e}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
