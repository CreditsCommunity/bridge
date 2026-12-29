"""tests/perf_bounds.py without executors (plan Task 8): builder lookup, exact outcomes, the parity
check, and the exit conditions of a timed call (wrong answer, wrong refusal, slow call, state)."""
import json
import pathlib
import subprocess
import sys
import types

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import perf_bounds as pb  # noqa: E402
from bounds import Answer, Call, Refused  # noqa: E402


class FakeH:
    """What perf_bounds uses of executor_harness: comparable over recorded steps."""

    @staticmethod
    def comparable(step):
        return None if "expect" in step else json.dumps(step, sort_keys=True)


class Rec:
    def __init__(self):
        self.steps = []


class FakeContract:
    """Answers by method name; a call that answers ok sets state; records one step per call."""

    def __init__(self, rec, answers, delay_ms=0.0, tag=""):
        self.rec, self.answers, self.delay_ms, self.tag = rec, answers, delay_ms, tag
        self.state = b"s0"

    def _answer(self, method):
        r = dict(self.answers[method])
        self.rec.steps.append({"step": method, "r": str(r.get("ret", r.get("error"))) + self.tag})
        if self.delay_ms:
            pb.time.sleep(self.delay_ms / 1000)
        return r

    def get(self, method, *args):
        return self._answer(method)

    def call(self, who, method, *args):
        r = self._answer(method)
        if r["ok"]:
            self.state = b"s1" * 10
        return r


class FakeSide:
    def __init__(self, name, contract, rec):
        self.name, self.c, self.rec, self.mark = name, contract, rec, 0


def make_run(answers, delay_ms=0.0, tags=("", "")):
    sides = []
    for name, tag in zip(("official", "community"), tags):
        rec = Rec()
        sides.append(FakeSide(name, FakeContract(rec, answers, delay_ms, tag), rec))
    run = pb.Run.__new__(pb.Run)
    cm = types.SimpleNamespace(error_message=lambda e: e.split("IllegalStateException: ", 1)[-1])
    run.h, run.cm, run.sides = FakeH, cm, sides
    run.r = {"failures": [], "calls": [], "state": {}}
    run.a = types.SimpleNamespace(reps=2, small=False, sequential=True)
    run.clock = types.SimpleNamespace(now=0, set=lambda ms: None)
    run.pair = pb.Pair(FakeH, sides, parallel=False)
    run.timed = []
    run.snap = {"max": ([b"s0", b"s0"], 0)}
    run.log = lambda msg: None
    return run


OK = {"ok": True, "ret": "applied"}
REFUSED = {"ok": False, "error": "java.lang.IllegalStateException: limit: records"}


def test_builder_name():
    assert pb.builder_name("CsUsdcProbe") == "probe"
    assert pb.builder_name("CsUsdcToken") == "token"
    assert pb.builder_name("CsUsdcCustody") == "custody"


def test_expected_text_needs_an_exact_outcome():
    assert pb.expected_text(Answer(3)) == "ok: 3"
    assert pb.expected_text(Refused("limit: records")) == "error: limit: records"
    try:
        pb.expected_text(None)
    except ValueError:
        pass
    else:
        raise AssertionError("an expectation is required")


def test_exact_outcomes_pass():
    run = make_run({"relay": OK, "fill": REFUSED, "getX": OK})
    run.time_call(Call("relay", b"k", "relay", (), Answer("applied")))
    run.time_call(Call("fill", b"k", "fill", (), Refused("limit: records")))
    run.time_call(Call("getX", None, "getX", (), Answer("applied")))
    assert run.r["failures"] == []
    assert [c["result"] for c in run.r["calls"]] == ["ok: applied", "error: limit: records", "ok: applied"]
    assert run.sides[0].c.state == b"s0"          # every repetition and the end restore the saved state


