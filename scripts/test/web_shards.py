#!/usr/bin/env python3
"""Run the web vitest suite, or some of its files, as parallel shards sized for the machine.

    python3 scripts/test/web_shards.py [--shards N] [--workers N] [FILE ...] [-- VITEST_ARG ...]

Each shard is a vitest process of its own, so modules are transformed side by side: one process has one Vite server,
which is why more workers alone stop helping. FILE arguments are web/ relative test files; without any, the whole
suite runs. The first shard's output streams and the others print whole when they end; then one line with the totals
of all shards, and the names of the failed and skipped tests. The counts and the sizes come from
scripts/test/machine_limits.py. Every shard must exit successfully and report files without failures.
"""
import argparse
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import threading

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # machine_limits sits beside it; -I leaves it off
import isolated  # noqa: E402
import machine_limits  # noqa: E402

WEB = Path(__file__).resolve().parents[2] / "web"
VITEST = Path("node_modules", ".bin", "vitest")
FILES_PER_SHARD = 8  # a shard with fewer files than this is not worth another process
NAMED = 20  # how many failed or skipped tests the summary names


def shard_count(shards, files):
    """shards, lowered for a selection too small to share among them (vitest refuses an empty shard)."""
    if files:
        shards = min(shards, len(files) // FILES_PER_SHARD)
    return max(1, shards)


def commands(shards, workers, files, extra, reports):
    """One vitest command per shard; reports are the paths each writes its JSON results to."""
    base = [str(VITEST), "run", "--maxWorkers=%d" % workers, "--reporter=default", "--reporter=json"]
    found = []
    for index in range(shards):
        command = base + ["--outputFile=%s" % reports[index]]
        if shards > 1:
            command.append("--shard=%d/%d" % (index + 1, shards))
        found.append(command + list(extra) + list(files))
    return found


def totals(reports, web=WEB):
    """The counts over all shards' JSON reports; missing lists the shards (from 1) that left no readable report."""
    found = {"files": 0, "failed_files": 0, "tests": 0, "passed": 0, "failed": [], "skipped": [], "missing": []}
    for index, path in enumerate(reports, 1):
        try:
            with open(path, encoding="utf-8") as report:
                results = json.load(report)["testResults"]
        except (OSError, ValueError, KeyError):
            results = []
        if not results:
            found["missing"].append(index)
            continue
        for result in results:
            found["files"] += 1
            found["failed_files"] += result["status"] == "failed"
            name = os.path.relpath(result["name"], str(web))
            for test in result["assertionResults"]:
                found["tests"] += 1
                if test["status"] == "passed":
                    found["passed"] += 1
                    continue
                full = " > ".join([name] + test["ancestorTitles"] + [test["title"]])
                found["failed" if test["status"] == "failed" else "skipped"].append(full)
    return found


def summary(found, shards, workers):
    """The lines that close a run."""
    lines = ["web: %d shard(s) x %d workers: %d files (%d failed), %d tests: %d passed, %d failed, %d skipped"
             % (shards, workers, found["files"], found["failed_files"], found["tests"], found["passed"],
                len(found["failed"]), len(found["skipped"]))]
    for label in ("failed", "skipped"):
        names = found[label]
        lines += ["web: %s: %s" % (label, name) for name in names[:NAMED]]
        if len(names) > NAMED:
            lines.append("web: %s: and %d more" % (label, len(names) - NAMED))
    lines += ["web: shard %d left no report with test files" % index for index in found["missing"]]
    return lines


def run(planned, cwd, directory):
    """Run the commands at once, each in its own process group; their exit statuses, in order."""
    lock = threading.Lock()
    started = []

    def emit(text):
        with lock:
            sys.stdout.write(text)
            sys.stdout.flush()

    def stop(signum, _frame):
        for process, _ in started:
            try:
                os.killpg(process.pid, signal.SIGTERM)
            except (OSError, ProcessLookupError):
                pass
        raise SystemExit(128 + signum)

    previous = {name: signal.signal(name, stop) for name in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
    try:
        for index, command in enumerate(planned):
            out = None if index == 0 else tempfile.TemporaryFile(mode="w+", errors="replace")
            home = directory / str(index)
            home.mkdir()
            env = isolated.environment(home)
            # Cache dependency bytecode across isolated workers for this run only. V8 coverage needs fresh code.
            if "NODE_V8_COVERAGE" not in env and not any(arg.startswith("--coverage") for arg in command):
                env["NODE_COMPILE_CACHE"] = str(directory / "node-compile")
            process = subprocess.Popen(command, cwd=str(cwd), env=env,
                                       stdout=out or subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                                       errors="replace", start_new_session=True)
            started.append((process, out))

        def finish(index, process, out):
            status = process.wait()
            out.seek(0)
            emit("== web shard %d/%d, exit %d\n%s" % (index, len(planned), status, out.read()))
            out.close()

        threads = [threading.Thread(target=finish, args=(index, process, out), daemon=True)
                   for index, (process, out) in enumerate(started[1:], 2)]
        for thread in threads:
            thread.start()
        first = started[0][0]
        with first.stdout:
            for line in first.stdout:
                emit(line)
        first.wait()
        for thread in threads:
            thread.join()
    finally:
        for name, handler in previous.items():
            signal.signal(name, handler)
    return [process.returncode for process, _ in started]


def parse(argv):
    """The options, the files and, after `--`, the arguments vitest gets as they are."""
    extra = []
    if "--" in argv:
        at = argv.index("--")
        argv, extra = argv[:at], argv[at + 1:]
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--shards", type=int, help="processes to split the files over (default: by machine)")
    parser.add_argument("--workers", type=int, help="vitest workers in each shard (default: by machine)")
    parser.add_argument("files", nargs="*", help="web/ relative test files (default: the whole suite)")
    args = parser.parse_args(argv)
    args.extra = extra
    return args


def main(argv=None, web=WEB):
    args = parse(sys.argv[1:] if argv is None else argv)
    try:
        limits = machine_limits.limits()
    except ValueError as err:
        print("web_shards: %s" % err, file=sys.stderr)
        return 2
    workers = args.workers or limits["web-workers"]
    shards = shard_count(args.shards or limits["web-shards"], args.files)
    if not (Path(web) / VITEST).exists():
        print("web_shards: no vitest in web/node_modules: run npm ci --no-audit --no-fund in web/", file=sys.stderr)
        return 2
    with tempfile.TemporaryDirectory(prefix="web-shards-") as directory:
        reports = [os.path.join(directory, "shard-%d.json" % index) for index in range(1, shards + 1)]
        print("web: %d shard(s) x %d workers" % (shards, workers), flush=True)
        statuses = run(commands(shards, workers, args.files, args.extra, reports), web, Path(directory).resolve())
        found = totals(reports, web)
    print("\n".join(summary(found, shards, workers)), flush=True)
    if found["missing"] or found["failed_files"] or found["failed"]:
        return 1
    return int(any(status != 0 for status in statuses))


if __name__ == "__main__":
    sys.exit(main())
