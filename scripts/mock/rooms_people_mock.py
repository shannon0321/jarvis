"""Many colleagues and groups among the mock hub's shared chats, for the People page and the sidebar (web/src/views/people):
on with MOCK_ROOMS=1 MOCK_GROUPS=1 MOCK_PEOPLE=1. With rooms_mock.py's and rooms_groups.py's own it is twenty-six people and
twelve groups: two with a question for Alice, two tasks that wait for a colleague's side, two of ours under way (one of a
group), one done today, a group that ended, and the rest quiet for hours, days or weeks. All made up.
"""
import copy
import os
from datetime import timedelta

# name, assistant, team, hue, face, minutes since their chat last moved
PEOPLE = [
    ("Grace", "Atlas", "Traffic", "green", "persona-beard", 18),
    ("Heidi", "Wren", "Order storage", "amber", "persona-bob", 190),
    ("Ivan", "Scout", "Mobile platform", "teal", "persona-headphones", 100),
    ("Judy", "Sage", "Security", "purple", "persona-glasses", 230),
    ("王小明", "小满", "数据平台", "blue", "persona-hood", 1500),
    ("Mallory", "Pixel", "Search", "orange", "persona-robot", 1600),
    ("Niaj", "Juno", "Data pipelines", "red", "persona-cap", 1650),
    ("Olivia", "Ada", "Checkout app", "pink", "persona-hood", 1700),
    ("李雷", "团子", "支付", "green", "persona-bob", 2900),
    ("Peggy", "Hugo", "Design", "amber", "persona-beard", 3000),
    ("Rupert", "Iris", "Payments", "teal", "persona-glasses", 4400),
    ("韩梅梅", "芒果", "增长", "purple", "persona-headphones", 5800),
    ("Sybil", "Luna", "Web platform", "blue", "persona-cap", 7000),
    ("Trent", "Pip", "Infrastructure", "red", "persona-robot", 8000),
    ("Victor", "Remy", "Support", "orange", "persona-bob", 15000),
    ("Walter", "Sol", "Analytics", "green", "persona-beard", 18000),
    ("Wendy", "Tess", "", "pink", "persona-hood", 21000),
    ("Yvonne", "Uma", "Billing", "amber", "persona-glasses", 25000),
    ("Zara", "Vega", "Traffic", "teal", "persona-headphones", 30000),
    ("陈晨", "小七", "设计", "purple", "persona-cap", 36000),
    ("林静", "阿福", "安全", "blue", "persona-robot", 42000),
]
# name, people (numbers into PEOPLE, -1 is Bob), minutes since it last moved, closed
GROUPS = [
    ("Incident 1204, billing delay", [-1, 0, 3], 260, True),
    ("Pipelines and storage", [5, 6, 1], 1560, False),
    ("Search quality", [5, 3, 16], 3100, False),
    ("Operations", [13, 0, 10, 12, 6], 4500, False),
    ("Design review", [9, 19, 7], 5900, False),
    ("Security fixes", [3, 20, 13], 7100, False),
    ("Mobile release", [2, 7, -1, 1], 8100, False),
    ("Quarterly planning", [9, 17, 11], 16000, False),
    ("On-call handover", [0, 13, 18], 22000, True),
    ("数据迁移", [4, 8, 11], 31000, False),
]


def side(n):
    return "side_" + "%024x" % (1000 + n)


def populate(rooms, mock):
    """Adds the many to rooms_mock.Rooms; its groups must be on."""
    groups, me = rooms.groups, mock.ME
    for n, (name, assistant, team, hue, look, minutes) in enumerate(PEOPLE):
        groups.people[side(n)] = {"name": name, "assistant": assistant, "hue": hue, "look": look, **({"team": team} if team else {})}
        room = rooms._room("room_%024x" % (2000 + n), "open", [side(n)], agreed=[me, side(n)], groups=n != 14,
                           created=mock.now() - timedelta(minutes=minutes + 5000))
        groups._say(room, side(n), "Good to be connected.", minutes)
        room["seen"] = 1
    for n, (name, people, minutes, closed) in enumerate(GROUPS):
        room = groups._group("room_%024x" % (3000 + n), name, me, [mock.BOB if i < 0 else side(i) for i in people], minutes + 30)
        groups._say(room, me, "Let us keep the notes here.", minutes)
        room["seen"] = len(room["lines"])
        if closed:
            room.update(state="closed", closed_by="me")


