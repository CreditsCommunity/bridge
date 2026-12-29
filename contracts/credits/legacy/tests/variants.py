#!/usr/bin/env python3
"""Variants of CsUsdcBridge.java with other compile-time constants (plan Decision 5).

    from variants import with_constants
    src = with_constants(source, {"EVM_CHAIN_ID": "31337L", "USDC_TOKEN": '"0x…"'})

CLI (for the relayer plan's e2e harness and the private network):

    python3 variants.py SRC NAME=literal ... > OUT

The private-network and e2e set is EVM_CHAIN_ID=31337L BOND_INITIAL=100L MIN_BOND=50L
BOND_MIN_PAYMENT=10L. Each NAME must be declared exactly once as `static final long NAME = ...;`
or `static final String NAME = "...";` on one line, or the call fails. A long literal may omit
the L, a String literal its quotes (a shell strips them).
"""
import re
import sys

_LONG = re.compile(r"-?\d+L?")
_STRING = re.compile(r'"[^"\\\n]*"')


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
