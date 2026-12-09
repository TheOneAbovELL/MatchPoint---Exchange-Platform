#!/usr/bin/env python3
"""Runs the test suites and records the evidence.

    python infrastructure/scripts/run-tests.py [--only name,name] [--list]

Run from Windows. Linux suites run inside WSL, web suites with the local Node.
Writes docs/testing/TEST_RESULTS.md and one log per suite in docs/testing/logs.
A suite that cannot run is reported as NOT RUN with the reason, never as passed.
"""
import argparse
import datetime
import json
import os
import re
import shutil
import subprocess
import sys
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / "docs" / "testing"
LOGS = OUT / "logs"
WIN = os.name == "nt"


class Result:
    def __init__(self, command):
        self.command = command
        self.status = "NOT RUN"
        self.passed = self.failed = self.skipped = None
        self.note = ""
        self.seconds = 0.0
        self.log = ""


def run(args, cwd=ROOT, env=None, timeout=1800):
    """Returns (exit code, combined output)."""
    merged = dict(os.environ, **(env or {}))
    done = subprocess.run(args, cwd=cwd, env=merged, capture_output=True, timeout=timeout)
    text = (done.stdout + done.stderr).decode("utf-8", "replace").replace("\x00", "")
    return done.returncode, text


class Linux:
    def __init__(self, distro):
        self.distro = distro
        if WIN:
            code, out = run(["wsl.exe", "-d", distro, "--", "wslpath", "-a", ROOT.as_posix()])
            if code:
                raise SystemExit(f"cannot reach WSL distribution {distro}: {out}")
            self.root = out.strip()
        else:
            self.root = str(ROOT)

    def __call__(self, script, timeout=1800):
        # Written to a file so that no quoting layer can alter the script.
        LOGS.mkdir(parents=True, exist_ok=True)
        path = LOGS / ".step.sh"
        path.write_text(
            "set -o pipefail\ncd '%s'\nsource infrastructure/scripts/env.sh\n%s\n" % (self.root, script),
            encoding="utf-8", newline="\n")
        target = f"{self.root}/docs/testing/logs/.step.sh"
        args = ["wsl.exe", "-d", self.distro, "--", "bash", target] if WIN else ["bash", target]
        try:
            return run(args, timeout=timeout)
        finally:
            path.unlink(missing_ok=True)


def gtest(linux, result, flavour, extra_env="", gtest_filter="*", prefix=""):
    result.command = f"build-engine.sh {flavour} && {extra_env}{prefix}engine_tests --gtest_filter='{gtest_filter}'"
    code, out = linux(
        f"bash infrastructure/scripts/build-engine.sh {flavour} || exit 1\n"
        f"cd \"$MP_HOME/build/engine-{flavour}\"\n"
        f"{extra_env}{prefix}./engine_tests --gtest_filter='{gtest_filter}' 2>&1 | grep -v '^{{\"ts_ms\"'")
    result.log = out
    ran = re.search(r"\[==========\] (\d+) tests? from \d+ test suites? ran", out)
    passed = re.search(r"\[  PASSED  \] (\d+) test", out)
    skipped = re.search(r"\[  SKIPPED \] (\d+) test", out)
    if ran and passed:
        result.passed = int(passed.group(1))
        result.skipped = int(skipped.group(1)) if skipped else 0
        result.failed = int(ran.group(1)) - result.passed - result.skipped
    warnings = out.count("WARNING: ThreadSanitizer")
    if warnings:
        result.note = f"{warnings} ThreadSanitizer warnings"
    result.status = "PASSED" if code == 0 and result.failed == 0 and not warnings else "FAILED"