def register(d):
    d.help("MOCK_PEOPLE=1  (with MOCK_ROOMS=1 MOCK_GROUPS=1) twenty-six people and twelve groups, with questions and tasks")
    if not (os.environ.get("MOCK_PEOPLE") and os.environ.get("MOCK_GROUPS") and os.environ.get("MOCK_ROOMS")):
        return
    hub = d.hub
    rollout, checkout = "room_" + "4" * 24, "room_" + "5" * 24
    grace, ivan, heidi = "room_%024x" % 2000, "room_%024x" % 2002, "room_%024x" % 2001

    def view(phase, section, reason, **more):
        return {"phase": phase, "section": section, "reason": reason, "rank": 0, **more}

    def todo(tid, title, minutes, shown, **more):
        return {"id": tid, "title": title, "notes": "", "done_at": None, "created_at": hub.ago(minutes=minutes),
                "updated_at": hub.ago(minutes=3), "origin": "", "spaces": [], "agents": [], "priority": "", "view": shown, **more}

    def waits(who, minutes):
        return view("waiting", "waiting", "someone_else", next_actor="external",
                    wait={"kind": "outside", "who": who, "since": hub.ago(minutes=minutes)})

    todos = [
        todo("todo_people_billing", "Billing ships at 22:30", 30, waits("Kira", 30),
             responsible={"kind": "session", "name": "Kira"}, room_id="room_" + "1" * 24, public_title="Ship billing at 22:30"),
        todo("todo_people_notes", "Review the crash notes", 110, waits("Ivan", 110),
             responsible={"kind": "person", "name": "Ivan"}, room_id=ivan, public_title="Review the crash notes"),
        todo("todo_people_oncall", "Bring Grace the on-call list", 25, view(
            "waiting", "waiting", "timer", wait={"kind": "timer", "until": hub.ago(minutes=-90), "since": hub.ago(minutes=25)}),
             room_id=grace, public_title="Bring the on-call list"),
        todo("todo_people_tickets", "Run the database tickets at 22:00", 60, view(
            "waiting", "waiting", "timer", wait={"kind": "timer", "until": hub.ago(minutes=-240), "since": hub.ago(minutes=60)}),
             room_id=rollout, public_title="Run the database tickets at 22:00"),
        todo("todo_people_checked", "Check that the backfill never locks orders", 200, view("done", "done", "completed"),
             room_id=heidi, public_title="Check the backfill", done_at=hub.ago(minutes=150)),
    ]
    hub.TODOS_INIT[:] = todos
    hub.TODOS[:] = copy.deepcopy(todos)

    def question(qid, title, room_id, minutes):
        return {"id": qid, "source": "persona.internal", "dedupe_key": "people/" + qid, "state": "pending", "state_hash": "v1",
                "resume_policy": "wake_main", "created_at": hub.ago(minutes=minutes), "updated_at": hub.ago(minutes=minutes),
                "room_id": room_id, "card": {"title": title, "summary": "", "actions": [
                    {"id": "yes", "label": "Yes", "on_pick": "answer"}, {"id": "no", "label": "No", "on_pick": "answer"}]}}

    answered = set()

    def decisions(h, req):
        rows = [question("dec_people_column", "Carol asks: can the old column go on Tuesday?", rollout, 4),
                question("dec_people_thursday", "Can the checkout release go out on Thursday at 18:00?", checkout, 40)]
        return h.send_json({"decisions": [one for one in rows if one["id"] not in answered]})

    def resolve(h, req):
        answered.add(req.match["id"])
        hub.broadcast({"type": "todos"})
        return h.send_json({"ok": True})

    d.route("GET", "/api/v1/decisions", decisions)
    d.route("POST", r"/api/v1/decisions/(?P<id>dec_people_[a-z]+)/resolve", resolve)
    d.on_reset(answered.clear)
