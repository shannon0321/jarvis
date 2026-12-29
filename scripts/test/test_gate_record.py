"""A passed release gate leaves a record of the code it tested (gate_record.sh, release-gate.sh), and code without one is
neither pushed to the public main (hooks/pre-push) nor deployed (deploy.sh).

The scripts run as they are, in a small repository of its own, with stand-ins for python3 and go in place of the suites.
"""
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

TESTS = Path(__file__).resolve().parent
PUBLIC = "https://github.com/shannon0321/jarvis.git"
PUBLIC_ROOT = "4aafe82d92435bf2756f73f43196d13c24a00fb7"  # the only root commit the hook takes for the public origin
# Every suite is "python3 <script>": this one passes, unless FAIL names the script, and runs MEANWHILE while the web suite
# would.
PYTHON = """#!/bin/sh
if [ "$1" = scripts/test/gate_lock.py ]; then exec "$PYTHON" "$@"; fi
[ -z "$TRACE" ] || echo "$GO_TEST_P $*" >>"$TRACE"
case "$*" in
  *machine_limits.py*go-p*) echo 16; exit 0 ;;
  *overlap-workers*) echo "$WORKERS"; exit 0 ;;
  *release-race*) echo "$REASON"; exit 0 ;;
  *race_packages.py*) echo ./busy; exit 0 ;;
esac
if [ -n "$BARRIER" ]; then
  meet=
  case "$*" in
    *go_test_partitioned.py*) meet='echo ready >"$BARRIER/go"; read -r ready <"$BARRIER/web"' ;;
    *"unittest test_other"*) meet='read -r ready <"$BARRIER/go"; echo ready >"$BARRIER/scripts"' ;;
    *web_shards.py*) meet='read -r ready <"$BARRIER/scripts"; echo ready >"$BARRIER/web"' ;;
  esac
  if [ -n "$meet" ]; then
    exec "$PYTHON" -c 'import os, signal, sys; signal.alarm(5); os.execl("/bin/sh", "sh", "-ec", sys.argv[1])' "$meet"
  fi
fi
case "$*" in *web_shards.py*) eval "${MEANWHILE:-:}" ;; esac
case "$*" in *"${FAIL:-no such script}"*) exit 1 ;; esac
echo 1
"""
GO = """#!/bin/sh
case "$*" in
  'list -m') echo example.com/module ;;
  'list ./...') printf '%s\\n' example.com/module/busy example.com/module/pure ;;
esac
"""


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
        self.env.pop("PERSONA_TEST_GATE_HELD", None)
        self.env.update(WORKERS="2", REASON="concurrency", TRACE="", BARRIER="", PATH=f"{programs}:{self.env['PATH']}", PYTHON=sys.executable, HOME=str(self.root),
                        PERSONA_TEST_GATE_LOCK=str(self.root / "gate.lock"),
                        GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull,
                        GIT_AUTHOR_NAME="Test User", GIT_AUTHOR_EMAIL="test@example.com",
                        GIT_COMMITTER_NAME="Test User", GIT_COMMITTER_EMAIL="test@example.com")
        for name in ("ci", "deploy", "diag", "mock", "test"):
            (self.repo / "scripts" / name).mkdir(parents=True)
        for name in ("test_wire_schema.py", "test_other.py"):
            (self.repo / "scripts/test" / name).touch()
        (self.repo / "server").mkdir()
        (self.repo / "server/code.txt").write_text("one\n")
        (self.repo / "scripts/test/tier0.sh").write_text("exit 0\n")
        for name in ("release-gate.sh", "gate_record.sh", "gate_lock.py"):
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

    def gate(self, *base, **env):
        return self.run_command("sh", "scripts/test/release-gate.sh", *base, **env)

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
        self.assertRegex(passed.stdout, r"release-gate: lock wait=[0-9.]+s")
        self.assertIn("tree=%s base=%s" % (self.git("rev-parse", "HEAD^{tree}"), self.git("rev-parse", "main")), passed.stdout)
        self.assertRegex(passed.stdout, r"release-gate: execution=[0-9.]+s exit=0")
        self.assertEqual(self.records(), ["refs/release-gate/" + self.git("rev-parse", "HEAD^{tree}")])

        self.commit("the same files under another message")
        other = self.root / "worktree"
        self.git("worktree", "add", "-q", "-b", "task", str(other))
        self.assertEqual(self.check(cwd=other).returncode, 0)
        (other / "server/code.txt").write_text("two\n")
        self.git("commit", "-q", "-am", "other code", cwd=other)
        self.assertEqual(self.check(cwd=other).returncode, 1)
        self.assertEqual(self.check("main", cwd=other).returncode, 0)

    def test_all_three_lanes_meet_before_go_returns(self):
        # Go cannot finish until the script suite and Vitest have both started.
        for lane in ("go", "scripts", "web"):
            os.mkfifo(self.root / lane)
        done = self.gate(BARRIER=str(self.root))
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertEqual(self.check().returncode, 0)

    def test_failed_lanes_leave_no_record_and_run_the_remaining_suites(self):
        trace = self.root / "calls"
        for workers in ("0", "2"):
            for suite in ("web_shards.py", "go_test_partitioned.py", "unittest"):
                with self.subTest(workers=workers, suite=suite):
                    trace.write_text("")
                    done = self.gate(FAIL=suite, TRACE=str(trace), WORKERS=workers)
                    self.assertEqual(done.returncode, 1, done.stdout + done.stderr)
                    self.assertRegex(done.stdout, r"release-gate: execution=[0-9.]+s exit=1")
                    self.assertEqual(self.records(), [])
                    calls = trace.read_text()
                    self.assertIn("-race ./busy ./pure", calls)
                    self.assertIn("-m unittest test_other", calls)
                    self.assertNotIn("test_wire_schema", calls)
                    self.assertIn("web_shards.py", calls)
                    if workers == "0":
                        self.assertLess(calls.index("go_test_partitioned"), calls.index("web_shards"))
                        self.assertLess(calls.index("web_shards"), calls.index("unittest"))
                    else:
                        self.assertIn("web_shards.py --workers 2", calls)

    def test_concurrency_classification_partitions_the_whole_list_once(self):
        trace = self.root / "calls"
        for workers, slots in (("0", [("16", "-race ./busy"), ("16", "./pure")]),
                               ("2", [("14", "-race ./busy"), ("2", "./pure")])):
            with self.subTest(workers=workers):
                trace.write_text("")
                done = self.gate(TRACE=str(trace), REASON="", WORKERS=workers)
                self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
                calls = trace.read_text().splitlines()
                self.assertEqual(sum("race_packages.py" in call for call in calls), 1)
                got = [(call.split()[0], call.split("30m ")[1]) for call in calls if "go_test_partitioned" in call]
                self.assertCountEqual(got, slots)
                if workers == "0":
                    self.assertEqual(got, slots)

    def test_a_failed_plain_partition_cannot_record_a_pass(self):
        failed = self.gate(REASON="", FAIL="./pure")
        self.assertEqual(failed.returncode, 1, failed.stdout + failed.stderr)
        self.assertIn("go test failed", failed.stderr)
        self.assertEqual(self.records(), [])

    def test_uncommitted_changes_are_tested_and_never_recorded(self):
        code, new = self.repo / "server/code.txt", self.repo / "server/new.txt"
        for what, change, named in (("edited", lambda: code.write_text("two\n"), " M server/code.txt"),
                                    ("staged", lambda: (code.write_text("two\n"), self.git("add", "-A")), "M  server/code.txt"),
                                    ("untracked", lambda: new.write_text("new\n"), "?? server/new.txt")):
            with self.subTest(what=what):
                change()
                result = self.gate()
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn("passed, but not recorded: the checkout had uncommitted changes", result.stdout)
                self.assertIn(f"\n    {named}\n", result.stderr)
                self.assertEqual(self.records(), [])
                self.git("reset", "-q", "--hard")
                new.unlink(missing_ok=True)

    def test_a_checkout_that_git_cannot_read_is_not_taken_for_a_clean_one(self):
        self.git("config", "status.showUntrackedFiles", "sometimes")
        self.assertIn("passed, but not recorded", self.gate().stdout)
        self.assertEqual(self.records(), [])

    def test_code_that_changes_while_the_gate_runs_is_not_recorded(self):
        edit = "echo changed >> server/code.txt"
        for meanwhile in (edit, edit + "; git commit -qam meanwhile"):
            with self.subTest(meanwhile=meanwhile):
                result = self.gate(MEANWHILE=meanwhile)
                self.assertIn("passed, but not recorded: the checkout changed while the gate ran", result.stdout)
                self.assertEqual(self.records(), [])
                self.git("reset", "-q", "--hard")

    def test_only_a_base_on_the_trunk_measures_the_whole_change(self):
        self.git("checkout", "-q", "-b", "task")
        for text in ("two", "three"):
            (self.repo / "server/code.txt").write_text(text + "\n")
            self.commit(text)
        for base in ("HEAD", "HEAD~1"):
            with self.subTest(base=base):
                self.assertIn("passed, but not recorded: the base", self.gate(base).stdout)
                self.assertEqual(self.records(), [])
        self.assertIn("passed, and recorded", self.gate("main").stdout)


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
        for ref, url in (("refs/heads/task/change", PUBLIC), ("refs/heads/main", "https://git.example.com/copy.git"),
                         ("refs/heads/main", "https://github.com/shannon0321/jarvis-docs.git")):
            with self.subTest(ref=ref, url=url):
                self.assertEqual(self.push(ref, url).returncode, 0)
        for url in (PUBLIC.replace("/", "//"), "https://github.com/shannon0321/jarvis/", "https://github.com/shannon0321/jarvis.git/",
                    "HTTPS://GitHub.com/Shannon0321/Jarvis", "https://github.com:443/shannon0321/jarvis",
                    "ssh://ssh.github.com:443/shannon0321/jarvis.git", "github-alias:shannon0321/jarvis"):
            with self.subTest(url=url):
                self.assertEqual(self.push(url=url).returncode, 1)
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
