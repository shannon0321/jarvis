"""go_test_partitioned has go test run the large packages' binaries through it, and splits each into processes."""
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

import go_partitions
import go_test_partitioned as gtp

SCRIPT = str(Path(gtp.__file__).resolve())
# A test binary: it lists its tests, or runs those -test.run picks and notes the run in $LOG. TestBad fails, TestHang
# waits for a signal and TestSlow takes a moment.
BINARY = r"""#!%s
import os, re, signal, sys, time
names = ["TestA", "TestB", "TestC", "TestSlow1", "TestSlow2", "ExampleD", "FuzzE"] + os.environ.get("MORE", "").split()
args = dict(arg.partition("=")[::2] for arg in sys.argv[1:])
if "-test.list" in args:
    print("\n".join(names + ["BenchmarkF"]))
    sys.exit(0)
picked = [name for name in names if re.search(args.get("-test.run", ""), name)]
note = lambda word: open(os.environ["LOG"], "a").write("%%s %%s %%s\n" %% (word, ",".join(picked), " ".join(sys.argv[1:])))
note("start")
if "TestHang" in picked:
    signal.signal(signal.SIGQUIT, lambda *_: (print("goroutine dump"), sys.exit(2)))
    print("hanging", flush=True)
    time.sleep(30)
time.sleep(0.05 if any("Slow" in name for name in picked) else 0)
note("end")
print("--- FAIL: TestBad" if "TestBad" in picked else "PASS")
sys.exit("TestBad" in picked)
""" % sys.executable


class CommandTests(unittest.TestCase):
    def command(self, *args):
        return gtp.go_command(["go", "test", *args])

    def test_one_failed_launch_fails_the_package_and_the_other_partitions_finish(self):
        good = mock.Mock()
        good.wait.return_value = 0
        with mock.patch.object(signal, "signal"), mock.patch.object(gtp.subprocess, "Popen",
                side_effect=[good, OSError("launch refused"), good]), \
                mock.patch.object(sys, "stdout"), mock.patch.object(sys, "stderr") as errors:
            self.assertEqual(gtp.run("./sample", [["a"], ["b"], ["c"]], jobs=1), 1)
        self.assertEqual(good.wait.call_count, 2)
        self.assertIn("launch refused", str(errors.write.call_args_list))

    def test_go_runs_each_binary_through_this_script_and_keeps_every_flag(self):
        flags = ["-race", "-count=1", "-p", "2", "-skip", "TestX|TestY", "-timeout", "20m"]
        command = self.command(*flags, "./internal/kb")
        self.assertEqual(command[:3], ["go", "test", "-exec"])
        self.assertEqual(command[4:], [*flags, "./internal/kb"])
        self.assertEqual(command[3].split(), [sys.executable, "-I", SCRIPT, gtp.RUN_BINARY])

    def test_a_path_with_a_space_is_quoted_as_go_splits_it(self):
        with mock.patch.object(gtp, "__file__", "/a b/runner.py"):
            self.assertIn(" '/a b/runner.py' ", self.command("./x")[3])

    def test_another_command_or_an_exec_of_the_callers_runs_as_given(self):
        for argv in (["go", "vet", "./..."], ["go", "test", "-exec", "sudo", "./..."],
                     ["go", "test", "--exec=sudo", "./..."], ["true"]):
            self.assertEqual(gtp.go_command(argv), argv)

    def test_the_longest_packages_go_first_and_the_others_keep_their_order(self):
        longest = list(go_partitions.LONGEST)
        for given, wanted in (
                (["-count=1", "./..."], ["-count=1", *longest, "./..."]),
                (["./internal/kb", "./internal/db/", "./cmd/x", "./internal/node"],
                 ["./internal/kb", "./internal/node", "./internal/db", "./cmd/x"]),
                (["./internal/db/..."], ["./internal/db", "./internal/db/managerstore", "./internal/db/..."]),
                (["-outputdir", "./out", "./internal/kb/..."], ["-outputdir", "./out", "./internal/kb/..."]),
                (["-outputdir", "./out", "./internal/hub"], ["-outputdir", "./out", "./internal/hub"])):
            with self.subTest(given=given):
                self.assertEqual(gtp.longest_first(given), wanted)
        under_internal = gtp.longest_first(["./internal/..."])
        self.assertEqual(under_internal, [*longest, "./internal/..."])

    def test_slow_packages_near_the_end_of_the_race_run_start_early_and_stay_unsplit(self):
        flags = ["-count=1", "-timeout", "30m", "-race"]
        slow = ["./internal/tzguard", "./internal/supervise", "./internal/rpc"]
        others = ["./internal/i18n", "./internal/streams", "./internal/update"]
        packages = sorted(["./internal/assistant", *slow, *others])
        self.assertEqual(self.command(*flags, *packages)[4:], [*flags, "./internal/assistant", *slow, *others])
        for package in slow:
            self.assertFalse(go_partitions.is_partitioned(package))


