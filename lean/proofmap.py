#!/usr/bin/env python3
"""proofmap — ties the Lean model to the Go tests and proves the tie holds.  Run from anywhere:

    python3 -I lean/proofmap.py                 # check; exit 0 only if every link holds
    python3 -I lean/proofmap.py --md lean/PROOFMAP.md   # also write the theorem ↔ test matrix
    python3 -I lean/proofmap.py --strict        # a theorem without a Go test is an error, not a warning

A link is a Go test name in backticks in a theorem's doc comment (/-- … Go: `TestX/case` … -/). proofmap checks:
1. Lean: every theorem exists, compiles, and is proved without `sorry` (`#print axioms`: no sorryAx).
2. Go: every linked test exists and passes under that exact name (subtests too), from one `go test -json` run.
3. Same cases: Lean `#eval` of CrossCheck.lean == crosscheck.expected == Go TestCrossCheckLean.
4. Coverage, both ways: theorems with no Go test; Go tests no theorem names (listed: the model does not cover them).
Go from ~/sdk/go, nice 19, build lock; no network (GOPROXY=off)."""
import json, os, re, subprocess, sys, tempfile
from pathlib import Path

LEAN = Path(__file__).resolve().parent
REPO = LEAN.parent
NS = "ViperCli"
LOCK = Path.home() / ".claude/skills/viper-skill/scripts/model-locks/with-lock.sh"
ENV = dict(os.environ, PATH=f"{Path.home() / 'sdk/go/bin'}:{os.environ.get('PATH', '')}", GOPROXY="off", GOFLAGS="-mod=readonly -p=2",
           GOTOOLCHAIN="local")


def run(cmd, cwd):
    cmd = ["nice", "-n", "19", *cmd]
    if LOCK.exists():
        cmd = [str(LOCK), "build", *cmd]
    return subprocess.run(cmd, cwd=cwd, env=ENV, capture_output=True, text=True, timeout=900, stdin=subprocess.DEVNULL)


def bindings(src):
    """[(theorem, [Go test names])] in file order; the names come from the doc comment right before the theorem."""
    out = []
    for m in re.finditer(r"(/--(?:(?!-/).)*-/\s*)?^theorem\s+([\w.']+)", src, re.S | re.M):
        out.append((m.group(2), sorted(set(re.findall(r"`(Test\w+(?:/[^`\s]+)?)`", m.group(1) or "")))))
    return out


def outside(src):
    """{Go test: why} from the model header's list «Go tests outside the model»: tests no theorem covers, on purpose."""
    m = re.search(r"Go tests outside the model[^\n]*\n((?:- .*\n?)+)", src)
    return {t: why.strip() for t, why in re.findall(r"- `(Test\w+)` — (.*)", m.group(1))} if m else {}


def go_results(stdout):
    """{test or test/subtest: "pass" | "fail" | "skip"} from `go test -json`."""
    res = {}
    for line in stdout.splitlines():
        try:
            e = json.loads(line)
        except ValueError:
            continue
        if e.get("Test") and e.get("Action") in ("pass", "fail", "skip"):
            res[e["Test"]] = e["Action"]
    return res


def lean_axioms(names):
    """{theorem: "proved" | "sorry" | "missing"} via one generated file of `#print axioms`."""
    with tempfile.NamedTemporaryFile("w", suffix=".lean", dir=LEAN, delete=False) as f:
        f.write("import ViperCli.Protocol\n" + "".join(f"#print axioms {NS}.{n}\n" for n in names))
    try:
        r = run(["lake", "env", "lean", f.name], LEAN)
    finally:
        os.unlink(f.name)
    text = r.stdout + r.stderr
    out = {}
    for n in names:
        m = re.search(rf"'{NS}\.{re.escape(n)}'[^\n]*(?:\n(?!').*)*", text)
        out[n] = "missing" if not m else "sorry" if "sorryAx" in m.group(0) else "proved"
    return out


def cross_check():
    bad = []
    expected = (LEAN / "crosscheck.expected").read_text()
    lean = run(["lake", "env", "lean", "CrossCheck.lean"], LEAN)
    if lean.returncode != 0 or lean.stdout.strip() != expected.strip():
        bad.append("same cases: Lean #eval differs from crosscheck.expected:\n" + (lean.stdout + lean.stderr)[-1500:])
    return bad, len(expected.strip().splitlines())


