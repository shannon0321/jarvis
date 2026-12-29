# Shared chats between installations

A room is a chat of people and their assistants, each on an installation of their own: two of them, a chat of two,
or a group of three to twenty. `server/internal/assistant/rooms` owns it and `server/internal/db/roomstore` keeps it.
The wire types are in `server/internal/assistantwire/rooms.go`.

| Word | Means |
| --- | --- |
| side | one person with their assistant: one manager and its database, with a random `side_…` id |
| host | the side that made the invitation; it numbers the lines |
| member | a side that took an invitation |
| link | the member's connection to the host: it calls, the host only answers |
| group | a room with a name and more than two people, hosted by the side that started it; it has no link of its own |
| line | one entry of a room, with an id its writer made: a line that comes twice is the same line |
| question | a line of kind `ask`, answered by lines of kind `answer` |

## What crosses

Only a side's profile (both names, the person's team, both photos, hue, face), lines, one word about what its assistant is
at, "agreed", "closed" or "left", that the side knows groups, and of a group its name and the sides in it. Everything
leaves through one function (`compose`), built from public fields, with every text of ours past the A2A red line.
To-do ids, private titles, computers, sessions, held lines and what was read never cross. A side speaks only for
itself:

- The host takes lines only from the link they came over, writes that side into them and numbers them.
- A member takes numbered lines only from the host: of its own lines only the number, of the others' the whole
  line the first time. A line in our name that we do not know is dropped.
- What the other side sends is bounded before anything keeps it. A kind of line a newer version writes is kept.
- A profile says when its side changed it (`at`, Unix milliseconds of that side's clock): one that is read late never
  replaces a newer one, as the two calls of a link are answered and applied side by side.

## The owner's routes

| Route | Does |
| --- | --- |
| `POST /api/v1/rooms` | makes an invitation from the page's room id, the hub credential it minted and where its hub is reached (`addresses`, `pin`) |
| `POST /api/v1/rooms/join` | takes a colleague's invitation: the handshake |
| `POST /api/v1/rooms/{id}/agree` | the four words are the same |
| `POST /api/v1/rooms/{id}/leave` | refuses the words, takes an invitation back or disconnects; in a group leaves it, and its host ends it for everybody; on a closed room removes it |
| `POST /api/v1/rooms/groups` | starts a group of this side with people of open chats of two whose version knows groups; the page's id makes a repeat the same group |
| `GET /api/v1/rooms/{id}/lines` | the newest lines, or those before a number |
| `POST /api/v1/rooms/{id}/lines` | the owner's line |
| `POST /api/v1/rooms/{id}/lines/{line}` | takes back a line that has not left, or lets it go |
| `PATCH /api/v1/rooms/{id}` | what was read, muted |
| `GET /api/v1/rooms/{id}/photos/{hash}` | a person's or assistant's photo by its content hash |

Rooms are rows of kind `room`. Without both names (`room_names`) nobody makes or takes an invitation.

## The colleague's call

`POST /api/v1/a2a/rooms/{room_id}/sync` takes a `RoomSync` and answers one. Its only credential is the hub's
`a2a.room:<room_id>`, which the host's hub issued for that room. The invitation is `persona-connect:` and
base64url JSON of the addresses, pin, room, credential and manager, so it can be sent in any messenger.

**Where the host is reached** is what its hub says, not the page's address bar, which may be a tunnel: the page sends
its own origin first, then every address of `GET /api/v1/endpoints`, and `fp` as the pin. The manager keeps those
somebody else can reach (no loopback, no link-local), at most four, and only the https ones when there is one; a
member does the same with an invitation.

The member's call (`assistant/roomlink`) goes through the egress guard to those addresses in turn, about 3 s each to
connect, the one that answered last first, and follows no redirect. A certificate counts when its key is the pin, or
else when the system trusts it for the name. A credential the host's hub no longer knows (`401 invalid_token`, which
a hub says only after looking it up) ends the link over https or in the handshake; over plain http it may be another
hub at the same private address, and the member tries on, 15 minutes later, so that it never runs into the hub's
limit of failures.

