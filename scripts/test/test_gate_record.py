"""A passed release gate leaves a record of the code it tested (gate_record.sh, release-gate.sh).

The gate runs as it is, in a small repository of its own, with stand-ins for python3 and go in place of the suites.
"""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

TESTS = Path(__file__).resolve().parent
# Every suite is "python3 <script>": this one passes, unless FAIL names the script, and writes to TOUCH while it runs.
PYTHON = """#!/bin/sh
case "$*" in *web_shards.py*) [ -z "${TOUCH:-}" ] || echo changed >> "$TOUCH" ;; esac
case "$*" in *"${FAIL:-no such script}"*) exit 1 ;; esac
echo 1
"""
GO = "#!/bin/sh\necho example.com/module\n"


class Repository(unittest.TestCase):
    """A repository with the gate's own scripts, one commit, and stand-ins for the programs it runs."""

    def setUp(self):
        directory = tempfile.TemporaryDirectory(prefix="gate-record-test-")
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.repo = self.root / "repo"
        programs = self.root / "bin"
        programs.mkdir()
        for name, body in (("python3", PYTHON), ("go", GO)):
            (programs / name).write_text(body)
            (programs / name).chmod(0o755)
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
        self.env.update(PATH=f"{programs}:{self.env['PATH']}", PERSONA_TEST_GATE_HELD="here", HOME=str(self.root),
                        GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull,
                        GIT_AUTHOR_NAME="Test User", GIT_AUTHOR_EMAIL="test@example.com",
                        GIT_COMMITTER_NAME="Test User", GIT_COMMITTER_EMAIL="test@example.com")
        for name in ("ci", "deploy", "diag", "mock", "test"):
            (self.repo / "scripts" / name).mkdir(parents=True)
        (self.repo / "server").mkdir()
        (self.repo / "server/code.txt").write_text("one\n")
        (self.repo / "scripts/test/tier0.sh").write_text("exit 0\n")
        for name in ("release-gate.sh", "gate_record.sh"):
            shutil.copy2(TESTS / name, self.repo / "scripts/test" / name)
        self.git("init", "-q", "-b", "main")
        self.commit("first")

    def run_command(self, *args, cwd=None, **env):
        return subprocess.run(args, cwd=cwd or self.repo, env={**self.env, **env}, capture_output=True, text=True,
                              timeout=30)

    def git(self, *args, cwd=None):
        result = self.run_command("git", *args, cwd=cwd)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        return result.stdout.strip()

    def commit(self, message):
        self.git("add", "-A")
        self.git("commit", "-q", "--allow-empty", "-m", message)

    def gate(self, **env):
        return self.run_command("sh", "scripts/test/release-gate.sh", **env)

    def check(self, commit="HEAD", cwd=None):
        return self.run_command("sh", "scripts/test/gate_record.sh", "check", commit, cwd=cwd)

    def records(self):
        return self.git("for-each-ref", "--format=%(refname)", "refs/release-gate").splitlines()


class GateRecordTests(Repository):
    def test_a_pass_counts_for_the_same_code_in_every_worktree_and_for_no_other_code(self):
        refused = self.check()
        self.assertEqual(refused.returncode, 1)
        self.assertIn("sh scripts/test/release-gate.sh", refused.stderr)
        passed = self.gate()
        self.assertEqual(passed.returncode, 0, passed.stdout + passed.stderr)
        self.assertIn("release-gate: passed, and recorded", passed.stdout)
        self.assertEqual(self.records(), ["refs/release-gate/" + self.git("rev-parse", "HEAD^{tree}")])

        self.commit("the same files under another message")
        other = self.root / "worktree"
        self.git("worktree", "add", "-q", "-b", "task", str(other))
        self.assertEqual(self.check(cwd=other).returncode, 0)
        (other / "server/code.txt").write_text("two\n")
        self.git("commit", "-q", "-am", "other code", cwd=other)
        self.assertEqual(self.check(cwd=other).returncode, 1)
        self.assertEqual(self.check("main", cwd=other).returncode, 0)

    def test_a_failed_run_leaves_no_record(self):
        for suite in ("web_shards.py", "go_test_partitioned.py", "unittest"):
            with self.subTest(suite=suite):
                self.assertEqual(self.gate(FAIL=suite).returncode, 1)
                self.assertEqual(self.records(), [])

    def test_uncommitted_changes_are_tested_and_never_recorded(self):
        code, new = self.repo / "server/code.txt", self.repo / "server/new.txt"
        for what, change in (("edited", lambda: code.write_text("two\n")),
                             ("staged", lambda: (code.write_text("two\n"), self.git("add", "-A"))),
                             ("untracked", lambda: new.write_text("new\n"))):
            with self.subTest(what=what):
                change()
                result = self.gate()
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn("passed, but not recorded", result.stdout)
                self.assertEqual(self.records(), [])
                self.git("reset", "-q", "--hard")
                new.unlink(missing_ok=True)

    def test_code_that_changes_while_the_gate_runs_is_not_recorded(self):
        result = self.gate(TOUCH=str(self.repo / "server/code.txt"))
        self.assertIn("passed, but not recorded", result.stdout)
        self.assertEqual(self.records(), [])


if __name__ == "__main__":
    unittest.main()
