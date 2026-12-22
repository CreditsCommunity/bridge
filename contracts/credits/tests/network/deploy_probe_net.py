#!/usr/bin/env python3
"""Pointer-source deploys of realistic size on the private Credits network (plan Task 3).

run.sh (CreditsCommunity/node ci/testnet) has no hook for outside scripts: the CI action
.github/actions/credits-testnet copies this file in place of ci/testnet/tokens.py (the original
becomes node_tokens.py), so run.sh with CONTRACTS=1 TOKENS=1 runs it as

    tokens.py <work_dir> <nodes> [--via N] [--json OUT] [--strict-api]

$CREDITS_CONTRACTS is this repository's contracts/credits; tools/build.py builds CsUsdcProbe with
the pinned JDK and tools/deploy_tx.py makes its deploy transaction: the classes sorted by class name
and the one-line pointer source, never the executor's compile. The wallet of the last node deploys
(fund.py gave it 60,000 CS; nothing else signs with it after fund.py's load).

Three pads of the probe's PROBE_PAD (deploy_tx.sizes; the node limits to_byte_stream() = "stream" to
Consensus::MaxTransactionSize = 102,400 B):
- A: the gate size ("deploy", the larger of stream and api) about 75,000 B: must land;
- B: the largest pad whose stream is at most 102,400 B (its api, about 78 B more, is above it): must
  land, which also shows the node does not limit the whole Thrift message (api);
- C: the next pad, stream above 102,400 B: the API must refuse it ("Transaction is too large.").
If B is refused or C lands, the boundary is searched by the API's verdict between the two and
recorded: deploy_tx.sizes is then off and must be fixed.

After each landed deploy SmartContractGet runs on every node until all have the contract with the
same state hash, and a getter is called on every node. A node that differs is, on an even node (the
official 1518 executor), the known constants race (plan N14, knowledge note "Official 1518 executor
constants race"): reported and the deploy re-run, at most 3 times. verify_deploy.py checks A.

Results: --json (tokens.json), <work_dir>/deploy_probe.json and stdout (tokens.log). Checks of kind
consensus fail the run.
"""
import argparse
import hashlib
import json
import os
import subprocess
import sys
import time
from decimal import Decimal

import base58

from fund import Client, api, general, node_account  # noqa: F401  (the node's ci/testnet helpers)
from node_tokens import Run, plain  # the original ci/testnet/tokens.py, copied aside by the CI

CREDITS = os.environ["CREDITS_CONTRACTS"]
sys.path.insert(0, os.path.join(CREDITS, "tools"))   # first: a pip "build" package must not shadow ours
import build  # noqa: E402
import deploy_tx  # noqa: E402

# one thriftpy2 load of the IDL: the node's, so the transaction objects are the client's own types
deploy_tx._thrift.update(api=api, general=general)

NAME = "CsUsdcProbe"
LIMIT = 102_400                       # Consensus::MaxTransactionSize (solver/src/consensus.cpp)
GATE_TARGET = 75_000
USDC = build.NETWORKS["polygon"]["USDC_TOKEN"]
KECCAK_ABC = "0x4e03657aea45a94fc7d47ba826c8d667c0d1e6e33a64a036ec44f58fa12d6c45"
RACE_ATTEMPTS = 3
SEARCH_DEPLOYS = 12


def b58(b):
    return base58.b58encode(b).decode()


def port_of(i):
    return 9090 if i == 1 else 9100 + i


def amount_of(a):
    return Decimal(a.integral) + Decimal(a.fraction) / Decimal(10) ** 18


