"""Tests of the pure parts of tools/shrink_probe.py (plan Task 4, Q5).

    python3 -m pytest contracts/credits/tests/test_shrink_probe.py -q
"""
import pathlib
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


def test_is_serial_detects_serializable_and_contract():
    assert sp.is_serial(SER) and sp.is_serial(CONTRACT) and not sp.is_serial(PLAIN)


def test_compare_identical_and_problems():
    before = {"A": SER, "B": PLAIN, "C": CONTRACT}
    assert sp.compare_forms(before, dict(before)) == (2, [])
    after = dict(before)
    after["A"] = SER.replace("7L", "8L")
    del after["C"]
    n, bad = sp.compare_forms(before, after)
    assert n == 2 and sorted(bad) == ["A FIELDS DIFFER", "C MISSING"]
    after = dict(before)
    after["A"] = SER.replace("  long amount;\n", "")
    assert sp.compare_forms(before, after)[1] == ["A FIELDS DIFFER"]


def test_sha1_check(tmp_path):
    f = tmp_path / "a.jar"
    f.write_bytes(b"abc")
    sp.check_sha1(f, "a9993e364706816aba3e25717850c26c9cd0d89d  a.jar\n")
    with pytest.raises(sp.Fail):
        sp.check_sha1(f, "0" * 40)


def test_jars_list_has_runtime_deps():
    names = [p.rsplit("/", 1)[-1] for p in sp.JARS]
    for want in ("proguard-base-7.7.0.jar", "log4j-api-2.24.2.jar", "log4j-core-2.24.2.jar", "json-20231013.jar"):
        assert want in names


def test_table_rows():
    rows = sp.table({"CsUsdcX": {"before": 1000, "a": 960, "b": 900, "classes": 4}})
    assert "| CsUsdcX | 1,000 | 960 (96.0%) | 900 (90.0%) |" in rows
