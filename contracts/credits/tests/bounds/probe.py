"""Bounds builder of CsUsdcProbe (plan Task 8): the smoke test of tests/perf_bounds.py itself.

The probe's bounded state is MAX_RECORDS records of 32 bytes, filled at most 64 per call, with one
channel end (count and acc over every record), its dedup window and two kept hourly snapshots.
"""
import certs
from bounds import Answer, Call, Refused

MAX_RECORDS = 2048          # CsUsdcProbe.MAX_RECORDS
MAX_FILL = 64               # CsUsdcProbe.MAX_FILL
SMALL_RECORDS = 256
HOUR = 3_600_000
# the synthetic worst case: 2,048 records of 32 bytes in an ArrayList (Java serialization about 37 B
# each), the channel end, the window, two snapshot lines, and the contract's class descriptors
state_target = 100_000

_start = {}


def size(env):
    return SMALL_RECORDS if env.small else MAX_RECORDS


def end(n):
    """(count, acc) of the probe's end after n records: record i = keccak256(i as 8 bytes), key text i."""
    return certs.acc("burns", [(str(i), certs.keccak(i.to_bytes(8, "big"))) for i in range(1, n + 1)])


def line(period, count):
    c, a = end(count)
    return f"{period}|{count}|{c}|0x{a.hex()}"


def build_max(env):
    user = env.key("probe-user")
    n = size(env)
    _start["period"] = env.clock.now // HOUR
    filled = env.ok(user, "fill", env.L(MAX_FILL))
    env.clock.advance(hours=1)                   # a second snapshot, kept beside the first
    while filled < n - 1:
        filled = env.ok(user, "fill", env.L(min(MAX_FILL, n - 1 - filled)))
    env.save("one below the bound")
    assert env.ok(user, "fill", env.L(1)) == n


def calls(env):
    user = env.key("probe-user")
    n = size(env)
    p = _start["period"]
    c, a = end(n)
    full = n == MAX_RECORDS
    return [
        Call("fill 1 to the bound", user, "fill", (env.L(1),), Answer(n), state="one below the bound"),
        Call("fill 65 (above MAX_FILL)", user, "fill", (env.L(MAX_FILL + 1),), Refused("limit: records")),
        Call("fill 1 more" + (" (above the bound)" if full else " (small scale: below the bound)"), user, "fill",
             (env.L(1),), Refused("limit: records") if full else Answer(n + 1)),
        Call("getCount", None, "getCount", (), Answer(n)),
        Call("getChannels", None, "getChannels", (), Answer(f"burns|source|{c}|0x{a.hex()}")),
        Call("getSnapshot", None, "getSnapshot", (), Answer(f"{p}|0|0|0x{'00' * 32}\n" + line(p + 1, MAX_FILL))),
        Call("getKeccakAbc", None, "getKeccakAbc", (),
             Answer("0x4e03657aea45a94fc7d47ba826c8d667c0d1e6e33a64a036ec44f58fa12d6c45")),
    ]
