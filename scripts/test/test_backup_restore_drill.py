"""Test the offline state and input guards of the SQLite restore drill."""

from contextlib import closing, redirect_stderr
import io
from pathlib import Path
import shutil
import sqlite3
import sys
import tempfile
import unittest
from unittest.mock import patch

import backup_restore_drill as drill


class DrillTests(unittest.TestCase):
    def test_persona_time_normalizes_sqlite_timestamps(self):
        with tempfile.TemporaryDirectory() as work, closing(drill.connect(Path(work) / "timestamps.sqlite")) as conn:
            # SQLite only allows deterministic functions in expression indexes.
            conn.execute("CREATE TABLE timestamps (value TEXT)")
            conn.execute("CREATE INDEX normalized ON timestamps (persona_time(value))")
            for value, expected in (
                (None, None),
                ("2026-01-01T00:00:00Z", "2026-01-01T00:00:00.000000000Z"),
                ("2026-01-01T00:15:00.123456789+05:30", "2025-12-31T18:45:00.123456789Z"),
                ("2026-01-01T23:45:00.9-03:30", "2026-01-02T03:15:00.900000000Z"),
                ("2026-01-01T1:00:00,1234567899+24:60", "2025-12-31T00:00:00.123456789Z"),
                ("0000-01-01T00:00:00+00:01", "-0001-12-31T23:59:00.000000000Z"),
                ("9999-12-31T23:59:00-00:01", "10000-01-01T00:00:00.000000000Z"),
            ):
                with self.subTest(value=value):
                    self.assertEqual(conn.execute("SELECT persona_time(?)", (value,)).fetchone(), (expected,))
            for value in ("", "2026-01-01T00:00:00", "2026-02-29T00:00:00Z", "2026-01-01T00:00:00+25:00", 0):
                with self.subTest(value=value), self.assertRaises(sqlite3.OperationalError):
                    conn.execute("SELECT persona_time(?)", (value,)).fetchone()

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