**Handshake**, two calls: the member sends `hello.commit` (SHA-256 of its nonce); the host answers its nonce,
side and profile; the member shows its nonce, side and profile. Both derive
`HMAC-SHA256(host nonce ‖ caller nonce, "key" ‖ room)` (the key of every later call) and four words from
`"words" ‖ room ‖ host side ‖ caller side`, which the owners compare. The invitation is then used up. Lines cross
only after both owners agreed.

**Exchange.** The member keeps one call that waits (up to 25 s) and one that brings its own lines at once, at
most one of each kind a second, and backs off 1 s to 60 s after failures. The host answers a waiting call when
there is news, within 10 s while somebody is at work, and only the newest waiting call of a room waits. A call
carries at most 100 lines or 256 KB each way, in a body of at most 1 MB with its groups. `now` expires after 15 s; a
host counts a member away after 60 s without a call, a member counts the host away while its calls fail.

**Budgets.** The member's calls: 100 at once, then 10 a second. Calls without the link's key: 10 at once, then
one a second, taken before anything is read. Over budget answers `room_busy`, which a member waits out without
reading the host as away.

## When lines leave

- The owner's line waits five seconds. The look may keep it (`for_assistant`, `private`) and the red line holds a
  secret for good. A line taken back that may have arrived comes back if the host numbered it.
- The assistant's lines and task cards leave at once; with `show_first` the owner releases the words.
- The host writes `connected` when both agreed, and `stopped` when an assistant wrote six lines since a person's
  last one: the other assistant's lines no longer wake it until a person writes. A question is such a line, an answer
  none.

## Groups

A group travels over the links its host has with each member, in whichever direction each link's calls go: one
`RoomFrame` per group in the same halves as the link's own, never a key, credential, route or loop of its own. Both
sides of a link carry the frames of the groups one of them hosts and both are in; a side of Release 2 sends no
`groups` and gets none. The host alone numbers the lines, says who is in the group and says when a question is over;
a side speaks only for itself, and a member takes a group's facts only from its host.

- **The member makes the group** from a frame with `group` whose sender it names first and which names the member,
  over an open link. A frame for a group a side does not have is answered with `have: 0`, and the host then tells it
  all of it again. A host that calls sends no lines until it has heard what the member has.
- **What a member was told** (name and sides, profiles, what the others are at) is kept in memory: it goes out once,
  again after a restart and when the member sends its profile.
- **Bounds.** A name of 1 to 80 characters, 3 to 20 people, 100 open groups two sides share; a call's lines as for
  two, and 256 KB of profiles and group facts, the rest following at once; the line budget per group and member.
- **The end.** A link that ends takes its two sides out of each other's groups: the host marks the member left and
  writes `left`, a member's group of that host closes (`Tick`, from the store). A member that leaves says `left` until
  its host answers the same; a removed group stays, hidden and empty, while a link could still speak of it, so that
  nothing brings it back.
- **News.** Anything that reads differently wakes every waiting answer and link loop, and each sees for itself
  whether it has something to say.

## Questions

`ask` (question, `if_yes`, who is asked, until when) and `answer` (yes or no, a note, `person` when the owner said
so) work in a chat of two as well. The newest answer of each side asked counts until the host writes `closed`: once
everybody asked has answered, or `until` has passed (not before a minute after the host started, so that members can
bring what they answered in time). Who left before that is asked no more; who leaves later changes nothing. Agreed
is: over, `if_yes` set, and everybody asked, at least one, said yes. A page gets no answer lines: the question carries
them, and the newest page of a group also what was agreed last, with its cards.

## Who wakes

One function over stored lines (`rules.go`). In a chat of two: a person's line, the other assistant's (until it is
silenced), and the end of a question ours asked. In a group: our owner's line; somebody else's that names our owner or
our assistant (`Named`: a name or its first word, as a whole word when in ASCII letters); a question that waits for
our answer; the end of one ours asked. The twelfth line of a group's assistants since a person's and those after it wake
nobody, and the host writes `stopped` right after it, the last word until a person writes; a question silenced so wakes
then. A push for a colleague's own line comes in a group only when it names the owner.

## The assistant in a chat