def test_wrong_path_fails():
    run = make_run({"relay": OK, "fill": REFUSED})
    run.time_call(Call("relay answers", b"k", "relay", (), Answer("pending")))
    run.time_call(Call("relay refused", b"k", "relay", (), Refused("limit: records")))
    run.time_call(Call("fill other refusal", b"k", "fill", (), Refused("limit: other")))
    run.time_call(Call("unknown state", b"k", "fill", (), Refused("limit: records"), state="nowhere"))
    assert len(run.r["failures"]) == 4, run.r["failures"]


def test_slow_call_fails():
    run = make_run({"getX": OK}, delay_ms=1.0)
    pb.LIMIT_MS, saved = 0.5, pb.LIMIT_MS
    try:
        run.time_call(Call("slow", None, "getX", (), Answer("applied")))
    finally:
        pb.LIMIT_MS = saved
    assert any("> 0 ms" in f or "ms >" in f for f in run.r["failures"]), run.r["failures"]


def test_parity_difference_stops():
    run = make_run({"getX": OK}, tags=("", "!"))
    try:
        run.time_call(Call("getX", None, "getX", (), Answer("applied")))
    except pb.ParityError as e:
        assert "getX" in str(e)
    else:
        raise AssertionError("a differing trace step must stop the run")


def test_state_limit_and_markdown():
    run = make_run({"relay": OK})
    run.b = types.SimpleNamespace(state_target=10, calls=lambda env: [Call("relay", b"k", "relay", (), Answer("applied"))])
    run.env = None
    run.r.update(contract="CsUsdcProbe", scale="full", jars={"official": "a", "community": "b"}, xint=[],
                 stateLimit=pb.STATE_LIMIT)
    run.r["state"]["max"] = pb.STATE_LIMIT + 1
    run.measure()
    assert any(f.startswith("state ") for f in run.r["failures"])
    md = pb.markdown(run.r)
    assert "against the synthetic 10 B" in md and "| relay | max | ok: applied |" in md


# ---- the CI selection (tools/bounds_matrix.py; Decision 17, S17, N9) ---------------------------------
sys.path.insert(0, str(HERE.parent / "tools"))
import bounds_matrix as bmx  # noqa: E402

ALL = ["CsUsdcCustody", "CsUsdcProbe", "CsUsdcToken"]


def test_matrix_measurable_has_gen_and_builder():
    assert "CsUsdcProbe" in bmx.measurable()
    assert "CsUsdcLib" not in bmx.measurable()            # no builder


def test_matrix_push_diff():
    sel = lambda changed, ref="refs/heads/feat/phase2": bmx.select(ALL, event="push", ref=ref, changed=changed)
    assert sel(["contracts/credits/gen/CsUsdcToken.java"]) == ["CsUsdcToken"]
    assert sel(["contracts/credits/tests/bounds/custody.py", "docs/spec.md"]) == ["CsUsdcCustody"]
    assert sel(["contracts/credits/src/lib/Chan.java"]) == []          # src alone changes no gen/ here
    assert sel(["contracts/credits/tests/perf_bounds.py"]) == ALL
    assert sel(["contracts/credits/tests/bounds/__init__.py"]) == ALL
    assert sel(None) == ALL                                             # before zero or unknown
    assert sel([], ref="refs/heads/main") == ALL


def test_matrix_dispatch_request():
    sel = lambda r: bmx.select(ALL, event="workflow_dispatch", ref="refs/heads/x", changed=None, request=r)
    assert sel("") == []
    assert sel("all") == ALL and sel("all-heap") == []     # all-heap: the bounds-heap job
    assert sel("CsUsdcToken") == ["CsUsdcToken"]
    try:
        sel("CsUsdcNope")
    except ValueError:
        pass
    else:
        raise AssertionError("an unknown contract is refused")


def _tree(tmp_path, contracts, builders):
    (tmp_path / "tests" / "bounds").mkdir(parents=True)
    (tmp_path / "manifest.json").write_text(json.dumps({"contracts": contracts}))
    for b in builders:
        (tmp_path / "tests" / "bounds" / f"{b}.py").write_text("")
    return tmp_path


