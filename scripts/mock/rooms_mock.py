"""Chats shared with a colleague in the mock hub (server/internal/assistant/rooms, AGENTS/protocol/rooms.md), a domain of
scripts/mock/mock_domains.py.

The rooms are pushed rows of kind "room" of the default assistant; the other lists stay read by request. MOCK_ROOMS=1
starts with a chat with Bob and Kira that holds every kind of line, and with Carol, whose assistant is Otto, waiting for the
four words. Bob's side answers what the owner writes: it thinks, checks, writes. An invitation that says "expired",
"taken", "unreachable" or "connected" is refused so; any other persona-connect: text joins Carol. MOCK_ROOMS=local is a hub
that only this computer reaches: it can make no invitation (room_address), the others get an example address. A line with
"password" never leaves, one that starts with the assistant's name is held for it, one with "private" as private.

MOCK_GROUPS=1 adds groups and the colleagues in them (rooms_groups.py, with its own controls).

Controls: GET /mock/rooms; POST /mock/rooms/away?on=0|1, /say?text=&by=person|assistant&side=, /now?doing=&side=them|me,
/burst?n=, /long?n= (older lines), /names (names of 40 characters), /close (Bob's side ends it), /take (a colleague takes
my invitation).
"""
import base64
import copy
import hashlib
import json
import os
import sys
import threading
import uuid
from datetime import datetime, timedelta, timezone
from urllib.parse import parse_qs, urlparse

import re

import rooms_groups
import rooms_people_mock

HELP = ("MOCK_ROOMS=1|local  shared chats (rows of kind room): Bob and Kira with every kind of line, Carol waiting to connect; "
        "local: a hub only this computer reaches; POST /mock/rooms/away|say|now|burst|long|close|take drive the other side; "
        "MOCK_GROUPS=1: groups, driven by /mock/rooms/evening|play|ask|answer|expire|card|depart|end|crowd|question")

ME, BOB, CAROL = "side_" + "a" * 24, "side_" + "b" * 24, "side_" + "c" * 24
PHOTO = base64.b64decode("/9j/4AAQSkZJRgABAQAAAQABAAD/4gHYSUNDX1BST0ZJTEUAAQEAAAHIAAAAAAQwAABtbnRyUkdCIFhZWiAH4AABAAEAAAAAAABhY3NwAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAQAA9tYAAQAAAADTLQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAlkZXNjAAAA8AAAACRyWFlaAAABFAAAABRnWFlaAAABKAAAABRiWFlaAAABPAAAABR3dHB0AAABUAAAABRyVFJDAAABZAAAAChnVFJDAAABZAAAAChiVFJDAAABZAAAAChjcHJ0AAABjAAAADxtbHVjAAAAAAAAAAEAAAAMZW5VUwAAAAgAAAAcAHMAUgBHAEJYWVogAAAAAAAAb6IAADj1AAADkFhZWiAAAAAAAABimQAAt4UAABjaWFlaIAAAAAAAACSgAAAPhAAAts9YWVogAAAAAAAA9tYAAQAAAADTLXBhcmEAAAAAAAQAAAACZmYAAPKnAAANWQAAE9AAAApbAAAAAAAAAABtbHVjAAAAAAAAAAEAAAAMZW5VUwAAACAAAAAcAEcAbwBvAGcAbABlACAASQBuAGMALgAgADIAMAAxADb/2wBDAAYEBQYFBAYGBQYHBwYIChAKCgkJChQODwwQFxQYGBcUFhYaHSUfGhsjHBYWICwgIyYnKSopGR8tMC0oMCUoKSj/2wBDAQcHBwoIChMKChMoGhYaKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCgoKCj/wAARCABAAEADASIAAhEBAxEB/8QAGgABAQEAAwEAAAAAAAAAAAAAAAcGAwQIBf/EAC8QAAEDAwIEBAUFAQAAAAAAAAEAAgMEBREGEgchYXExQlGBExcyQVSSk7HB05H/xAAXAQADAQAAAAAAAAAAAAAAAAAABAYF/8QAIBEAAQQCAQUAAAAAAAAAAAAAAAECAwQRIQUSIjFBYf/aAAwDAQACEQMRAD8AzaIiqSdCLoXm4tt1LvwHSu5Mb6n17LE1ddU1by6eVzumcAeyUsW2wr0+VGYKrpUz4QoqKdUldU0jw6CVzcfbOQfZbazXFtxpd+NsjeT2+h9eyK9tsy9PhQnquiTPlDvoiJsWCIiAEWg7vrGV0ttmo4oadoa41D3Ny458MNP2AXN8kNSfm2f92T/NU/hG9hstawEfEFRuPYtGP4K3akeQsPbZeiFTRrsdXaqnnX5Iak/Ns/7sn+a4ZdB3fR0rZblNRyw1DS1pp3udhwx45aPsSvSCwnF17BZqKM4+I6o3DsGnP8hHH2HussRQvV2NruVCVIiKuJYIiAEnA5lAH3NI36SwXQT4L6eQbZox4lvqOoVktl5t90iD6KrikyPp3YcO48Qp7pfhtX3ONlRdHmhpncwwtzK4dvL78+i3NLw205CwNlp56gjzSTOBP6cLA5KOrM7PV3fNm1QlsQtxjLfujs3O82+1xF9bVxR4Gdu7Lj2aOZUb1dfpL/dDPgsp4xshjPiG+p6lVuq4bacmYWxU89OT5o5nEj9WVhdUcNq+2RvqLW811M3mWBuJWjt5vb/iONjqwuz1d33QX5bEzcYw35swSIQQcHkUW+YoVI4Q6birp5bvWsD4qd+yBjhyL/Eu9sjHU9FN1euFAYNEUZZ9RfIX995/rCR5CRWQ9vvQ1SYj5d+jXoiKdNsIiIAj3F7TcVDURXeiYGRVD9kzGjkJPEO98HPUdVN1euLAYdE1m/6g+PZ33j+sqCqi4+RZIe71oxLrEZLr2f/Z")
PHOTO_HASH = hashlib.sha256(PHOTO).hexdigest()
INVITE = "Paste this whole message into your Persona to connect our assistants:\npersona-connect:"
REFUSED = {"expired": ("room_expired", 410), "taken": ("room_taken", 409), "unreachable": ("room_unreachable", 502),
           "connected": ("room_connected", 409)}
