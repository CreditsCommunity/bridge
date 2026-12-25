"""Spam by a stranger: the cheapest calls that fill a bounded table, the per-wallet caps that refuse one step beyond, with the
cost in CS / csUSDC. The global bounds (1,000 asks, 1,024 open credits, 768 claims) are built and refused beyond by the
bounds builders (tests/bounds/exchange.py, token.py; CI job `bounds=all-heap`); here are the per-wallet gates a stranger hits."""
from decimal import Decimal

import certs
import contract as cm
import pytest
import tenv
import xenv

WHALE = cm.key("sp-whale")


def test_token_open_credits_per_wallet_cap(deploy, clock, report):
    """toExchange opens a credit that stays open until Exchange returns its debits; a wallet may hold PER_WALLET = 8
    (R1, spec 5.11). The 9th is refused `limit`, for ever (open credits are the buyer's, never time out)."""
    t = tenv.setup(deploy, clock)
    t.fund(WHALE, "100")
    opened = 0
    while True:
        r = t.c.call(WHALE, "toExchange", cm.D("1"), cm.D("0"))
        if not r["ok"]:
            assert cm.error_message(r["error"]).startswith("limit"), r["error"]
            break
        opened += 1
        assert opened <= 8
    report("token-open-credits-per-wallet", opened=opened, cost_csUSDC=str(Decimal("1") * opened))
    assert opened == 8
    assert t.c.get("getOpenCredits").split("|")[0] == "8"
    # the swap fee is the only non-recoverable cost; the residual stays in EXCHANGE as the buyer's pending CS
    assert t.c.get("getBounds").split("|")[2] == "8/1024"


def test_exchange_asks_per_wallet_cap(deploy, clock, report):
    """A seller holds at most MAX_PER_WALLET = 20 open asks (Book, spec 5.7). The 21st is refused; the CS of an ask is
    escrowed and comes back on cancelAsk, so the spam is recoverable, and a new ask evicts one only at a strictly better price."""
    x = xenv.setup(deploy, clock)
    placed = 0
    while True:
        r = x.c.call(WHALE, "payable", cm.D("10"), cm.h.v_bytes(b"ask|0.05"))
        if not r["ok"]:
            assert cm.error_message(r["error"]).startswith("limit"), r["error"]
            break
        placed += 1
        assert placed <= 20
    report("exchange-asks-per-wallet", placed=placed, cs_escrow_recoverable=str(10 * placed))
    assert placed == 20
    assert x.c.get("getBounds").split("|")[0] == "20/1000"
