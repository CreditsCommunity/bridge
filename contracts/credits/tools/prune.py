#!/usr/bin/env python3
"""The source-level pruner (plan Task 8b, Decision 23; spec 9.6 §5.15, lever 1).

tools/assemble.py calls prune() on every generated contract except the test aggregate CsUsdcLib
(manifest "prune": false). The committed gen/<Contract>.java is the pruned text: plain Java that javac
compiles, so the deployed bytes stay pure javac output. Nothing is renamed, rewritten or optimised;
whole members are removed from the generated text, never from src/.

    python3 contracts/credits/tools/prune.py FILE.java     # prints the report; the text is not written

How it works:
1. Compile the text (javac --release 11 -g:none against tests/stubs-classes, like tools/build.py).
2. Read every class with `javap -c -p -v` and build a graph over members (class, method by name,
   field): invocations, field reads and writes, `new`, class literals and every other class constant,
   invokedynamic bootstrap arguments (lambdas, method references), and every class named in a
   member's descriptor, generic signature, throws clause or stack map.
3. Walk it from the roots (below). Then cut, in the module part of the text only (from the first
   `//! module:` line: the outer file is the contract's API and is never cut), every member that was
   not reached, and every nested class that nothing references.
4. Two source rules complete the graph, because javac leaves no trace of them in the byte code: a
   compile-time constant (a field with a ConstantValue attribute, inlined at its uses) stays while
   the kept text names it; a class stays while the kept text names it (a local variable's type).
5. Recompile the cut text (it must compile), check that the serialized form of every Serializable
   class is unchanged (Task 4's Uids helper, through tools/shrink_probe.py), and repeat from 1 on the
   cut text until nothing more is cut (the fixed point).

Roots (Decision 23, and the conservative rules: when in doubt, keep):
- the outer class: every member (its public methods are the contract API, `payable`, the @Getters,
  the token-standard methods; the executor reaches them by reflection), its constructor and its
  initialisers;
- for every class reached: its constructors and instance initialisers; its static initialiser,
  except the part that only computes the value of one static field (no call into contract code, no
  write of anything else, no lambda), which goes with that field; the whole static initialiser of a
  class whose source has a `static { }` block; every method that overrides or implements a method of
  a supertype (contract or library: Decisions.Target, Comparable.compareTo, Object.toString, ...),
  matched by name; abstract methods; bridges;
- interfaces, enums, annotations, anonymous and local classes: every member;
- Serializable classes (through any supertype; SmartContract is one): every field, serialVersionUID,
  and the serialization hooks (writeObject, readObject, readObjectNoData, writeReplace, readResolve);
  a Serializable class without a declared serialVersionUID keeps every member (its computed UID
  depends on them).

Granularity. A method is kept with all its overloads (by name); a field declaration with several
names is kept when any of them is. Cuts follow the assembler's layout: a member is cut only when its
first token starts a line and its last token ends one; the comment lines just above it go with it
(never a `//!` module header or a `//@` marker). Any other layout keeps the member.
"""
import collections
import dataclasses
import hashlib
import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile

ROOT = pathlib.Path(__file__).resolve().parent.parent
TOOLS = ROOT / "tools"
MAX_ROUNDS = 8
CACHE = ROOT / "build" / "prune-cache"

Member = collections.namedtuple("Member", "cls kind name")   # kind: "class" (name ""), "method", "field"

SER_HOOKS = {"writeObject", "readObject", "readObjectNoData", "writeReplace", "readResolve"}
INVOKES = {"invokevirtual", "invokespecial", "invokestatic", "invokeinterface"}
# the static-initialiser whitelist (Graph.pure_segment)
PURE_CONST1 = {"aconst_null", "iconst_m1", "iconst_0", "iconst_1", "iconst_2", "iconst_3", "iconst_4", "iconst_5",
               "fconst_0", "fconst_1", "fconst_2", "bipush", "sipush"}
PURE_CONST2 = {"lconst_0", "lconst_1", "dconst_0", "dconst_1"}
STORE1 = {"iastore", "bastore", "castore", "sastore", "aastore", "fastore"}
STORE2 = {"lastore", "dastore"}
PURE_STATIC_OWNERS = {"java/math/BigInteger", "java/math/BigDecimal", "java/lang/String"}


def _size(desc):
    """Operand-stack slots of a value of type desc (0 for V)."""
    return 0 if desc == "V" else 2 if desc in ("J", "D") else 1


def _desc_sizes(desc):
    """([slots of each argument], slots of the result) of a method descriptor."""
    m = re.match(r"\((.*)\)(.+)$", desc.strip())
    if not m:
        raise ValueError(desc)
    args = re.findall(r"\[*(?:L[^;]+;|[ZBCSIFJD])", m.group(1))
    return [2 if a in ("J", "D") else 1 for a in args], _size(m.group(2))


class Fail(Exception):
    pass


@dataclasses.dataclass
class PruneReport:
    kept: int                  # source members kept in the module text (classes, methods, fields, ...)
    dropped: list              # the members cut, as "Class.member" or "Class" (nested names with '.')
    bytes_before: int          # byte code (sum of the class files, -g:none) of the text given
    bytes_after: int           # byte code of the pruned text
    text: str = ""             # the pruned text
    removed: list = dataclasses.field(default_factory=list)   # (binary class, kind, name): class, method, field


