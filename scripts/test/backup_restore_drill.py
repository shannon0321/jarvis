#!/usr/bin/env python3
"""Exercise the shipped backup CLI against a synthetic SQLite installation."""

import argparse
from contextlib import closing
from datetime import datetime, timedelta
import hashlib
import json
import os
from pathlib import Path
import re
import sqlite3
import subprocess
import tempfile
import time
import uuid

ROOT = Path(__file__).resolve().parents[2]
MIGRATIONS = ROOT / "server/internal/db/migrations"
STAMP = "2026-01-01T00:00:00.123456789Z"
RFC3339_NANO = re.compile(
    r"(\d{4})-(\d{2})-(\d{2})T(\d{1,2}):(\d{2}):(\d{2})(?:[.,](\d+))?(Z|[+-]\d{2}:\d{2})",
    re.ASCII,
)
SEED = {
    "hub": [
        ("INSERT INTO hub_settings(key,value) VALUES (?,?)", ("fixture", '{"display":true}')),
        ("INSERT INTO client_ops(id,kind,target,digest) VALUES (?,?,?,?)",
         ("op-fixture", "send", '{"session":"fixture"}', "fixture-receipt")),
    ],
    "manager": [
        ("INSERT INTO settings(key,value) VALUES (?,?)", ("assistant", '{"timezone":"UTC"}')),
        ("INSERT INTO todos(id,title) VALUES (?,?)", ("todo-fixture", "Synthetic follow-up")),
        ("INSERT INTO interactions(id,machine_id,kind,payload) VALUES (?,?,?,?)",
         ("interaction-fixture", "machine-fixture", "approval", "{}")),
        ("INSERT INTO manager_outbox(id,kind,body,created_at) VALUES (?,?,?,?)",
         ("outbox-fixture", "push", b"queued fixture", STAMP)),
    ],
}
FILES = {
    "hub.json": b'{"token":"synthetic-install-fixture"}',
    "managers/assistant/manager.json": b'{"id":"assistant"}',
    "managers/assistant/secret.key": bytes(range(32)),
    "skills/fixture/note.md": b"Fixture knowledge\n",
}


