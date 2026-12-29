#!/usr/bin/env python3
"""One-line faults of UsdcVault.sol that the invariant campaign must catch: `mutants.py --list`, `mutants.py NAME FILE`."""
import sys

MUTANTS = {
    # a refused queued payout does not give the user funds back
    "refused-loses-funds": ("            q.unlockTime = SET_ASIDE;\n            userUsdc += amount;", "            q.unlockTime = SET_ASIDE;"),
    # a paid queued entry can be paid again
    "paid-twice": ("            emit QueuedClaimPaid(index, q.withdrawalId);\n            emit Claimed(q.withdrawalId, q.kind, to, amount);",
                   "            q.paid = false;\n            emit QueuedClaimPaid(index, q.withdrawalId);\n"
                   "            emit Claimed(q.withdrawalId, q.kind, to, amount);"),
    # the head passes an entry that is only locked
    "head-passes-locked": ("(_queue[h].paid || _queue[h].unlockTime == SET_ASIDE)",
                           "(_queue[h].paid || _queue[h].unlockTime > block.timestamp)"),
    # a claim that has to wait 24 hours is payable at once
    "no-delay": ("uint64(delayed ? block.timestamp + CLAIM_DELAY : block.timestamp)", "uint64(block.timestamp)"),
    # a direct claim is not counted against the user funds
    "direct-not-counted": ("        userUsdc -= amount;\n        _window.add(block.timestamp, amount);\n    }",
                           "        _window.add(block.timestamp, amount);\n    }"),
    # a small claim is paid under the full pause too
    "full-pause-pays": ("if (block.timestamp < _ps.fullPauseUntil) revert FullyPaused();", ""),
}

if sys.argv[1] == "--list":
    print("\n".join(MUTANTS))
else:
    old, new = MUTANTS[sys.argv[1]]
    text = open(sys.argv[2]).read()
    assert text.count(old) == 1, f"{sys.argv[1]}: the line is there {text.count(old)} times"
    open(sys.argv[2], "w").write(text.replace(old, new))
