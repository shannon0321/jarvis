#!/usr/bin/env python3
"""Read-only: does anything live only in the legacy settings mirrors of a manager database?

The manager writes every session archive, agent name, to-do acceptance and stage record to its table and, for a build
that was rolled back, to a blob in `settings`. Run this before the blobs stop being written and deleted:

    python3 scripts/diag/settings_mirrors.py ~/.persona/db/manager.sqlite

While both are written, any difference is something only a blob holds. Once the writes stop, the tables move on: an
older archive still reads as older, but a changed or deleted record can no longer be told from a rolled-back build's.

The database is opened read-only and read in one transaction. Only counts, byte sizes and ids are printed, never a
record. Exit 0: nothing lives only in a blob. Exit 1: something does. Exit 2: the database could not be read.
"""
import argparse
import collections
import datetime as dt
import json
from pathlib import Path
import re
import sqlite3
import sys

RECORDS = {"assistant.acceptance": "todo_acceptance", "assistant.todo_stages": "todo_stages"}
NAMES = "agent.naming.v1"
ARCHIVES = "sessions.archived"
NATIVE = "sessions.archived.native"
RULES = "assistant.rule_files"
ONLY_IN_BLOB = ("differs", "missing")


def instant(text):
    """(seconds, nanoseconds) of an RFC 3339 time, (0, 0) for none."""
    if not text or text.startswith("0001-01-01T00:00:00"):
        return (0, 0)
    found = re.fullmatch(r"(.{19})(?:\.(\d+))?(Z|[+-]\d\d:\d\d)", text)
    if not found:
        raise ValueError(f"not an RFC 3339 time: {text!r}")
    head, fraction, zone = found.groups()
    seconds = dt.datetime.fromisoformat(head + zone.replace("Z", "+00:00")).timestamp()
    return (int(seconds), int((fraction or "").ljust(9, "0")[:9]))


def canonical(value):
    """The value as jsonb_patch, which writes the blobs, leaves it: no null members in objects."""
    def strip(v):
        return {k: strip(x) for k, x in v.items() if x is not None} if isinstance(v, dict) else v
    return json.dumps(strip(value), sort_keys=True)


def size(value):
    return len(json.dumps(value, ensure_ascii=False, separators=(",", ":")).encode())


def blob(settings, key):
    """The entries of a mirror; a value that is no object was never copied and no build can read it."""
    value = json.loads(settings.get(key) or "{}")
    return value if isinstance(value, dict) else {}


def compare_records(entries, rows):
    """entries: [(id, record)]; rows: {id: stored JSON}."""
    for key, record in entries:
        if not key or not isinstance(record, dict):
            yield "unreadable", key
        elif key not in rows:
            yield "missing", key
        else:
            yield ("same" if canonical(json.loads(rows[key])) == canonical(record) else "differs"), key


def spells(key, session):
    try:
        return json.loads(key) == list(session)
    except ValueError:
        return False


def compare_names(entries, rows):
    """A record names its own session. Of several keys for one session the canonical one counts, as in the
    migration; the others are older spellings."""
    sessions = collections.defaultdict(list)
    for key, record in entries.items():
        if isinstance(record, dict) and record.get("machine") and record.get("session"):
            sessions[record["machine"], record["session"]].append((key, record))
        else:
            yield "unreadable", key
    for session, found in sessions.items():
        found.sort(key=lambda entry: (not spells(entry[0], session), entry[0]))
        yield from compare_records([(session, found[0][1])], rows)
        yield from (("stale", key) for key, _ in found[1:])


def compare_archives(entries, native, rows):
    for key, entry in entries.items():
        if not isinstance(entry, dict):
            yield "unreadable", key
            continue
        session = entry["session"] if isinstance(entry.get("session"), dict) else {}
        other = native[key] if isinstance(native.get(key), dict) else {}
        ident = (session.get("machine_id") or other.get("machine_id"), session.get("session_id") or other.get("session_id"))
        if not all(ident):
            yield "unreadable", key
            continue
        row = rows.get(ident)
        if row is None or (row["changed_at"] is None and instant(entry.get("changed_at")) != (0, 0)):
            yield "missing", ident
            continue
        ours, theirs = instant(row["changed_at"]), instant(entry.get("changed_at"))
        if ours > theirs:
            yield "stale", ident
        elif (ours == theirs and bool(row["archived"]) == bool(entry.get("archived"))
              and bool(row["explicit_restore"]) == bool(entry.get("explicit_restore"))
              and instant(row["closed_at"]) == instant(entry.get("closed_at"))
              and row["forced_wait_status"] == (entry.get("forced_wait_status") or "")):
            yield "same", ident
        else:
            yield "differs", ident


