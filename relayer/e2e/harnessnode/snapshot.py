"""What the executor's JVM looks like, for one measuring run (branch test/epoch-executor-restart; never merged).

`Threads` splits the JVM's CPU by kind of thread between two readings; `take` writes the JDK tools' answers at one moment
to a directory of the logs and returns the figures worth a line."""
import collections
import os
import pathlib
import re
import shutil
import subprocess
import time

TICKS = os.sysconf("SC_CLK_TCK")
FAMILY = re.compile(r"[#\-]?\d+.*")


def run(argv, timeout=60):
    try:
        return subprocess.run(argv, capture_output=True, text=True, errors="replace", timeout=timeout).stdout
    except (OSError, subprocess.SubprocessError) as e:
        return f"{type(e).__name__}\n"


def cpu_ms(path):
    """(thread name, CPU ms) of a stat file."""
    with open(path) as f:
        text = f.read()
    fields = text.rsplit(")", 1)[1].split()
    return text[text.index("(") + 1:text.rindex(")")], (int(fields[11]) + int(fields[12])) * 1000 / TICKS


class Threads:
    """CPU ms by kind of thread since the last reading of the same process; what ended in between is "(ended)"."""

    def __init__(self):
        self._pid, self._total, self._each = None, 0.0, {}

    def read(self, pid):
        each = {}
        try:
            total = cpu_ms(f"/proc/{pid}/stat")[1]
            for tid in os.listdir(f"/proc/{pid}/task"):
                try:
                    each[tid] = cpu_ms(f"/proc/{pid}/task/{tid}/stat")
                except OSError:
                    pass
        except OSError:
            return {}
        out = collections.Counter()
        if pid == self._pid:
            for tid, (name, ms) in each.items():
                out[FAMILY.sub("", name)] += ms - self._each.get(tid, ("", 0))[1]
            out["(ended)"] = total - self._total - sum(out.values())
        self._pid, self._total, self._each = pid, total, each
        return {"threads": len(each), "cpu_ms": {k: round(v) for k, v in out.most_common(10)}}


def table(text):
    """The two lines of a jstat as {column: value}."""
    lines = text.split("\n")
    return dict(zip(lines[0].split(), lines[1].split())) if len(lines) > 1 else {}


def take(pid, jdk, directory, name):
    tool = lambda t, *a: run([os.path.join(jdk, "bin", t), *a])  # noqa: E731
    out = pathlib.Path(directory, name)
    out.mkdir(parents=True, exist_ok=True)
    (out / "top.txt").write_text(run(["top", "-H", "-b", "-n", "2", "-d", "3", "-p", str(pid), "-w", "160"]))
    for i in range(3):
        (out / f"jstack{i}.txt").write_text(tool("jstack", str(pid)))
        time.sleep(3)
    if shutil.which("perf"):
        # the JVM's own functions by name: jstack shows none of them
        data = str(out / "perf.data")
        run(["sudo", "-n", "perf", "record", "-F", "299", "-g", "-o", data, "-p", str(pid), "--", "sleep", "10"], 90)
        for file, more in (("perf-flat.txt", ["--no-children", "-g", "none"]), ("perf-callers.txt", ["--no-children", "-g", "caller", "--percent-limit", "1.5"])):
            (out / file).write_text("\n".join(run(["sudo", "-n", "perf", "report", "--stdio", "-i", data, "--sort", "dso,symbol", *more],
                                                  180).split("\n")[:600]))
        run(["sudo", "-n", "rm", "-f", data])
    asked = {}
    for command in ("Compiler.codecache", "VM.classloader_stats", "VM.metaspace", "VM.stringtable", "VM.symboltable"):
        asked[command] = tool("jcmd", str(pid), command)
        (out / f"{command}.txt").write_text(asked[command])
    loaders = collections.Counter(line.split()[-1] for line in asked["VM.classloader_stats"].split("\n") if line.startswith("0x"))
    code = [int(x) for x in re.findall(r" used=(\d+)Kb", asked["Compiler.codecache"])]
    first = lambda k: int((re.search(r"entries\s+:\s+(\d+)", asked[k]) or [0, 0])[1])  # noqa: E731
    return {"snapshot": name, "gc": table(tool("jstat", "-gcutil", str(pid))), "classes": tool("jstat", "-class", str(pid)).split("\n")[1:2],
            "loaders": loaders.most_common(6), "code_kb": code, "strings": first("VM.stringtable"), "symbols": first("VM.symboltable")}
