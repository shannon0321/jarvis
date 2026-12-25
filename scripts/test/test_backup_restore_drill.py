"""Test the offline state and input guards of the SQLite restore drill."""

from contextlib import closing, redirect_stderr
import io
from pathlib import Path
import shutil
import sys
import tempfile
import unittest
from unittest.mock import patch

import backup_restore_drill as drill


class DrillTests(unittest.TestCase):
    def test_execute_is_explicit(self):
        with redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            drill.parse_args(["--binary", sys.executable])

    def test_runtime_binary_is_refused(self):
        with tempfile.TemporaryDirectory() as work:
            path = Path(work) / "personad"
            path.touch(mode=0o700)
            with patch.dict("os.environ", {"PERSONA_HOME": work}):
                with redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                    drill.parse_args(["--execute", "--binary", str(path)])

    def test_offline_verifier_counts_and_detects_changed_state(self):
        with tempfile.TemporaryDirectory() as work:
            root = Path(work)
            source, target = root / "source", root / "target"
            drill.seed_install(source)
            shutil.copytree(source, target)
            self.assertGreater(drill.verify_state(source, target)["manager"], 4)
            with closing(drill.connect(target / "db/manager.sqlite")) as conn, conn:
                conn.execute("UPDATE interactions SET status='done'")
            with self.assertRaisesRegex(ValueError, "manager restored"):
                drill.verify_state(source, target)

    def test_runtime_files_are_verified(self):
        with tempfile.TemporaryDirectory() as work:
            root = Path(work)
            source, target = root / "source", root / "target"
            drill.seed_install(source)
            shutil.copytree(source, target)
            (target / "skills/fixture/note.md").write_text("changed")
            with self.assertRaisesRegex(ValueError, "runtime file content"):
                drill.verify_state(source, target)


if __name__ == "__main__":
    unittest.main()