def test_exemption_printed_never_silent(tmp_path, capsys):
    root = _tree(tmp_path, {"CsUsdcExchange": {"bounds": "pending:T11"}, "CsUsdcProbe": {"test": True}}, [])
    assert bmx.pending(root) == {"CsUsdcExchange": "pending:T11"}
    assert bmx.missing_builders(root) == []
    assert bmx.main(["--event", "workflow_dispatch", "--ref", "refs/heads/x"], root=root) == 0
    assert "CsUsdcExchange pending:T11" in capsys.readouterr().err


def test_exemption_refused_when_builder_exists(tmp_path):
    root = _tree(tmp_path, {"CsUsdcExchange": {"bounds": "pending:T11"}, "CsUsdcToken": {}}, ["exchange"])
    assert bmx.stale_exemptions(root) == ["CsUsdcExchange"]
    assert bmx.missing_builders(root) == ["CsUsdcToken"]          # no exemption, no builder: still refused
    assert bmx.main(["--event", "workflow_dispatch", "--ref", "refs/heads/x"], root=root) == 1


def test_exemption_in_this_manifest_has_no_builder():
    assert bmx.stale_exemptions() == []
    assert bmx.missing_builders() == []


def test_matrix_changed_files_unknown_before():
    assert bmx.changed_files("0" * 40, "HEAD") is None
    assert bmx.changed_files("", "HEAD") is None
    assert bmx.changed_files("f" * 40, "HEAD") is None                  # not in this clone


# ---- fix round 1: the gate never passes with nothing measured ----------------------------------------
def measured_run(calls, target, at_bounds):
    run = make_run({"relay": OK})
    run.b = types.SimpleNamespace(__name__="bounds.fake", state_target=target, calls=lambda env: calls)
    run.env = None
    run.r["state"]["max"] = at_bounds
    return run


def test_zero_calls_fail():
    run = measured_run([], 1000, 10)
    run.measure()
    assert any("no call to time" in f for f in run.r["failures"]), run.r["failures"]


def test_state_target_missing_or_zero_fails():
    for bad in (None, 0, -5, "1000", True):
        b = types.SimpleNamespace(__name__="bounds.fake", state_target=bad)
        try:
            pb.state_target(b)
        except pb.PathError:
            pass
        else:
            raise AssertionError(f"state_target {bad!r} accepted")
    assert pb.state_target(types.SimpleNamespace(__name__="x", state_target=7)) == 7
    run = measured_run([Call("relay", b"k", "relay", (), Answer("applied"))], 0, 10)
    try:
        run.measure()
    except pb.PathError:
        pass
    else:
        raise AssertionError("a zero state_target must fail the run")


def test_state_above_target_fails():
    ok = measured_run([Call("relay", b"k", "relay", (), Answer("applied"))], 1000, 1000)
    ok.measure()
    assert ok.r["failures"] == []
    over = measured_run([Call("relay", b"k", "relay", (), Answer("applied"))], 1000, 1001)
    over.measure()
    assert any("> the synthetic 1,000 B" in f for f in over.r["failures"]), over.r["failures"]


def test_matrix_missing_builder_fails(tmp_path):
    (tmp_path / "tests" / "bounds").mkdir(parents=True)
    (tmp_path / "manifest.json").write_text(json.dumps({"contracts": {
        "CsUsdcLib": {"test": True}, "CsUsdcProbe": {"test": True}, "CsUsdcToken": {}, "CsUsdcGov": {}}}))
    (tmp_path / "tests" / "bounds" / "gov.py").write_text("state_target = 1\n")
    assert bmx.missing_builders(tmp_path) == ["CsUsdcToken"]
    assert bmx.missing_builders() == []             # the repository today: no non-test contract yet


def test_a_waiting_thread_does_not_keep_the_process():
    code = ("import sys, threading; sys.path.insert(0, sys.argv[1]); import perf_bounds as p; "
            "threading.Thread(target=threading.Event().wait).start(); print('FAIL'); p.leave(1)")
    r = subprocess.run([sys.executable, "-c", code, str(HERE)],
                       capture_output=True, text=True, timeout=30)
    assert (r.returncode, r.stdout) == (1, "FAIL\n")
