"""Mint approvals (§5.4 approveMint, §5.7). The counting itself is unit-tested (unit/MintsTest.java);
the approveMint scenarios come with Task 8, once a contract can reach Normal."""
from bridge import D, L, S, b58

TX = "0x" + "ab" * 32


def test_approve_mint_refused_in_bootstrap(bridge, r1, alice):
    bridge.fails(r1, "approveMint", L(0), S(b58(alice)), D("100"), D("0.02"), S(TX), S("v1"), prefix="state")
    assert bridge.getj("getMint", L(0)) == {"id": 0, "status": "none", "hashes": [], "evicted": []}
    assert int(bridge.get("getMintedBelow")) == 0
    a = bridge.accounts()
    assert a["supply"] == "0.000000" and a["fund"] == "0.000000"
