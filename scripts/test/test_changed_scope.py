"""What tier1.sh tests for a change (changed_scope.py)."""
import contextlib
import io
from pathlib import Path
import tempfile
import unittest
from unittest import mock

import changed_scope as cs


class ScopeTests(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory(prefix="changed-scope-")
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)

    def write(self, relative, text="package x\n"):
        path = self.root / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)

    def test_changed_files_are_the_fork_points_diff_and_the_untracked_files_once(self):
        outputs = {("merge-base", "refs/heads/main", "HEAD"): "f0rk\n",
                   ("diff", "--name-only", "--no-renames", "-z", "f0rk"): "b.go\0a.go\0",
                   ("ls-files", "--others", "--exclude-standard", "-z"): "c.go\0a.go\0"}
        with mock.patch.object(cs, "git", side_effect=lambda *args: outputs[args]):
            self.assertEqual(cs.changed_files("refs/heads/main"), ["a.go", "b.go", "c.go"])

    def test_the_default_base_is_origin_main_when_fetched_else_the_local_main(self):
        for status, base in ((0, "refs/remotes/origin/main"), (1, "refs/heads/main")):
            with self.subTest(status=status), mock.patch.object(cs.subprocess, "run") as run:
                run.return_value.returncode = status
                self.assertEqual(cs.default_base(), base)
                self.assertEqual(run.call_args.args[0][-1], "refs/remotes/origin/main^{commit}")

    def test_a_changed_file_stands_for_the_package_above_it(self):
        for relative in ("server/internal/db/db.go", "server/internal/db/dbtest/dbtest.go",
                         "server/internal/prompts/prompts.go", "server/cmd/tool/main.go"):
            self.write(relative)
        files = ["server/internal/db/migrations/manager/0002_x.sql", "server/internal/db/dbtest/dbtest_test.go",
                 "server/internal/prompts/templates/a/b.tmpl", "server/internal/db/testdata/x/main.go",
                 "server/internal/gone/gone.go", "server/cmd/tool/main.go", "server/go.mod", "server/build-tags.txt",
                 "web/src/App.tsx", "scripts/test/tier1.sh"]
        self.assertEqual(cs.go_packages(files, self.root / "server"),
                         ["./cmd/tool", "./internal/db", "./internal/db/dbtest", "./internal/prompts"])

    def test_concurrent_packages_are_raced_except_the_large_packages(self):
        self.write("server/internal/pure/pure.go", "package pure\n\nimport \"sync\"\n\nvar mu sync.Mutex\n")
        self.write("server/internal/busy/busy.go", "package busy\n\nfunc f() { go f() }\n")
        self.write("server/internal/db/db.go", "package db\n\nfunc f() { go f() }\n")
        race, plain = cs.go_split(["./internal/busy", "./internal/db", "./internal/pure"], self.root / "server")
        self.assertEqual((race, plain), (["./internal/busy"], ["./internal/db", "./internal/pure"]))

    def test_splitting_rooms_preserves_its_tier1_race_check(self):
        self.write("server/internal/assistant/rooms/clock_test.go", "package rooms\nfunc f() { <-armed }\n")
        rooms = "./internal/assistant/rooms"
        self.assertEqual(cs.go_split([rooms], self.root / "server"), ([rooms], []))

    def test_web_files_are_traceable_modules_and_shared_configuration_runs_everything(self):
        for relative in ("src/a.ts", "src/b.test.tsx", "src/styles.css", "e2e/smoke.mjs", "src/notes.md"):
            self.write("web/" + relative, "")
        files = ["web/src/a.ts", "web/src/b.test.tsx", "web/src/styles.css", "web/e2e/smoke.mjs", "web/src/notes.md",
                 "web/src/deleted.ts", "server/internal/x/x.go"]
        self.assertEqual(cs.web_files(files, self.root / "web"), ["src/a.ts", "src/b.test.tsx", "src/styles.css"])
        for shared in ("package.json", "vite.config.ts", "src/i18n/test-setup.ts", "src/test-support/setup.ts"):
            self.assertEqual(cs.web_files(files + ["web/" + shared], self.root / "web"), ["--all"])
        self.assertEqual(cs.web_files(["server/go.mod"], self.root / "web"), [])

    def test_script_tests_are_the_changed_tests_and_those_beside_changed_scripts(self):
        for relative in ("test/test_alpha.py", "test/test_beta.py", "ci/test_gofmt.py"):
            self.write("scripts/" + relative, "")
        self.write("scripts/test/test_source.py", "")
        files = ["scripts/source.py", "scripts/test/alpha.py", "scripts/test/test_beta.py", "scripts/test/gamma.py", "scripts/ci/gofmt.py",
                 "scripts/test/tier1.sh", "scripts/privacy_check.py", "scripts/test/test_deleted.py"]
        self.assertEqual(cs.script_tests(files, self.root / "scripts"), ["ci test_gofmt", "test test_alpha test_beta test_source"])

    def test_main_prints_the_asked_kind(self):
        self.write("server/internal/busy/busy.go", "package busy\n\nfunc f() { go f() }\n")
        self.write("server/internal/pure/pure.go")
        files = ["server/internal/busy/busy.go", "server/internal/pure/pure.go"]
        with mock.patch.object(cs, "ROOT", self.root), mock.patch.object(cs, "changed_files", return_value=files):
            for kind, printed in (("go-race", "./internal/busy\n"), ("go-plain", "./internal/pure\n"),
                                  ("web", ""), ("scripts", "")):
                with self.subTest(kind=kind):
                    out = io.StringIO()
                    with contextlib.redirect_stdout(out):
                        self.assertEqual(cs.main([kind, "--base", "origin/main"]), 0)
                    self.assertEqual(out.getvalue(), printed)
                    cs.changed_files.assert_called_with("origin/main")


