"""Tests of the pure parts of tools/shrink_probe.py (plan Task 4, Q5).

    python3 -m pytest contracts/credits/tests/test_shrink_probe.py -q
"""
import pathlib
import re
import sys

import pytest

CREDITS = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(CREDITS / "tools"))

import shrink_probe as sp  # noqa: E402

SER = """Compiled from "X.java"
final class CsUsdcX$Rec implements java.io.Serializable {
  private static final long serialVersionUID = 7L;
  static final int KIND;
  long amount;
  private transient int scratch;
  java.util.TreeMap<java.lang.String, java.lang.Long> m;
  CsUsdcX$Rec();
  long get();
}
"""
PLAIN = """final class CsUsdcX$Helper {
  long x;
  static long f();
}
"""
CONTRACT = """public class CsUsdcX extends com.credits.scapi.v3.SmartContract {
  long total;
  public CsUsdcX();
}
"""


def test_form_keeps_uid_and_instance_fields_only():
    assert sp.form(SER) == ["java.util.TreeMap m;", "long amount;", "static long serialVersionUID = 7L;"]


def test_form_ignores_access_final_and_generics_but_not_types_or_uid():
    shrunk = SER.replace("private static final long serialVersionUID", "static final long serialVersionUID") \
                .replace("java.util.TreeMap<java.lang.String, java.lang.Long> m", "public final java.util.TreeMap m")
    assert sp.form(shrunk) == sp.form(SER)
    assert sp.form(SER.replace("long amount", "int amount")) != sp.form(SER)


def info(ser=True, sc=False, explicit=True, uid="7"):
    return {"ser": ser, "sc": sc, "explicit": explicit, "uid": uid}


def test_parse_uids():
    out = sp.parse_uids("A\ttrue\tfalse\ttrue\t7\nB\tMISSING\nC\tERR\tjava.lang.Boom: x\nD\tfalse\tfalse\tfalse\t-\n")
    assert out["A"] == info() and out["B"] == {"missing": True} and out["C"] == {"err": "java.lang.Boom: x"}
    assert out["D"]["ser"] is False


def test_identical_and_missing_and_fields():
    bi = {"A": info(), "B": info(ser=False), "C": info(ser=False, sc=True)}
    bj = {"A": SER, "B": PLAIN, "C": CONTRACT}
    r = sp.compare_forms(bi, dict(bi), bj, dict(bj))
    assert (r["checked"], r["contracts"], r["bad"]) == (2, 1, [])
    aj = dict(bj)
    aj["A"] = SER.replace("  long amount;\n", "")
    ai = dict(bi)
    del ai["C"]
    r = sp.compare_forms(bi, ai, bj, aj)
    assert sorted(r["bad"]) == ["A FIELDS DIFFER", "C MISSING"]


def test_implicit_uid_that_changes_is_a_problem_and_counted():
    bi = {"A": info(explicit=False, uid="111")}
    ai = {"A": info(explicit=False, uid="222")}
    r = sp.compare_forms(bi, ai, {"A": SER}, {"A": SER})
    assert r["implicit"] == 1 and r["bad"] == ["A UID CHANGED (implicit)"]
    assert sp.compare_forms(bi, dict(bi), {"A": SER}, {"A": SER})["bad"] == []


def test_declared_uid_that_changes_is_a_problem():
    r = sp.compare_forms({"A": info(uid="7")}, {"A": info(uid="8")}, {"A": SER}, {"A": SER})
    assert r["bad"] == ["A UID CHANGED"] and r["implicit"] == 0


def test_serializable_only_through_a_superclass_is_checked():
    # javap of the subclass shows no Serializable in its header; the helper's isAssignableFrom does
    sub = "final class CsUsdcX$Sub extends CsUsdcX$Base {\n  long extra;\n}\n"
    r = sp.compare_forms({"S": info()}, {"S": info()}, {"S": sub}, {"S": sub.replace("long extra;\n", "")})
    assert r["checked"] == 1 and r["bad"] == ["S FIELDS DIFFER"]


def test_zero_checked_is_not_checked():
    r = sp.compare_forms({"B": info(ser=False)}, {}, {"B": PLAIN}, {})
    assert r["checked"] == 0
    assert sp.verdict(r, expect_contract=False) == ("NOT CHECKED: 0 classes checked", False)
    text, failed = sp.verdict(r, expect_contract=True)
    assert text.startswith("NOT CHECKED") and failed


def test_verdict_reports_counts_and_problems():
    r = sp.compare_forms({"A": info(explicit=False), "C": info(ser=False, sc=True)},
                         {"A": info(explicit=False), "C": info(ser=False, sc=True)}, {"A": SER, "C": CONTRACT},
                         {"A": SER, "C": CONTRACT})
    text, failed = sp.verdict(r, True)
    assert not failed and "2 classes checked (1 contract, 1 without a declared serialVersionUID)" in text
    assert sp.verdict({"checked": 1, "contracts": 1, "implicit": 0, "bad": ["A MISSING"]}, True)[1]


def test_javap_failure_on_a_before_class_raises(tmp_path):
    jdk = tmp_path / "jdk"
    (jdk / "bin").mkdir(parents=True)
    fake = jdk / "bin" / "javap"
    fake.write_text("#!/bin/sh\necho boom >&2\nexit 1\n")
    fake.chmod(0o755)
    with pytest.raises(sp.Fail):
        sp.javap_all(jdk, tmp_path / "x.jar", ["A"], required=True)
    assert sp.javap_all(jdk, tmp_path / "x.jar", ["A"]) == {}


def test_sha1_check(tmp_path):
    f = tmp_path / "a.jar"
    f.write_bytes(b"abc")
    sp.check_sha1(f, "a9993e364706816aba3e25717850c26c9cd0d89d  a.jar\n")
    with pytest.raises(sp.Fail):
        sp.check_sha1(f, "0" * 40)
    sp.check_sha1(f, "a9993e364706816aba3e25717850c26c9cd0d89d", pinned="a9993e364706816aba3e25717850c26c9cd0d89d")
    with pytest.raises(sp.Fail):      # Maven's file agrees, the pinned digest does not
        sp.check_sha1(f, "a9993e364706816aba3e25717850c26c9cd0d89d", pinned="0" * 40)


def test_every_jar_is_pinned():
    assert sorted(sp.PINNED_SHA1) == sorted(p.rsplit("/", 1)[-1] for p in sp.JARS)
    assert all(re.fullmatch(r"[0-9a-f]{40}", v) for v in sp.PINNED_SHA1.values())


def test_jars_list_has_runtime_deps():
    names = [p.rsplit("/", 1)[-1] for p in sp.JARS]
    for want in ("proguard-base-7.7.0.jar", "log4j-api-2.24.2.jar", "log4j-core-2.24.2.jar", "json-20231013.jar"):
        assert want in names


def test_table_rows():
    rows = sp.table({"CsUsdcX": {"before": 1000, "a": 960, "b": 900, "classes": 4}})
    assert "| CsUsdcX | 1,000 | 960 (96.0%) | 900 (90.0%) |" in rows