def _build():
    if str(TOOLS) not in sys.path:
        sys.path.insert(0, str(TOOLS))
    import build
    return build


# ---- class files ----------------------------------------------------------------------------------
@dataclasses.dataclass
class MethodInfo:
    name: str
    desc: str
    flags: set
    code: list                 # [(opcode, cp index or None)]
    text: str                  # the javap block of the member (for class names)


@dataclasses.dataclass
class FieldInfo:
    name: str
    desc: str
    flags: set
    constant: bool
    text: str


@dataclasses.dataclass
class ClassInfo:
    name: str
    flags: set
    supers: list               # superclass and interfaces, internal names (a/b/C)
    cp: dict                   # index -> (kind, comment text)
    methods: list
    fields: list
    bsm: dict                  # bootstrap index -> [(owner, name)] of its method-handle arguments


HEADER = re.compile(r"^(?:[\w ]*?\b)?(class|interface|enum)\s+(\S+)(?:\s+extends\s+(.+?))?(?:\s+implements\s+(.+))?\s*$")
CP_LINE = re.compile(r"^\s+#(\d+) = (\w+)(?:\s+(\S.*?))?\s*(?://\s?(.*))?$")
INSN = re.compile(r"^\s+\d+: (\w+)(?:\s+#(\d+))?")
REF = re.compile(r'^"?([^".:]+?)"?\."?([\w$<>]+)"?:')
HANDLE = re.compile(r'REF_\w+ ([\w/$\[;]+)\."?([\w$<>]+)"?:')


def _strip_generics(s):
    while True:
        t = re.sub(r"<[^<>]*>", "", s)
        if t == s:
            return s
        s = t


def _internal(name):
    return name.strip().replace(".", "/")


def _flags(line):
    return set(re.findall(r"ACC_(\w+)", line))


def parse_javap(out):
    """{class name: ClassInfo} from the output of `javap -c -p -v` over several classes."""
    classes = {}
    for block in re.split(r"(?m)^(?=Classfile )", out):
        if not block.startswith("Classfile "):
            continue
        lines = block.split("\n")
        k = next(i for i, l in enumerate(lines) if l.startswith("  minor version:"))
        m = HEADER.match(_strip_generics(lines[k - 1]).rstrip())
        if not m:
            raise Fail(f"javap: cannot read the class header {lines[k - 1]!r}")
        kind, name = m.group(1), _internal(m.group(2))
        supers = []
        if kind == "interface":
            supers += [_internal(s) for s in (m.group(3) or "").split(",") if s.strip()]
        else:
            supers += [_internal(m.group(3))] if m.group(3) else ["java/lang/Object"]
            supers += [_internal(s) for s in (m.group(4) or "").split(",") if s.strip()]
        flags = _flags(next(l for l in lines[k:] if l.startswith("  flags:")))
        cp = {}
        i = next(i for i, l in enumerate(lines) if l.startswith("Constant pool:")) + 1
        while i < len(lines) and re.match(r"^\s+#\d+ =", lines[i]):
            c = CP_LINE.match(lines[i])
            if not c:
                raise Fail(f"javap: cannot read the constant-pool line {lines[i]!r} of {name}")
            cp[int(c.group(1))] = (c.group(2), (c.group(4) or c.group(3) or "").strip())
            i += 1
        while lines[i] != "{":
            i += 1
        i += 1
        members = []
        while lines[i] != "}":
            if lines[i].startswith("  ") and not lines[i].startswith("   ") and lines[i].strip():
                members.append([lines[i]])
            elif members:
                members[-1].append(lines[i])
            i += 1
        bsm, cur = {}, None
        for l in lines[i:]:
            b = re.match(r"^  (\d+): #\d+ ", l)
            if b:
                cur = int(b.group(1))
                bsm[cur] = []
                continue
            if cur is not None and l.startswith("      "):
                h = HANDLE.search(l)
                if h:
                    bsm[cur].append((h.group(1), h.group(2)))
            elif cur is not None and not l.startswith("    "):
                cur = None
        methods, fields = [], []
        simple = name.replace("/", ".")
        for mem in members:
            head = mem[0].strip()
            desc = next((l.split("descriptor:", 1)[1].strip() for l in mem if l.startswith("    descriptor:")), "")
            fl = next((_flags(l) for l in mem if l.startswith("    flags:")), set())
            text = "\n".join(mem)
            if desc.startswith("("):
                if head.startswith("static {}"):
                    mname = "<clinit>"
                else:
                    mname = _strip_generics(head).split("(", 1)[0].split()[-1]
                    if mname == simple:
                        mname = "<init>"
                code = []
                for l in mem:
                    ins = INSN.match(l)
                    if ins:
                        code.append((ins.group(1), int(ins.group(2)) if ins.group(2) else None))
                methods.append(MethodInfo(mname, desc, fl, code, text))
            else:
                fname = _strip_generics(head).rstrip(";").split()[-1]
                const = any(l.startswith("    ConstantValue:") for l in mem)
                fields.append(FieldInfo(fname, desc, fl, const, text))
        classes[name] = ClassInfo(name, flags, supers, cp, methods, fields, bsm)
    return classes


_LIB_CACHE = {}


