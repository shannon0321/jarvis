"""A passed release gate leaves a record of the code it tested (gate_record.sh, release-gate.sh), and code without one is
neither pushed to the public main (hooks/pre-push) nor deployed (deploy.sh).

The scripts run as they are, in a small repository of its own, with stand-ins for python3 and go in place of the suites.
"""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

TESTS = Path(__file__).resolve().parent
PUBLIC = "https://github.com/shannon0321/jarvis.git"
PUBLIC_ROOT = "4aafe82d92435bf2756f73f43196d13c24a00fb7"  # the only root commit the hook takes for the public origin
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


class PushTests(Repository):
    def setUp(self):
        super().setUp()
        self.env.update(GIT_AUTHOR_NAME="shannon0321", GIT_COMMITTER_NAME="shannon0321")
        shutil.copytree(TESTS.parent / "hooks", self.repo / "scripts/hooks")
        # The hook wants the public history, so borrow this checkout's objects and start from its root commit.
        objects = self.run_command("git", "rev-parse", "--path-format=absolute", "--git-path", "objects", cwd=TESTS)
        if self.run_command("git", "cat-file", "-e", PUBLIC_ROOT + "^{commit}", cwd=TESTS).returncode:
            self.skipTest("this checkout does not hold the public history")
        (self.repo / ".git/objects/info/alternates").write_text(objects.stdout)
        self.git("add", "-A")
        self.git("reset", "-q", "--soft", PUBLIC_ROOT)
        self.commit("the code before")

    def push(self, ref="refs/heads/main", url=PUBLIC):
        ends = self.git("rev-parse", "HEAD", "HEAD^").split()
        return subprocess.run([str(self.repo / "scripts/hooks/pre-push"), "origin", url], cwd=self.repo, env=self.env,
                              input=f"refs/heads/main {ends[0]} {ref} {ends[1]}\n", capture_output=True, text=True,
                              timeout=30)

    def test_the_public_main_takes_only_code_that_passed(self):
        (self.repo / "server/code.txt").write_text("two\n")
        self.commit("change")
        refused = self.push()
        self.assertEqual(refused.returncode, 1, refused.stderr)
        self.assertIn("    sh scripts/test/release-gate.sh\n", refused.stderr)
        self.assertIn("pre-push: refused refs/heads/main;", refused.stderr)
        self.assertEqual(self.gate(FAIL="web_shards.py").returncode, 1)
        self.assertEqual(self.push().returncode, 1)
        for ref, url in (("refs/heads/task/change", PUBLIC), ("refs/heads/main", "https://git.example.com/copy.git")):
            with self.subTest(ref=ref, url=url):
                self.assertEqual(self.push(ref, url).returncode, 0)
        self.assertEqual(self.gate().returncode, 0)
        accepted = self.push()
        self.assertEqual(accepted.returncode, 0, accepted.stderr)


class DeployTests(Repository):
    def setUp(self):
        super().setUp()
        shutil.copy2(TESTS.parent / "deploy/deploy.sh", self.repo / "scripts/deploy/deploy.sh")
        self.commit("deploy.sh")

    def deploy(self, **env):
        # The stand-in for python3 takes the place of the operation lock and all that runs under it: it prints 1.
        return self.run_command("bash", "scripts/deploy/deploy.sh", "web", **env)

    def test_only_committed_code_that_passed_is_deployed(self):
        for env in ({}, {"PERSONA_DEPLOY_ANY_COMMIT": "1"}):
            with self.subTest(env=env):
                refused = self.deploy(**env)
                self.assertEqual((refused.returncode, refused.stdout), (2, ""))
                self.assertIn("    sh scripts/test/release-gate.sh\n", refused.stderr)
        self.assertEqual(self.gate().returncode, 0)
        accepted = self.deploy()
        self.assertEqual((accepted.returncode, accepted.stdout), (0, "1\n"), accepted.stderr)
        (self.repo / "server/code.txt").write_text("two\n")
        refused = self.deploy()
        self.assertEqual((refused.returncode, refused.stdout), (2, ""))
        self.assertIn("uncommitted changes", refused.stderr)


if __name__ == "__main__":
    unittest.main()