def go_test(linux, result, packages, env="", flags=""):
    result.command = f"go test -count=1 {flags}{packages}"
    code, out = linux(f"{env}go test -count=1 -json {flags}{packages}")
    counts = {"pass": 0, "fail": 0, "skip": 0}
    lines = []
    for line in out.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            lines.append(line)
            continue
        if event.get("Output"):
            lines.append(event["Output"].rstrip("\n"))
        if event.get("Test") and event.get("Action") in counts:
            counts[event["Action"]] += 1
    result.log = "\n".join(lines)
    result.passed, result.failed, result.skipped = counts["pass"], counts["fail"], counts["skip"]
    result.status = "PASSED" if code == 0 and result.passed > 0 and not result.failed else "FAILED"


def simple(result, command, code, out, note=""):
    result.command, result.log, result.note = command, out, note
    result.status = "PASSED" if code == 0 else "FAILED"


SYSTEM_ENV = (
    "bash infrastructure/scripts/build-engine.sh test >/dev/null || exit 1\n"
    "go build -o \"$MP_HOME/bin/matchpoint-api-test\" ./apps/api/cmd/api || exit 1\n"
    "export MP_ENGINE_BIN=\"$MP_HOME/build/engine-test/matchpoint-engine\" "
    "MP_API_BIN=\"$MP_HOME/bin/matchpoint-api-test\"\n")

NPM = "npm.cmd" if WIN else "npm"
NPX = "npx.cmd" if WIN else "npx"
NODE = "node"


def web_url():
    port = "3000"
    env = ROOT / ".env"
    if env.exists():
        for line in env.read_text(encoding="utf-8").splitlines():
            if line.startswith("WEB_PORT="):
                port = line.split("=", 1)[1].strip()
    return f"http://localhost:{port}"


def stack_up():
    try:
        urllib.request.urlopen(web_url() + "/api/openapi.json", timeout=3).close()
        return True
    except OSError:
        return False


