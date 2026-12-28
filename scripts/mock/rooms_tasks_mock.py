"""The tasks and questions of the chat with Bob in the mock hub, for what stands around a shared chat (web/src/views/people):
a domain of scripts/mock/mock_domains.py, on with MOCK_ROOMS=1 MOCK_ROOM_TASKS=1.

The to-dos are these alone: four of the chat (one an Agent is at, one waiting for Kira, one whose Agent failed, one done) beside
two others of the owner's. Two questions are about the chat (exact words to send, and a time Kira asks to move) and one is
not; answering one takes it off the list. The conversation behind the chat also asks before it deletes a folder, a
permission card that keeps no Always, on a row no list shows (origin room).
"""
import copy
import os

ROOM = "room_" + "1" * 24
# the cards rooms_mock writes into the chat name these to-dos
INDEX, ROLLBACK, LOAD = "todo_room_index", "todo_room_rollback", "todo_room_load"


def register(d):
    d.help("MOCK_ROOM_TASKS=1  (with MOCK_ROOMS=1) tasks and questions of the chat with Bob, beside others of the owner's")
    if not (os.environ.get("MOCK_ROOM_TASKS") and os.environ.get("MOCK_ROOMS")):
        return
    hub = d.hub

    def agent(n, sid_tail, title, cwd, line, state="working", machine="macbook"):
        sid = "d4e6f8a0-0000-4000-8000-%012d" % sid_tail
        hub.SESSIONS.append(hub.sess(machine, sid, title, cwd, "done" if state == "idle" else "working", state,
                                     cwd.rsplit("/", 1)[-1], 20 + n, "1", n, 2 + n, line))
        return {"machine_id": machine, "session_id": sid, "linked_at": hub.ago(minutes=30), "released_at": None,
                "title": title, "cwd": cwd, "agent": "claude", "start_error": "", "source": "spawned", "via": ""}

    def todo(tid, title, minutes, view, agents=(), **more):
        return {"id": tid, "title": title, "notes": "", "done_at": None, "created_at": hub.ago(minutes=minutes),
                "updated_at": hub.ago(minutes=min(minutes, 3)), "origin": "", "spaces": [], "agents": list(agents),
                "priority": "", "view": view, **more}

    def view(phase, section, reason, **more):
        return {"phase": phase, "section": section, "reason": reason, "rank": 0, **more}

    todos = [
        todo(LOAD, "Check the new index under load", 12, view("working", "working", "agent_running"),
             [agent(1, 1, "Index load check", "/Users/me/code/orders-db", "Replaying yesterday's writes against a copy.")],
             room_id=ROOM, public_title="Check the index under load"),
        todo("todo_room_release", "Find out when billing goes out", 9, view(
            "waiting", "waiting", "someone_else", next_actor="external",
            wait={"kind": "outside", "who": "Kira", "since": hub.ago(minutes=9)}),
             responsible={"kind": "session", "name": "Kira"}, room_id=ROOM, public_title="Ask when billing goes out"),
        todo(ROLLBACK, "Write the rollback steps for tonight", 26, view("needs_you", "needs_you", "interrupted"),
             [agent(2, 2, "Rollback steps", "/Users/me/code/orders-db", "The session stopped before it finished.", state="idle")],
             room_id=ROOM, public_title="Write the rollback steps"),
        todo("todo_retry", "One retry policy for the collector", 44, view("working", "working", "agent_running"),
             [agent(3, 3, "Collector retry policy", "/Users/me/code/collector", "Comparing the three retry loops.", machine="studio")]),
        todo("todo_report", "Nightly report is ready before 06:00", 200, view(
            "waiting", "waiting", "timer", wait={"kind": "timer", "until": hub.ago(minutes=-300), "since": hub.ago(minutes=60)})),
        todo(INDEX, "Check how long the index takes", 55, view("done", "done", "completed"),
             room_id=ROOM, public_title="Check how long the index takes", done_at=hub.ago(minutes=34)),
    ]
    hub.TODOS_INIT[:] = todos
    hub.TODOS[:] = copy.deepcopy(todos)

    def question(qid, title, summary, options, recommend=None, **more):
        card = {"title": title, "summary": summary, "actions": [{"id": i, "label": label, "on_pick": "answer"} for i, label in options]}
        if recommend:
            card["recommend"] = recommend
        return {"id": qid, "source": "persona.internal", "dedupe_key": "rooms/" + qid, "state": "pending", "state_hash": "v1",
                "resume_policy": "wake_main", "created_at": hub.ago(minutes=2), "updated_at": hub.ago(minutes=2), "card": card, **more}

    def questions():
        return [
            question("dec_room_words", "Send this to Bob & Kira?", "It says when your change is safe to ship after.",
                     [("send", "Send it"), ("keep", "Don't send")], recommend="send", room_id=ROOM,
                     message={"text": "The index is built by **22:12** on a copy of the data. Billing can ship any time after 22:15."}),
            question("dec_room_time", "Kira asks: can your change start at 21:30 instead of 22:00?",
                     "Keeping 22:00 is safer: the change window only opens then, and billing ships after it anyway.",
                     [("keep", "Keep 22:00"), ("move", "Start at 21:30")], recommend="keep", room_id=ROOM),
            question("dec_phone", "Reset the test phone before the last screenshots?", "Six screenshots are left.",
                     [("reset", "Reset it"), ("skip", "Keep it")]),
        ]

    answered = set()

    def decisions(h, req):
        return h.send_json({"decisions": [q for q in questions() if q["id"] not in answered]})

    def resolve(h, req):
        answered.add(req.match["id"])
        hub.broadcast({"type": "todos"})
        return h.send_json({"ok": True})

    # the conversation rooms_mock names on the chat with Bob, and what it asks before it runs
    machine, chat, folder = "server", "room-bob", "/Users/me/.persona/assistant"
    hub.SESSIONS.append(hub.sess(machine, chat, "Chat with Bob", folder, "working", "needs_you", "assistant", 40, "1", 1, 1, "",
                                 pending=1, assistant=True, origin="room"))
    delete = {"id": "ix_room_rm", "machine_id": machine, "session_id": chat, "kind": "permission", "agent": "claude",
              "tool_name": "Bash", "tool_use_id": "toolu_room_rm", "cwd": folder, "always_honored": False,
              "tool_input": {"command": "rm -rf ~/notes/old", "description": "Delete the old notes folder"}, "created_at": hub.ago(minutes=1)}
    hub.INTERACTIONS.append(copy.deepcopy(delete))

    def restore():
        if not any(one["id"] == delete["id"] for one in hub.INTERACTIONS):
            hub.INTERACTIONS.append(copy.deepcopy(delete))

    d.on_reset(restore)
    d.route("GET", "/api/v1/decisions", decisions)
    d.route("POST", r"/api/v1/decisions/(?P<id>dec_[a-z_]+)/resolve", resolve)
    d.on_reset(answered.clear)