class WebSelectionTests(unittest.TestCase):
    """The web test files Tier 1 runs for a change (changed_scope.web_tests)."""

    FILES = {
        "src/lib/price.ts": "export const price = 1;\n",
        "src/lib/cart.ts": "import { price } from './price';\n",
        "src/lib/price.test.ts": "import { price } from './price';\n",
        "src/lib/price.rounding.test.ts": "import { it } from 'vitest';\n",
        "src/lib/cart.test.ts": "import { total } from './cart';\n",
        "src/lib/types.test.ts": "import type { Price } from './price';\n",
        "src/lib/stubbed.test.ts": "vi.mock('./price', () => ({ price: 2 }));\n",
        "src/lib/partly.test.ts": "vi.mock('./price', async (original) => ({ ...await original() }));\n",
        "src/views/Lazy.test.tsx": "const view = await import('../lib/price');\n",
        "src/views/guard.test.ts": "readFileSync(new URL('../lib/price.ts', import.meta.url));\n",
        "src/views/fixture.test.ts": "import cases from '../../../spec/fixtures/triage/cases.json';\n",
        "src/views/words.test.tsx": "expect(text).toBe(t('lib-cart.title'));\n",
        "src/ui/index.ts": "export {};\n",
        "src/ui/kit.test.tsx": "import {} from '.';\n",
        "src/lib/store.ts": "export {};\n",
        "src/lib/store-todos.ts": "export {};\n",
        "src/lib/store.extra.test.ts": "import {} from 'vitest';\n",
        "src/lib/outbox.test.ts": "import {} from 'vitest';\n",
        "src/views/chat/sync/sync-scenarios.test.tsx": "import {} from 'vitest';\n",
    }

    def setUp(self):
        directory = tempfile.TemporaryDirectory(prefix="web-selection-")
        self.addCleanup(directory.cleanup)
        self.web = Path(directory.name)
        for relative, text in self.FILES.items():
            path = self.web / relative
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)

    def selected(self, *files):
        # without the guards, which every web change runs
        return [name for name in cs.web_tests(list(files), self.web) if name not in cs.WEB_SENTINELS]

    def test_direct_importers_the_same_name_and_readers_are_chosen_and_nothing_further(self):
        self.assertEqual(self.selected("web/src/lib/price.ts"), [
            "src/lib/partly.test.ts", "src/lib/price.rounding.test.ts", "src/lib/price.test.ts",
            "src/views/Lazy.test.tsx", "src/views/guard.test.ts",
        ])  # not cart.test.ts (one step away), types.test.ts (a type only) or stubbed.test.ts (a full mock)

    def test_every_web_change_also_runs_the_guards_that_exist(self):
        self.assertEqual(cs.web_tests(["web/src/lib/cart.ts"], self.web),
                         ["src/lib/cart.test.ts", "src/lib/outbox.test.ts",
                          "src/views/chat/sync/sync-scenarios.test.tsx"])

    def test_a_changed_test_an_index_module_and_a_deleted_module(self):
        self.assertEqual(self.selected("web/src/lib/cart.test.ts"), ["src/lib/cart.test.ts"])
        self.assertEqual(self.selected("web/src/ui/index.ts"), ["src/ui/kit.test.tsx"])
        (self.web / "src/lib/cart.ts").unlink()
        self.assertEqual(self.selected("web/src/lib/cart.ts"), ["src/lib/cart.test.ts"])

    def test_a_state_machine_runs_its_whole_suite(self):
        self.assertEqual(self.selected("web/src/lib/store-todos.ts"), ["src/lib/store.extra.test.ts"])

    def test_shared_fixtures_and_locale_files_choose_the_tests_that_name_them(self):
        self.assertEqual(self.selected("spec/fixtures/triage/more.json"), ["src/views/fixture.test.ts"])
        self.assertEqual(self.selected("web/src/i18n/locales/en/lib-cart.json"), ["src/views/words.test.tsx"])

    def test_nothing_for_a_change_outside_the_web_and_everything_for_shared_configuration(self):
        self.assertEqual(cs.web_tests(["server/internal/x/x.go"], self.web), [])
        self.assertEqual(cs.web_tests(["web/package.json", "web/src/lib/price.ts"], self.web), ["--all"])

    def test_every_guard_is_a_test_file_of_the_web_app(self):
        web = Path(__file__).resolve().parents[2] / "web"
        self.assertEqual([name for name in cs.WEB_SENTINELS if not (web / name).is_file()], [])
        self.assertEqual(len(cs.WEB_SENTINELS), 8)

    def test_only_a_laptop_class_machine_hands_a_large_selection_over(self):
        many = ["t%d" % i for i in range(101)]
        self.assertIn("101 web test files, more than 100", cs.handover(many, small=1, limit=100))
        self.assertIn("whole web suite", cs.handover(["--all"], small=1, limit=100))
        for selection, small, limit in ((many[:100], 1, 100), (many, 0, 100), (["--all"], 0, 100),
                                        (many, 1, 0), ([], 1, 100)):
            self.assertEqual(cs.handover(selection, small, limit), "")

    def test_the_handover_kind_prints_the_reason_with_the_callers_limit(self):
        with mock.patch.object(cs, "changed_files", return_value=[]), \
                mock.patch.object(cs, "web_tests", return_value=["a", "b"]), \
                mock.patch.object(cs.machine_limits, "limits", return_value={"small": 1}):
            for limit, printed in (("1", "the change selects 2 web test files, more than 1\n"), ("5", "")):
                out = io.StringIO()
                with mock.patch.dict(cs.os.environ, {"TIER1_WEB_LIMIT": limit}), contextlib.redirect_stdout(out):
                    self.assertEqual(cs.main(["web-handover", "--base", "main"]), 0)
                self.assertEqual(out.getvalue(), printed)
            with mock.patch.dict(cs.os.environ, {"TIER1_WEB_LIMIT": "lots"}), \
                    contextlib.redirect_stderr(io.StringIO()):
                self.assertEqual(cs.main(["web-handover", "--base", "main"]), 2)


