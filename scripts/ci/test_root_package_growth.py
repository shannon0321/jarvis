"""Exercise the package size policy against tracked and untracked Go sources."""
from contextlib import redirect_stdout
import io
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import root_package_growth as growth
from root_package_growth import Size, judge, tally


class Verdicts(unittest.TestCase):
    def test_a_package_under_the_ceilings_at_the_base_may_not_cross_them(self):
        for now, then in ((Size(81, 10, 0), Size(80, 10, 0)), (Size(1, 15001, 0), Size(0, 0, 0))):
            with self.subTest(now=now):
                verdict, text = judge(now, then)
                self.assertEqual("fail", verdict)
                self.assertIn("over the ceiling of 80 files and 15000 lines", text)

    def test_an_oversized_package_adds_no_production_file(self):
        self.assertEqual("fail", judge(Size(91, 100, 0), Size(90, 100, 0))[0])
        self.assertEqual("ok", judge(Size(90, 100, 0), Size(90, 100, 0))[0])  # a rename or a split with a move
        self.assertEqual("ok", judge(Size(89, 400, 0), Size(90, 100, 0))[0])

    def test_proto_may_add_feature_domain_files(self):
        self.assertEqual("ok", judge(Size(87, 9000, 1), Size(86, 9000, 0))[0])
        self.assertEqual("fail", judge(Size(87, 9000, 1), Size(86, 9000, 1))[0])
        names = ["features_alpha.go", "features_alpha_beta.go", "features_X.go", "features.go", "proto.go"]
        self.assertEqual(Size(5, 5, 2), tally("internal/proto", [(name, 1) for name in names]))
        self.assertEqual(Size(5, 5, 0), tally("internal/node", [(name, 1) for name in names]))

    def test_lines_past_the_buffer_warn_without_failing(self):
        # The buffer is 5 % of the base, at least 300 lines.
        for base, buffer in ((1000, 300), (20000, 1000)):
            with self.subTest(base=base):
                self.assertEqual("ok", judge(Size(90, base + buffer, 0), Size(90, base, 0))[0])
                verdict, text = judge(Size(90, base + buffer + 1, 0), Size(90, base, 0))
                self.assertEqual("warn", verdict)
                self.assertIn("(warning past +%d)" % buffer, text)


