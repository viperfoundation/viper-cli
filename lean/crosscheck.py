#!/usr/bin/env python3
"""Ties the Lean model to the Go code. Run from anywhere:  python3 -I lean/crosscheck.py
1. Links: every Go test named in lean/ViperCli/Protocol.lean exists (`go test -list .`) and, for a subtest
   `TestX/case`, passes under that exact name (`go test -v`).
2. Cross-check: Lean `#eval` of lean/CrossCheck.lean == lean/crosscheck.expected == Go TestCrossCheckLean.
Exit 0 only if all hold. Go from ~/sdk/go, nice 19, build lock; no network (GOPROXY=off)."""
import os, re, subprocess, sys
from pathlib import Path

LEAN = Path(__file__).resolve().parent
REPO = LEAN.parent
LOCK = Path.home() / ".claude/skills/viper-skill/scripts/model-locks/with-lock.sh"
ENV = dict(os.environ, PATH=f"{Path.home() / 'sdk/go/bin'}:{os.environ.get('PATH', '')}", GOPROXY="off", GOFLAGS="-mod=readonly -p=2",
           GOTOOLCHAIN="local")


def run(cmd, cwd):
    cmd = ["nice", "-n", "19", *cmd]
    if LOCK.exists():
        cmd = [str(LOCK), "build", *cmd]
    return subprocess.run(cmd, cwd=cwd, env=ENV, capture_output=True, text=True, timeout=900, stdin=subprocess.DEVNULL)


def referenced(src):
    return sorted(set(re.findall(r"`(Test\w+(?:/[^`\s]+)?)`", src)))


def main():
    bad = []
    names = referenced((LEAN / "ViperCli/Protocol.lean").read_text())
    top = set(run(["go", "test", "-list", "."], REPO).stdout.split())
    passed = set(re.findall(r"--- PASS: (\S+)", run(["go", "test", "-count=1", "-v", "."], REPO).stdout))
    for n in names:
        if n.split("/")[0] not in top:
            bad.append(f"link: {n}: no such Go test")
        elif n not in passed:
            bad.append(f"link: {n}: not a passing (sub)test name")
    build = run(["lake", "build"], LEAN)  # a fresh checkout (git archive copy) has no .lake yet
    if build.returncode != 0:
        bad.append("lean: lake build failed:\n" + (build.stdout + build.stderr)[-1500:])
    lean = run(["lake", "env", "lean", "CrossCheck.lean"], LEAN)
    expected = (LEAN / "crosscheck.expected").read_text()
    if lean.returncode != 0 or lean.stdout.strip() != expected.strip():
        bad.append("cross-check: Lean #eval differs from crosscheck.expected:\n" + (lean.stdout + lean.stderr)[-1500:])
    go = run(["go", "test", "-count=1", "-run", "^TestCrossCheckLean$", "."], REPO)
    if go.returncode != 0:
        bad.append("cross-check: Go differs from crosscheck.expected:\n" + (go.stdout + go.stderr)[-1500:])
    print(f"{len(names)} Go test names referenced by the Lean model; {len(bad)} problems")
    for b in bad:
        print(b)
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