def _library(jdk, stubs, name):
    """(supers, {non-static non-private method names}) of a library class, from `javap -p`, cached per
    (JDK, stubs, class). A class javap cannot read, or whose header does not parse, raises Fail: the
    override rule must never silently miss a supertype."""
    key = (str(jdk), str(stubs), name)
    if key not in _LIB_CACHE:
        r = subprocess.run([str(jdk / "bin" / "javap"), "-p", "-cp", str(stubs), name.replace("/", ".")],
                           capture_output=True, text=True)
        lines = [l for l in r.stdout.split("\n") if l.strip() and not l.startswith("Compiled from")]
        if r.returncode != 0 or not lines:
            raise Fail(f"javap cannot read the library class {name}: {(r.stdout + r.stderr).strip()[-500:]}")
        m = HEADER.match(_strip_generics(lines[0]).rstrip(" {"))
        if not m:
            raise Fail(f"javap: cannot read the header of the library class {name}: {lines[0]!r}")
        supers, meths = [], set()
        if m.group(1) == "interface":
            supers += [_internal(s) for s in (m.group(3) or "").split(",") if s.strip()]
        else:
            supers += [_internal(m.group(3))] if m.group(3) else ([] if name == "java/lang/Object"
                                                                   else ["java/lang/Object"])
            supers += [_internal(s) for s in (m.group(4) or "").split(",") if s.strip()]
        for l in lines[1:]:
            l = _strip_generics(l.strip())
            if "(" in l and l.endswith(";"):
                mods = l.split("(", 1)[0].split()
                if "static" not in mods and "private" not in mods:
                    meths.add(mods[-1])
        _LIB_CACHE[key] = (supers, meths)
    return _LIB_CACHE[key]


