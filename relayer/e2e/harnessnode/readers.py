"""An executor of its own for each relayer's READS (server.py --reader), as a relayer whose node has its own executor
reads in reality. Calls that change state run once, on the chain's executor: the state is the same for all.

An executor holds no state: each request carries the contract's. A read takes, under the
chain's lock and so between two blocks, the contract's state and the balances of all contracts at the head of then, and
runs on exactly those: what it answers is the state after that block, never an earlier one and never a later one, however
many blocks are sealed while it runs.
"""
import contextlib
import json
import threading
import time

import base58

import blocks


class Reader:
    """One read executor. Its stub holds one set of balances: reads that want the same set run together, one that wants
    another waits for them to end."""

    def __init__(self, engine):
        self.engine = engine
        self.count = 0
        self._cond = threading.Condition()
        self._balances, self._busy, self._changing = None, 0, 0

    @contextlib.contextmanager
    def _holding(self, balances):
        with self._cond:
            self.count += 1
            while True:
                if balances == self._balances:
                    # a waiting change goes first, or a row of reads would keep it out for good
                    if not self._changing:
                        break
                    self._cond.wait()
                elif not self._busy:
                    for address, units in balances.items():
                        self.engine.set_balance(address, units)
                    self._balances = balances
                    break
                else:
                    self._changing += 1
                    self._cond.wait()
                    self._changing -= 1
            self._busy += 1
        try:
            yield
        finally:
            with self._cond:
                self._busy -= 1
                self._cond.notify_all()

    def read(self, chain, tx):
        with chain.lock:
            contract = chain.contract(tx.target)
            balances = {a: chain.balances.get(a, 0) for a in chain.contracts}
        if contract is None:
            raise blocks.Refused("Failure: ")
        sci = tx.smartContract
        chain.check_method(tx.target, contract, sci)
        with self._holding(balances):
            return self.engine.get(tx.source, tx.target, contract.bco, contract.state, sci.method, list(sci.params or []))


class Readers:
    """The read executors by the wallet that reads; a getter of any other wallet runs where it did."""

    def __init__(self, engines):
        self.by = {bytes(wallet): Reader(engine) for wallet, engine in engines.items()}
        self._others = 0
        self._lock = threading.Lock()

    def attach(self, chain):
        others = chain.getter

        def getter(tx):
            reader = self.by.get(bytes(tx.source))
            if reader is None:
                with self._lock:
                    self._others += 1
                return others(tx)
            return reader.read(chain, tx)

        chain.getter = getter

    def counts(self):
        """Getters run so far, by the reading wallet."""
        out = {base58.b58encode(w).decode(): r.count for w, r in self.by.items()}
        return {**out, "others": self._others}

    def watch(self, seconds):
        """Prints the counts every so often: the harness takes the last line into its report."""
        def loop():
            while True:
                time.sleep(seconds)
                print("READS " + json.dumps(self.counts()) + "\n", end="", flush=True)
        threading.Thread(target=loop, daemon=True).start()
