"""The web vitest suite in parallel shards (web_shards.py)."""
import contextlib
import io
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

import web_shards as ws

# Stands in for web/node_modules/.bin/vitest: writes the JSON report its shard was asked for. The shard named by
# FAIL_SHARD reports a failure and exits 1; the one named by SILENT_SHARD writes nothing.
FAKE_VITEST = """#!%s
import json, os, sys
print("profile", json.dumps([os.path.expanduser("~"), os.environ["TZ"], os.environ["LC_ALL"], os.getenv("HTTP_PROXY")]))
print("cache", os.environ.get("NODE_COMPILE_CACHE"))
args = sys.argv[1:]
report = next(a.split("=", 1)[1] for a in args if a.startswith("--outputFile="))
shard = next((a.split("=", 1)[1].split("/")[0] for a in args if a.startswith("--shard=")), "1")
print("shard " + shard + " ran: " + " ".join(a for a in args if not a.startswith("--outputFile")), flush=True)
if os.environ.get("SILENT_SHARD") == shard:
    sys.exit(0)
failed = os.environ.get("FAIL_SHARD") == shard
tests = [{"status": "passed", "title": "a", "ancestorTitles": ["s"]},
         {"status": "failed" if failed else "skipped", "title": "b", "ancestorTitles": ["s"]}]
with open(report, "w") as out:
    json.dump({"testResults": [{"name": os.getcwd() + "/src/x%%s.test.ts" %% shard, "status": "failed" if failed else
                                "passed", "assertionResults": tests}]}, out)
sys.exit(1 if failed else 0)
""" % sys.executable


class PlanTests(unittest.TestCase):
    def test_a_small_selection_is_not_spread_over_more_shards_than_it_fills(self):
        self.assertEqual(ws.shard_count(3, []), 3)  # the whole suite
        self.assertEqual(ws.shard_count(3, ["f"] * 100), 3)
        self.assertEqual(ws.shard_count(3, ["f"] * 17), 2)
        self.assertEqual(ws.shard_count(3, ["f"]), 1)
        self.assertEqual(ws.shard_count(0, []), 1)

    def test_every_shard_gets_its_number_its_report_and_the_callers_arguments(self):
        found = ws.commands(2, 16, ["src/a.test.ts"], ["--bail=1"], ["/r/1.json", "/r/2.json"])
        self.assertEqual(found[1], [str(ws.VITEST), "run", "--maxWorkers=16", "--reporter=default", "--reporter=json",
                                    "--outputFile=/r/2.json", "--shard=2/2", "--bail=1", "src/a.test.ts"])
        self.assertIn("--shard=1/2", found[0])
        (only,) = ws.commands(1, 3, [], [], ["/r/1.json"])
        self.assertFalse([a for a in only if a.startswith("--shard")])

    def test_arguments_after_the_double_dash_are_vitests(self):
        args = ws.parse(["--shards", "2", "src/a.test.ts", "--", "--bail=1", "-t", "name"])
        self.assertEqual((args.shards, args.workers, args.files, args.extra),
                         (2, None, ["src/a.test.ts"], ["--bail=1", "-t", "name"]))


class RunTests(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory(prefix="web-shards-test-")
        self.addCleanup(directory.cleanup)
        self.web = Path(directory.name).resolve()

    def install(self):
        vitest = self.web / ws.VITEST
        vitest.parent.mkdir(parents=True)
        vitest.write_text(FAKE_VITEST)
        vitest.chmod(0o755)

    def run_main(self, argv, **environ):
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.dict(ws.os.environ, environ), contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            status = ws.main(argv, web=self.web)
        return status, out.getvalue(), err.getvalue()

    def test_the_shards_totals_add_up_and_name_what_did_not_pass(self):
        self.install()
        status, out, _ = self.run_main(["--shards", "3", "--workers", "2"])
        self.assertEqual(status, 0, out)
        for shard in ("1/3", "2/3", "3/3"):
            self.assertIn("--shard=" + shard, out)
        self.assertIn("web: 3 shard(s) x 2 workers: 3 files (0 failed), 6 tests: 3 passed, 0 failed, 3 skipped", out)
        self.assertIn("web: skipped: src/x2.test.ts > s > b", out)

    def test_each_shard_gets_a_private_home_and_no_host_settings(self):
        self.install()
        status, out, _ = self.run_main(["--shards", "2"], HOME=str(self.web),
                                      TZ="Pacific/Kiritimati", HTTP_PROXY="http://proxy.invalid")
        self.assertEqual(status, 0, out)
        profiles = [json.loads(line.removeprefix("profile ")) for line in out.splitlines() if line.startswith("profile ")]
        self.assertEqual(len({row[0] for row in profiles}), 2)
        for home, *settings in profiles:
            self.assertNotEqual(Path(home), self.web)
            self.assertFalse(Path(home).exists())
            self.assertEqual(settings, ["UTC", "C", None])
        caches = [Path(line.removeprefix("cache ")) for line in out.splitlines() if line.startswith("cache ")]
        self.assertEqual(len(caches), 2)
        self.assertEqual(caches[0], caches[1])
        self.assertEqual(caches[0].parent, Path(profiles[0][0]).parent)
        self.assertFalse(caches[0].exists())

    def test_one_failing_shard_fails_the_run_and_a_shard_without_a_report_does_too(self):
        self.install()
        with mock.patch.dict(ws.os.environ):
            ws.os.environ.pop("NODE_COMPILE_CACHE", None)
            status, out, _ = self.run_main(["--shards", "2", "--workers", "2", "--", "--coverage"], FAIL_SHARD="2")
        self.assertEqual(out.count("cache None"), 2)
        self.assertEqual(status, 1, out)
        self.assertIn("web: failed: src/x2.test.ts > s > b", out)
        self.assertIn("== web shard 2/2, exit 1", out)
        status, out, _ = self.run_main(["--shards", "2", "--workers", "2"], SILENT_SHARD="2")
        self.assertEqual(status, 1, out)
        self.assertIn("web: shard 2 left no report", out)

        # A zero exit does not overrule the report, including a failure outside an assertion.
        for file_status, test_status in (("failed", "passed"), ("passed", "failed"), (None, None)):
            with self.subTest(file=file_status, test=test_status):
                def reported(commands, web, directory):
                    test = {"status": test_status, "title": "a", "ancestorTitles": []}
                    files = [{"name": "x.test.ts", "status": file_status, "assertionResults": [test]}] if file_status else []
                    (directory / "shard-1.json").write_text(json.dumps({"testResults": files}))
                    return [0]

                with mock.patch.object(ws, "run", reported):
                    status, out, _ = self.run_main(["--shards", "1"])
                    self.assertEqual(status, 1, out)

    def test_a_long_list_of_names_is_cut(self):
        found = {"files": 1, "failed_files": 0, "tests": 25, "passed": 0, "failed": [], "missing": [],
                 "skipped": ["t%d" % i for i in range(25)]}
        lines = ws.summary(found, 1, 3)
        self.assertEqual(lines[-1], "web: skipped: and 5 more")
        self.assertEqual(len(lines), 1 + ws.NAMED + 1)

    def test_missing_dependencies_and_bad_sizes_stop_before_a_run(self):
        status, _, err = self.run_main([])
        self.assertEqual(status, 2)
        self.assertIn("npm ci", err)
        status, _, err = self.run_main([], WEB_TEST_SHARDS="none")
        self.assertEqual(status, 2)
        self.assertIn("WEB_TEST_SHARDS", err)


if __name__ == "__main__":
    unittest.main()