class Graph:
    """The member graph of one compile (classes_dir)."""

    def __init__(self, classes_dir, jdk=None):
        b = _build()
        self.jdk = jdk or b.jdk_home()
        self.stubs = b.stubs_classes(self.jdk)
        names = sorted(p.stem for p in pathlib.Path(classes_dir).glob("*.class"))
        r = subprocess.run([str(self.jdk / "bin" / "javap"), "-c", "-p", "-v", "-cp", str(classes_dir), *names],
                           capture_output=True, text=True)
        if r.returncode != 0:
            raise Fail("javap failed:\n" + (r.stdout + r.stderr)[-2000:])
        self.classes = parse_javap(r.stdout)
        if set(self.classes) != set(names):
            raise Fail(f"javap: read {sorted(self.classes)}, expected {names}")
        local = sorted(self.classes, key=len, reverse=True)
        # a name stands alone or follows the L of a descriptor (LCsUsdcX$Y;)
        self.name_re = re.compile(r"(?:(?<=L)|(?<![\w$/]))(" + "|".join(re.escape(n) for n in local) + r")(?![\w$])")
        self._memo = {}
        self._ancestors = {}
        self._lib_methods = {}
        self.serializable = {c for c in self.classes if "java/io/Serializable" in self.ancestors(c)}

    # -- hierarchy
    def ancestors(self, c):
        """Every proper supertype of c (contract and library classes), transitively."""
        if c in self._ancestors:
            return self._ancestors[c]
        out, todo = [], list(self.classes[c].supers) if c in self.classes else []
        while todo:
            s = todo.pop()
            if s in out:
                continue
            out.append(s)
            if s in self.classes:
                todo += self.classes[s].supers
            else:
                todo += _library(self.jdk, self.stubs, s)[0]
        self._ancestors[c] = out
        return out

    def inherited_names(self, c):
        """Names of the non-static non-private methods of c's proper supertypes."""
        if c not in self._lib_methods:
            names = set()
            for s in self.ancestors(c):
                if s in self.classes:
                    names |= {m.name for m in self.classes[s].methods
                              if not {"STATIC", "PRIVATE"} & m.flags and not m.name.startswith("<")}
                else:
                    names |= _library(self.jdk, self.stubs, s)[1]
            self._lib_methods[c] = names
        return self._lib_methods[c]

    # -- references
    def classes_named(self, text):
        return {Member(n, "class", "") for n in self.name_re.findall(text)}

    def ref(self, ci, idx):
        """The members a constant-pool entry names (contract classes only)."""
        kind, text = ci.cp.get(idx, ("", ""))
        out = set()
        if kind in ("Methodref", "InterfaceMethodref", "Fieldref"):
            m = REF.match(text)
            if m and m.group(1) in self.classes:
                out.add(Member(m.group(1), "field" if kind == "Fieldref" else "method", m.group(2)))
            out |= self.classes_named(text)
        elif kind == "InvokeDynamic":
            b = re.match(r"#(\d+):", text)
            if b:
                for owner, name in ci.bsm.get(int(b.group(1)), []):
                    if owner in self.classes:
                        out.add(Member(owner, "method", name))
            out |= self.classes_named(text)
        elif kind == "MethodHandle":
            h = HANDLE.search(text)
            if h and h.group(1) in self.classes:
                out.add(Member(h.group(1), "method", h.group(2)))
            out |= self.classes_named(text)
        elif kind in ("Class", "MethodType"):
            out |= self.classes_named(text)
        return out

    def code_refs(self, ci, code):
        out = set()
        for op, idx in code:
            if idx is not None:
                out |= self.ref(ci, idx)
        return out

    def method_refs(self, ci, m):
        return self.code_refs(ci, m.code) | self.classes_named(m.text)

    def clinit_segments(self, ci):
        key = ("clinit", ci.name)
        if key not in self._memo:
            self._memo[key] = self._clinit_segments(ci)
        return self._memo[key]

    def _clinit_segments(self, ci):
        """(per-field segments {field: refs}, refs of the rest) of ci's static initialiser. A segment ends
        at a putstatic of one of ci's own fields; it goes with that field only when pure_segment accepts
        it (fail-closed whitelist). Every other instruction is the rest, a root of the class."""
        clinit = [m for m in ci.methods if m.name == "<clinit>"]
        if not clinit:
            return {}, set()
        own = {f.name for f in ci.fields}
        segs, rest, cur, code = collections.defaultdict(set), set(), set(), []
        for op, idx in clinit[0].code:
            refs = self.ref(ci, idx) if idx is not None else set()
            if op == "putstatic":
                kind, text = ci.cp.get(idx, ("", ""))
                m = REF.match(text)
                if m and m.group(1) == ci.name and m.group(2) in own:
                    refs = {r for r in refs if r != Member(ci.name, "field", m.group(2))}
                    if self.pure_segment(ci, code + [(op, idx)]):
                        segs[m.group(2)] |= cur | refs
                    else:
                        rest |= cur | refs | {Member(ci.name, "field", m.group(2))}
                    cur, code = set(), []
                    continue
            cur |= refs
            code.append((op, idx))
        rest |= cur | self.classes_named(clinit[0].text)
        return dict(segs), rest

    def pure_segment(self, ci, code):
        """Whether code, a static-initialiser segment ending with a putstatic of ci's own field, has no
        effect but that value. Fail-closed (review fix round 1): the operand stack is simulated and only
        these are allowed: constants and ldc; new arrays and stores into an array this segment just
        created; `new` and `<init>` of library classes; static calls of BigInteger, BigDecimal and String
        (immutable values); string concatenation (invokedynamic makeConcatWithConstants without method
        handles); getstatic of ci's own fields. Anything else, or a stack that does not end empty, is
        impure."""
        stack = []          # (tag, size): F = an array created here, U = an uninitialised `new`, V = a value

        def pop(size=1, tag=None):
            if not stack or stack[-1][1] != size or (tag is not None and stack[-1][0] != tag):
                raise ValueError
            return stack.pop()

        try:
            for k, (op, idx) in enumerate(code):
                kind, text = ci.cp.get(idx, ("", "")) if idx is not None else ("", "")
                if op in PURE_CONST1:
                    stack.append(("V", 1))
                elif op in PURE_CONST2:
                    stack.append(("V", 2))
                elif op in ("ldc", "ldc_w"):
                    if kind not in ("String", "Integer", "Float", "Class"):
                        return False
                    stack.append(("V", 1))
                elif op == "ldc2_w":
                    if kind not in ("Long", "Double"):
                        return False
                    stack.append(("V", 2))
                elif op in ("newarray", "anewarray"):
                    pop(1, "V")
                    stack.append(("F", 1))
                elif op == "dup":
                    if not stack or stack[-1][1] != 1:
                        return False
                    stack.append(stack[-1])
                elif op in STORE1 or op in STORE2:
                    pop(2 if op in STORE2 else 1)
                    pop(1, "V")
                    pop(1, "F")
                elif op == "getstatic":
                    m = REF.match(text)
                    if not (kind == "Fieldref" and m and m.group(1) == ci.name):
                        return False
                    stack.append(("V", _size(text.rsplit(":", 1)[1])))
                elif op == "new":
                    if kind != "Class" or text.strip('"') in self.classes:
                        return False
                    stack.append(("U", 1))
                elif op == "invokespecial":
                    m = REF.match(text)
                    if not (kind == "Methodref" and m and m.group(2) == "<init>" and m.group(1) not in self.classes):
                        return False
                    args, _ = _desc_sizes(text.split(":", 1)[1])
                    for s in reversed(args):
                        pop(s)
                    pop(1, "U")
                    if stack and stack[-1] == ("U", 1):
                        stack[-1] = ("V", 1)
                elif op == "invokestatic":
                    m = REF.match(text)
                    if not (kind == "Methodref" and m and m.group(1) in PURE_STATIC_OWNERS):
                        return False
                    args, ret = _desc_sizes(text.split(":", 1)[1])
                    for s in reversed(args):
                        pop(s)
                    if ret:
                        stack.append(("V", ret))
                elif op == "invokedynamic":
                    b = re.match(r"#(\d+):makeConcatWithConstants:(\(.*)$", text)
                    if not b or ci.bsm.get(int(b.group(1))):
                        return False
                    args, ret = _desc_sizes(b.group(2))
                    for s in reversed(args):
                        pop(s)
                    stack.append(("V", ret))
                elif op == "putstatic" and k == len(code) - 1:
                    pop(_size(text.rsplit(":", 1)[1]))
                else:
                    return False
        except ValueError:
            return False
        return not stack

    # -- roots of a class reached
    def class_successors(self, c, whole_clinit):
        ci = self.classes[c]
        out = {Member(s, "class", "") for s in ci.supers if s in self.classes}
        if "$" in c:
            out.add(Member(c.rsplit("$", 1)[0], "class", ""))
        last = c.rsplit("$", 1)[-1] if "$" in c else ""
        explicit_uid = any(f.name == "serialVersionUID" and {"STATIC", "FINAL"} <= f.flags for f in ci.fields)
        keep_all = (bool({"INTERFACE", "ENUM", "ANNOTATION"} & ci.flags) or last[:1].isdigit()
                    or (c in self.serializable and not explicit_uid))
        inherited = self.inherited_names(c)
        ser = c in self.serializable
        for m in ci.methods:
            if (keep_all or m.name == "<init>" or {"ABSTRACT", "BRIDGE"} & m.flags
                    or (m.name in inherited and not {"STATIC", "PRIVATE"} & m.flags)
                    or (ser and m.name in SER_HOOKS)):
                out.add(Member(c, "method", m.name))
            if m.name == "<clinit>" and (keep_all or c in whole_clinit):
                out.add(Member(c, "method", "<clinit>"))
        for f in ci.fields:
            if keep_all or ser or "SYNTHETIC" in f.flags:
                out.add(Member(c, "field", f.name))
        if not (keep_all or c in whole_clinit):
            out |= self.clinit_segments(ci)[1]
        return out

    def successors(self, m, whole_clinit):
        key = (m, whole_clinit)
        if key not in self._memo:
            self._memo[key] = self._successors(m, whole_clinit)
        return self._memo[key]

    def _successors(self, m, whole_clinit):
        if m.cls not in self.classes:
            return set()
        ci = self.classes[m.cls]
        if m.kind == "class":
            return self.class_successors(m.cls, whole_clinit)
        out = {Member(m.cls, "class", "")}
        # a member named through a subclass may be declared in a supertype
        out |= {Member(a, m.kind, m.name) for a in self.ancestors(m.cls) if a in self.classes}
        if m.kind == "method":
            for mi in ci.methods:
                if mi.name == m.name:
                    out |= self.method_refs(ci, mi)
        else:
            for f in ci.fields:
                if f.name == m.name:
                    out |= self.classes_named(f.text)
            out |= self.clinit_segments(ci)[0].get(m.name, set())
        return out