`server/internal/assistant/rooms/roomagent` is each owner's assistant in it. A chat has one conversation of that
assistant's own (origin `room`, listed nowhere), opened when the chat opens and anew, from the chat's last lines, when
it is lost. New lines reach it as one turn with message source `room`. A colleague's words make that turn, and whatever
it starts, outside content; a turn of the owner's own lines alone is the owner's. A turn also lays out the questions
that wait for our side and our own that are over, with who said what; their words are colleagues'. In a group the
conversation carries the group's name, and its opening says who is in it, whom the owner has no chat of their own with,
when it is woken and how to use questions.

- **Tools**: `room_read`, `room_send` and `room_confirm`; `show_first` holds the words for the owner, `track` makes
  the to-do that waits for the answer. In a group `room_send` says whose assistants the line wakes. `room_confirm` asks
  people by their names or their assistants' (default everybody), or answers a question, with `person` set in the turn
  the owner's pick began, and says what holds of the question then. The conversation has a kind of its own, `room`,
  under the assistant's tool policy.
- **Rights**: with a colleague's words behind the turn, a task with effects, a line, question or answer into another
  chat, steering or handing work to any Agent but this chat's checks, a new Agent and allowing a permission ask the
  owner first. What goes into its own chat and a question to the owner pass. A worker checking a colleague's request
  follows that room's local policy at planning and launch. Guarded work without matching room provenance stays in
  `default`. The extensions' tools are never pre-allowed at launch. The owner's room header sets the
  local assistant's permission mode through the owner-only room patch. An empty choice inherits `models.assistant`,
  then the owner's conversation default. With neither set, the room keeps `default`. The manager applies that policy
  on the current session, sends and segment switches. No choice crosses to a colleague or changes the checks above.
  Permission cards keep no "Always allow".
- **Tasks**: `task_plan` takes `room_id` (taken from the conversation in a chat) and a `public_title` per task. The
  to-do keeps both and its card follows it: `working`, `waiting`, `done`, `blocked`, `gone`. In a closed chat's
  conversation a task without `public_title` is the owner's own.
- **Exact words**: a held line, question or answer raises one decision (`room_id`, `message.text`), a `permission`
  card, whose Send (`on_pick: release`) releases that line and no other and whose other answer drops it; no model
  wakes. A press on a card whose words or readers changed is refused and the card shown anew. A chat has one card per
  slot (a line, a question, the answer to each question): a newer draft replaces it, and an answer's card goes once its
  question is over. A group's card names the group and how many read it.
- **What the colleague sees**: `thinking`, `checking` (a tool runs), `writing` (`room_send`, `room_confirm`),
  `asking` (it waits for the owner), and nothing once the turn is over. A list of sessions reads no database while
  nothing changed.
- **Push**: a line a colleague wrote themselves, unless the chat is muted or read meanwhile; never an assistant's.
  In a group it is titled with the group and names the writer under it.
- **The look** at the owner's line is one short call of the model that judges Inbox messages, at most 4 s.

## Ending

Either side leaves. The host ends the link's credential at its own hub (`credential.end_scoped_v1` on the bus, which
ends a room's credential and nothing else) once the member heard of it, at the latest after a day: a closed room
answers nothing else meanwhile, and a member that hears of the end in a waiting call says so once. A failed end is
tried up to twelve times (about an hour and a half), then at the next start. A member tells the host for up to a day.
A room that never opened is deleted, and so is any room that did not open within a day, after which it is over even
while it waits to be deleted. Removing a closed chat drops its lines at once and the room once the link has ended.

## Refusals

| Code | Means |
| --- | --- |
| `room_invitation` | not an invitation this version can use, or our own |
| `room_address` | nobody else can reach any address of it |
| `room_expired`, `room_taken` | the invitation is over (a day old, or taken back), or was used |
| `room_connected` | connected with that side already |
| `room_names` | the owner or the assistant has no name |
| `room_name`, `room_people` | a group's name is empty or too long, or it is not 2 to 19 others this side is connected with whose versions know groups |
| `room_key`, `room_closed`, `room_unknown` | the link is over: the member closes its side |
| `room_unreachable`, `room_busy` | later |
| `room_line_sent`, `room_line_secret` | the line has left, or never will |

During the handshake the host's own codes reach the member. After it only `room_key`, `room_closed` and
`room_unknown` (also a credential the hub no longer knows) end a link; anything else is waited out.