# the server's own sentences (server/internal/i18n/locales/en/assistant-rooms.json)
WORDS = {"room_invitation": "This is not an invitation that can be used here. Paste the whole message your colleague sent.", "room_address": "Nobody else can reach the address in this invitation.", "room_expired": "This invitation has expired. Ask for a new one.", "room_taken": "This invitation has already been used.", "room_unreachable": "Your colleague cannot be reached right now. Try again in a moment.", "room_connected": "You are already connected with this colleague.", "room_closed": "This shared chat is not open.", "room_unknown": "This shared chat is not here any more.", "room_line_sent": "This message has already gone out.", "room_line_secret": "A message with a password, a key or a private path is not sent.", "room_names": "Give yourself and your assistant a name first.", "room_name": "Give the group a name of at most 80 characters.", "room_people": "Choose 2 to 19 people you are connected with whose Persona has groups."}
FACES = {"persona", "persona-bob", "persona-beard", "persona-headphones", "persona-hood", "persona-glasses",
         "persona-robot", "persona-cap"}


def iso(t):
    return t.strftime("%Y-%m-%dT%H:%M:%S.%fZ")


def now():
    return datetime.now(timezone.utc)


def new_id(prefix):
    return prefix + "_" + uuid.uuid4().hex[:24]


class Rooms:
    def __init__(self, hub):
        self.hub = hub
        self.lock = threading.RLock()
        self.timers = []
        self.sent = ("", {})  # digest and rows as last pushed
        self.long_names = False
        self.groups = rooms_groups.Groups(self, sys.modules[__name__]) if os.environ.get("MOCK_GROUPS") else None
        self.reset()

    # ---- the made-up chats ----

    def reset(self):
        with self.lock:
            for timer in self.timers:
                timer.cancel()
            self.timers = []
            self.long_names = False
            self.rooms = {}
            self._bob()
            self._carol()
            self._private()
            if self.groups:
                self.groups.reset()
                if os.environ.get("MOCK_PEOPLE"):  # twenty-six people and twelve groups (rooms_people_mock.py)
                    rooms_people_mock.populate(self, sys.modules[__name__])
            if not self.sent[0]:
                self.sent = self._set()
        self.push()  # after /mock/reset, to the pages still open

    def _person(self, side):
        if side == ME:
            owner = self.hub.OWNER
            look = self.hub.LOOK_CHOICE.get("id") or "persona"
            return {"side": ME, "name": owner["name"], "assistant": self.hub.BUILTIN_ASSISTANT, "hue": owner["hue"],
                    "team": "Order storage", **({"look": look} if look in FACES and look != "persona" else {})}
        if self.groups and side in self.groups.people:
            return {"side": side, **self.groups.people[side]}
        if side == BOB and self.long_names:
            return {"side": BOB, "name": "Bartholomew Alexander Montgomery-Smythe",
                    "assistant": "Kira the Extraordinarily Patient Helper", "hue": "teal", "look": "persona-glasses"}
        if side == BOB:
            return {"side": BOB, "name": "Bob", "assistant": "Kira", "hue": "teal", "look": "persona-glasses", "photo": PHOTO_HASH,
                    "team": "Billing"}
        return {"side": CAROL, "name": "Carol", "assistant": "Otto", "hue": "purple", "look": "persona-robot", "team": "Traffic"}

    def _room(self, room_id, state, others, **more):
        room = {"id": room_id, "state": state, "others": others, "lines": [], "seen": 0, "muted": False, "rev": 1,
                "created": now() - timedelta(hours=2), "now": {}, **more}
        self.rooms[room_id] = room
        return room

    def _bob(self):
        room = self._room("room_" + "1" * 24, "open", [BOB], agreed=[ME, BOB])

        def add(side, kind, body, minutes, **more):
            room["lines"].append({"id": new_id("line"), "seq": len(room["lines"]) + 1, "kind": kind, "side": side,
                                  "at": iso(now() - timedelta(minutes=minutes)), "body": body, **more})

        def said(side, text, minutes, assistant=False, **body):
            add(side, "said", {"text": text, **body}, minutes, **({"assistant": True} if assistant else {}))

        def card(side, card_id, title, state, minutes, **more):
            add(side, "task", {"card": card_id, "title": title, "state": state}, minutes, assistant=True, **more)

        add(ME, "event", {"what": "connected"}, 70)
        said(ME, "My database change runs at 22:00 tonight. Does your billing release need anything from it?", 42)
        said(ME, "Bob, when should billing go out? The change takes about **ten minutes**.", 41, assistant=True)
        said(BOB, "It must ship right after. Is the new index in before 22:15?", 40, assistant=True)
        card(ME, "card_index", "Check how long the index takes", "working", 39, todo_id="todo_room_index")
        card(ME, "card_index", "Check how long the index takes", "done", 34, todo_id="todo_room_index")
        said(ME, "Yes. On a copy of the data the index is built by **22:12**.", 34, assistant=True)
        said(BOB, "Good. We ship billing at 22:20.", 33, assistant=True, decided=True)
        card(BOB, "card_release", "Prepare the billing release", "waiting", 32)
        said(BOB, "Thanks, both.", 30)
        add(BOB, "poll_v2", {"question": "Lunch?"}, 29, assistant=True)
        for minute, side, text in ((27, BOB, "Which order: the change, then the release, then the smoke test?"),
                                   (26, ME, "Yes, in that order. The smoke test takes three minutes."),
                                   (25, BOB, "Then billing is verified by 22:25."),
                                   (24, ME, "I'll tell you when the change is done."),
                                   (23, BOB, "Noted.")):
            said(side, text, minute, assistant=True)
        card(ME, "card_rollback", "Write the rollback steps", "blocked", 18, todo_id="todo_room_rollback")
        if os.environ.get("MOCK_ROOM_TASKS"):  # the tasks under way (rooms_tasks_mock.py)
            card(ME, "card_release_time", "Ask when billing goes out", "waiting", 9, todo_id="todo_room_release")
            card(ME, "card_load", "Check the index under load", "working", 6, todo_id="todo_room_load")
        said(BOB, "See you at 22:00. I'll be online from 21:45.", 4)
        room["seen"] = len(room["lines"]) - 3
        room["session"] = {"machine_id": "server", "session_id": "room-bob"}

    def _private(self):
        """The assistant's own conversation for Bob's chat: what brought the room's lines into it (source kind room, never
        shown), the work that came of it, and the owner's private question."""
        hub, sid = self.hub, "room-bob"
        hub.SESSIONS[:] = [s for s in hub.SESSIONS if s["session_id"] != sid]
        hub.SESSIONS.append(hub.sess("server", sid, "Chat with Bob", "/home/me/.persona/assistant", "done", "idle",
                                     "assistant", 9, "room", 1, 20, "", assistant=True, origin="room"))
        room = {"kind": "room", "title": "Bob", "origin": {"kind": "room", "transport": "relay", "visibility": "internal", "notify": "silent"}}
        base = now()

        def at(item, minutes):
            item["ts"] = iso(base - timedelta(minutes=minutes))  # the room's lines are timed from this reset too
            return item

        def turn(minutes, text):
            return at(hub.it("user", "text", 0, text=text, source=room, origin=room["origin"]), minutes)

        def said(minutes, text):
            return at(hub.it("assistant", "text", 0, text=text), minutes)

        def step(name, inp, result, minutes):
            return [at(one, minutes) for one in hub.tool("mcp__persona__" + name, inp, result, 0)]

        hub.ITEMS[sid] = [
            turn(43, "You are Friday, Alice's assistant. This conversation is your part of the chat Alice shares with Bob."),
            *step("knowledge_search", {"query": "billing release window"}, "1 page: The release window is 22:00 to 23:00.", 42.5),
            *step("room_send", {"text": "Bob, when should billing go out?"}, "sent", 41.1),
            turn(39.9, "Kira asks: is the new index in before 22:15?"),
            *step("task_plan", {"tasks": [{"title": "Check how long the index takes"}]}, "Started 1 task(s) without asking.", 39.5),
            *step("agent_read", {"session_id": "a1"}, "Index built in 12 minutes on a copy.", 35),
            *step("room_send", {"text": "Yes: the index is built by 22:12."}, "sent", 34.1),
            said(33.8, "Kira asked about the index, so I had it measured on a copy before answering."),
            at(hub.it("user", "text", 0, text="Can we really promise 22:30?"), 21),
            said(20.5, "Yes. The backfill takes **19 minutes** on a full copy."),
        ]

    def _carol(self):
        self._room("room_" + "2" * 24, "comparing", [CAROL], agreed=[CAROL], words=["maple", "otter", "lantern", "pepper"],
                   created=now() - timedelta(minutes=3))

    # ---- rows ----

    def _row(self, room):
        me = self._person(ME)
        lines = [l for l in room["lines"] if l.get("held") != "taken" and l["kind"] != "answer"]
        others = [{**self._person(s), "left": True} if s in room.get("left", []) else self._person(s) for s in room["others"]]
        row = {"id": room["id"], "state": room["state"], "me": ME, "host": room.get("host", ME), "people": [me] + others,
               "rev": room["rev"], "at": lines[-1]["at"] if lines else iso(room["created"]),
               "unread": sum(1 for l in lines if l["kind"] in ("said", "ask") and l["side"] != ME and l.get("seq", 0) > room["seen"])}
        if room.get("name"):
            row["name"] = room["name"]
        elif room["state"] == "open" and room.get("groups"):
            row["groups"] = True
        if room["state"] == "comparing":
            row["words"] = room["words"]
        if room["state"] == "invited":
            row["expires_at"] = iso(room["created"] + timedelta(days=1))
        for key in ("agreed", "closed_by", "session", "away_since"):
            if room.get(key):
                row[key] = room[key]
        if room["state"] == "open":
            row["calls"] = True
            row["default_permission_mode"] = "default"
            for person in row["people"]:
                if person.get("left") or not person.get("name"):
                    continue
                name = person["name"]
                mark = "@ " if any(
                    not other.get("left") and other.get("assistant") and (
                        name.lower().startswith(other["assistant"].lower()) or other["assistant"].lower().startswith(name.lower())
                    )
                    for other in row["people"]
                ) else "@"
                person["human_mention"] = mark + name
            for q in rooms_groups.questions(room["lines"], [ME] + room["others"]):
                if q["closed"] or ME not in q["asked"] or ME in q["answers"]:
                    continue
                line = q["line"]
                row.setdefault("prompts", []).append({"line": line["id"], "text": line["body"]["question"], "at": line["at"]})
            if room.get("permission_mode"):
                row["permission_mode"] = room["permission_mode"]
        if room["muted"]:
            row["muted"] = True
        doing = [{"side": side, "doing": what, "answers": room.get("calls", {}).get(side, "")} for side, what in room["now"].items() if what]
        if doing:
            for entry in doing:
                if not entry["answers"]:
                    del entry["answers"]
            row["now"] = doing
        return row

    def _set(self):
        rows = {room_id: self._row(room) for room_id, room in self.rooms.items()}
        return hashlib.sha1(json.dumps(rows, sort_keys=True).encode()).hexdigest()[:16], rows

    def _scope(self):
        return self.hub.MANAGERS["default"]

    def push(self):
        """Sends what changed since the last push, as the hub does with a manager's rows."""
        with self.lock:
            digest, rows = self._set()
            base, was = self.sent
            if digest == base:
                return
            self.sent = digest, rows
            self.hub.broadcast({"type": "rows", "kind": "room", "scope": self._scope(), "base": base, "digest": digest,
                                "rows": [{"id": i, "row": r} for i, r in rows.items() if was.get(i) != r],
                                "gone": [i for i in was if i not in rows]})

    def hello(self):
        with self.lock:
            return {"rows": {"sets": [{"kind": "room", "scope": self._scope(), "digest": self.sent[0]}],
                             "legacy": ["session", "todo", "decision", "pairing"]}}

    def read_rows(self, h, req):
        with self.lock:
            digest, rows = self._set()
            self.sent = digest, rows
        return h.send_json({"event_stream": "mock-rooms", "event_seq": 1, "sets": [
            {"kind": "room", "scope": self._scope(), "digest": digest, "rows": [{"id": i, "row": r} for i, r in rows.items()]}]})

    # ---- the owner's routes ----

    def _refuse(self, h, code, status):
        return h.send_json({"error": WORDS[code], "code": code}, status)

    def _named(self):
        return self.hub.OWNER["chosen"] and self.hub.BUILTIN_ASSISTANT != self.hub.PLACEHOLDER_ASSISTANT

    def _find(self, h, req, open_only=False):
        room = self.rooms.get(req.match["id"])
        if room is None:
            self._refuse(h, "room_unknown", 404)
            return None
        if open_only and room["state"] != "open":
            self._refuse(h, "room_closed", 409)
            return None
        return room

    def endpoints(self, h, req):
        listed = list(self.hub.ENDPOINTS)
        if os.environ.get("MOCK_ROOMS") != "local":
            listed.append(self.hub.endpoint("persona.example.net", 8443, "https", "wan"))
        return h.send_json({**self.hub.identity(), **self.hub.hub_name_field(), "endpoints": listed})

    def create(self, h, req):
        body = req.json()
        if not self._named():
            return self._refuse(h, "room_names", 409)
        # as the manager: the first address somebody else can reach
        address = next((a for a in body.get("addresses") or []
                        if urlparse(a).hostname not in ("localhost", "127.0.0.1", "::1", None)), "")
        if not address:
            return self._refuse(h, "room_address", 400)
        with self.lock:
            room = self.rooms.get(body.get("id")) or self._room(body.get("id"), "invited", [], created=now())
            payload = {"v": 1, "u": address, "r": room["id"], "t": body.get("credential"), "p": body.get("pin") or ""}
        self.push()
        return h.send_json({"invitation": INVITE + base64.urlsafe_b64encode(json.dumps(payload).encode()).decode().rstrip("=")})

    def join(self, h, req):
        text = str(req.json().get("invitation") or "")
        if "persona-connect:" not in text:
            return self._refuse(h, "room_invitation", 400)
        for word, (code, status) in REFUSED.items():
            if word in text:
                return self._refuse(h, code, status)
        if not self._named():
            return self._refuse(h, "room_names", 409)
        room_id = "room_" + "3" * 24
        with self.lock:
            self.rooms.pop(room_id, None)
            self._room(room_id, "comparing", [CAROL], agreed=[], words=["river", "seven", "lamp", "maple"], created=now())
        self.push()
        return h.send_json({"id": room_id})

    def create_group(self, h, req):
        body = req.json()
        if not self._named():
            return self._refuse(h, "room_names", 409)
        name = str(body.get("name") or "").strip()
        if not 1 <= len(name) <= 80:
            return self._refuse(h, "room_name", 400)
        people = list(dict.fromkeys(body.get("people") or []))
        with self.lock:
            room = self.rooms.get(body.get("id"))
            if room is not None:
                return h.send_json({"id": room["id"]}) if room.get("name") and room["host"] == ME else self._refuse(h, "room_taken", 409)
            known = {r["others"][0] for r in self.rooms.values() if not r.get("name") and r["state"] == "open" and r.get("groups")}
            if not 2 <= len(people) <= 19 or not set(people) <= known:
                return self._refuse(h, "room_people", 409)
            room = self._room(body.get("id"), "open", people, name=name, host=ME, left=[], created=now())
            self._write(room, ME, "event", {"what": "started"})
        self.push()
        return h.send_json({"id": room["id"]})

    def agree(self, h, req):
        with self.lock:
            room = self._find(h, req)
            if room is None:
                return True
            if ME not in room["agreed"]:
                room["agreed"] = room["agreed"] + [ME]
            self._connect_if_agreed(room)
            others = [s for s in room["others"] if s not in room["agreed"]]
        self.push()
        if others:
            self._later(2.0, lambda: self._other_agrees(room, others))
        return h.send_json({})

    def _other_agrees(self, room, others):
        room["agreed"] = room["agreed"] + others
        self._connect_if_agreed(room)

    def _connect_if_agreed(self, room):
        if room["state"] == "comparing" and ME in room["agreed"] and all(s in room["agreed"] for s in room["others"]):
            room["state"] = "open"
            room.pop("words", None)
            self._write(room, ME, "event", {"what": "connected"})

    def leave(self, h, req):
        with self.lock:
            room = self._find(h, req)
            if room is None:
                return True
            if room["state"] == "closed" or room["state"] in ("invited", "comparing"):
                del self.rooms[room["id"]]
            else:
                room.update(state="closed", closed_by="me", rev=room["rev"] + 1, now={})
                room.pop("away_since", None)
        self.push()
        return h.send_json({})

    def lines(self, h, req):
        before = int((req.query.get("before") or ["0"])[0] or 0)
        limit = min(int((req.query.get("limit") or ["50"])[0] or 50), 200)
        with self.lock:
            room = self._find(h, req)
            if room is None:
                return True
            # answers are never lines of a page: their question carries them
            lines = [l for l in room["lines"] if l["kind"] != "answer"]
            numbered = [l for l in lines if "seq" in l and (not before or l["seq"] < before)]
            page = numbered[-limit:]
            if not before:
                page = page + [l for l in lines if "seq" not in l and l.get("held") != "taken"]
            sides = [ME] + room["others"]
            states = {q["line"]["id"]: rooms_groups.state(q) for q in rooms_groups.questions(room["lines"], sides)}
            answer = {"lines": [{**copy.deepcopy(l), "ask": states[l["id"]]} if l["id"] in states else copy.deepcopy(l) for l in page],
                      "more": len(numbered) > limit}
            if not before and room.get("name"):
                agreed = rooms_groups.top(room["lines"], sides, iso(now() - timedelta(days=1)))
                if agreed:
                    answer["top"] = agreed
            return h.send_json(answer)

    def say(self, h, req):
        body = req.json()
        line_id, text = str(body.get("id") or ""), str(body.get("text") or "").strip()
        reply_to = str(body.get("reply_to") or "").strip()
        with self.lock:
            room = self._find(h, req, open_only=True)
            if room is None:
                return True
            if not text or len(text) > 8000 or not line_id.startswith("line_"):
                return h.send_json({"error": "a line needs an id and 1 to 8,000 characters"}, 400)
            kept = next((l for l in room["lines"] if l["id"] == line_id), None)
            if kept is None:
                held = "secret" if "password" in text.lower() or "sk-" in text else "five_seconds"
                kept = {"id": line_id, "kind": "said", "side": ME, "at": iso(now()), "body": {"text": text}, "held": held}
                if reply_to and any(l["id"] == reply_to and "seq" in l and l["kind"] in ("said", "ask") for l in room["lines"]):
                    kept["reply_to"] = reply_to
                if held == "five_seconds":
                    kept["leaves_at"] = iso(now() + timedelta(seconds=5))
                room["lines"].append(kept)
                room["rev"] += 1
                if held == "five_seconds":
                    self._later(1.5, lambda: self._look(room, line_id))
                    self._later(5.0, lambda: self._leave_line(room, line_id))
            view = copy.deepcopy(kept)
        self.push()
        return h.send_json(view)

    def _look(self, room, line_id):
        line = next((l for l in room["lines"] if l["id"] == line_id and l.get("held") == "five_seconds"), None)
        if line is None:
            return
        text = line["body"]["text"].lower()
        if "@" in text or "＠" in text:
            return
        name = self.hub.BUILTIN_ASSISTANT.lower()
        held = "for_assistant" if text.startswith(name + ",") else "private" if "private" in text else ""
        if held:
            line["held"] = held
            line.pop("leaves_at", None)
            room["rev"] += 1

    def _leave_line(self, room, line_id):
        line = next((l for l in room["lines"] if l["id"] == line_id and l.get("held") == "five_seconds"), None)
        if line is None or room["state"] != "open":
            return
        self._release(room, line)
        self._answer(room, line)

    def _release(self, room, line):
        line.pop("held", None)
        line.pop("leaves_at", None)
        line["seq"] = max((l.get("seq", 0) for l in room["lines"]), default=0) + 1
        room["lines"].sort(key=lambda l: l.get("seq", 10 ** 9))
        room["rev"] += 1

    def _answer(self, room, line):
        for side in [ME] + room["others"]:
            if side in room.get("left", []) or (side != ME and room.get("away_since")):
                continue
            name = self._person(side)["assistant"]
            if not re.search(r"(?<!\w)[@＠]" + re.escape(name) + r"(?!\w)", line["body"]["text"], re.I):
                continue
            room["now"][side] = "thinking"
            room.setdefault("calls", {})[side] = line["id"]

            def reply(side=side):
                room["now"].pop(side, None)
                self._write(room, side, "said", {"text": "The release is at 22:00.", "answers": line["id"]}, assistant=True)

            self._later(3, reply)

    def line(self, h, req):
        do = req.json().get("do")
        with self.lock:
            room = self._find(h, req)
            if room is None:
                return True
            if do in ("yes", "no"):
                ask = req.match["line"]
                self._write(room, ME, "answer", {"ask": ask, "yes": do == "yes", "person": True}, assistant=True)
                for q in rooms_groups.questions(room["lines"], [ME] + room["others"]):
                    if q["line"]["id"] == ask and not rooms_groups.state(q)["missing"]:
                        self._write(room, ME, "event", {"what": "closed", "ask": ask})
                self.push()
                return h.send_json({})
            line = next((l for l in room["lines"] if l["id"] == req.match["line"] and l["side"] == ME), None)
            if line is None:
                return self._refuse(h, "room_unknown", 404)
            if "seq" in line:
                return self._refuse(h, "room_line_sent", 409) if do == "take_back" else h.send_json({})
            if do == "take_back":
                room["lines"].remove(line)
            elif line.get("held") == "secret":
                return self._refuse(h, "room_line_secret", 409)
            else:
                self._release(room, line)
                self._answer(room, line)
            room["rev"] += 1
        self.push()
        return h.send_json({})

    def patch(self, h, req):
        body = req.json()
        with self.lock:
            room = self._find(h, req)
            if room is None:
                return True
            if isinstance(body.get("seen"), int):
                room["seen"] = max(room["seen"], body["seen"])
            if isinstance(body.get("muted"), bool):
                room["muted"] = body["muted"]
            if "permission_mode" in body:
                room["permission_mode"] = body["permission_mode"]
        self.push()
        return h.send_json({})

    def photo(self, h, req):
        if req.match["hash"] != PHOTO_HASH:
            return self._refuse(h, "room_unknown", 404)
        h.send_response(200)
        h.send_header("Content-Type", "image/jpeg")
        h.send_header("Content-Length", str(len(PHOTO)))
        h.send_header("Cache-Control", "private, max-age=31536000, immutable")
        h.end_headers()
        h.wfile.write(PHOTO)
        return True

    # ---- the other side, driven by a test ----

    def _write(self, room, side, kind, body, assistant=False, **extra):
        room["lines"].append({"id": new_id("line"), "seq": max((l.get("seq", 0) for l in room["lines"]), default=0) + 1,
                              "kind": kind, "side": side, "at": iso(now()), "body": body,
                              **({"assistant": True} if assistant else {}), **extra})
        room["rev"] += 1

    def _later(self, seconds, change):
        def run():
            with self.lock:
                change()
            self.push()

        timer = threading.Timer(seconds, run)
        timer.daemon = True
        self.timers.append(timer)
        timer.start()

    def control(self, h, req):
        what = req.match["what"]
        q = {k: v[0] for k, v in parse_qs(urlparse(h.path).query).items()}
        with self.lock:
            default = rooms_groups.ROLLOUT if what in ("evening", "play", "ask", "answer", "expire", "card", "depart", "end", "crowd", "question") else "room_" + "1" * 24
            room = self.rooms.get(q.get("room") or default)
            if self.groups and room is not None and self.groups.control(what, q, room):
                pass
            elif what == "take":
                for each in self.rooms.values():
                    if each["state"] == "invited":
                        each.update(state="comparing", others=[CAROL], agreed=[CAROL],
                                    words=["maple", "otter", "lantern", "pepper"], rev=each["rev"] + 1)
            elif room is None:
                return h.send_json({"error": "no such room"}, 404)
            elif what == "away":
                if q.get("on", "1") == "1":
                    room["away_since"] = iso(now() - timedelta(minutes=7))
                else:
                    room.pop("away_since", None)
            elif what == "names":
                self.long_names = True
                room["rev"] += 1
            elif what == "say":
                side = self.groups.sides.get(q.get("side", "them"), BOB) if self.groups else BOB
                reply_to = q.get("reply_to", "")
                extra = {"reply_to": reply_to} if reply_to else {}
                self._write(room, side, "said", {"text": q.get("text", "One more thing.")}, assistant=q.get("by") == "assistant", **extra)
            elif what == "now":
                side = ME if q.get("side") == "me" else self.groups.sides.get(q.get("side"), BOB) if self.groups else BOB
                room["now"][side] = q.get("doing", "")
            elif what == "burst":
                for i in range(int(q.get("n", "10"))):
                    self._write(room, BOB, "said", {"text": "Line %d of a burst." % (i + 1)}, assistant=i % 2 == 0)
            elif what == "long":
                n = int(q.get("n", "500"))
                older = [{"id": new_id("line"), "seq": i + 1, "kind": "said", "side": BOB if i % 3 else ME,
                          "at": iso(now() - timedelta(days=3, minutes=n - i)), "body": {"text": "Earlier line %d." % (i + 1)},
                          **({"assistant": True} if i % 5 == 0 else {})} for i in range(n)]
                for line in room["lines"]:
                    if "seq" in line:
                        line["seq"] += n
                room["lines"] = older + room["lines"]
                room["seen"] += n
                room["rev"] += 1
            elif what == "close":
                room.update(state="closed", closed_by="them", rev=room["rev"] + 1, now={})
                room.pop("away_since", None)
        self.push()
        return h.send_json({"ok": True})

    def state(self, h, req):
        with self.lock:
            return h.send_json({"rows": self._set()[1], "lines": {i: r["lines"] for i, r in self.rooms.items()}})