def roots(classes_dir, outer, jdk=None, graph=None):
    """Decision 23 roots that hold whatever else is reached: the outer class with every member of it
    (the outer file is never cut). The roots of every class reached are added by reachable()."""
    g = graph or Graph(classes_dir, jdk)
    if outer not in g.classes:
        raise Fail(f"no class {outer} in {classes_dir}")
    ci = g.classes[outer]
    return ({Member(outer, "class", "")} | {Member(outer, "method", m.name) for m in ci.methods}
            | {Member(outer, "field", f.name) for f in ci.fields})


def reachable(classes_dir, roots, jdk=None, graph=None, whole_clinit=frozenset()):
    """Every member reached from roots: invocations, field reads and writes, constants, `new`, class
    literals and names, bootstrap arguments; with the roots of each class reached (module doc)."""
    g = graph or Graph(classes_dir, jdk)
    whole_clinit = frozenset(whole_clinit)
    seen, todo = set(), list(roots)
    while todo:
        m = todo.pop()
        if m in seen:
            continue
        seen.add(m)
        todo += [s for s in g.successors(m, whole_clinit) if s not in seen]
    return seen


# ---- source ---------------------------------------------------------------------------------------
Tok = collections.namedtuple("Tok", "kind text start end")    # kind: id, num, str, chr, op
OPS = sorted([">>>=", "<<=", ">>=", ">>>", "==", "!=", "<=", ">=", "&&", "||", "->", "::", "++", "--", "+=", "-=",
              "*=", "/=", "&=", "|=", "^=", "%=", "<<", ">>", "..."], key=len, reverse=True)
TYPE_KEYWORDS = {"class", "interface", "enum"}


def lex(s):
    """Java tokens of s (comments and whitespace skipped)."""
    toks, i, n = [], 0, len(s)
    while i < n:
        c = s[i]
        if c.isspace():
            i += 1
        elif s.startswith("//", i):
            j = s.find("\n", i)
            i = n if j < 0 else j
        elif s.startswith("/*", i):
            j = s.find("*/", i + 2)
            if j < 0:
                raise Fail("unterminated comment")
            i = j + 2
        elif c in "\"'":
            j = i + 1
            while j < n and s[j] != c:
                if s[j] == "\n":
                    raise Fail(f"unterminated literal at offset {i}")
                j += 2 if s[j] == "\\" else 1
            toks.append(Tok("str" if c == '"' else "chr", s[i:j + 1], i, j + 1))
            i = j + 1
        elif c.isalpha() or c in "_$":
            j = i + 1
            while j < n and (s[j].isalnum() or s[j] in "_$"):
                j += 1
            toks.append(Tok("id", s[i:j], i, j))
            i = j
        elif c.isdigit() or (c == "." and i + 1 < n and s[i + 1].isdigit()):
            m = re.compile(r"(?:0[xX][0-9a-fA-F_]+|[\d_]*\.?[\d_]+(?:[eE][+-]?\d+)?)[lLfFdD]?|\d[\d_]*\.").match(s, i)
            j = m.end() if m and m.end() > i else i + 1
            toks.append(Tok("num", s[i:j], i, j))
            i = j
        else:
            op = next((o for o in OPS if s.startswith(o, i)), c)
            toks.append(Tok("op", op, i, i + len(op)))
            i += len(op)
    return toks


@dataclasses.dataclass
class SrcMember:
    kind: str                  # type, method, ctor, init, field
    names: list                # method or type name; field names; [] for an initializer
    first: int                 # token index of the first token (annotations included)
    last: int                  # token index of the last token (';' or '}')
    binary: str = ""           # types: the binary class name
    type_kind: str = ""        # types: class, interface, enum, annotation
    static_init: bool = False  # init: a static { } block
    children: list = dataclasses.field(default_factory=list)
    body: int = -1             # types: token index of the body's '{'