def main(argv):
    strict = "--strict" in argv
    md = argv[argv.index("--md") + 1] if "--md" in argv else None
    src = (LEAN / f"{NS}/Protocol.lean").read_text()
    B, OUT = bindings(src), outside(src)
    bad, warn = [], []
    build = run(["lake", "build"], LEAN)   # a fresh checkout has no .lake yet
    if build.returncode != 0:
        print("lean: lake build failed:\n" + (build.stdout + build.stderr)[-1500:])
        return 1
    ax = lean_axioms([t for t, _ in B])
    go = go_results(run(["go", "test", "-count=1", "-json", "."], REPO).stdout)
    rows = []
    for t, tests in B:
        if ax[t] != "proved":
            bad.append(f"lean: {t}: {ax[t]}")
        st = {n: go.get(n, "missing") for n in tests}
        bad += [f"link: {t} → {n}: {s}" for n, s in st.items() if s != "pass"]
        if not tests:
            (bad if strict else warn).append(f"coverage: theorem {t} names no Go test")
        rows.append((t, ax[t], st))
    cc, ncases = cross_check()
    bad += cc
    if go.get("TestCrossCheckLean") != "pass":
        bad.append("same cases: Go TestCrossCheckLean " + go.get("TestCrossCheckLean", "missing"))
    linked = {n.split("/")[0] for _, ts in B for n in ts}
    unmodelled = sorted(n for n in go if "/" not in n and n not in linked and n not in OUT and n != "TestCrossCheckLean")
    (bad if strict else warn).extend(f"coverage: Go test {n} is neither linked to a theorem nor listed as outside the model" for n in unmodelled)
    bad += [f"outside list: {n} is also linked to a theorem" for n in OUT if n in linked]
    bad += [f"outside list: {n}: no such Go test" for n in OUT if n not in go]
    print(f"proofmap: {len(B)} theorems, {sum(bool(ts) for _, ts in B)} linked to {len({n for _, ts in B for n in ts})} Go (sub)tests, "
          f"{ncases} shared cases; {len(bad)} problems, {len(warn)} warnings")
    for x in bad + warn:
        print(" ", x)
    if OUT:
        print(f"  outside the model (stated in Protocol.lean): {len(OUT)} — " + ", ".join(OUT))
    if md:
        mark = {"pass": "✓", "fail": "✗ fail", "skip": "skip", "missing": "✗ missing"}
        lines = ["# Lean ↔ Go links", "", "Generated by `python3 -I lean/proofmap.py --md lean/PROOFMAP.md` — do not edit by hand.", "",
                 "| theorem | Lean | Go tests |", "|---|---|---|"]
        lines += [f"| `{t}` | {'✓ proved' if a == 'proved' else '✗ ' + a} | " + (", ".join(f"`{n}` {mark[s]}" for n, s in st.items()) or "— no test") + " |"
                  for t, a, st in rows]
        lines += ["", f"Same cases through both: {ncases} (`CrossCheck.lean` = `crosscheck.expected` = `TestCrossCheckLean`: "
                  + ("✓" if not cc and go.get("TestCrossCheckLean") == "pass" else "✗") + ").", "",
                  "Go tests outside the model, on purpose (from the `Protocol.lean` header):", ""]
        lines += [f"- `{n}` — {why}" for n, why in OUT.items()]
        lines += [f"- `{n}` — ✗ not linked and not explained" for n in unmodelled] + [""]
        Path(md).write_text("\n".join(lines))
    return 1 if bad else 0


def _selftest():
    src = '/-! Every theorem names a test. -/\n/-- Go: `TestA/x`, `TestB`. -/\ntheorem t1 : True := trivial\ntheorem t2 : True := trivial\n/-- no link -/\ntheorem t3 : True := trivial'
    assert bindings(src) == [("t1", ["TestA/x", "TestB"]), ("t2", []), ("t3", [])], bindings(src)
    j = '{"Action":"pass","Test":"TestA/x"}\n{"Action":"fail","Test":"TestB"}\nnoise\n{"Action":"output","Test":"TestB"}'
    assert go_results(j) == {"TestA/x": "pass", "TestB": "fail"}
    assert outside("x\nGo tests outside the model (why):\n- `TestP` — grammar.\n- `TestQ` — TL.\n\nrest") == {"TestP": "grammar.", "TestQ": "TL."}


if __name__ == "__main__":
    _selftest()
    sys.exit(main(sys.argv[1:]))