def suites(linux):
    web = ROOT / "apps" / "web"
    e2e = ROOT / "tests" / "e2e"

    def engine_unit(r):
        gtest(linux, r, "test")

    def engine_sanitizers(r):
        gtest(linux, r, "sanitize")

    def engine_tsan(r):
        gtest(linux, r, "tsan", gtest_filter="Concurrency.*:Matching.*:Accounting.*:Recovery.*",
              prefix='setarch "$(uname -m)" -R ')

    def engine_random(r):
        gtest(linux, r, "test", extra_env="MP_RANDOM_SEEDS=40 MP_RANDOM_STEPS=4000 ",
              gtest_filter="Randomised.*")
        r.note = "40 seeds x 4,000 commands, checked after every command"

    def cpp_static(r):
        command = "clang-format --dry-run -Werror + cppcheck over engine/"
        code, out = linux(
            "command -v clang-format >/dev/null && command -v cppcheck >/dev/null || { echo MISSING; exit 3; }\n"
            "bash infrastructure/scripts/lint-cpp.sh")
        simple(r, command, code, out)
        if code == 3:
            r.status, r.note = "NOT RUN", "clang-format or cppcheck not in the toolchain"

    def go_lint(r):
        command = "gofmt -l && go vet"
        code, out = linux(
            "unformatted=$(gofmt -l apps database tests); [ -z \"$unformatted\" ] || { echo \"$unformatted\"; exit 1; }\n"
            "go vet -tags integration ./apps/api/... ./database/... ./gen/... ./tests/...")
        simple(r, command, code, out)

    def go_unit(r):
        go_test(linux, r, "./apps/api/...")

    def integration(r):
        # -p 1: each package starts its own copy of the system.
        go_test(linux, r, "./tests/integration ./apps/api/internal/projection", SYSTEM_ENV, "-p 1 -tags integration ")
        r.note = "real engine, PostgreSQL, Redis and API"

    def resilience(r):
        go_test(linux, r, "./tests/resilience", SYSTEM_ENV)

    def web_lint(r):
        code, out = run([NPX, "eslint", "."], cwd=web)
        simple(r, "npx eslint .", code, out)

    def web_types(r):
        code, out = run([NPX, "tsc", "-b"], cwd=web)
        simple(r, "npx tsc -b", code, out)

    def web_unit(r):
        report = LOGS / ".vitest.json"
        code, out = run([NPX, "vitest", "run", "--reporter=default", "--reporter=json",
                         f"--outputFile.json={report}"], cwd=web)
        simple(r, "npx vitest run", code, out)
        if report.exists():
            data = json.loads(report.read_text(encoding="utf-8"))
            r.passed, r.failed = data["numPassedTests"], data["numFailedTests"]
            r.skipped = data.get("numPendingTests", 0) + data.get("numTodoTests", 0)
            report.unlink()

    def web_build(r):
        code, out = run([NPM, "run", "build"], cwd=web)
        simple(r, "npm run build", code, out)

    def end_to_end(r):
        r.command = "npx playwright test (against the running stack)"
        if not stack_up():
            r.note = f"no stack at {web_url()}; run .\\matchpoint.ps1 start first"
            return
        code, out = run([NPX, "playwright", "test"], cwd=e2e)
        r.log = out
        report = e2e / "test-results" / "results.json"
        if report.exists():
            stats = json.loads(report.read_text(encoding="utf-8"))["stats"]
            r.passed = stats["expected"]
            r.failed = stats["unexpected"] + stats.get("flaky", 0)
            r.skipped = stats["skipped"]
        r.status = "PASSED" if code == 0 else "FAILED"

    def demo(r):
        r.command = "node infrastructure/scripts/demo.mjs"
        if not stack_up():
            r.note = f"no stack at {web_url()}"
            return
        code, out = run([NODE, str(ROOT / "infrastructure" / "scripts" / "demo.mjs")])
        simple(r, r.command, code, out)
        r.passed, r.failed = len(re.findall(r"^\s+ok\s", out, re.M)), 0 if code == 0 else 1
        r.note = "counts are verified checks inside the script"

    def deploy_files(r):
        code, out = linux("bash infrastructure/scripts/check-deploy.sh", timeout=1200)
        simple(r, "check-deploy.sh (compose config, image tags, Dockerfile build steps without Docker)", code, out,
               "static and native-equivalent checks only; containers are not built or run")

    def docker_runtime(r):
        r.command = "python infrastructure/scripts/check-docker.py"
        if running_mode(linux) != "docker":
            r.note = "the Docker stack is not running (.\\matchpoint.ps1 start -Mode docker)"
            return
        code, out = run([sys.executable, str(ROOT / "infrastructure" / "scripts" / "check-docker.py"),
                         "--distro", linux.distro], timeout=900)
        simple(r, r.command, code, out, "restarts the stack once; checks exposure, persistence, monitoring")
        total = re.search(r"passed=(\d+) failed=(\d+)", out)
        if total:
            r.passed, r.failed, r.skipped = int(total.group(1)), int(total.group(2)), 0

    def dependencies(r):
        code, out = linux(
            "[ -x \"$GOPATH/bin/govulncheck\" ] || go install golang.org/x/vuln/cmd/govulncheck@latest || exit 1\n"
            "govulncheck ./apps/api/...")
        results = ["== govulncheck", out]
        worst = code
        for folder in (web, e2e):
            code, out = run([NPM, "audit", "--audit-level=high"], cwd=folder)
            results += [f"== npm audit ({folder.name})", out]
            worst = worst or code
        simple(r, "govulncheck ./apps/api/... && npm audit", worst, "\n".join(results),
               "a clean scan means no *known* advisories, not that the software is secure")

    return [
        ("engine-unit", engine_unit), ("engine-asan-ubsan", engine_sanitizers), ("engine-tsan", engine_tsan),
        ("engine-randomised-extended", engine_random), ("cpp-static", cpp_static), ("go-lint", go_lint),
        ("go-unit", go_unit), ("integration", integration), ("resilience", resilience),
        ("web-lint", web_lint), ("web-typecheck", web_types), ("web-unit", web_unit), ("web-build", web_build),
        ("end-to-end", end_to_end), ("demo", demo), ("deploy-files", deploy_files), ("docker-runtime", docker_runtime),
        ("dependency-scan", dependencies),
    ]