def _skip_balanced(toks, i):
    """Index of the token closing the bracket at toks[i]."""
    pairs = {"{": "}", "(": ")", "[": "]"}
    stack = [pairs[toks[i].text]]
    i += 1
    while stack:
        t = toks[i].text
        if toks[i].kind == "op":
            if t in pairs:
                stack.append(pairs[t])
            elif t in ")]}":
                if t != stack.pop():
                    raise Fail(f"unbalanced {t!r} at offset {toks[i].start}")
        i += 1
    return i - 1


def _core(head):
    """Header tokens without annotations."""
    out, i = [], 0
    while i < len(head):
        t = head[i]
        if t.text == "@" and i + 1 < len(head) and head[i + 1].text != "interface":
            i += 2
            while i + 1 < len(head) and head[i].text == "." and head[i + 1].kind == "id":
                i += 2
            if i < len(head) and head[i].text == "(":
                depth = 0
                while i < len(head):
                    depth += {"(": 1, ")": -1}.get(head[i].text, 0)
                    i += 1
                    if depth == 0:
                        break
            continue
        out.append(t)
        i += 1
    return out


def parse_body(toks, open_idx, binary):
    """Members of the class body opened at toks[open_idx]; returns (members, index of its '}')."""
    members, i = [], open_idx + 1
    while True:
        t = toks[i]
        if t.text == "}" and t.kind == "op":
            return members, i
        if t.text == ";" and t.kind == "op":
            i += 1
            continue
        start, j, paren = i, i, 0
        while True:
            x = toks[j]
            if x.kind == "op":
                if x.text == "(":
                    paren += 1
                elif x.text == ")":
                    paren -= 1
                elif paren == 0 and x.text in ("{", ";", "="):
                    break
            j += 1
        head = toks[start:j]
        core = _core(head)
        words = [x.text for x in core]
        stop = toks[j].text
        if stop == "{" and TYPE_KEYWORDS & set(words):
            kw = next(w for w in words if w in TYPE_KEYWORDS)
            k = words.index(kw)
            tk = "annotation" if k > 0 and words[k - 1] == "@" else kw
            name = core[k + 1].text
            sub = f"{binary}${name}"
            m = SrcMember("type", [name], start, -1, binary=sub, type_kind=tk, body=j)
            if tk == "class":
                m.children, m.last = parse_body(toks, j, sub)
            else:
                m.last = _skip_balanced(toks, j)
            members.append(m)
        elif stop == "{" and (not words or words == ["static"]):
            members.append(SrcMember("init", [], start, _skip_balanced(toks, j), static_init=words == ["static"]))
        elif "(" in words:
            name = core[words.index("(") - 1].text
            simple = binary.rsplit("$", 1)[-1]
            last = _skip_balanced(toks, j) if stop == "{" else j
            if stop == "=":
                raise Fail(f"cannot read the member at offset {toks[start].start}")
            members.append(SrcMember("ctor" if name == simple else "method",
                                     ["<init>" if name == simple else name], start, last))
        else:
            ids = [x for x in core if x.kind == "id"]
            names = []
            for k, x in enumerate(core):
                if x.kind == "op" and x.text == "," and k > 0 and core[k - 1].kind == "id":
                    names.append(core[k - 1].text)
            if ids:
                names.append(ids[-1].text)
            last = j
            if stop == "=":
                depth, k = 0, j + 1
                while True:
                    x = toks[k]
                    if x.kind == "op":
                        if x.text in "({[":
                            depth += 1
                        elif x.text in ")}]":
                            depth -= 1
                        elif depth == 0 and x.text == ";":
                            break
                        elif depth == 0 and x.text == ",":
                            nxt = toks[k + 1]
                            if nxt.kind == "id":
                                names.append(nxt.text)
                    k += 1
                last = k
            elif stop == "{":
                raise Fail(f"cannot read the member at offset {toks[start].start}")
            members.append(SrcMember("field", names, start, last))
        i = members[-1].last + 1


class Source:
    """The member tree of a generated file and where its module text begins."""

    def __init__(self, text):
        self.text = text
        self.toks = lex(text)
        self.line_starts = [0] + [m.end() for m in re.finditer("\n", text)]
        depth = 0
        for k, t in enumerate(self.toks):
            if t.kind == "op" and t.text in "{}":
                depth += 1 if t.text == "{" else -1
            if depth == 0 and t.kind == "id" and t.text in ("class", "interface", "enum"):
                self.outer = self.toks[k + 1].text
                body = next(i for i in range(k, len(self.toks)) if self.toks[i].text == "{" and self.toks[i].kind == "op")
                self.body = body
                self.members, self.close = parse_body(self.toks, body, self.outer)
                break
        else:
            raise Fail("no top-level class")
        m = re.search(r"(?m)^//! module: ", text)
        self.module_start = m.start() if m else len(text)

    def line(self, offset):
        lo, hi = 0, len(self.line_starts) - 1
        while lo < hi:
            mid = (lo + hi + 1) // 2
            if self.line_starts[mid] <= offset:
                lo = mid
            else:
                hi = mid - 1
        return lo

    def static_blocks(self):
        out = set()

        def walk(ms, binary):
            for m in ms:
                if m.kind == "init" and m.static_init:
                    out.add(binary)
                if m.kind == "type":
                    walk(m.children, m.binary)
        walk(self.members, self.outer)
        return out


