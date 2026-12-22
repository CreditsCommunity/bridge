#!/usr/bin/env python3
"""The histories of the four replayed contracts, run on the real contracts, for the Go replay test.

    python3 relayer/scripts/gen_replay_history.py --node NODE_CHECKOUT --jar contract-executor.jar --jdk JDK11_DIR \
        --executor community --work DIR --out DIR

It runs the scenario of gen_fixtures.py (the whole bridge on the executor harness), records the deploy and every call
of Token, Mint, Custody and Exchange with its block time and outcome, and then what their record getters and
getSnapshot answer. relayer/internal/archive (go test -tags replay) replays each history with the relayer's own
executor and compares. Every argument of gen_fixtures.py applies; --out receives <contract>.json.
"""
import json
import os
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "relayer" / "scripts"))
sys.path.insert(0, str(ROOT / "contracts" / "credits" / "tools"))

import gen_fixtures  # noqa: E402

REPLAYED = {"CsUsdcToken": "token", "CsUsdcMint": "mint", "CsUsdcCustody": "custody", "CsUsdcExchange": "exchange"}
KINDS = {"v_string": "s", "v_big_decimal": "d", "v_byte_array": "b", "v_long": "l", "v_int": "i", "v_boolean": "z"}


def variant(v):
    """A parameter as {"<kind>": value}; a kind the Go test does not know stops the run."""
    for field, kind in KINDS.items():
        value = getattr(v, field)
        if value is not None:
            return {kind: value.hex() if kind == "b" else value}
    raise SystemExit(f"gen_replay_history: a parameter of another kind: {v}")


def dump(h, out, histories):
    """Writes <contract>.json from the instance of each contract with the most calls; the executor still runs."""
    import build
    out.mkdir(parents=True, exist_ok=True)
    for cls, name in REPLAYED.items():
        c, txs = max((x for x in histories.values() if x[0].name == cls), key=lambda x: len(x[1]))

        def get(method, *params, c=c):
            r = h.Contract.get(c, method, *params)
            if not r["ok"]:
                raise SystemExit(f"gen_replay_history: {cls}.{method}: {r['error']}")
            return r["ret"]

        long = lambda i: h.general.Variant(v_long=i)  # noqa: E731
        # a call in a later hour: its snapshot covers every record, as the replayer wants before it takes one
        h.BLOCK_TIME_MS += 2 * 3_600_000
        r = h.Contract.call(c, c.deployer, "getTime")      # recorded like every call
        if not r["ok"]:
            raise SystemExit(f"gen_replay_history: {cls}.getTime: {r['error']}")
        expect = {"getSnapshot": get("getSnapshot")}
        lists = {"token": ("getBurnsFrom", "getCreditsFrom"), "exchange": ("getDebitsFrom",),
                 "mint": ("getOrdersFrom",), "custody": ()}
        for method in lists[name]:
            expect[method] = get(method, long(0), h.v_int(100))
        if name == "custody":
            claims = []
            while line := get("getFalseClaim", long(len(claims))):
                claims.append(line)
            expect["getFalseClaim"] = "\n".join(claims)
        classes = sorted((o.name, o.byteCode) for o in c.bco)
        doc = {"name": name, "address": c.address.hex(), "deployer": c.deployer.hex(),
               "sha256Classes": build.sha256_classes(classes),
               "classes": [{"name": o.name, "code": o.byteCode.hex()} for o in c.bco], "txs": txs, "expect": expect}
        (out / f"{name}.json").write_text(json.dumps(doc) + "\n")
        print(f"gen_replay_history: {name}: {len(txs)} transactions, "
              f"{sum(1 for t in txs if not t['ok'])} of them failed")


def main():
    argv = sys.argv[1:]
    node = os.path.abspath(argv[argv.index("--node") + 1])
    out = pathlib.Path(argv[argv.index("--out") + 1]).resolve()
    sys.path.insert(0, os.path.join(node, "ci", "contracts"))
    os.environ.setdefault("CREDITS_NODE", node)
    import executor_harness as h

    histories = {}                                  # id of the instance -> (contract, transactions)
    deploy, call, stop = h.Contract.deploy, h.Contract.call, h.Executor.stop

    def record(c, caller, method, params, at, result):
        if c.name in REPLAYED:
            histories.setdefault(id(c), (c, []))[1].append(
                {"caller": caller.hex(), "method": method, "params": [variant(p) for p in params], "time": at,
                 "ok": bool(result and result["ok"])})

    def hooked_deploy(c, *args, **kw):
        at = h.BLOCK_TIME_MS
        result = deploy(c, *args, **kw)
        if result and result["ok"]:
            record(c, c.deployer, "", [], at, result)
        return result

    def hooked_call(c, initiator, method, *params, **kw):
        at = h.BLOCK_TIME_MS
        result = call(c, initiator, method, *params, **kw)
        record(c, initiator, method, params, at, result)
        return result

    def hooked_stop(ex):
        if sys.exc_info()[0] is None:
            dump(h, out, histories)
        stop(ex)

    h.Contract.deploy, h.Contract.call, h.Executor.stop = hooked_deploy, hooked_call, hooked_stop
    # gen_fixtures writes its own files to --out: give it a directory of its own
    argv[argv.index("--out") + 1] = str(out / "fixtures")
    sys.argv = [sys.argv[0], *argv]
    gen_fixtures.main()


if __name__ == "__main__":
    main()
