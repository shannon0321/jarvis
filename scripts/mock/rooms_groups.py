"""Groups among the mock hub's shared chats (server/internal/assistant/rooms, AGENTS/protocol/rooms.md), a part of
rooms_mock.py. What a question holds and what was agreed last are read from the lines as the server reads them; that
part holds for every chat. The made-up world is on with MOCK_ROOMS=1 MOCK_GROUPS=1: Alice is connected with Bob, Carol,
Dan and Eve, and with Frank, whose version knows no groups. "Rollout tonight" is Alice's group of five at the end of an
evening: everybody said yes to Friday's question and the work is under way. "Checkout release" is Bob's group, where a
question still waits for Alice.

Controls (POST /mock/rooms/<what>, ?room= another chat than "Rollout tonight"):
  evening?to=started|asked|answered|agreed  Alice's group as it stood then
  play                                      that evening step by step, to the last card and somebody leaving
  ask?question=&if_yes=&people=bob,carol    our assistant asks
  answer?side=dan&yes=1&note=&person=1      a side answers the newest question
  expire                                    the newest question's time is up
  card?side=&card=&title=&state=            a card appears or changes
  depart?side=carol                         somebody leaves
  end                                       the host ends it
  crowd                                     a group of twenty with long names, long words and forty open cards
  question                                  Dan asks Alice something by name, and Friday brings it to her as a card
"""
from datetime import timedelta

ROLLOUT = "room_" + "4" * 24
CHECKOUT = "room_" + "5" * 24
CROWD = "room_" + "9" * 24


def _bodies(line):
    return line["body"] if isinstance(line.get("body"), dict) else {}


def _ordered(lines):
    """Numbered lines in their order, then those still without a number."""
    return sorted(lines, key=lambda line: line.get("seq", 10 ** 9))


def questions(lines, sides):
    """The questions among a room's lines: who is asked, the newest answer of each, and the host's closed event."""
    out, by_line, gone = [], {}, set()
    for line in _ordered(lines):
        body = _bodies(line)
        if line["kind"] == "ask":
            asked = [s for s in body.get("people", []) if s in sides and s not in gone and s != line["side"]]
            question = {"line": line, "asked": asked, "answers": {}, "closed": None}
            out.append(question)
            by_line[line["id"]] = question
        elif line["kind"] == "answer":
            question = by_line.get(body.get("ask"))
            if question and question["closed"] is None and line["side"] in question["asked"]:
                question["answers"][line["side"]] = line
        elif line["kind"] == "event" and body.get("what") == "closed":
            question = by_line.get(body.get("ask"))
            if question and question["closed"] is None:
                question["closed"] = line
        elif line["kind"] == "event" and body.get("what") == "left":
            gone.add(body.get("side"))
            for question in out:
                if question["closed"] is None:
                    question["asked"] = [s for s in question["asked"] if s != body.get("side")]
                    question["answers"].pop(body.get("side"), None)
    return out


def state(question):
    """What holds of a question, as the page reads it (assistantwire.RoomAskState)."""
    answers, missing = [], []
    for side in question["asked"]:
        line = question["answers"].get(side)
        if line is None:
            missing.append(side)
            continue
        body = _bodies(line)
        answers.append({"side": side, "yes": bool(body.get("yes")), "at": line["at"],
                        **{key: body[key] for key in ("note", "person") if body.get(key)}})
    over = question["closed"] is not None
    agreed = bool(over and _bodies(question["line"]).get("if_yes") and answers and not missing and all(a["yes"] for a in answers))
    return {"answers": answers, "missing": missing, "over": over, "agreed": agreed}


