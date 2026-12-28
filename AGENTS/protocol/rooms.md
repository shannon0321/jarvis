# Shared chats between two installations

A room is a chat of two people and their two assistants, each on an installation of their own.
`server/internal/assistant/rooms` owns it and `server/internal/db/roomstore` keeps it. The wire types are in
`server/internal/assistantwire/rooms.go`.

| Word | Means |
| --- | --- |
| side | one person with their assistant: one manager and its database, with a random `side_…` id |
| host | the side that made the invitation; it numbers the lines |
| member | a side that took an invitation |
| link | the member's connection to the host: it calls, the host only answers |
| line | one entry of a room, with an id its writer made: a line that comes twice is the same line |

## What crosses

Only a side's profile (both names, photo, hue, face), lines, one word about what its assistant is at, and
"agreed" or "closed". Everything leaves through one function (`compose`), built from public fields, with every
text of ours past the A2A red line. To-do ids, private titles, computers, sessions, held lines and what was read
never cross. A side speaks only for itself:

- The host takes lines only from the link they came over, writes that side into them and numbers them.
- A member takes numbered lines only from the host: of its own lines only the number, of the others' the whole
  line the first time. A line in our name that we do not know is dropped.
- What the other side sends is bounded before anything keeps it. A kind of line a newer version writes is kept.

## The owner's routes

| Route | Does |
| --- | --- |
| `POST /api/v1/rooms` | makes an invitation from the page's room id, the hub credential it minted and where its hub is reached (`addresses`, `pin`) |
| `POST /api/v1/rooms/join` | takes a colleague's invitation: the handshake |
| `POST /api/v1/rooms/{id}/agree` | the four words are the same |
| `POST /api/v1/rooms/{id}/leave` | refuses the words, takes an invitation back or disconnects; on a closed room removes it |
| `GET /api/v1/rooms/{id}/lines` | the newest lines, or those before a number |
| `POST /api/v1/rooms/{id}/lines` | the owner's line |
| `POST /api/v1/rooms/{id}/lines/{line}` | takes back a line that has not left, or lets it go |
| `PATCH /api/v1/rooms/{id}` | what was read, muted |
| `GET /api/v1/rooms/{id}/photos/{hash}` | a person's photo |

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
carries at most 100 lines or 256 KB each way. `now` expires after 15 s; a host counts a member away after 60 s
without a call, a member counts the host away while its calls fail.

**Budgets.** The member's calls: 100 at once, then 10 a second. Calls without the link's key: 10 at once, then
one a second, taken before anything is read. Over budget answers `room_busy`, which a member waits out without
reading the host as away.

## When lines leave

- The owner's line waits five seconds. The look may keep it (`for_assistant`, `private`) and the red line holds a
  secret for good. A line taken back that may have arrived comes back if the host numbered it.
- The assistant's lines and task cards leave at once; with `show_first` the owner releases the words.
- The host writes `connected` when both agreed, and `stopped` when an assistant wrote six lines since a person's
  last one: the other assistant's lines no longer wake it until a person writes.

## The assistant in a chat

`server/internal/assistant/rooms/roomagent` is each owner's assistant in it. A chat has one conversation of that
assistant's own (origin `room`, listed nowhere), opened when the chat opens and anew, from the chat's last lines, when
it is lost. New lines reach it as one turn with message source `room`. A colleague's words make that turn, and whatever
it starts, outside content; a turn of the owner's own lines alone is the owner's.

- **Tools**: `room_read` and `room_send`; `show_first` holds the words for the owner, `track` makes the to-do that
  waits for the answer. The conversation has a kind of its own, `room`, under the assistant's tool policy.
- **Rights**: with a colleague's words behind the turn, a task with effects, a line into another chat, steering or
  handing work to any Agent but this chat's checks, a new Agent and allowing a permission ask the owner first; the reply
  into its own chat and a question to the owner pass. A task planned so, and one that takes its place, starts its Agent
  in the `default` mode. The extensions' tools are never pre-allowed in a chat's conversation. The conversation runs in the `default`
  permission mode, fixed against settings, picks and mode changes: what its CLI does beyond reading is the owner's
  card, which keeps no "Always allow".
- **Tasks**: `task_plan` takes `room_id` (taken from the conversation in a chat) and a `public_title` per task. The
  to-do keeps both and its card follows it: `working`, `waiting`, `done`, `blocked`, `gone`. In a closed chat's
  conversation a task without `public_title` is the owner's own.
- **Exact words**: a held line raises one decision (`room_id`, `message.text`), a `permission` card, whose Send
  (`on_pick: release`) releases that line and no other and whose other answer drops it; no model wakes. A press on a card whose words or readers
  changed is refused and the card shown anew. A newer draft replaces the card.
- **What the colleague sees**: `thinking`, `checking` (a tool runs), `writing` (`room_send`), `asking` (it waits for
  the owner), and nothing once the turn is over.
- **Push**: a line the colleague wrote themselves, unless the chat is muted or read meanwhile; never an assistant's.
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
| `room_key`, `room_closed`, `room_unknown` | the link is over: the member closes its side |
| `room_unreachable`, `room_busy` | later |
| `room_line_sent`, `room_line_secret` | the line has left, or never will |

During the handshake the host's own codes reach the member. After it only `room_key`, `room_closed` and
`room_unknown` (also a credential the hub no longer knows) end a link; anything else is waited out.
