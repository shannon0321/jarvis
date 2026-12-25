"""One release or nightly gate at a time (gate_lock.py)."""
import contextlib
import io
import os
from pathlib import Path
import sys
import tempfile
import threading
import unittest

import gate_lock as gl

TIERS = Path(__file__).resolve().parent


class GateLockTests(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory(prefix="gate-lock-test-")
        self.addCleanup(directory.cleanup)
        self.path = os.path.join(directory.name, "gate.lock")
        self.environ = dict(os.environ, PERSONA_TEST_GATE_LOCK=self.path)
        self.environ.pop(gl.HELD, None)

    def main(self, *argv):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            status = gl.main(list(argv), environ=self.environ)
        return status, out.getvalue()

    def test_a_second_gate_exits_busy_and_names_the_holder(self):
        descriptor, _ = gl.acquire(self.path, True, self.fail)
        self.addCleanup(os.close, descriptor)
        status, out = self.main("--no-wait", "--", sys.executable, "-c", "raise SystemExit(0)")
        self.assertEqual(status, gl.BUSY)
        self.assertIn("operation lock busy: test gate, held by pid %d in " % os.getpid(), out)

    def test_a_second_gate_waits_until_the_first_lets_go(self):
        descriptor, _ = gl.acquire(self.path, True, self.fail)
        said, waiting = [], threading.Event()
        found = []

        def say(line):
            said.append(line)
            waiting.set()

        second = threading.Thread(target=lambda: found.append(gl.acquire(self.path, True, say)), daemon=True)
        second.start()
        self.assertTrue(waiting.wait(10))
        self.assertFalse(found)  # still waiting while the first holds it
        os.close(descriptor)
        second.join(10)
        self.assertEqual(len(found), 1)
        os.close(found[0][0])
        self.assertIn("test gate: waiting for pid %d" % os.getpid(), said[0])

    def test_the_lock_is_free_again_after_the_command_and_its_status_is_passed_on(self):
        status, _ = self.main("--", sys.executable, "-c", "raise SystemExit(7)")
        self.assertEqual(status, 7)
        status, _ = self.main("--no-wait", "--", sys.executable, "-c", "pass")
        self.assertEqual(status, 0)

    def test_a_signalled_command_exits_128_plus_the_signal(self):
        status, _ = self.main("--", sys.executable, "-c", "import os, signal; os.kill(os.getpid(), signal.SIGKILL)")
        self.assertEqual(status, 137)

    def test_a_gate_inside_the_gate_is_not_locked_again(self):
        # the command is told the lock is held, and a gate it starts on the same file runs at once
        inner = "import os,sys; sys.path.insert(0, %r); import gate_lock as g; sys.exit(g.main(['--no-wait', '--', " \
                "sys.executable, '-c', 'raise SystemExit(3)']))" % str(TIERS)
        status, _ = self.main("--", sys.executable, "-c", inner)
        self.assertEqual(status, 3)

    def test_the_default_lock_is_one_per_user_outside_any_checkout(self):
        self.assertEqual(gl.lock_path({}), "/tmp/persona-test-gate-%d.lock" % os.getuid())

    def test_the_release_gate_locks_first_and_the_nightly_run_is_it_with_every_package_raced(self):
        gate = (TIERS / "release-gate.sh").read_text()
        self.assertIn('exec python3 scripts/test/gate_lock.py -- sh scripts/test/release-gate.sh "$@"', gate)
        self.assertLess(gate.index("exec python3 scripts/test/gate_lock.py"), gate.index("sh scripts/test/tier0.sh"))
        self.assertIn("changed_scope.py release-race", gate)
        self.assertIn('step "vitest" python3 scripts/test/web_shards.py', gate)
        self.assertIn('release-gate.sh" --full-race "$@"', (TIERS / "tier2.sh").read_text())


if __name__ == "__main__":
    unittest.main()
