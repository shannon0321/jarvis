#!/usr/bin/env python3
import contextlib
import importlib.util
import io
import json
from pathlib import Path
import re
import sqlite3
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("settings_mirrors", HERE / "settings_mirrors.py")
mirrors = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mirrors)

MIGRATIONS = HERE.parents[1] / "server/internal/db/migrations/manager"
TABLES = ("settings", "session_archives", "agent_names", "todo_acceptance", "todo_stages")


def schema():
    """The five tables as the migrations create them, so a renamed column fails here."""
    ddl = "".join(path.read_text() for path in sorted(MIGRATIONS.glob("*.sql")))
    for table in TABLES:
        yield re.search(rf"CREATE TABLE (?:IF NOT EXISTS )?{table} \(.*?\n\)[^;]*;", ddl, re.S)[0]


class SettingsMirrorTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.path = Path(folder.name) / "manager.sqlite"
        for statement in schema():
            self.run_sql(statement)
        self.blobs = {
            "sessions.archived": {'["demo","a"]': self.visibility("a", "2026-01-01T12:00:00.000000001+01:00")},
            "sessions.archived.native": {'["demo","a"]': {"machine_id": "demo", "session_id": "a", "archived": True,
                                                          "state": "pending", "at": "2026-01-01T11:00:00Z"}},
            "agent.naming.v1": {'["demo","a"]': {"machine": "demo", "session": "a", "title": "Example"},
                                "older spelling": {"machine": "demo", "session": "a", "title": "Before"}},
            "assistant.acceptance": {"todo_a": {"no_card": True}},
            "assistant.todo_stages": {"todo_a": {"stage": "review"}},
        }
        self.run_sql("""INSERT INTO session_archives (machine_id, session_id, archived, changed_at, native_archived,
            native_state, native_updated_at) VALUES ('demo', 'a', 1, '2026-01-01T11:00:00.000000001Z', 1, 'pending',
            '2026-01-01T11:00:00.000000000Z')""")
        self.run_sql("""INSERT INTO agent_names VALUES ('demo', 'a', '{"machine":"demo","session":"a",
            "title":"Example","note":null}')""")
        self.run_sql("""INSERT INTO todo_acceptance (todo_id, record) VALUES ('todo_a', '{"no_card":true}')""")
        self.run_sql("""INSERT INTO todo_stages VALUES ('todo_a', '{"stage":"review"}')""")

    @staticmethod
    def visibility(session, changed_at):
        return {"archived": True, "changed_at": changed_at, "session": {"machine_id": "demo", "session_id": session}}

    def run_sql(self, statement, *args):
        with contextlib.closing(sqlite3.connect(self.path)) as db, db:
            db.create_function("persona_now", 0, lambda: "")  # the manager registers it
            # Python's SQLite may be older than the manager's: before 3.45 json_valid(NULL) fails a CHECK.
            db.execute("PRAGMA ignore_check_constraints=ON")
            db.execute(statement, args)

    def check(self):
        for key, value in self.blobs.items():
            self.run_sql("INSERT OR REPLACE INTO settings VALUES (?, ?, '')", key, json.dumps(value))
        with contextlib.redirect_stdout(io.StringIO()) as out:
            code = mirrors.main([str(self.path)])
        return code, json.loads(out.getvalue())

    def test_equal_copies_pass(self):
        code, out = self.check()
        self.assertEqual(code, 0, out)
        for key in self.blobs:
            self.assertEqual((out[key]["same"], out[key].get("differs"), out[key].get("missing")), (1, None, None), key)
        self.assertEqual(out["agent.naming.v1"]["stale"], 1)

    def test_what_only_a_blob_holds_fails(self):
        self.blobs["sessions.archived"]['["demo","a"]']["changed_at"] = "2026-01-01T11:00:00.000000002Z"
        self.blobs["sessions.archived"]["old"] = self.visibility("b", "2026-01-01T11:00:00Z")
        self.blobs["sessions.archived"]["junk"] = "not an entry"
        self.blobs["sessions.archived.native"]['["demo","a"]']["state"] = "done"
        self.blobs["assistant.acceptance"]["todo_b"] = {"no_card": True}
        self.blobs["assistant.todo_stages"]["todo_a"] = {"stage": "merge"}
        code, out = self.check()
        self.assertEqual(code, 1)
        archives = out["sessions.archived"]
        self.assertEqual((archives["differs"], archives["missing"], archives["unreadable"]), (1, 1, 1))
        self.assertEqual(out["sessions.archived.native"]["differs"], 1)
        self.assertEqual(out["assistant.acceptance"]["examples"], {"missing": ["todo_b"]})
        self.assertEqual(out["assistant.todo_stages"]["examples"], {"differs": ["todo_a"]})

    def test_a_table_that_moved_on_passes(self):
        self.run_sql("UPDATE session_archives SET changed_at='2026-02-01T00:00:00.000000000Z', archived=0")
        code, out = self.check()
        self.assertEqual((code, out["sessions.archived"]["stale"]), (0, 1))

    def test_rule_files_are_counted_not_printed(self):
        self.blobs["assistant.rule_files"] = [{"machine": "demo", "dir": "d", "kept": {"notes": "kept words"}, "sessions": {
            "a": {"loaded": {"notes": "private words"}}, "live": {"loaded_digests": {"notes_sha": "aa"}}}}]
        code, out = self.check()
        rules = out["assistant.rule_files"]
        self.assertEqual((code, rules["members"], rules["archived_members"], rules["full_text_members"]), (0, 2, 1, 1))
        self.assertNotIn("words", json.dumps(out))

    def test_an_unreadable_database(self):
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(mirrors.main([str(self.path.with_name("none.sqlite"))]), 2)


if __name__ == "__main__":
    unittest.main()