class Probe:
    def __init__(self, args):
        self.args = args
        self.run = Run(args.nodes, args.strict_api, args.via)
        self.api = Client(port_of(args.via), 300)
        self.clients = {i: Client(port_of(i), 30) for i in range(1, args.nodes + 1)}
        self.master = node_account(args.work, args.nodes)
        self.commit = build.head_commit()
        self.out = os.path.join(args.work, "deploy-probe")
        self.facts = {"commit": self.commit, "limit": LIMIT, "deployer": b58(self.master.pk), "deploys": [],
                      "searches": []}
        self._sizes = {}

    # ---- builds ------------------------------------------------------------------------------------
    def consts(self, pad):
        return {"USDC_TOKEN": USDC, "PROBE_PAD": str(pad)}

    def build(self, pad, label):
        out = os.path.join(self.out, label)
        rep = build.build(NAME, self.consts(pad), out, commit=self.commit)
        d = os.path.join(out, NAME)
        classes = sorted((f[:-len(".class")], open(os.path.join(d, "classes", f), "rb").read())
                         for f in os.listdir(os.path.join(d, "classes")) if f.endswith(".class"))
        with open(os.path.join(d, "pointer.txt"), "rb") as f:
            pointer = f.read().decode("utf-8")
        self._sizes[pad] = rep
        return rep, classes, pointer

    def size(self, pad, measure):
        if pad not in self._sizes:
            self.build(pad, "search")
        return self._sizes[pad][measure]

    def pad_for(self, measure, target):
        """The largest pad whose measure is at most target (sizes grow with the pad)."""
        pad = max(0, int((target - 6_600) / 1.03))
        for _ in range(12):
            got = self.size(pad, measure)
            if got == target:
                return pad
            step = target - got
            nxt = max(0, pad + (step if abs(step) > 1 else (1 if step > 0 else -1)))
            if got < target and self.size(nxt, measure) > target:
                return pad                      # target falls in a gap (a new string field): below it
            if got > target and self.size(nxt, measure) <= target:
                return nxt
            pad = nxt
        raise RuntimeError(f"no pad found for {measure} {target}")

    # ---- the network -------------------------------------------------------------------------------
    def balance(self):
        return amount_of(self.api.WalletBalanceGet(self.master.pk).balance)

    def contract_get(self, i, address):
        try:
            r = self.clients[i].call("SmartContractGet", address, retry=False)
        except Exception as e:
            return f"unreachable ({type(e).__name__}: {str(e)[:80]})"
        if r.status.code != 0 or r.smartContract is None:
            return "absent"
        return hashlib.sha256(r.smartContract.objectState or b"").hexdigest()[:16]

    def send(self, classes, pointer):
        """Sign and send the deploy; returns (address, inner id, sizes, status, message)."""
        last = self.api.WalletTransactionsCountGet(self.master.pk).lastTransactionInnerId or 0
        inner = int(last) + 1
        tx = deploy_tx.deploy_transaction(NAME, classes, pointer, 0, self.master.pk, inner,
                                          time_ms=int(time.time() * 1000))
        tx.signature = self.master.sk.sign(deploy_tx.signed_payload(tx)).signature
        sizes = deploy_tx.sizes(tx)
        try:
            r = self.api.call("TransactionFlow", tx, retry=False)
            status, message = r.status.code, (r.status.message or "").strip()
        except Exception as e:      # the API stopped waiting: the deploy may still land
            status, message = None, f"{type(e).__name__}: {e}"
        return tx.target, inner, sizes, status, message

    def wait_landed(self, address, seconds=600):
        deadline = time.time() + seconds
        while time.time() < deadline:
            s = self.contract_get(self.args.via, address)
            if s != "absent" and not s.startswith("unreachable"):
                return True
            time.sleep(5)
        return False

    def per_node(self, address, seconds=300):
        """{node: state hash or absent/unreachable}, polled until all agree or the time is up."""
        deadline = time.time() + seconds
        while True:
            states = {i: self.contract_get(i, address) for i in range(1, self.args.nodes + 1)}
            ok = len(set(states.values())) == 1 and not any(v in ("absent",) or v.startswith("unreachable")
                                                            for v in states.values())
            if ok or time.time() >= deadline:
                return states, ok
            time.sleep(10)

    def deploy(self, label, pad, expect_land):
        rep, classes, pointer = self.build(pad, label)
        entry = {"label": label, "pad": pad, "expect": "land" if expect_land else "refused",
                 "bytecode": rep["bytecode"], "classes": rep["classes"], "attempts": []}
        self.facts["deploys"].append(entry)
        for attempt in range(1, RACE_ATTEMPTS + 1):
            before = self.balance()
            address, inner, sizes, status, message = self.send(classes, pointer)
            a = {"address": b58(address), "inner_id": inner, "stream": sizes["stream"], "api": sizes["api"],
                 "status": status, "message": message[:300]}
            entry["attempts"].append(a)
            entry.update(stream=sizes["stream"], api=sizes["api"], address=b58(address), inner_id=inner)
            print(f"deploy {label}: pad {pad}, stream {sizes['stream']} B, api {sizes['api']} B, byte code "
                  f"{rep['bytecode']} B -> status {status} {message[:160]!r}", flush=True)
            if status not in (0, None):
                time.sleep(30)
                # a lookup of an address that was never created may answer an error rather than a status:
                # only a state hash means the contract exists; the deployer's inner id must not advance
                lookup = self.contract_get(self.args.via, address)
                last = int(self.api.WalletTransactionsCountGet(self.master.pk).lastTransactionInnerId or 0)
                landed = lookup != "absent" and not lookup.startswith("unreachable")
                entry["verdict"] = "refused"
                entry["refusal"] = message[:300]
                entry["after_refusal"] = {"lookup": lookup, "last_inner_id": last}
                self.run.check(not landed and last == inner - 1,
                               f"{label}: refused by the API, nothing landed ({message[:80]!r}; lookup {lookup!r}, "
                               f"last inner id {last}, refused id {inner})")
                return entry
            if not self.wait_landed(address):
                entry["verdict"] = "not landed in 600 s"
                return entry
            after = self.balance()
            a["fee_paid"] = str(before - after)
            entry["fee_paid"] = str(before - after)
            states, agree = self.per_node(address)
            a["state_per_node"] = states
            entry["state_per_node"] = states
            if agree:
                entry["verdict"] = "landed"
                break
            majority = max(set(states.values()), key=list(states.values()).count)
            odd = [i for i, v in states.items() if v != majority]
            if all(i % 2 == 0 for i in odd) and attempt < RACE_ATTEMPTS:
                a["race"] = odd
                print(f"  {label}: nodes {odd} (official 1518) differ: the known constants race (N14), "
                      f"deploy re-run", flush=True)
                self.facts.setdefault("races", []).append({"label": label, "attempt": attempt, "nodes": odd,
                                                           "states": states})
                continue
            entry["verdict"] = "landed, nodes differ"
            break
        if entry.get("verdict", "").startswith("landed"):
            got = {i: self.read(i, address, "getKeccakAbc") for i in range(1, self.args.nodes + 1)}
            pads = {i: self.read(i, address, "getPad") for i in range(1, self.args.nodes + 1)}
            entry["getKeccakAbc"] = got
            entry["getPad"] = pads
            entry["callable"] = all(v == KECCAK_ABC for v in got.values()) and all(v == pad for v in pads.values())
        return entry

    def read(self, i, address, method):
        for _ in range(12):
            try:
                v = self.run.read(i, self.master, address, method, [])
                if v is not None:
                    return v
            except Exception as e:
                v = f"error ({type(e).__name__})"
            time.sleep(5)
        return v

    def verdict_only(self, pad):
        """Send the deploy at pad and return the API's verdict: True accepted, False refused as too large."""
        rep, classes, pointer = self.build(pad, "search")
        address, inner, sizes, status, message = self.send(classes, pointer)
        accepted = status in (0, None)
        self.facts["searches"].append({"pad": pad, "stream": sizes["stream"], "api": sizes["api"],
                                       "status": status, "message": message[:200], "accepted": accepted})
        print(f"  search pad {pad}: stream {sizes['stream']} api {sizes['api']} -> {status} {message[:100]!r}",
              flush=True)
        if accepted:
            self.wait_landed(address, 300)
        return accepted

    def search(self, low_pad, high_pad):
        """The boundary between an accepted low_pad and a refused high_pad, by the API's verdict."""
        n = 0
        while high_pad - low_pad > 1 and n < SEARCH_DEPLOYS:
            mid = (low_pad + high_pad) // 2
            if self.verdict_only(mid):
                low_pad = mid
            else:
                high_pad = mid
            n += 1
        return low_pad, high_pad


