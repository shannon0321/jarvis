#!/usr/bin/env python3
"""Run `go test` with the large packages split into concurrent processes.

    python3 go_test_partitioned.py go test -count=1 -p 12 [flags] [packages]

go builds, vets, links and reports as always, with whatever flags it is given; it runs each test binary through this
script (go test -exec). A package of go_partitions.PACKAGES then has its tests listed and shared out among several
processes of that one binary, each with an exact -test.run pattern; every other binary, and any run that picks its
tests or measures (-run, -list, -bench, -fuzz, a profile), runs as it is. A split package is linked once.

Each partition's output is printed whole when it ends, so lines never mix, and go prints it when the package failed or
with -v. -timeout is the package's. GO_TEST_JOBS bounds how many processes a split package runs at once (0 or unset:
all of them); go test -p bounds how many packages do. The packages that take longest go first.
"""
from concurrent.futures import ThreadPoolExecutor
import os
import signal
import subprocess
import sys
import tempfile
import threading
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # go_partitions sits beside it; -I leaves it off the path
import go_partitions  # noqa: E402

RUN_BINARY = "--run-binary"
# A run with one of these picks its tests, lists them, or writes one file that several processes would overwrite.
WHOLE = {"-test." + name for name in ("run", "list", "bench", "fuzz", "coverprofile", "gocoverdir", "cpuprofile",
                                      "memprofile", "blockprofile", "mutexprofile", "trace")}


def go_command(argv):
    """argv with this script as go test's -exec and the longest packages first; argv itself when it is no go test, or
    names an -exec of its own."""
    if argv[:2] != ["go", "test"] or any(token.lstrip("-").split("=")[0] == "exec" for token in argv if token[:1] == "-"):
        return argv
    words = [sys.executable, "-I", os.path.abspath(__file__), RUN_BINARY]
    runner = " ".join("'%s'" % word if " " in word else word for word in words)  # go splits the value and honours quotes
    return ["go", "test", "-exec", runner, *longest_first(argv[2:])]


def longest_first(args):
    """args with the packages of go_partitions.LONGEST that they name, or that a ./... pattern among them covers, moved
    to the front of the first package argument. go starts packages in the order given, and takes each once."""
    def covered(token):
        if token.startswith("./") and token.endswith("/..."):
            return [name for name in go_partitions.LONGEST if (name + "/").startswith(token[:-len("...")])]
        return [name for name in go_partitions.LONGEST if token.rstrip("/") == name]

    first, rest, at = [], [], None
    for token in args:
        found = covered(token)
        if at is None and found:
            at = len(rest)
        first += found
        if not found or token.endswith("/..."):
            rest.append(token)
    ordered = [name for name in go_partitions.LONGEST if name in first]
    return args if at is None else rest[:at] + ordered + rest[at:]


def package_here():
    """The package go runs a binary for, as ./<path> from its module's root: go starts it in the package's directory."""
    here = root = os.getcwd()
    while not os.path.exists(os.path.join(root, "go.mod")):
        root, before = os.path.dirname(root), root
        if root == before:
            return ""
    return "./" + os.path.relpath(here, root).replace(os.sep, "/")


def run_binary(binary, args):
    """Run one package's test binary: in partitions when the package has some and the run is of all its tests."""
    package = package_here()
    count = go_partitions.PACKAGES.get(package, 1)
    names = []
    if count > 1 and not any(arg.split("=")[0].replace("--", "-", 1) in WHOLE for arg in args):
        listed = subprocess.run([binary, "-test.list=.*"], stdout=subprocess.PIPE, text=True)
        names = go_partitions.names(listed.stdout) if listed.returncode == 0 else []
    if len(names) < 2:
        os.execv(binary, [binary, *args])  # its signals and its exit status are the binary's own
    # go's test cache reads one log of what a run opened; without it the run is not cached
    args = [arg for arg in args if not arg.startswith("-test.testlogfile=")]
    patterns = go_partitions.patterns(names, count, package)
    commands = [[binary, "-test.run=" + pattern, *args] for pattern in patterns]
    jobs = os.environ.get("GO_TEST_JOBS", "")
    return run(package, commands, int(jobs) if jobs.isdigit() else 0)


def run(package, commands, jobs=0):
    """Run commands, at most jobs at once (0: all), printing each one's output whole as it ends; 1 when any failed."""
    lock = threading.Lock()
    running, stopped = set(), []

    def stop(signum, _frame):
        stopped.append(signum)
        for process in list(running):
            process.send_signal(signum)

    def partition(index, command):
        started = time.monotonic()
        with tempfile.TemporaryFile(mode="w+", errors="replace") as out:
            if stopped:
                return
            process = subprocess.Popen(command, stdout=out, stderr=subprocess.STDOUT)
            running.add(process)
            for signum in stopped:  # it came while the process started
                process.send_signal(signum)
            status = process.wait()
            running.discard(process)
            out.seek(0)
            with lock:
                sys.stdout.write("== %s partition %d of %d, %.1fs, exit %d\n%s" % (
                    package, index, len(commands), time.monotonic() - started, status, out.read()))
                sys.stdout.flush()
            return status

    for signum in (signal.SIGINT, signal.SIGTERM, signal.SIGQUIT, signal.SIGHUP):
        signal.signal(signum, stop)  # go asks a run past its -timeout for its goroutines with SIGQUIT
    # Join every launch before inspecting results. A worker exception must fail the package too.
    with ThreadPoolExecutor(max_workers=jobs or len(commands)) as pool:
        runs = [pool.submit(partition, i, cmd) for i, cmd in enumerate(commands, 1)]
    try:
        statuses = [run.result() for run in runs]
    except OSError as err:
        print("%s: could not run a partition: %s" % (package, err), file=sys.stderr)
        return 1
    return 1 if stopped or any(statuses) else 0


def main(argv):
    if argv[:1] == [RUN_BINARY] and len(argv) > 1:
        return run_binary(argv[1], argv[2:])
    if not argv:
        print("usage: go_test_partitioned.py go test [flags] [packages]", file=sys.stderr)
        return 2
    command = go_command(argv)
    os.execvp(command[0], command)  # callers see go's own process, signals and exit status


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
