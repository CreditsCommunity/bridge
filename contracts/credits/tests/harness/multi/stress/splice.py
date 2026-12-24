"""A contract state made large at once: the byte[] of a table (Recs, D24) replaced inside the serialized state (Java serialization: a
4-byte length, then the bytes). The byte code stays the deployable one and the state is what the public calls would have made; the
tests check the contract's own totals after the splice."""


def table(records) -> bytes:
    """Sorted fixed-length records as one array."""
    return b"".join(sorted(records))


def splice(state: bytes, old: bytes, new: bytes) -> bytes:
    pat = len(old).to_bytes(4, "big") + old
    assert old and state.count(pat) == 1, f"the table must occur once in the state, not {state.count(pat)} times"
    return state.replace(pat, len(new).to_bytes(4, "big") + new)
