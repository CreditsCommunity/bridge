"""An executor of its own for each relayer's reads (readers.py): which executor a getter runs on, and what it sees.

    python3 -m pytest relayer/e2e/harnessnode/test_readers.py -q
"""
import pathlib
import sys
import threading

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parent))

import server  # noqa: E402,I001  (first: it puts the contracts' tools on the path)
import readers  # noqa: E402
from test_server import (ALICE, BOB, CS, JAR, JDK, MASTER, FakeEngine, call, fund, getter, make_contract,  # noqa: E402
                         vs)

import blocks  # noqa: E402
import pytest  # noqa: E402


class ReadEngine:
    """A read executor: answers `state:balance of the contract`, and waits in get while `hold` is clear."""

    def __init__(self):
        self.balances, self.reads = {}, 0
        self.hold, self.entered = threading.Event(), threading.Event()
        self.hold.set()

    def set_balance(self, address, units):
        self.balances[address] = units

    def get(self, initiator, address, bco, state, method, params):
        self.reads += 1
        self.entered.set()
        assert self.hold.wait(10), "never released"
        return 0, "", vs(f"{state[0]}:{self.balances.get(address, 0) // CS}")


def setup():
    chain = blocks.Chain(FakeEngine(), funds={MASTER.pk: 10_000_000 * CS}, history=3)
    fund(chain, ALICE, BOB)
    address = make_contract(chain)
    mine, theirs = ReadEngine(), ReadEngine()
    pool = readers.Readers({ALICE.pk: mine, BOB.pk: theirs})
    pool.attach(chain)
    return chain, address, mine, theirs, pool


def inc(chain, address):
    """One block with the call, one with its new state."""
    p = chain.submit(call(MASTER, address, chain.last_inner(MASTER.pk) + 1, "inc"))
    chain.produce()
    chain.produce()
    assert p.code == 0, p.message


def read(chain, wallet, address):
    code, message, ret = chain.getter(getter(wallet, address, "get"))
    assert code == 0, message
    return ret.v_string


def test_each_relayer_reads_on_its_own_executor_and_others_on_the_main_one():
    chain, address, mine, theirs, _ = setup()
    assert read(chain, ALICE, address) == "0:0"
    assert read(chain, BOB, address) == "0:0"
    assert read(chain, BOB, address) == "0:0"
    assert read(chain, MASTER, address) == "0"          # the main engine's answer has no balance
    assert (mine.reads, theirs.reads) == (1, 2)


def test_calls_that_change_state_run_on_the_main_executor_only():
    chain, address, mine, theirs, _ = setup()
    p = chain.submit(call(ALICE, address, 1, "inc"))
    chain.produce()
    chain.produce()
    assert p.code == 0
    assert [m for m, _, _ in chain.engine.seen] == ["inc"]
    assert (mine.reads, theirs.reads) == (0, 0)


def test_a_read_after_block_n_sees_it():
    chain, address, _, _, _ = setup()
    for n in range(1, 4):
        inc(chain, address)
        assert read(chain, ALICE, address) == f"{n}:0"


def test_a_read_held_while_blocks_come_answers_of_the_head_it_was_asked_at():
    chain, address, mine, _, _ = setup()
    inc(chain, address)
    chain.balances[address] = 7 * CS
    mine.hold.clear()
    got = []
    t = threading.Thread(target=lambda: got.append(read(chain, ALICE, address)))
    t.start()
    assert mine.entered.wait(10)
    inc(chain, address)                                    # the chain goes on while the read runs
    chain.balances[address] = 9 * CS
    mine.hold.set()
    t.join(10)
    assert got == ["1:7"]
    assert read(chain, ALICE, address) == "2:9"