@patch.object(growth, "MAX_FILES", 2)
class AgainstTheBase(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.git("init", "-q", "-b", "main")
        for package in ("hub", "node", "proto", "assistant", "small"):
            for n in range(1 if package == "small" else 3):
                self.write(f"{package}/f{n}.go", f"package {package}\n\n")
        self.write("hub/testdata/x.go", "package x\n")
        self.commit("base")

    def git(self, *args):
        return subprocess.run(["git", "-C", self.root, "-c", "user.name=Fixture", "-c", "user.email=test@example.com",
                               "-c", "commit.gpgsign=false", *args],
                              capture_output=True, check=True, text=True).stdout.strip()

    def write(self, name, text):
        path = self.root / "server/internal" / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)
        return path

    def commit(self, message):
        self.git("add", "server")
        self.git("commit", "-q", "-m", message)

    def run_gate(self, *args):
        output = io.StringIO()
        with redirect_stdout(output):
            status = growth.main(list(args), self.root)
        return status, output.getvalue()

    def main_moves_on(self):
        """On main small crosses the ceiling, hub gains a file and assistant loses one."""
        for name in ("small/f1.go", "small/f2.go", "hub/f3.go"):
            self.write(name, "package x\n")
        (self.root / "server/internal/assistant/f0.go").unlink()
        self.commit("main moves on")

    def test_a_merge_of_main_is_judged_as_the_commit_it_makes(self):
        self.main_moves_on()
        linked = self.root / "linked"  # a task's own worktree, whose MERGE_HEAD is not at .git/MERGE_HEAD
        self.git("worktree", "add", "-q", "-b", "topic", linked, "main~1")
        self.root = linked
        self.git("merge", "--no-ff", "--no-commit", "main")
        merging = self.run_gate("--base", "main")
        self.assertEqual(0, merging[0], merging[1])
        self.assertRegex(merging[1], r"internal/small vs \w+: \+0 files, \+0 lines")
        self.commit("merge")
        self.assertEqual(merging, self.run_gate("--base", "main"))

    def test_a_fork_can_measure_its_own_changes_against_the_synced_upstream(self):
        self.git("update-ref", "refs/remotes/origin/main", "HEAD")
        self.main_moves_on()
        self.git("update-ref", "refs/remotes/upstream/main", "HEAD")
        self.assertEqual(1, self.run_gate()[0])  # the default still counts every change since origin/main
        self.assertEqual(0, self.run_gate("--base", "upstream/main")[0])
        self.write("hub/local.go", "package hub\n")
        status, output = self.run_gate("--base", "upstream/main")
        self.assertEqual(1, status)
        self.assertIn("error: internal/hub", output)

    def test_a_merge_of_main_still_fails_on_what_the_branch_adds(self):
        self.main_moves_on()
        self.git("checkout", "-q", "-b", "topic", "main~1")
        for name in ("topic/f0.go", "topic/f1.go", "topic/f2.go", "assistant/f0.go"):
            self.write(name, "package x\n")
        self.commit("the branch grows")
        with self.assertRaises(subprocess.CalledProcessError):  # assistant/f0.go: deleted on main, edited here
            self.git("merge", "--no-ff", "main")
        self.write("hub/f4.go", "package hub\n")  # comes in with the resolution, which also keeps assistant/f0.go
        status, output = self.run_gate("--base", "main")
        self.assertEqual(1, status)
        self.assertEqual(["internal/assistant", "internal/hub", "internal/topic"],
                         [line.split()[1] for line in output.splitlines() if line.startswith("error: ")])

    def test_the_working_tree_is_charged_to_the_right_package(self):
        hub = self.root / "server/internal/hub"
        (hub / "transport").mkdir()
        (hub / "f0.go").rename(hub / "transport/reader.go")  # an extraction leaves hub at 2 files: no longer judged
        self.write("hub/reader_test.go", "package hub\n")
        self.write("hub/testdata/y.go", "package y\n")
        self.write("node/new.go", "package node")  # untracked, without a final line feed
        self.write("proto/features_alpha.go", "package proto\n")
        self.write("assistant/f0.go", "package assistant\n\n" + "var _ = 0\n" * 301)
        for n in range(3):
            self.write(f"fresh/f{n}.go", "package fresh\n")
        status, output = self.run_gate("--base", "main")
        self.assertEqual(1, status)
        self.assertEqual(sorted(output.splitlines()), sorted([
            f"error: internal/fresh vs {self.git('rev-parse', 'main')[:12]}: 3 production files and 3 lines, over the "
            "ceiling of 2 files and 15000 lines; put new code in a package of its own (AGENTS/02-server-architecture.md)",
            f"error: internal/node vs {self.git('rev-parse', 'main')[:12]}: +1 files, +1 lines (warning past +300); an "
            "oversized package adds no production file, put new code in a package of its own "
            "(AGENTS/02-server-architecture.md)",
            f"internal/proto vs {self.git('rev-parse', 'main')[:12]}: +1 files, +1 lines (warning past +300)",
            f"warning: internal/assistant vs {self.git('rev-parse', 'main')[:12]}: +0 files, +301 lines (warning past "
            "+300); move code out of this package before it grows further",
        ]))
        (self.root / "server/internal/node/new.go").unlink()
        for n in range(3):
            (self.root / f"server/internal/fresh/f{n}.go").unlink()
        status, output = self.run_gate("--base", "main")
        self.assertEqual(0, status, output)
        self.assertIn("warning: internal/assistant", output)

    def test_the_base_is_the_shared_trunk_then_the_local_one(self):
        local = self.git("rev-parse", "HEAD")
        self.git("checkout", "-q", "-b", "topic")
        self.write("node/f3.go", "package node\n")
        self.commit("node grows on the shared trunk, which the local one has not fetched")
        self.git("update-ref", "refs/remotes/origin/main", "HEAD")
        fork, verdicts = growth.compare(self.root)
        self.assertEqual((self.git("rev-parse", "HEAD"), "ok"), (fork, verdicts["internal/node"][0]))
        self.git("update-ref", "-d", "refs/remotes/origin/main")
        fork, verdicts = growth.compare(self.root)
        self.assertEqual((local, "fail"), (fork, verdicts["internal/node"][0]))


if __name__ == "__main__":
    unittest.main()