def _display(binary, name=None):
    parts = binary.split("$")[1:]
    return ".".join(parts + ([name] if name else []))


def _cut(text, keep, serialized):
    """(pruned text, dropped, kept count): see prune_source."""
    src = Source(text)
    lines = text.split("\n")
    drop_lines, dropped, kept, removed = set(), [], [0], []

    def is_comment(l):
        s = l.strip()
        return s.startswith(("/*", "*", "//")) and not s.startswith(("//!", "//@"))

    def cuttable(m, prev_end_line):
        """The lines member m takes, or None when its layout is not whole lines (then it stays)."""
        a, b = src.toks[m.first], src.toks[m.last]
        la, lb = src.line(a.start), src.line(b.start)
        if la <= prev_end_line or text[src.line_starts[la]:a.start].strip():
            return None
        eol = src.line_starts[lb + 1] - 1 if lb + 1 < len(src.line_starts) else len(text)
        if text[b.end:eol].strip():
            return None
        top = la
        while top - 1 > prev_end_line and is_comment(lines[top - 1]):
            top -= 1
        span = set(range(top, lb + 1))
        if top - 1 > prev_end_line and not lines[top - 1].strip():
            span.add(top - 1)
        elif lb + 1 < len(lines) and not lines[lb + 1].strip():
            span.add(lb + 1)
        return span

    def walk(ms, binary, open_tok):
        prev_end = src.line(src.toks[open_tok].start)
        for m in ms:
            in_modules = src.toks[m.first].start >= src.module_start
            if m.kind == "type":
                live = Member(m.binary, "class", "") in keep
                go = not live
            elif m.kind == "method":
                go = Member(binary, "method", m.names[0]) not in keep
            elif m.kind == "field":
                go = binary not in serialized and not any(Member(binary, "field", n) in keep for n in m.names)
            else:       # constructors and initialisers stay with their class
                go = False
            span = cuttable(m, prev_end) if go and in_modules else None
            if span is not None:
                drop_lines.update(span)
                dropped.append(_display(m.binary) if m.kind == "type" else _display(binary, m.names[0] if m.names else "?"))
                if m.kind == "type":
                    removed.append((m.binary, "class", ""))
                else:
                    removed.extend((binary, m.kind, n) for n in m.names)
                prev_end = max(span)
                continue
            if in_modules:
                kept[0] += 1
            if m.kind == "type" and m.type_kind == "class":
                walk(m.children, m.binary, m.body)
            prev_end = src.line(src.toks[m.last].start)

    walk(src.members, src.outer, src.body)
    out = "\n".join(l for k, l in enumerate(lines) if k not in drop_lines)
    return out, dropped, kept[0], removed


def prune_source(java_text, keep, serialized):
    """java_text without every member of its module text that keep does not hold (whole nested classes
    when their class is not in keep). serialized: binary names of the classes whose fields all stay.
    Constructors and initialisers stay with their class; the outer text is never cut."""
    return _cut(java_text, keep, serialized)[0]


def identifiers(text):
    return {t.text for t in lex(text) if t.kind == "id"}


# ---- the whole step --------------------------------------------------------------------------------
def _compile(jdk, name, text, work):
    b = _build()
    work.mkdir(parents=True, exist_ok=True)
    java = work / f"{name}.java"
    java.write_text(text, encoding="utf-8")
    classes = work / "classes"
    classes.mkdir()
    try:
        b.javac(jdk, "-cp", str(b.stubs_classes(jdk)), "-d", str(classes), str(java))
    except b.Fail as e:
        raise Fail(str(e))
    return classes


def _bytes(classes):
    return sum(p.stat().st_size for p in classes.glob("*.class"))


def serial_forms(jdk, before, after):
    """shrink_probe.compare_forms over the Serializable classes (and the contract) present after pruning:
    the declared or computed serialVersionUID and the instance fields of each, before and after. A class
    absent after pruning is referenced by nothing, so no instance of it can be in state."""
    b = _build()
    if str(TOOLS) not in sys.path:
        sys.path.insert(0, str(TOOLS))
    import shrink_probe
    with tempfile.TemporaryDirectory() as tmp:
        helper = pathlib.Path(tmp)
        b.javac(jdk, "-d", str(helper), str(TOOLS / "shrinker" / "Uids.java"))
        stubs = b.stubs_classes(jdk)
        names = sorted(p.stem for p in pathlib.Path(after).glob("*.class"))
        binfo = shrink_probe.uids(jdk, helper, before, stubs, names)
        ainfo = shrink_probe.uids(jdk, helper, after, stubs, names)
        return shrink_probe.compare_forms(binfo, ainfo, shrink_probe.javap_all(jdk, before, names, required=True),
                                          shrink_probe.javap_all(jdk, after, names))