def test_a_newer_read_does_not_change_the_balances_under_a_read_that_runs():
    chain, address, mine, _, _ = setup()
    chain.balances[address] = 7 * CS
    mine.hold.clear()
    first, second = [], []
    a = threading.Thread(target=lambda: first.append(read(chain, ALICE, address)))
    a.start()
    assert mine.entered.wait(10)
    chain.balances[address] = 9 * CS
    b = threading.Thread(target=lambda: second.append(read(chain, ALICE, address)))
    b.start()
    b.join(0.3)
    assert b.is_alive() and mine.balances[address] == 7 * CS
    mine.hold.set()
    a.join(10)
    b.join(10)
    assert (first, second) == (["0:7"], ["0:9"])


def test_reads_of_the_same_head_run_together():
    chain, address, mine, _, _ = setup()
    mine.hold.clear()
    threads = [threading.Thread(target=read, args=(chain, ALICE, address)) for _ in range(3)]
    for t in threads:
        t.start()
    for _ in range(100):
        if mine.reads == 3:
            break
        threading.Event().wait(0.05)
    assert mine.reads == 3
    mine.hold.set()
    for t in threads:
        t.join(10)


def test_a_getter_of_no_contract_is_refused_as_before():
    chain, _, _, _, _ = setup()
    with pytest.raises(blocks.Refused):
        chain.getter(getter(ALICE, bytes(32), "get"))


def test_counts_say_who_read_how_often():
    chain, address, _, _, pool = setup()
    read(chain, ALICE, address)
    read(chain, MASTER, address)
    import base58
    assert pool.counts() == {base58.b58encode(ALICE.pk).decode(): 1, base58.b58encode(BOB.pk).decode(): 0, "others": 1}


def test_no_reader_is_the_default():
    a = server.arguments(["--port", "1", "--jar", "x=y", "--jdk", "j"])
    assert a.reader == [] and a.reader_heap == 384
    a = server.arguments(["--port", "1", "--jar", "x=y", "--jdk", "j", "--reader", "A", "--reader", "B",
                          "--reader-heap", "256"])
    assert a.reader == ["A", "B"] and a.reader_heap == 256


def test_the_network_hook_takes_the_number_of_relayers():
    import credits_hook
    env = {"RELAYER_E2E_BIN": "/b/relayer-e2e"}
    argv, _ = credits_hook.command("/w", 5, env)
    assert argv[argv.index("-relayers") + 1] == "7"
    argv, _ = credits_hook.command("/w", 5, dict(env, E2E_RELAYERS="3"))
    assert argv[argv.index("-relayers") + 1] == "3"


def test_a_real_read_executor_sees_the_state_of_every_block(tmp_path):
    if not (JAR and JDK):
        import os
        assert os.environ.get("HARNESS_REQUIRE_EXECUTOR") != "1", "HARNESS_JAR and HARNESS_JDK are required"
        pytest.skip("no executor: set HARNESS_JAR and HARNESS_JDK")
    main = server.ExecutorEngine(JAR, JDK, str(tmp_path / "main"))
    own = server.ExecutorEngine(JAR, JDK, str(tmp_path / "reader"), ["-Xmx256m"])
    main.start()
    try:
        own.start()
        chain = blocks.Chain(main, funds={MASTER.pk: 10_000_000 * CS}, history=3)
        fund(chain, ALICE)
        from test_server import compiled_counter, deploy
        tx, address = deploy(MASTER, chain.last_inner(MASTER.pk) + 1, compiled_counter(main))
        p = chain.submit(tx)
        chain.produce()
        chain.produce()
        assert p.code == 0, p.message
        readers.Readers({ALICE.pk: own}).attach(chain)

        def value(wallet):
            code, message, ret = chain.getter(getter(wallet, address, "get"))
            assert code == 0, message
            return ret.v_int if ret.v_int is not None else ret.v_int_box

        for n in range(3):
            assert (value(ALICE), value(MASTER)) == (n, n)
            q = chain.submit(call(MASTER, address, chain.last_inner(MASTER.pk) + 1, "inc"))
            chain.produce()
            chain.produce()
            assert q.code == 0, q.message
    finally:
        own.stop()
        main.stop()