def scenario(p):
    run, facts = p.run, p.facts
    print(f"deployer: the wallet of n{p.args.nodes}, {b58(p.master.pk)}, commit {p.commit}", flush=True)
    pad_a = p.pad_for("deploy", GATE_TARGET)
    pad_b = p.pad_for("deploy_stream", LIMIT)
    pad_c = pad_b + 1
    facts["pads"] = {"A": pad_a, "B": pad_b, "C": pad_c}

    a = p.deploy("A-gate-75000", pad_a, True)
    run.check(a.get("verdict") == "landed", f"A (gate {p._sizes[pad_a]['deploy']} B) lands on all "
                                            f"{p.args.nodes} nodes with equal state ({a.get('state_per_node')})")
    run.check(a.get("callable") is True, f"A is callable on every node ({a.get('getKeccakAbc')})")
    if a.get("verdict") == "landed":
        v = subprocess.run([sys.executable, os.path.join(CREDITS, "tools", "verify_deploy.py"), NAME,
                            "--api", f"127.0.0.1:{port_of(p.args.via)}", "--address", a["address"],
                            "--deployer", b58(p.master.pk), "--inner-id", str(a["inner_id"]), "--commit", p.commit,
                            "--const", f"USDC_TOKEN={USDC}", "--const", f"PROBE_PAD={pad_a}"],
                           capture_output=True, text=True)
        print(v.stdout + v.stderr, flush=True)
        facts["verify_deploy"] = {"exit": v.returncode, "output": (v.stdout + v.stderr)[-1500:]}
        run.check(v.returncode == 0, "verify_deploy.py: A's classes, pointer source and address match the rebuild")

    b = p.deploy("B-stream-limit", pad_b, True)
    c = p.deploy("C-stream-limit+1", pad_c, False)
    run.check(b.get("stream", 0) <= LIMIT < c.get("stream", 0),
              f"B and C straddle the limit by deploy_tx.sizes stream ({b.get('stream')} <= {LIMIT} < {c.get('stream')})")
    run.check(b.get("verdict") == "landed", f"B (stream {b.get('stream')} B, api {b.get('api')} B) lands on all "
                                            f"nodes with equal state ({b.get('state_per_node')})")
    run.check(b.get("callable") is True, f"B is callable on every node ({b.get('getKeccakAbc')})")
    run.check(c.get("verdict") == "refused" and "too large" in c.get("refusal", "").lower(),
              f"C (stream {c.get('stream')} B) is refused as too large ({c.get('refusal')!r})")

    b_ok, c_refused = b.get("verdict") == "landed", c.get("verdict") == "refused"
    cal = {"limit": LIMIT, "B": {"stream": b.get("stream"), "api": b.get("api"), "verdict": b.get("verdict")},
           "C": {"stream": c.get("stream"), "api": c.get("api"), "verdict": c.get("verdict")}}
    if b_ok and c_refused:
        cal["boundary_stream"] = [b["stream"], c["stream"]]
        cal["enforced"] = "stream" if b.get("api", 0) > LIMIT else "stream or api (B's api is not above the limit)"
    else:
        # the model is off: find where the API's verdict changes
        low, high = (pad_a, pad_b) if not b_ok else (pad_c, pad_c + 2_000)
        if b_ok and not c_refused:
            while p.verdict_only(high) and high < pad_c + 20_000:
                low, high = high, high + 2_000
        low, high = p.search(low, high)
        cal["boundary_pads"] = [low, high]
        cal["boundary_stream"] = [p.size(low, "deploy_stream"), p.size(high, "deploy_stream")]
        cal["boundary_api"] = [p.size(low, "deploy_api"), p.size(high, "deploy_api")]
        cal["enforced"] = "unknown: the boundary is not at stream 102,400 (see boundary_stream / boundary_api)"
    facts["calibration"] = cal
    print(f"calibration: {json.dumps(cal)}", flush=True)
    run.check(cal["enforced"] == "stream", f"the node limits deploy_tx.sizes stream to {LIMIT} B ({cal['enforced']})")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("work")
    parser.add_argument("nodes", type=int)
    parser.add_argument("--via", type=int, default=1)
    parser.add_argument("--json", default="")
    parser.add_argument("--strict-api", action="store_true")
    args = parser.parse_args()
    p = Probe(args)
    try:
        scenario(p)
    except Exception as e:  # report what ran, then fail
        import traceback
        traceback.print_exc()
        p.run.check(False, f"the probe ran to its end ({type(e).__name__}: {e})")
    out = {"facts": p.facts, "checks": p.run.log}
    print(json.dumps(p.facts, indent=1, default=str), flush=True)
    print(f"\n{p.run.failures} failures, {len(p.run.findings)} findings", flush=True)
    for path in filter(None, [args.json, os.path.join(args.work, "deploy_probe.json")]):
        with open(path, "w") as f:
            json.dump(out, f, indent=1, default=str)
    sys.exit(1 if p.run.failures else 0)


if __name__ == "__main__":
    main()