@unittest.skipIf(os.name == "nt", "the runner's exec and its signals need POSIX")
class BinaryTests(unittest.TestCase):
    """The script as go starts it: a binary, its -test flags, the package's directory."""

    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="go-test-partitioned-")
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name).resolve()
        (self.root / "go.mod").write_text("module example\n")
        self.binary = self.root / "x.test"
        self.binary.write_text(BINARY)
        self.binary.chmod(0o755)
        self.log = self.root / "log"

    def start(self, package, *args, **environment):
        directory = self.root / package
        directory.mkdir(parents=True, exist_ok=True)
        env = {key: value for key, value in os.environ.items() if key != "GO_TEST_JOBS"}
        return subprocess.Popen([sys.executable, "-I", SCRIPT, gtp.RUN_BINARY, str(self.binary), *args], cwd=directory,
                                env=dict(env, LOG=str(self.log), **environment), stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, text=True)

    def run_binary(self, package, *args, **environment):
        process = self.start(package, *args, **environment)
        out, _ = process.communicate(timeout=60)
        return process.returncode, out

    def runs(self):
        return [line.split(" ", 2)[1:] for line in self.log.read_text().splitlines() if line.startswith("start")]

    def test_a_large_package_runs_every_test_once_in_its_partitions_with_the_callers_flags(self):
        status, out = self.run_binary("internal/db", "-test.paniconexit0", "-test.timeout=10m0s",
                                      "-test.testlogfile=/x/testlog.txt", "-test.count=1")
        self.assertEqual(status, 0, out)
        runs = self.runs()
        self.assertEqual(len(runs), 7)  # fewer tests than the eight partitions: one each
        self.assertEqual(sorted(",".join(picked for picked, _ in runs).split(",")),
                         ["ExampleD", "FuzzE", "TestA", "TestB", "TestC", "TestSlow1", "TestSlow2"])
        for _, args in runs:
            self.assertEqual(args.split()[1:], ["-test.paniconexit0", "-test.timeout=10m0s", "-test.count=1"])
        self.assertEqual(out.count("PASS"), 7)

    def test_a_small_package_and_a_run_that_picks_or_measures_run_the_binary_itself(self):
        for package, args in (("internal/kb", ["-test.count=1"]), ("internal/db/dbtest", ["-test.count=1"]),
                              ("internal/db", ["-test.run=^TestA$"]), ("internal/db", ["-test.coverprofile=/x/c"]),
                              ("internal/db", ["-test.bench=."])):
            with self.subTest(package=package, args=args):
                self.log.write_text("")
                process = self.start(package, *args)
                out, _ = process.communicate(timeout=60)
                self.assertEqual(process.returncode, 0, out)
                self.assertEqual([run[1].split() for run in self.runs()], [args])
                self.assertNotIn("partition", out)

    def test_a_failing_partition_fails_the_package_and_its_output_is_whole(self):
        status, out = self.run_binary("internal/devices", "-test.count=1", MORE="TestBad")
        self.assertEqual(status, 1)
        self.assertEqual([line for line in out.splitlines() if line.startswith("--- ")], ["--- FAIL: TestBad"])
        headers = [line for line in out.splitlines() if line.startswith("== ./internal/devices partition ")]
        self.assertEqual(len(headers), go_partitions.PACKAGES["./internal/devices"])
        self.assertEqual(sum(line.endswith("exit 1") for line in headers), 1)

    def test_the_job_bound_runs_no_more_at_once(self):
        status, out = self.run_binary("internal/devices", GO_TEST_JOBS="1")
        self.assertEqual(status, 0, out)
        self.assertEqual([line.split()[0] for line in self.log.read_text().splitlines()], ["start", "end"] * 3)

    def test_gos_stop_reaches_the_partitions_and_their_dump_is_printed(self):
        process = self.start("internal/devices", MORE="TestHang")
        for _ in range(500):
            if self.log.exists() and "TestHang" in self.log.read_text():
                break
            time.sleep(0.01)
        time.sleep(0.2)  # until it waits
        process.send_signal(signal.SIGQUIT)
        out, _ = process.communicate(timeout=20)
        self.assertEqual(process.returncode, 1)
        self.assertIn("goroutine dump", out)


@unittest.skipIf(os.name == "nt", "the runner's exec needs POSIX")
class ExecTests(unittest.TestCase):
    def test_go_replaces_the_runner_and_keeps_its_signal_status(self):
        # A go killed by SIGKILL (the OOM killer) still reads as killed to the caller, not as python's exit status.
        with tempfile.TemporaryDirectory(prefix="go-test-partitioned-exec-") as directory:
            root = Path(directory)
            go = root / "bin/go"
            go.parent.mkdir()
            go.write_text('#!/bin/sh\nprintf "%%s\\n" "$$" > "%s"\nkill -KILL "$$"\n' % (root / "go.pid"))
            go.chmod(0o755)
            env = dict(os.environ, PATH="%s%s%s" % (go.parent, os.pathsep, os.environ.get("PATH", "")))
            process = subprocess.Popen([sys.executable, "-I", SCRIPT, "go", "test", "-count=1", "./internal/foo"],
                                       cwd=root, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
            out, _ = process.communicate(timeout=60)
            self.assertEqual(-signal.SIGKILL, process.returncode, out)
            self.assertEqual(str(process.pid), (root / "go.pid").read_text().strip(), out)


if __name__ == "__main__":
    unittest.main()