def parse_args(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--execute", action="store_true")
    parser.add_argument("--binary", type=Path)
    parser.add_argument("--work-dir", type=Path)
    parser.add_argument("--report", type=Path)
    parser.add_argument("--timeout", type=float, default=900)
    parser.add_argument("--step-timeout", type=float, default=300)
    parser.add_argument("--checks", choices=("full", "verify-only"), default="full")
    args = parser.parse_args(argv)
    if not args.execute or args.binary is None:
        parser.error("--execute and a locally built --binary are required")
    args.binary = args.binary.expanduser().resolve()
    roots = [Path.home().resolve() / name for name in (".persona", ".jarvis")]
    roots += [Path(path).expanduser().resolve() for key in ("PERSONA_HOME", "JARVIS_HOME")
              if (path := os.getenv(key))]
    base = (args.work_dir or Path(tempfile.gettempdir())).expanduser().resolve()
    for path in (args.binary, base, args.report):
        if path is not None and any(path.resolve().is_relative_to(root) for root in roots):
            parser.error("inputs and outputs cannot point into a Persona runtime directory")
    if not args.binary.is_file() or not os.access(args.binary, os.X_OK):
        parser.error("--binary is not executable")
    if not base.is_dir():
        parser.error("--work-dir is not a directory")
    if args.report is not None and args.report.exists():
        parser.error("--report already exists")
    if not 30 <= args.timeout <= 7200 or not 1 <= args.step_timeout <= 3600:
        parser.error("--timeout must be 30..7200 seconds and --step-timeout 1..3600")
    args.work_dir = base
    return args


def normalize_timestamp(value):
    """Match the database's persona_time (Go RFC3339Nano to fixed-width UTC)."""
    if value is None:
        return None
    match = RFC3339_NANO.fullmatch(value) if isinstance(value, str) else None
    if match is None:
        raise ValueError("invalid RFC3339 timestamp")
    year, month, day, hour, minute, second = map(int, match.groups()[:6])
    fraction, zone = match.group(7, 8)

    # Use an equivalent Gregorian year so datetime can handle year zero and UTC rollover at both ends.
    calendar_year = 2000 + year % 400
    moment = datetime(calendar_year, month, day, hour, minute, second)
    if zone != "Z":
        zone_hours, zone_minutes = int(zone[1:3]), int(zone[4:6])
        if zone_hours > 24 or zone_minutes > 60:
            raise ValueError("RFC3339 offset out of range")
        offset = timedelta(hours=zone_hours, minutes=zone_minutes)
        moment = moment - offset if zone[0] == "+" else moment + offset

    utc_year = year + moment.year - calendar_year
    sign = "-" if utc_year < 0 else ""
    nanos = (fraction or "")[:9].ljust(9, "0")
    return f"{sign}{abs(utc_year):04d}-{moment:%m-%dT%H:%M:%S}.{nanos}Z"


def connect(path, *, readonly=False):
    query = "?mode=ro" if readonly else "?mode=rwc"
    conn = sqlite3.connect(path.resolve().as_uri() + query, uri=True)
    conn.create_function("persona_now", 0, lambda: STAMP)
    conn.create_function("persona_time", 1, normalize_timestamp, deterministic=True)
    conn.create_function("persona_uuid", 0, lambda: str(uuid.uuid4()))
    conn.create_function("persona_sha256", 1, lambda text: None if text is None else hashlib.sha256(text.encode()).hexdigest(),
                         deterministic=True)
    conn.create_function("octet_length", 1, lambda text: len(text.encode()), deterministic=True)
    conn.execute("PRAGMA foreign_keys=ON")
    return conn


def seed_install(home):
    (home / "db").mkdir(parents=True, mode=0o700)
    for name, content in FILES.items():
        path = home / name
        path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
        path.write_bytes(content)
        path.chmod(0o600)
    for part, records in SEED.items():
        path = home / "db" / (part + ".sqlite")
        with closing(connect(path)) as conn, conn:
            conn.execute("PRAGMA journal_mode=WAL")
            conn.execute("CREATE TABLE schema_migrations(part TEXT, version INTEGER, name TEXT, applied_at TEXT, PRIMARY KEY(part,version))")
            for migration in sorted((MIGRATIONS / part).glob("*.sql")):
                conn.executescript(migration.read_text())
                conn.execute("INSERT INTO schema_migrations VALUES (?,?,?,?)",
                             (part, int(migration.name.split("_", 1)[0]), migration.name, STAMP))
            for sql, args in records:
                conn.execute(sql, args)
        path.chmod(0o600)


def state(path):
    with closing(connect(path, readonly=True)) as conn:
        if conn.execute("PRAGMA integrity_check").fetchone() != ("ok",) or conn.execute("PRAGMA foreign_key_check").fetchone() is not None:
            raise ValueError("database integrity check failed")
        tables = conn.execute("SELECT name FROM sqlite_schema WHERE type='table' ORDER BY name")
        report = {}
        for (name,) in tables:
            ident = '"' + name.replace('"', '""') + '"'
            rows = sorted(hashlib.sha256(repr(row).encode()).digest() for row in conn.execute("SELECT * FROM " + ident))
            report[name] = (len(rows), hashlib.sha256(b"".join(rows)).hexdigest())
        return report


def assert_read_only(path):
    with closing(connect(path, readonly=True)) as conn:
        try:
            conn.execute("DELETE FROM schema_migrations")
        except sqlite3.OperationalError as err:
            if err.sqlite_errorcode == sqlite3.SQLITE_READONLY:
                return
            raise
        raise ValueError("offline verification opened a writable database")


def verify_state(source, target):
    counts = {}
    for part in SEED:
        filename = f"{part}.sqlite"
        expected = state(source / "db" / filename)
        restored = target / "db" / filename
        assert_read_only(restored)
        if expected != state(restored):
            raise ValueError(f"{part} restored table inventory or content changed")
        counts[part] = sum(count for count, _ in expected.values())
    for name in FILES:
        if (source / name).read_bytes() != (target / name).read_bytes():
            raise ValueError("runtime file content changed after restore")
    return counts


def drill(args):
    started = time.monotonic()
    phase_times = {}
    with tempfile.TemporaryDirectory(prefix="persona-backup-drill-", dir=args.work_dir) as directory:
        root = Path(directory)
        source, target, bundle = root / "source", root / "target", root / "install.backup"
        target.mkdir(mode=0o700)
        started_phase = time.monotonic()
        seed_install(source)
        phase_times["seed"] = round(time.monotonic() - started_phase, 3)
        env = {k: v for k, v in os.environ.items() if not k.startswith(("PERSONA_", "JARVIS_", "PG"))}
        env.update(HOME=directory, PERSONA_HOME=str(source))

        def run(phase, *arguments):
            remaining = args.timeout - (time.monotonic() - started)
            if remaining <= 0:
                raise TimeoutError("restore drill deadline expired")
            phase_start = time.monotonic()
            result = subprocess.run([args.binary, "backup", phase, *arguments], env=env,
                                    stdin=subprocess.DEVNULL, capture_output=True,
                                    timeout=min(remaining, args.step_timeout))
            if result.returncode:
                raise ValueError(f"backup {phase} failed with exit status {result.returncode}")
            phase_times[phase] = round(time.monotonic() - phase_start, 3)

        run("create", "--home", source, "--output", bundle)
        run("verify", "--home", target, "--bundle", bundle)
        report = {"verified": True, "restored": False, "seconds": phase_times}
        if args.checks == "full":
            run("restore", "--home", target, "--bundle", bundle, "--writes-quiesced")
            report.update(restored=True, row_counts=verify_state(source, target))
        return report


def main(argv=None):
    args = parse_args(argv)
    try:
        report = drill(args)
    except (ValueError, OSError, sqlite3.Error, subprocess.TimeoutExpired) as err:
        print(json.dumps({"verified": False, "error": str(err)}))
        return 1
    data = (json.dumps(report, sort_keys=True) + "\n").encode()
    if args.report is not None:
        fd = os.open(args.report, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, "wb") as report_file:
            report_file.write(data)
    print(data.decode(), end="")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