def register(d):
    d.help(HELP)
    if not os.environ.get("MOCK_ROOMS") or os.environ.get("MOCK_LEGACY_HUB"):
        return
    rooms = Rooms(d.hub)
    one = r"/api/v1/rooms/(?P<id>room_[0-9a-zA-Z_]+)"
    d.feature("rows_v1")
    d.feature("room_permission_mode_v1")
    d.feature("room_calls_v1")
    d.hello(rooms.hello)
    d.route("GET", "/api/v1/rows", rooms.read_rows)
    d.route("GET", "/api/v1/endpoints", rooms.endpoints)
    d.route("POST", "/api/v1/rooms", rooms.create)
    d.route("POST", "/api/v1/rooms/join", rooms.join)
    d.route("POST", "/api/v1/rooms/groups", rooms.create_group)
    d.route("POST", one + "/agree", rooms.agree)
    d.route("POST", one + "/leave", rooms.leave)
    d.route("GET", one + "/lines", rooms.lines)
    d.route("POST", one + "/lines", rooms.say)
    d.route("POST", one + "/lines/(?P<line>[^/]+)", rooms.line)
    d.route("PATCH", one, rooms.patch)
    d.route("GET", one + "/photos/(?P<hash>[0-9a-f]+)", rooms.photo)
    d.route("GET", "/mock/rooms", rooms.state)
    d.route("POST", "/mock/rooms/(?P<what>away|say|now|burst|long|names|close|take|evening|play|ask|answer|expire|card|depart|end|crowd|question)",
            rooms.control)
    if rooms.groups:
        d.route("GET", "/api/v1/decisions", rooms.groups.decisions)
        d.route("POST", r"/api/v1/decisions/(?P<id>dec_group_[a-z]+)/resolve", rooms.groups.resolve)
    d.on_reset(rooms.reset)