def compare_native(entries, rows):
    for key, entry in entries.items():
        ident = (entry.get("machine_id"), entry.get("session_id")) if isinstance(entry, dict) else (None, None)
        if not all(ident):
            yield "unreadable", key
            continue
        row = rows.get(ident)
        if row is None or not row["native_state"]:
            yield "missing", ident
            continue
        ours, theirs = instant(row["native_updated_at"]), instant(entry.get("at"))
        if ours > theirs:
            yield "stale", ident
        elif (ours == theirs and bool(row["native_archived"]) == bool(entry.get("archived"))
              and row["native_state"] == (entry.get("state") or "")
              and row["native_error"] == (entry.get("error") or "")
              and row["native_via"] == (entry.get("via") or "")
              and row["native_tries"] == (entry.get("tries") or 0)
              and canonical(json.loads(row["native_blocked_owner"] or "null")) == canonical(entry.get("blocked"))):
            yield "same", ident
        else:
            yield "differs", ident


def rule_files(text, archived):
    """What the live rule-file book holds. The manager rewrites it from memory, so only its code can slim it."""
    document = json.loads(text)
    if not isinstance(document, list):
        return {"bytes": size(document), "old_shape": True}
    members = [(d.get("machine"), sid, m or {}) for d in document for sid, m in (d.get("sessions") or {}).items()]
    gone = [m for machine, sid, m in members if (machine, sid) in archived]
    return {
        "bytes": size(document), "directories": len(document), "members": len(members),
        "archived_members": len(gone), "archived_member_bytes": sum(map(size, gone)),
        "full_text_members": sum(1 for _, _, m in members if "loaded" in m or "told" in m),
        "full_text_bytes": sum(size(m[field]) for _, _, m in members for field in ("loaded", "told") if field in m),
    }


def report(conn):
    keys = [ARCHIVES, NATIVE, NAMES, *RECORDS, RULES]
    settings = dict(conn.execute(f"SELECT key, value FROM settings WHERE key IN ({','.join('?' * len(keys))})", keys))
    conn.row_factory = sqlite3.Row
    archives = {(r["machine_id"], r["session_id"]): r for r in conn.execute("SELECT * FROM session_archives")}
    names = {(r["machine_id"], r["session_id"]): r["record"] for r in conn.execute("SELECT * FROM agent_names")}
    native = blob(settings, NATIVE)
    results = {
        ARCHIVES: compare_archives(blob(settings, ARCHIVES), native, archives),
        NATIVE: compare_native(native, archives),
        NAMES: compare_names(blob(settings, NAMES), names),
    }
    for key, table in RECORDS.items():
        rows = {r["todo_id"]: r["record"] for r in conn.execute("SELECT todo_id, record FROM " + table)}
        results[key] = compare_records(blob(settings, key).items(), rows)
    out = {}
    for key, found in results.items():
        counts, examples = collections.Counter(), collections.defaultdict(list)
        for outcome, ident in found:
            counts[outcome] += 1
            if outcome in ONLY_IN_BLOB and len(examples[outcome]) < 5:
                examples[outcome].append(ident)
        out[key] = {"bytes": len((settings.get(key) or "").encode()), **counts}
        if examples:
            out[key]["examples"] = dict(examples)
    if RULES in settings:
        gone = {ident for ident, r in archives.items() if r["archived"] and r["changed_at"]}
        out[RULES] = rule_files(settings[RULES], gone)
    return out


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.partition("\n")[0])
    parser.add_argument("database", type=Path, help="a manager.sqlite; it is only read")
    args = parser.parse_args(argv)
    try:
        conn = sqlite3.connect(args.database.resolve().as_uri() + "?mode=ro", uri=True, timeout=10,
                               isolation_level=None)
        try:
            conn.execute("BEGIN")  # one snapshot: each write puts the row and its mirror in one transaction
            out = report(conn)
        finally:
            conn.close()
    except (sqlite3.Error, ValueError) as err:
        print(f"settings_mirrors: cannot read {args.database.name}: {err}", file=sys.stderr)
        return 2
    print(json.dumps(out, indent=2, sort_keys=True))
    return int(any(v.get(outcome) for v in out.values() for outcome in ONLY_IN_BLOB))


if __name__ == "__main__":
    sys.exit(main())