def top(lines, sides, at_least):
    """What was agreed last, with the cards that came of it (assistantwire.RoomTop), or None. It stays while a card is
    open or it was agreed after `at_least`."""
    agreed = [q for q in questions(lines, sides) if state(q)["agreed"]]
    if not agreed:
        return None
    last = max(agreed, key=lambda q: q["closed"].get("seq", 0))
    cards = {}
    for line in _ordered(lines):
        if line["kind"] != "task":
            continue
        key = (line["side"], _bodies(line).get("card"))
        began = cards[key][0] if key in cards else line.get("seq", 0)
        cards[key] = (began, line)
    out = {"ask": last["line"]["id"], "text": _bodies(last["line"])["if_yes"], "at": last["closed"]["at"], "cards": [],
           "done": 0, "all": 0}
    for began, line in cards.values():
        body = _bodies(line)
        is_open = body.get("state") not in ("done", "gone")
        if body.get("state") == "gone" or not is_open and began and began < last["line"].get("seq", 0):
            continue
        out["all"] += 1
        if is_open:
            out["cards"].append({"card": body["card"], "title": body["title"], "state": body["state"], "side": line["side"]})
        else:
            out["done"] += 1
    return out if out["cards"] or out["at"] >= at_least else None


class Groups:
    """The made-up groups of rooms_mock.Rooms; `mock` is the module that holds it, for its sides and helpers."""

    def __init__(self, rooms, mock):
        self.rooms, self.mock = rooms, mock
        self.dan, self.eve, self.frank = "side_" + "d" * 24, "side_" + "e" * 24, "side_" + "f" * 24
        self.people = {
            self.dan: {"name": "Dan", "assistant": "Echo", "hue": "blue", "look": "persona-headphones", "team": "Data pipelines"},
            self.eve: {"name": "Eve", "assistant": "Milo", "hue": "pink", "look": "persona-hood", "team": "Checkout app"},
            self.frank: {"name": "Frank", "assistant": "Nova", "hue": "green", "look": "persona-cap", "team": "Operations"},
        }
        self.sides = {"me": mock.ME, "them": mock.BOB, "bob": mock.BOB, "carol": mock.CAROL, "dan": self.dan,
                      "eve": self.eve, "frank": self.frank}

    # ---- the made-up world ----

    def reset(self):
        """Carol is connected too, as are Dan, Eve and Frank; Frank's version knows no groups."""
        self.question = None
        self.rooms.rooms.pop("room_" + "2" * 24, None)
        for number, side, knows, minutes in (("2", self.mock.CAROL, True, 3000), ("6", self.dan, True, 3100),
                                             ("7", self.eve, True, 3200), ("8", self.frank, False, 3300)):
            room = self.rooms._room("room_" + number * 24, "open", [side], agreed=[self.mock.ME, side], groups=knows,
                                    created=self.mock.now() - timedelta(minutes=minutes))
            self._say(room, side, "Good to be connected.", minutes - 1)
            room["seen"] = 1
        self.rooms.rooms["room_" + "1" * 24]["groups"] = True
        self.evening("agreed")
        self._checkout()

    def _group(self, room_id, name, host, others, minutes):
        # its rev goes on from the group it replaces: a page reads again what grew
        before = self.rooms.rooms.get(room_id, {}).get("rev", 0)
        room = self.rooms._room(room_id, "open", others, name=name, host=host, left=[], rev=before + 1,
                                created=self.mock.now() - timedelta(minutes=minutes))
        self._add(room, host, "event", {"what": "started"}, minutes)
        return room

    def _add(self, room, side, kind, body, minutes=0, **more):
        line = {"id": self.mock.new_id("line"), "seq": max((l.get("seq", 0) for l in room["lines"]), default=0) + 1,
                "kind": kind, "side": side, "at": self.mock.iso(self.mock.now() - timedelta(minutes=minutes)),
                "body": body, **more}
        room["lines"].append(line)
        room["rev"] += 1
        return line

    def _say(self, room, side, text, minutes=0, assistant=False):
        return self._add(room, side, "said", {"text": text}, minutes, **({"assistant": True} if assistant else {}))

    def _card(self, room, side, card, title, how, minutes=0, **more):
        return self._add(room, side, "task", {"card": card, "title": title, "state": how}, minutes, assistant=True, **more)

    def _ask(self, room, side, question, if_yes, people, minutes=0, hours=24):
        body = {"question": question, "people": people,
                "until": self.mock.iso(self.mock.now() + timedelta(hours=hours))}
        if if_yes:
            body["if_yes"] = if_yes
        return self._add(room, side, "ask", body, minutes, assistant=True)

    def _answer(self, room, side, ask, yes, note="", person=False, minutes=0):
        body = {"ask": ask["id"], "yes": yes, **({"note": note} if note else {}), **({"person": True} if person else {})}
        return self._add(room, side, "answer", body, minutes, assistant=True)

    def _close(self, room, ask, minutes=0):
        return self._add(room, room["host"], "event", {"what": "closed", "ask": ask["id"]}, minutes)

    def evening(self, stage):
        """Alice's group as it stood: "started" (her line), "asked" (two of four answered, two asking their people),
        "answered" (everybody said yes) or "agreed" (the work under way, a few words more)."""
        me, bob, carol, dan, eve = self.mock.ME, self.mock.BOB, self.mock.CAROL, self.dan, self.eve
        room = self._group(ROLLOUT, "Rollout tonight", me, [bob, carol, dan, eve], 25)
        room["session"] = {"machine_id": "server", "session_id": "room-rollout"}
        self._private()
        self._say(room, me, "Database change tonight at 22:00, then the billing release at 22:30. Does anything on your side speak against it?", 22)
        if stage == "started":
            return room
        ask = self._ask(room, me, "Can the change start tonight at 22:00?", "Start at 22:00, billing at 22:30",
                        [bob, carol, dan, eve], 21)
        self._answer(room, bob, ask, True, "Billing follows at 22:30", minutes=20)
        self._answer(room, carol, ask, True, "Traffic is lowest after 22:00", minutes=20)
        if stage == "asked":
            room["now"] = {dan: "asking", eve: "asking"}
            return room
        self._answer(room, dan, ask, True, "I pause the ETL job at 21:45", True, minutes=17)
        self._answer(room, eve, ask, True, person=True, minutes=16)
        self._close(room, ask, 16)
        if stage == "answered":
            return room
        for side, card, title, how, words in (
                (dan, "card_etl", "Pause the ETL job at 21:45", "waiting", "I'll pause the ETL job at 21:45."),
                (me, "card_tickets", "Run the database tickets at 22:00", "waiting", "The eight database tickets run at 22:00."),
                (bob, "card_billing", "Ship billing at 22:30", "waiting", "Billing ships at 22:30."),
                (eve, "card_checkout", "Run the checkout tests at 22:40", "waiting", "Checkout tests run at 22:40."),
                (carol, "card_old_path", "Keep 5% of traffic on the old path", "working", "I keep 5% of traffic on the old path."),
                (me, "card_done", "Share the billing release notes", "done", "The release notes are shared with everybody.")):
            self._say(room, side, words, 15, assistant=True)
            self._card(room, side, card, title, how, 15)
        self._say(room, eve, "Can the old column stay this week? App version 8.2 still reads it.", 12)
        self._say(room, me, "Yes. We only drop it next Tuesday.", 11)
        self._card(room, me, "card_column", "Keep the old column until next Tuesday", "done", 11)
        self._say(room, carol, "If the error rate goes over 0.5%, I move traffic back right away and tell you here. No need to ask me first.", 7)
        self._card(room, carol, "card_back", "Move traffic back if errors pass 0.5%", "waiting", 7)
        room["seen"] = max(l.get("seq", 0) for l in room["lines"]) - 1
        return room

    def _checkout(self):
        me, bob, eve = self.mock.ME, self.mock.BOB, self.eve
        room = self._group(CHECKOUT, "Checkout release", bob, [bob, eve], 180)
        self._say(room, bob, "We want the checkout release out this week.", 179)
        ask = self._ask(room, bob, "Can the checkout release go out on Thursday at 18:00?", "Release on Thursday at 18:00",
                        [me, eve], 40)
        self._answer(room, eve, ask, True, "Thursday works", True, minutes=30)
        room["seen"] = max(l.get("seq", 0) for l in room["lines"])

    def _private(self):
        """Friday's own conversation for Alice's group: what brought its lines in, the work, and a private word."""
        hub, sid, base = self.rooms.hub, "room-rollout", self.mock.now()
        hub.SESSIONS[:] = [s for s in hub.SESSIONS if s["session_id"] != sid]
        hub.SESSIONS.append(hub.sess("server", sid, "Rollout tonight", "/home/me/.persona/assistant", "done", "idle",
                                     "assistant", 9, "room", 1, 10, "", assistant=True, origin="room"))
        source = {"kind": "room", "title": "Rollout tonight",
                  "origin": {"kind": "room", "transport": "relay", "visibility": "internal", "notify": "silent"}}

        def at(item, minutes):
            item["ts"] = self.mock.iso(base - timedelta(minutes=minutes))
            return item

        def step(name, inp, result, minutes):
            return [at(one, minutes) for one in hub.tool("mcp__persona__" + name, inp, result, 0)]

        hub.ITEMS[sid] = [
            at(hub.it("user", "text", 0, text="You are Friday, Alice's assistant. This conversation is your part of the group Rollout tonight.",
                      source=source, origin=source["origin"]), 23),
            *step("knowledge_search", {"query": "database change window"}, "1 page: Changes start at 22:00.", 21.5),
            at(hub.it("user", "text", 0, text="What do I have to do tonight?"), 9),
            at(hub.it("assistant", "text", 0, text="Run the **eight database tickets** at 22:00. Dan pauses the ETL job at 21:45."), 8.5),
        ]

    # ---- what a test drives ----

    def control(self, what, q, room):
        """One group control; False when `what` is none of them."""
        me = self.mock.ME
        side = self.sides.get(q.get("side", "them"), me)
        newest = next((l for l in reversed(room["lines"]) if l["kind"] == "ask"), None)
        if what == "evening":
            self.evening(q.get("to", "agreed"))
        elif what == "play":
            self.play()
        elif what == "crowd":
            self.crowd()
        elif what == "question":
            self.ask_the_owner(room)
        elif what == "ask":
            people = [self.sides[one] for one in q.get("people", "bob,carol").split(",") if one in self.sides]
            self._ask(room, me, q.get("question", "Can we start at 22:00?"), q.get("if_yes", "Start at 22:00"), people)
        elif what == "answer" and newest:
            self._answer(room, side, newest, q.get("yes", "1") == "1", q.get("note", ""), q.get("person") == "1")
            room["now"].pop(side, None)
        elif what == "expire" and newest:
            self._close(room, newest)
            room["now"] = {s: doing for s, doing in room["now"].items() if doing != "asking"}
        elif what == "card":
            self._card(room, side, q.get("card", "card_new"), q.get("title", "One more thing"), q.get("state", "working"))
        elif what == "depart":
            self.depart(room, side)
        elif what == "end":
            room.update(state="closed", closed_by="me" if room.get("host", me) == me else "them", rev=room["rev"] + 1, now={})
            room.pop("away_since", None)
        else:
            return False
        return True

    def ask_the_owner(self, room):
        """Dan asks Alice by name (the design's 4c); her assistant puts it to her as a card with a suggestion."""
        self._say(room, self.dan, "I'm on call until 23:00, so I'm around for all of it. Alice, who restarts the ETL job "
                                  "after the backfill, you or me?")
        hub = self.rooms.hub
        card = {"title": "Dan asks: who restarts the ETL job after the backfill?",
                "summary": "Friday suggests Dan's side does it: Echo already pauses the job at 21:45 and knows when the backfill is done.",
                "actions": [{"id": "dan", "label": "Dan's side restarts it", "on_pick": "answer"},
                            {"id": "me", "label": "I restart it", "on_pick": "answer"}], "recommend": "dan"}
        self.question = {"id": "dec_group_etl", "source": "persona.internal", "dedupe_key": "rooms/dec_group_etl",
                         "state": "pending", "state_hash": "v1", "resume_policy": "wake_main", "room_id": room["id"],
                         "created_at": hub.ago(minutes=0), "updated_at": hub.ago(minutes=0), "card": card}
        hub.broadcast({"type": "todos"})

    def decisions(self, h, req):
        if self.question is None:
            return False  # the next domain, or the hub's own
        return h.send_json({"decisions": [self.question]})

    def resolve(self, h, req):
        if not self.question or req.match["id"] != self.question["id"]:
            return False
        self.question = None
        self.rooms.hub.broadcast({"type": "todos"})
        return h.send_json({"ok": True})

    def crowd(self):
        """Twenty people, some with names of forty characters, a question of 280 characters with notes of 200, and forty
        open cards under what was agreed."""
        me, others = self.mock.ME, []
        for i in range(19):
            side = "side_%024d" % (i + 1)
            long = i % 5 == 0
            self.people[side] = {"name": ("Maximiliana Theodora Worthington-%02d" % i)[:40] if long else "Person %d" % (i + 1),
                                 "assistant": "Assistant of the Long Name Number %02d" % i if long else "Helper %d" % (i + 1),
                                 "hue": ["teal", "purple", "blue", "pink", "green", "amber", "indigo"][i % 7], "team": "Team %d" % i}
            others.append(side)
        room = self._group(CROWD, "A rollout across every team that owns a service", me, others, 60)
        question = ("Before the change tonight, does everybody's on-call person confirm that alerts are muted only for the "
                    "five services listed, that the rollback script was run once on a copy, and that nobody ships anything "
                    "else between 21:30 and 23:00 whatever happens to their own release?")[:280]
        agreed = self._ask(room, me, "Can we start at 22:00?", "Start at 22:00, nobody ships anything else until 23:00", others, 50)
        for side in others:
            self._answer(room, side, agreed, True, minutes=45)
        self._close(room, agreed, 40)
        for i in range(40):
            self._card(room, others[i % 19], "card_%d" % i, "Step %d: check the dashboards of the service and report back" % (i + 1),
                       ["working", "waiting", "blocked"][i % 3], 30)
        self._say(room, others[0], "One more question before we start.", 20)
        asked = self._ask(room, me, question, "", others, 15)
        note = ("only after the nightly export has finished, which usually happens around a quarter past ten; if it is "
                "late I will say so here and we wait for it rather than killing it half way through the data set.")[:200]
        self._answer(room, others[0], asked, True, note, minutes=10)
        self._answer(room, others[1], asked, False, note, True, minutes=9)
        room["now"] = {others[2]: "asking", others[3]: "checking"}

    def depart(self, room, side):
        if side in room.get("left", []) or side not in room["others"]:
            return
        room["left"] = room["left"] + [side]
        room["now"].pop(side, None)
        self._add(room, room["host"], "event", {"what": "left", "side": side})

    def play(self):
        """The evening of Alice's group, step by step: the question, the answers one after the other, what was agreed, the
        cards that come of it and change, and somebody who leaves."""
        room = self.evening("started")
        me, bob, carol, dan, eve = self.mock.ME, self.mock.BOB, self.mock.CAROL, self.dan, self.eve
        later, asked = self.rooms._later, {}

        def ask():
            asked["line"] = self._ask(room, me, "Can the change start tonight at 22:00?", "Start at 22:00, billing at 22:30",
                                      [bob, carol, dan, eve])
            room["now"] = {bob: "thinking", carol: "thinking"}

        def answer(side, note, person=False, then=None):
            self._answer(room, side, asked["line"], True, note, person)
            room["now"].pop(side, None)
            room["now"].update(then or {})

        def agree():
            self._close(room, asked["line"])
            room["now"] = {}

        later(1.0, lambda: room["now"].update({me: "writing"}))
        later(2.0, lambda: (room["now"].pop(me, None), ask()))
        later(3.5, lambda: answer(bob, "Billing follows at 22:30", then={dan: "asking"}))
        later(4.5, lambda: answer(carol, "Traffic is lowest after 22:00", then={eve: "asking"}))
        later(7.0, lambda: answer(dan, "I pause the ETL job at 21:45", True))
        later(8.0, lambda: answer(eve, "", True))
        later(8.5, agree)
        later(10.0, lambda: (self._say(room, dan, "I'll pause the ETL job at 21:45.", assistant=True),
                             self._card(room, dan, "card_etl", "Pause the ETL job at 21:45", "waiting")))
        later(11.0, lambda: (self._say(room, me, "The eight database tickets run at 22:00.", assistant=True),
                             self._card(room, me, "card_tickets", "Run the database tickets at 22:00", "waiting")))
        later(12.0, lambda: (self._say(room, bob, "Billing ships at 22:30.", assistant=True),
                             self._card(room, bob, "card_billing", "Ship billing at 22:30", "waiting")))
        later(14.0, lambda: self._card(room, dan, "card_etl", "Pause the ETL job at 21:45", "done"))
        later(16.0, lambda: self.depart(room, carol))