ANSI = re.compile(r"\x1b\[[0-9;]*m")


def running_mode(linux):
    """Which stack the browser and demo suites are talking to."""
    code, out = linux("docker compose ps -q web 2>/dev/null")
    return "docker" if code == 0 and out.strip() else "native"


def write_report(results):
    """Merges with earlier runs so that --only updates just those rows."""
    store = OUT / "results.json"
    data = json.loads(store.read_text(encoding="utf-8")) if store.exists() else {}
    for name, r, when in results:
        data[name] = {"command": r.command, "date": when, "status": r.status, "passed": r.passed,
                      "failed": r.failed, "skipped": r.skipped, "seconds": round(r.seconds, 1), "note": r.note}
    store.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8", newline="\n")

    def cell(value):
        return "—" if value is None else str(value)

    lines = ["# Test results", "",
             "Generated by `infrastructure/scripts/run-tests.py`. Full output of each suite is in `logs/`.",
             "A dash means the suite is a pass/fail check without a test count.", "",
             "| Suite | Result | Passed | Failed | Skipped | Run (local time) | Seconds |",
             "|---|---|---:|---:|---:|---|---:|"]
    for name, row in data.items():
        lines.append(f"| {name} | {row['status']} | {cell(row['passed'])} | {cell(row['failed'])} | "
                     f"{cell(row['skipped'])} | {row['date']} | {row['seconds']} |")
    lines += ["", "## Commands", ""]
    for name, row in data.items():
        note = f" — {row['note']}" if row["note"] else ""
        lines.append(f"- **{name}**: `{row['command']}`{note}")
    (OUT / "TEST_RESULTS.md").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--only", help="comma separated suite names")
    parser.add_argument("--list", action="store_true")
    parser.add_argument("--distro", default="Ubuntu")
    options = parser.parse_args()
    LOGS.mkdir(parents=True, exist_ok=True)
    if WIN and not shutil.which("wsl.exe"):
        raise SystemExit("WSL is required")
    linux = Linux(options.distro)
    every = suites(linux)
    if options.list:
        print("\n".join(name for name, _ in every))
        return 0
    wanted = set(options.only.split(",")) if options.only else None
    if wanted and wanted - {name for name, _ in every}:
        raise SystemExit(f"unknown suites: {', '.join(wanted - {name for name, _ in every})}")

    finished = []
    for name, suite in every:
        if wanted and name not in wanted:
            continue
        label = name
        if name in ("end-to-end", "demo") and stack_up():
            label = f"{name}-{running_mode(linux)}"
            if name == "end-to-end" and os.environ.get("E2E_BROWSER"):
                label += f"-{os.environ['E2E_BROWSER']}"
        print(f"{label:28}", end=" ", flush=True)
        result = Result(name)
        start = time.time()
        try:
            suite(result)
        except subprocess.TimeoutExpired:
            result.status, result.note = "FAILED", "timed out"
        except OSError as error:
            result.status, result.note = "NOT RUN", str(error)
        result.seconds = time.time() - start
        stamp = datetime.datetime.now().strftime("%Y-%m-%d %H:%M")
        text = ANSI.sub("", result.log)
        (LOGS / f"{label}.log").write_text(
            f"$ {result.command}\n# {stamp} — {result.status}\n\n{text}\n", encoding="utf-8", newline="\n")
        counts = "" if result.passed is None else f"passed={result.passed} failed={result.failed} skipped={result.skipped}"
        print(f"{result.status:8} {counts} ({result.seconds:.0f}s) {result.note}")
        finished.append((label, result, stamp))
        write_report(finished)
    return 1 if any(r.status == "FAILED" for _, r, _ in finished) else 0


if __name__ == "__main__":
    sys.exit(main())