class ReleaseRaceTests(unittest.TestCase):
    """Whether a release changes concurrency, and so needs -race on every package (release-gate.sh)."""

    def test_lines_that_touch_concurrency_are_found(self):
        for line in ("\tgo s.loop()", "\twg.Go(work)", "\tgo func() {", "\tdone := make(chan struct{})", "\tselect {", "\tv := <-ch",
                     "\tmu sync.Mutex", "\ts.mu.Lock()", "\tdefer s.mu.RUnlock()", "\tvar n atomic.Int64",
                     "\tg, ctx := errgroup.WithContext(ctx)", "\ttime.AfterFunc(d, f)", "\tt.Parallel()",
                     "\tsignal.Notify(ch, os.Interrupt)"):
            with self.subTest(line=line):
                self.assertTrue(cs.concurrency_change([("a.go", line)]))

    def test_test_concurrency_stays_local_and_cannot_hide_a_production_edit(self):
        tests = [("server/x/worker_test.go", line) for line in
                 ("<-ready", "done <- result", "ch := make(chan int)", "go work()", "t.Parallel()", "mu sync.Mutex")]
        self.assertEqual(cs.concurrency_change(tests), "")
        self.assertEqual(cs.concurrency_change(tests + [("server/x/worker.go", "done <- result")]),
                         "server/x/worker.go: done <- result")

    def test_comments_strings_and_ordinary_code_are_not(self):
        for line in ("\t// go s.loop() would race, <-ch", '\treturn errors.New("chan <- closed; sync.Mutex")',
                     "\tname := cargo.Name", "\tchannels := s.Channels()", "\tif selected {", "\treturn a < -b",
                     "\tblock.Locked = true"):
            with self.subTest(line=line):
                self.assertEqual(cs.concurrency_change([("a.go", line)]), "")

    def test_the_reason_names_the_file_and_the_line(self):
        self.assertEqual(cs.concurrency_change([("x/a.go", "\tx := 1"), ("x/b.go", "\t  go   run()")]),
                         "x/b.go: go run()")

    def test_added_removed_and_untracked_go_lines_are_read(self):
        diff = ("diff --git a/server/a.go b/server/a.go\n--- a/server/a.go\n+++ b/server/a.go\n@@ -1 +1 @@\n"
                "-\tmu.Lock()\n+\tx := 1\n context\n")
        with tempfile.TemporaryDirectory(prefix="release-race-") as directory:
            Path(directory, "server").mkdir()
            Path(directory, "server", "new.go").write_text("package x\n")
            outputs = {"merge-base": "f0rk\n", "diff": diff, "ls-files": "server/new.go\0"}
            with mock.patch.object(cs, "git", side_effect=lambda *args: outputs[args[0]]), \
                    mock.patch.object(cs, "ROOT", Path(directory)):
                self.assertEqual(list(cs.changed_go_lines("main")),
                                 [("server/a.go", "\tmu.Lock()"), ("server/a.go", "\tx := 1"),
                                  ("server/new.go", "package x")])

    def test_a_dependency_change_races_every_package_and_prints_why(self):
        with mock.patch.object(cs, "changed_files", return_value=["server/go.sum", "web/src/a.ts"]):
            self.assertIn("server/go.sum changed", cs.release_race("main"))
        for reason, printed in (("", ""), ("a.go: go run()", "a.go: go run()\n")):
            out = io.StringIO()
            with mock.patch.object(cs, "release_race", return_value=reason), contextlib.redirect_stdout(out):
                self.assertEqual(cs.main(["release-race", "--base", "main"]), 0)
            self.assertEqual(out.getvalue(), printed)


if __name__ == "__main__":
    unittest.main()