def _round(name, text, jdk, work, before=None):
    """One compile-graph-cut-recompile round: (cut text, dropped, kept, classes before, classes after).
    before: the classes of text when the previous round compiled them already."""
    before = before or _compile(jdk, name, text, work / "a")
    g = Graph(before, jdk)
    src = Source(text)
    if src.outer != name:
        raise Fail(f"the top-level class is {src.outer}, not {name}")
    base = roots(before, name, graph=g)
    whole = src.static_blocks()
    # the source rules: a constant javac inlined stays while the kept text names it (never making its
    # class live: a class stays only when referenced or named itself); a class the kept text names is live
    consts = {}
    for c, ci in g.classes.items():
        for f in ci.fields:
            if f.constant and f.name != "serialVersionUID":     # never named in code; stored classes keep it
                consts.setdefault(f.name, set()).add(Member(c, "field", f.name))
    simple = {}
    for c in g.classes:
        if "$" in c and not c.rsplit("$", 1)[-1][:1].isdigit():
            simple.setdefault(c.rsplit("$", 1)[-1], set()).add(Member(c, "class", ""))
    named_classes, named_consts = set(), set()
    for _ in range(100):
        keep = reachable(before, base | named_classes, graph=g, whole_clinit=whole) | named_consts
        cut, dropped, kept, removed = _cut(text, keep, g.serializable)
        ids = identifiers(cut)
        new_classes = set().union(*(simple.get(i, set()) for i in ids))
        new_consts = set().union(*(consts.get(i, set()) for i in ids))
        if new_classes <= keep | named_classes and new_consts <= keep:
            break
        named_classes |= new_classes
        named_consts |= new_consts
    else:
        raise Fail("the source rules did not settle")
    if cut == text:
        return cut, [], [], kept, before, before
    try:
        after = _compile(jdk, name, cut, work / "b")
    except Fail as e:
        raise Fail(f"the pruned text does not compile (dropped {', '.join(dropped)}):\n{e}")
    return cut, dropped, removed, kept, before, after


def prune(name, java_text, jdk=None):
    """Prune java_text (the generated file of contract name) to its fixed point; returns the report
    with the pruned text. Raises Fail when a cut text does not compile or changes a serialized form."""
    jdk = pathlib.Path(jdk) if jdk else _build().jdk_home()
    text, dropped, removed, first, kept, after = java_text, [], [], None, 0, None
    with tempfile.TemporaryDirectory(prefix="prune-") as tmp:
        tmp = pathlib.Path(tmp)
        for r in range(MAX_ROUNDS):
            cut, d, rm, kept, before, after = _round(name, text, jdk, tmp / f"r{r}", after)
            if first is None:
                first = before
                bytes_before = _bytes(before)
            dropped += d
            removed += rm
            if cut == text:
                bytes_after = _bytes(after)
                break
            text = cut
        else:
            raise Fail(f"no fixed point after {MAX_ROUNDS} rounds")
        if text != java_text:
            res = serial_forms(jdk, first, after)
            if res["bad"]:
                raise Fail("the pruned text changes a serialized form: " + ", ".join(res["bad"]))
            if res["contracts"] == 0 and "SmartContract" in java_text:
                raise Fail("the serialized-form check found no contract class")
    return PruneReport(kept, dropped, bytes_before, bytes_after, text, removed)


def cache_key(name, java_text, jdk):
    """sha256 over everything the pruned text depends on: the text, this tool and the helpers it runs,
    the build flags (build.py), the pinned JDK and the API stubs."""
    h = hashlib.sha256()
    for part in (name.encode(), java_text.encode("utf-8"), str(jdk).encode()):
        h.update(len(part).to_bytes(8, "big") + part)
    files = [TOOLS / "prune.py", TOOLS / "shrink_probe.py", TOOLS / "build.py", TOOLS / "jdk.lock",
             TOOLS / "shrinker" / "Uids.java"] + sorted((ROOT / "tests" / "stubs").rglob("*.java"))
    for f in files:
        b = f.read_bytes()
        h.update(str(f.relative_to(ROOT)).encode() + b"\0" + len(b).to_bytes(8, "big") + b)
    return h.hexdigest()


def prune_cached(name, java_text, jdk=None):
    """prune(), remembered under build/prune-cache/ (git-ignored) by cache_key: tools/build.py and the
    harness regenerate gen/ on every build, so the same text is pruned once per checkout."""
    jdk = pathlib.Path(jdk) if jdk else _build().jdk_home()
    cache = CACHE / f"{cache_key(name, java_text, jdk)}.json"
    sha = hashlib.sha256(java_text.encode("utf-8")).hexdigest()
    try:
        d = json.loads(cache.read_text(encoding="utf-8"))
        if d["input"] == sha:       # the entry records the text it was pruned from
            return PruneReport(d["kept"], d["dropped"], d["bytes_before"], d["bytes_after"], d["text"],
                               [tuple(x) for x in d["removed"]])
    except (OSError, ValueError, KeyError, TypeError):
        pass
    r = prune(name, java_text, jdk)
    cache.parent.mkdir(parents=True, exist_ok=True)
    tmp = cache.with_suffix(f".tmp{os.getpid()}")
    tmp.write_text(json.dumps({"input": sha, **dataclasses.asdict(r)}), encoding="utf-8")
    os.replace(tmp, cache)
    return r


def main(argv):
    if len(argv) != 1:
        print("usage: prune.py FILE.java", file=sys.stderr)
        return 2
    p = pathlib.Path(argv[0])
    try:
        r = prune(p.stem, p.read_text(encoding="utf-8"))
    except (Fail, OSError) as e:
        print(f"prune.py: {e}", file=sys.stderr)
        return 1
    print(f"{p.stem}: {r.bytes_before} -> {r.bytes_after} B of byte code; {r.kept} members kept, "
          f"{len(r.dropped)} dropped")
    for d in r.dropped:
        print(f"  - {d}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
