"""Observe only the Manager identities whose work can span a binary replacement."""
from contextlib import closing
from datetime import datetime
import re
import sqlite3
import time


def capture(live, deadline):
    """Read the scheduler's computed due times and one consistent Manager WAL snapshot."""
    view, _ = live.read("/api/v1/assistant/tasks?manager=assistant", deadline)
    due = {t["id"]: [t.get("at"), t.get("next_run")] for t in view["tasks"] if t["enabled"]}
    uri = live.databases["manager"].as_uri() + "?mode=ro"
    with closing(sqlite3.connect(uri, uri=True, timeout=max(0, min(0.25, deadline - time.monotonic())))) as db:
        db.execute("BEGIN")
        def rows(sql):
            return [list(row) for row in db.execute(sql)]

        tasks = rows("""
            SELECT j.value ->> 'id', j.value ->> 'at', j.value ->> 'last_run',
                   j.value ->> 'last_status', j.value ->> 'status_run', j.value ->> 'skip_next_at'
            FROM settings s, json_each(s.value) j WHERE s.key='assistant.tasks'
              AND j.value ->> 'enabled'
            ORDER BY 1""")
        if {row[0]: row[1] for row in tasks} != {k: v[0] for k, v in due.items()}:
            raise ValueError("scheduler projection changed during observation")
        for row in tasks:
            row.append(due[row[0]][1])
        runs = rows("""
            SELECT j.value ->> 'id', j.value ->> 'ref_id', j.value ->> 'due', j.value ->> 'status',
                   j.value ->> 'phase', j.value ->> 'retry_at', j.value ->> 'retried',
                   j.value ->> 'delivery_unknown', j.value ->> 'machine_id', j.value ->> 'session_id'
            FROM settings s, json_each(s.value) j WHERE s.key='assistant.runs' ORDER BY 1""")
        seats = rows("""
            SELECT id, supervisor_choice, plan_id, after_ids, require_accepted_after, reopened_at
            FROM todos WHERE done_at IS NULL AND (supervisor_choice IS NOT NULL OR json_array_length(after_ids)>0)
            ORDER BY id""")
        links = rows("""
            SELECT a.todo_id,a.machine_id,a.session_id,a.source,a.linked_at
            FROM todo_agents a JOIN todos t ON a.todo_id=t.id
            WHERE t.done_at IS NULL AND a.released_at IS NULL AND a.dismissed_at IS NULL
            ORDER BY 1,2,3""")
        queue = queue_markers(db)
        claims = rows("""
            SELECT launch_id,todo_id,binding ->> 'state',binding ->> 'launch_id',binding ->> 'plan_id',
                   binding ->> 'plan_index',binding ->> 'machine',binding ->> 'logical_id',binding ->> 'native_id',
                   binding ->> '$.agent.machine_id',binding ->> '$.agent.session_id',binding ->> 'epoch'
            FROM supervision_session_bindings WHERE launch_id GLOB 'seat:*'
              OR binding ->> 'state' IN ('prepared','ready') ORDER BY 1""")
    return dict(tasks=tasks, runs=runs, seats=seats, links=links, queue=queue, claims=claims)


def queue_markers(db):
    # Expand serialized plans once. Only actual queue slots drive indexed
    # to-do and membership lookups; historical links remain observable.
    cursor = db.execute("""
        WITH q AS MATERIALIZED (
          SELECT p.id AS plan,j.key AS slot,j.value ->> 'todo_id' AS todo,
                 j.value ->> 'reuse_todo' AS reused,j.value ->> 'queue' AS marker
          FROM task_plans p, json_each(p.tasks) j
          WHERE p.state IN ('started','dismissed') AND json_type(j.value,'$.queue')='object')
        SELECT q.plan,q.slot,q.todo,q.reused,q.marker ->> 'key' AS reason,q.marker ->> 'attempt' AS attempt,
               q.marker ->> 'queued_at' AS queued,q.marker ->> 'next_at' AS next_at,
               q.marker ->> 'blockers' AS blockers,q.marker ->> 'claimed' AS claimed,
               q.marker ->> 'claimed_at' AS claimed_at,q.marker ->> 'retry' AS retry,
               t.plan_id AS assignment,t.done_at,t.reopened_at,t.after_ids
        FROM q LEFT JOIN todos t ON t.id=q.todo ORDER BY q.plan,q.slot""")
    keys = [c[0] for c in cursor.description]
    markers = [dict(zip(keys, row)) for row in cursor]
    for marker in markers:
        marker["links"] = [list(row) for row in db.execute("""
            SELECT machine_id,session_id,linked_at,released_at,dismissed_at,source,start_error=''
            FROM todo_agents WHERE todo_id=? ORDER BY machine_id,session_id""", (marker["todo"],))]
    return markers


def instant(value):
    # SQLite timestamps have nine fractional digits; Go's JSON trims trailing
    # zeroes. Preserve nanoseconds for the strict reachedSince comparison.
    instant = datetime.fromisoformat(value.replace("Z", "+00:00"))
    part = re.search(r"\.(\d+)", value)
    return instant.replace(microsecond=0), part[1].ljust(9, "0") if part else "000000000"


def ended(marker):
    if (not marker["todo"] or marker["assignment"] != marker["plan"]
            or not marker["done_at"] or not marker["claimed_at"] or not marker["queued"]):
        return False
    queued, claimed, done = map(instant, (marker["queued"], marker["claimed_at"], marker["done_at"]))
    if not queued <= claimed < done or marker["reopened_at"] and instant(marker["reopened_at"]) > queued:
        return False
    reached = False
    for _, _, linked, released, dismissed, source, started in marker["links"]:
        if not released and not dismissed:
            return False
        if started and source != "space" and queued < instant(linked) <= done:
            reached = True
    return reached


def ready(work, through):
    """A due time can veto a handover. It cannot authorize one."""
    for value in [row[-1] for row in work["tasks"]] + [row[5] for row in work["runs"] if row[5]]:
        if not value or datetime.fromisoformat(value.replace("Z", "+00:00")).timestamp() <= through:
            raise ValueError("scheduled work overlaps handover")
    if any(row[4] in ("starting", "interrupted") for row in work["runs"]):
        raise ValueError("unsettled scheduled dispatch")
    if work["claims"] or any(q["claimed"] and not ended(q) for q in work["queue"]):
        raise ValueError("unsettled task launch claim")
    leaders = set()
    for task, choice, *_ in work["seats"]:
        if choice != "agent":
            continue
        active = [(machine, session) for todo, machine, session, source, _ in work["links"]
                  if todo == task and source == "leader"]
        if len(active) != 1 or active[0] in leaders:
            raise ValueError("unresolved supervisor seat")
        leaders.add(active[0])


def changes(before, current):
    return [name for name in before if before[name] != current[name]]
