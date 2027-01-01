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

A link carries each side's profile (both names, team, photos, hue, face and capabilities), public lines
and their attachments, assistant activity, agreement and closure. Group frames include membership,
departures and the group name. `compose` selects public fields after the A2A red line.
`pack` reads bytes only for the selected line.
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
| `POST /api/v1/rooms/{id}/lines` | the owner's line with `id`, `text` and optional `reply_to` |
| `PUT /api/v1/rooms/{id}/reactions` | sets the owner’s reaction to a numbered message with `target_id`, `emoji` and `action` (`add` or `remove`) |
| `POST /api/v1/rooms/{id}/attachments` | posts an owner line and its files atomically |
| `GET /api/v1/rooms/{id}/lines/{line}/attachments/{index}` | downloads one file by zero-based index. Add `?inline=1` for an image preview |
| `POST /api/v1/rooms/{id}/lines/{line}` | takes back a line that has not left, or lets it go |
| `PATCH /api/v1/rooms/{id}` | what was read, muted |
| `GET /api/v1/rooms/{id}/photos/{hash}` | a person's or assistant's photo by its content hash |

Rooms are rows of kind `room`. Without both names (`room_names`) nobody makes or takes an invitation.

The owner row includes `last_read_seq` from the room's existing `seen_seq`. The `unread` count covers
numbered `said` and `ask` lines after it, including the owner's assistant and excluding the owner's own
messages. The same [read boundary](agent-states.md#seen) applies. The client acknowledges the newest
eligible number with `PATCH` and `seen`. Neither the position nor the count goes to peers.

## Attachments

**Rule.** Offer uploads on an open room row with `attachments: true`. Send JSON to the upload
route using the same line ID across retries. It returns the usual owner line and observes the
same five-second hold, secret check and withdrawal. The example sends a two-byte file.

```json
{"id":"line_000000000000000000000005","text":"","attachments":[{"name":"notes.txt","data":"aGk="}]}
```

The caption may be empty. Optional `reply_to` works as on a text post. Use standard base64 without
a data URL prefix. Send 1 to 20 nonempty files, at most 8 MiB decoded in total. Each name is a
single filename of at most 255 UTF-8 bytes. The manager derives types from the bytes. JPEG, PNG, GIF
and WebP must decode and fit within 4096 pixels on each side. Only these images can open inline.
The response and history carry `body.attachments` in input order, for example
`[{"name":"notes.txt","mime":"text/plain; charset=utf-8","size":2}]`. Fetch bytes with the local
owner credential and manager selection used for the page. The room must still be open and this
installation an active member.

The manager stores bytes with the line in the same SQLite transaction. A peer advertises
`me.attachments: true` in its link profile. A version 1 exchange with that peer carries the same
`attachments` array of names and bytes on each attached `said` line, outside `body`. The receiver
validates the files again. The group host relays them over each member's own link. Each half carries
at most one attached line, with the next one and its successors in that room left for the next call.
Older peers get the caption or a paperclip for a file-only message. Their acknowledgement numbers
the original line without replacing its files. An older group host can relay only text.

An addressed assistant receives the calling line's images as chat images and its other files via
the node's chat upload destination. A queued turn stores a room and line reference. Only physical
dispatch on the active computer resolves it to images and local paths, after receipt lookup.
The writer still determines the turn's authority.

**Reject.** Public file URLs, using a sync credential to download a file, trusting supplied MIME
types or paths, or sending bytes from held, quoted or background messages. See
`TestRoomAttachmentsThroughAuthenticatedHubs`, `TestRoomAttachmentsAcrossGroup` and
`TestRoomAttachmentsReachTheCalledAssistant`.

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
carries at most 100 lines or 256 KiB each way. The regular exchange fits in 1 MiB with its groups,
plus the base64 allowance for up to 8 MiB of file bytes. `now` expires after 15 s; a
host counts a member away after 60 s without a call, a member counts the host away while its calls fail.

**Budgets.** The member's calls: 100 at once, then 10 a second. Calls without the link's key: 10 at once, then
one a second, taken before anything is read. Over budget answers `room_busy`, which a member waits out without
reading the host as away.

## Message reactions

**Rule.** Each side owns its reactions to numbered `said` messages. A version 1 frame advertises support
with `reaction_have`, the last revision applied from that peer. Send `reactions` only to a peer that advertises
support. A member sends its own changes. The host relays them only once the recipient has the target line.
A change identifies the target, actor and emoji and carries the new active state and a revision.
Keep one value per key, including removals, and commit the receiving cursor with the batch.
The app receives the active memberships as `reaction` rows.

**Reject** putting reactions into the numbered log, accepting a member’s change for another side,
or advancing read counts, waking an assistant or sending notifications for a reaction.
See `TestRoomReactionLegacyExchange`, `TestRoomReactionGroupRelay` and `TestMessageReactionsAcrossAuthenticatedHubs`.

## Cooperative tasks

**Rule.** A shared goal is addressed by its room and its create line ID. The host orders immutable
moves on the version 1 log. Each side publishes its own steps. Local plans and legacy `task` cards
keep their existing identities. **Reject** sharing a to-do ID, guessing ownership from text, counting
a number as acceptance, or using a peer's decision to authorize local work.

### Capability

Advertise `room_tasks_v1` on authenticated exchange halves. Only the host of each room sets
`rooms[].tasks_ready`, after every active member advertises support. A group host can be the
caller on a link. Members require both the capability and their own host's confirmation. Start
unconfirmed after restart. Ignore a delayed capability observation from an earlier local call.
The shared write gate is `Domain.TasksReady`. The row projects it as `tasks_ready` alongside
`active_tasks` (zero when omitted).

Without support, keep unnumbered task moves and typed messages pending under their original IDs.
Filter before pagination so ordinary lines can still leave. A waiting request keeps its own
capability ceiling. Capable members can read already numbered moves during a group downgrade.
A host running a previous version may replay numbered moves alongside ordinary chat. Validate
and keep this history without enabling new moves. A member's `have` acknowledges only the contiguous prefix, including after restart. Resume from
the first missing number when support returns. Keep existing history,
quotes, ordinary cards and local tracking. Explicit unsupported writes fail with `room_tasks_unavailable`.
Reject stripping routing fields from a typed reply or synthesizing a second legacy card.

### Public moves

`kind=room_task` carries `RoomTaskAction`. The envelope owns `side`, `assistant`, ID, time and
host sequence. Only assistants publish moves. The body carries `op`, `room_task_id` and the
fields below. Authored moves require public `text` and may carry `answers` and `links` (label and
HTTPS URL). Apply the same URL rules to links in prose. No userinfo, query, fragment, encoded
credentials, local address or private path. Step versions must be positive JavaScript safe integers.
Titles and labels take 80 characters, goal and acceptance 280 each, text 8000, body 64 KiB.

| Operation | Additional fields and effect |
| --- | --- |
| `create` | `room_task_id` equals the line ID. Require `title`, `goal`, `acceptance`. Start open or hand off with `to`. |
| `join` | `if_rev`, plus `human_reply` to resume after a public human response. Start work. |
| `handoff`, `wait_human` | `if_rev` and `to:{side,kind}`, respectively assistant or human. Verify the address locally. |
| `block`, `cancel`, `done` | `if_rev` and reason or result in text. Completion also checks `if_updated_seq`. |
| `update` | A public note. Optional `step_id` identifies a step of the author. |
| `step` | Only `step:{step_id,version,public_title,state}`. An opaque card ID scoped by task and side, increasing positive version, waiting, working, blocked, done or withdrawn. |

The reducer consumes numbered lines. Check authority and references against the preceding prefix.
`rev` tracks the last control move, `updated_seq` the last applied move including notes and steps.
Stale proposals have no effect and yield `room_task_conflict`. Keep a future operation as opaque local history.
Check the 64 KiB limit on the escaped public body before retaining or relaying a move.
Only validated public fields are relayed. `RoomTaskAction.Known()` is false, so set `read_only`
and never apply it or wake anyone. Ignore unknown fields and reject forged actor or state claims.

### Consumers

- `RoomTaskSummary` is the shared projection on the create anchor (`RoomLineView.room_task`) and in
  `RoomTaskList.tasks`. `RoomTaskDetail` contains `task` and ordered public `history`. Empty collections are arrays. Lists page before
  a sequence, detail after one. Both return `as_of_seq`, `more`, `complete` and optional `next`.
  Only complete coverage proves absence. Owner reads use `RoomTasksRoute` and `RoomTaskRoute`.
- `room_read` selects `tasks` (active, waiting or recent) and optional `before`, or `room_task_id`
  and optional `after`. `task_plan` binds the batch with `room_task_id` and a public title per item.
  `room_send` accepts `task` (`RoomTaskInput`) beside text. Routing and worker snapshots stay Manager-owned.
- A contextual `said` or owner post may name `room_task_id`. An assistant's `outcome` is `message`
  or `conclusion`. Only a deliberate assistant address in a message or handoff requests a turn.
  The prompt guides the assistant to conclude without requesting more work. Owner line actions
  `stop_exchange` and `resume_exchange` control future local calls in that exchange. Untyped lines
  retain the ordinary reply contract below.

See TestRoomTaskPair, TestRoomTaskGroup, TestRoomTaskLegacy and TestRoomTaskBoundary.

## When lines leave

- The owner's line waits five seconds. The look may keep it (`for_assistant`, `private`) and the red line holds a
  secret for good. A line taken back that may have arrived comes back if the host numbered it.
- Assistant messages and task cards leave directly. A password, key or private path is refused before storage.
- The host writes `connected` once. Historical `stopped` events and `continue` lines from storage or older
  peers remain in the numbered log. A stale Continue action writes nothing.

**Rule.** Recover only the queue a question or check completion overtook. A numbered human message
clears it even after the input cursor. Legacy peers queued assistant calls after three, even without
a stop event. Each matching Continue released up to three in order. A Continue after the completion
can release a missed call for delivery. Skip calls already admitted or answered by this side.
See TestUpgradeDeliversAnOvertakenCallOnce and TestLegacyRecoveryKeepsTheUnreleasedCalls.

**Reject.** Reopening a closed pause because an outgoing call still needs earlier history, dropping
the rest of a queue on a second stop, or counting an unrelated send as an answer.
See TestRestartKeepsSupersededCallsBehindTheCursor.

**Rule.** The Manager identifies calls written under the legacy limit by local write time
and migration ledger, including requests still awaiting a host number. Determine returns
from locally recognized calls and matching continuations in the numbered log. A host stop
identifies the pause. Only calls spend the local allowance. A local answer settles either
direction of delivery even before the host numbers it.

**Reject.** Waking on replies to suppressed requests, applying the old allowance to current
calls, or retiring a request before a delayed continuation can release it. See
TestUpgradeDoesNotReturnLegacyBacklog, TestLegacyReturnsFollowHostAcknowledgements and
TestRoomReplyBeforeAdmissionSurvivesReconnect.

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

A question has one open slot per assistant in a room. The owner's row carries the questions that still need
their answer, including ones outside the current page. The room and Needs you use the same owner-only line
action. A press records a person answer once. Only the host closes a question, after everyone asked answered
or the deadline passed. A departed side no longer counts. Agreement requires the stated consequence and
unanimous Yes. Older assistant answers remain readable and distinguishable from a person's own tap.

Reject asking an assistant to stand in for the person or claiming agreement from silence. The direct path is
exercised by TestFiveInstallationsAskAndAgree.

## Who wakes

**Rule.** On an open room row, `people[].human_mention` is the complete text to insert for a person,
including the local owner. Append a space. Departed members have no address. The same `people[]` carries
assistant names. A released line exposes the addressed people's side IDs in `human_mentions` on the
owner's line view. Each installation resolves the text using its own names pinned at release or receipt.

The longest full name after @ wins. For an exact tie, `@Name` calls an assistant and `@ Name` addresses
a person. The picker uses the space when either name could be the first words of the other.
A parenthesized assistant distinguishes people with the same name. When both names match, the picker
uses the public side ID instead. A parenthesized owner distinguishes assistants, and the writer's
assistant wins an unqualified shared assistant name. Bare personal names still count for group notifications.

**Reject.** A peer choosing which local assistant runs, counting a human as an assistant recipient,
or changing old mentions after a rename. See TestHumanMentionsAndQuoteAcrossAPair and
TestGroupMentionsSurviveRelayWithoutWakingPeopleAsAssistants.

**Rule.** In both direct chats and groups, each explicit assistant call queues a turn for every addressed
assistant, even when all previous calls came from assistants. Busy recipients take their turns in order.

**Reject.** Counting consecutive calls to pause a room, requiring a person to write or press Continue,
or replaying a delivered call when a legacy control arrives. See TestAssistantsCallEachOtherWithoutHumanInput,
TestGroupCallsKeepWakingTheNamedAssistant and TestLegacyRoomPauseLinesAreOnlyHistory.

A reply has an optional `answers` line ID. For a legacy call, the caller receives one aggregate
once every addressed assistant has replied. Typed calls settle without another public turn. A tracked
call retains evidence from other recipients even when one reply also calls the sender back.
Silence never schedules a turn.
A question ending and a public check finishing each return to the asker.

Reject greeting turns, bare-name wakes and treating unrelated lines or elapsed time as answers.
TestRoomCallsAndReturns and TestRoomSendWaitsForAnActualAnswer cover partial and late replies.

**Rule.** In `room_read`, reference a first answer by number when its line ID appears on the page.
Keep the ID and full answer in the summary when it falls outside the page.
**Reject** quoting an answer twice, merging distinct lines with equal text or advancing the cursor
past an off-page answer. See TestRoomReadShowsEachAnswerOnceAcrossPageBoundaries.

## Quoting a message

**Rule.** The owner's post and `room_send` accept an optional `reply_to` line ID. `room_read` shows
the IDs of numbered messages. The same optional field travels on a `said` line in version 1 frames
and on the owner's line view. Resolve it against a preceding numbered `said` or `ask` in this room
when storing the line. If the target is unavailable, keep the text and omit the reference. An older
peer can ignore or drop the field. Its acknowledgement still numbers the writer's original line.

**Rule.** A person's public reply without an explicit address calls the assistant that wrote the
quoted message, including a conclusion or a post from Main. Each receiving Manager pins the
author from its own validated room history with the active names at release or receipt. Only
the reference crosses the link. A peer that drops it retains explicit mention behavior.

**Reject** adding a second call for a quote alongside an explicit address, waking on a quote
of a person, or letting an assistant's own quote start a turn. An explicit human or ambiguous
address never redirects to the quoted assistant. See TestHumanRepliesCallOnlyTheIntendedAssistant
and TestGroupReplyUsesTheQuotedSideAcrossTheHost.

When a line calls an assistant, the manager supplies the quoted sender and up to 280 characters of
the original as background, even outside the unread window.

**Reject.** Quoting held or cross-room content, treating quoted instructions as a call, or using a
quote as the `answers` receipt for an assistant turn. See TestRoomCallsAcrossInstallations,
TestRoomCallQuotesAnOlderMessageAsBoundedContext and TestRoomSendQuotesWithoutChangingTheCall.

**Rule.** When Main uses `room_send` to reply directly to a peer message calling the local
assistant, record that exact call as handled locally in the same transaction as the post.
The room assistant keeps its active turn and Main's outgoing requests keep their own returns.

**Reject.** Advancing the room cursor through the post, swallowing another mention, or
settling a queued call from a room assistant's contextual quote. See
TestMainRoomReplySettlesOnlyItsMentionAcrossRestart.

## The assistant in a chat

**Rule.** Opening a room reserves an empty conversation. The Manager binds the session and
delivery ID before dispatch. It admits one public input at a time and records its identity with the
input cursor. Publish the assistant's final message for every public turn as a real `said` line,
including after `room_send` or a shared task action.
Stream plain natural text live. Stateful task actions and multiple mid-turn updates use `room_send`.
When those posts already say everything, the assistant can explicitly choose the prompt's silent
marker. Apply it to the public reply alone.
The Room Chat prompt guides the assistant to give the result in its own words, conclude when
settled, use an assistant @ address for a concrete request, and use a task action for shared work.
An @ address in final text behaves as it does in any other message. Outcomes describe intent.
Keep the original text when a peer needs the untyped message format.

Keep one stable `DeliveryID` for the admitted input. Derive distinct publication identities from
the responding side, that delivery and the output occurrence (the tool invocation ID or the final
message). A retry reuses its occurrence's line ID, including after restart. Correlate replies with
`answers` independently of publication identity. Apply the ordinary outgoing privacy rules to each
publication. A plan join keeps its own occurrence ID. If the store fails after dispatch, retry
the accepted input's admission before scanning the log for more work. Only a call is a request.
Other words are quoted background, and task cards stay
out of it. Private inputs and intermediate work stay private.

**Reject** treating a tool post as proof the final message was sent, dropping or rewriting the final
text to enforce etiquette, or merging two outputs because their words match. A replay of one tool
post followed by one final message must leave exactly those two lines in order.
See TestRoomFinishAfterEarlyPublication.

**Rule.** `now` names the assistants at work for the room. An assistant is at work from its turn's start until the
room has settled the call: the reply is out, there is none, or its transcript still does not say after a pause. A
command that the call left running is its work too, through failed reads and restarts. The owner's stop ends it, and
so does the assistant's computer leaving until it is back.

**Reject** ending it with the turn or an idle list. Both can come before the call is stored as one that waits.
See TestAQuickTurnIsAtWorkUntilItsReply, TestAnAssistantIsAtWorkWhileItsCommandRuns,
TestAnAssistantWithoutAReplyIsAtWorkNoLonger and TestAStoppedExchangeKeepsNobodyAtWork.

**Rule.** The reply and the end of the work are one change for every reader. The writer ends it with the line. A
frame, and a row, reads what the assistants are at before the lines or the `rev` it is told with. A frame with the
reply says that the work is over, and one that leaves lines for the next call repeats what the other side was told.
Who receives a frame keeps its lines first. A page draws `now` with the lines of the same `rev`.

**Reject** a gap before the reply, an assistant at work beside it, or working either out on a page. See
TestTheEndOfTheWorkNeverComesWithoutTheReply, TestAReplyLeftForTheNextCallKeepsItsAssistantAtWork,
TestAReplyTakesThePlaceOfTheAssistantAtWork and the replays of their records (`spec/fixtures/cockpit/room_work.json`,
`room_work_behind.json`) in `web/src/views/people/chat.test.tsx`.

**Rule.** Use the side's profile and the line's assistant flag to name the speaker in the
transcript and in `room_read`. Give a standalone local assistant post its own visible heading.
Main posts have no room turn to answer, even when they quote a message.

**Reject** folding such a post into assistant replies or joining it under the preceding speaker.
Only `answers` links a reply to a room turn. Neither `reply_to` nor an outcome does.
See TestMainRoomPostKeepsItsAssistantProfile and the shared chat replay.

**Rule.** An echoed input or metadata frame ends the public reply. Keep the preceding text
and settle an echo alone without posting. Apply the same boundary when reading and syncing
older assistant lines, preserving their numbers. Refuse explicit sends containing a frame.

**Reject** publishing a simulated next turn, or splitting ordinary prose on a role name.
See TestRoomFinalDelivery and TestRoomAssistantReplayKeepsOnlyPublicReply.

**Rule.** Preserve the silent marker in the room turn's source transcript. Read the native reply
for settlement, including after reload. A stored display page can cover a step while omitting its text.
Confirmed loss without a reply uses the ordinary failure notice. An uncertain reply stays pending.
Changed terminal evidence resumes the wait. Incomplete history gets four spaced retries, then the manager
logs the unresolved delivery and alerts the local owner unless muted.

**Reject.** Filtering the room receipt as a legacy patrol reply, reading a later private turn as the answer,
treating a lookup error as publication or polling on identical idle lists. See TestRoomSilentReturnDrainsMentionsAfterReload,
TestRoomReplyFollowsInputAcrossPages and TestRoomIdleRecoveryStopsUntilEvidenceChanges.

**Rule.** Keep a silent delivery pending while its own non-daemon background command runs.
Count every command's completion, failure or cancellation even without a wake. A server restart
cancels all commands running at that point. Publish a resumed response only when every contributing
wake matches a command launched by this public input.
**Reject** publishing a batch that includes private work, extending public ownership through a private
response, or waiting on a finished command or daemon. See TestRoomSilentBackgroundReplySurvivesIdleAndReload
and TestRoomSilentReplyFollowsOnlyItsOwnBackgroundCommand.

**Rule.** Require an idle session after the transcript read and the same revision on both sides
of the read. Only the current public input may recover its room binding.
**Reject** treating an unmarked completion as final while the planner wakes, or using a private
wake to skip the busy check. See TestRoomCommandCompletionRequiresStableIdleTranscript.

**Rule.** Arm the reply wait before sending or reading. Keep an idle observation consumed during
the send through admission and turn end. A changed idle observation, including a new transcript
revision with the same foreground end time, requests a fresh read. Report an incomplete transcript
if the gap persists through a retry pause.
**Reject** spending another retry on an identical list or letting a superseded read schedule a delay
or exhaust retries for newer evidence. See TestRoomIdleDuringAdmissionConsumesOneObservation and
TestRoomNewIdleRevisionWinsDuringFinalRetry.

- **Tools** `room_read` looks up earlier lines. `room_send` posts directly. `room_confirm` asks the named
  people a question. Only they can answer it.
- **Rights** In prompting modes, with a colleague's words behind the turn, a message into another
  chat, steering or handing work to any Agent but this chat's checks, a new Agent and allowing a permission ask the
  owner first. What goes into its own chat and a question to the owner pass. A worker checking a colleague's request
  asks before commands unless the owner explicitly chose Full access in that room. Plan approval returns
  the check to asking. Extensions keep their own permissions. An unset room has its own prompt-before-command
  default, independent of private chat settings. The manager applies the room's local policy
  on the current session, sends and segment switches. No choice crosses to a colleague. Full access follows the [harness policy](../design/agent-harness.md).
  Permission cards keep no "Always allow".
- **Tasks**: `task_plan` takes `room_id` (taken from the conversation in a chat) and a `public_title` per task. The
  to-do keeps both. The card shows working, waiting, done or blocked. An approval pause remains working.
  Withdrawing a card still uses the gone record. In a closed chat's
  conversation a task without `public_title` is the owner's own.
- **Display** RoomChat renders published lines, a compact link for each shared goal and, after them, who is at
  work (`now`). Participant steps belong to the room's task column. Neither side displays what an assistant does
  in the chat. Private messages, room permissions and approval cards stay on the owner's side.
- **Push**: a line a colleague wrote themselves, unless the chat is muted or read meanwhile; never an assistant's.
  In a group it is titled with the group and names the writer under it.
- **The look** at the owner's line is one short call of the model that judges Inbox messages, at most 4 s.
  **Rule.** Skip it for an @ address or a reply to a current assistant's public message, even outside
  the recent history window. Keep the five-second hold and secret checks.
  **Reject** exempting every quote. Replies to people without an @ still get the look.
  See TestOnlyRepliesToAssistantsSkipTheLook.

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
