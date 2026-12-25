# Shared behavior specifications

These pages describe the behavior shared by the Go server and web app. The fixtures live under `spec/fixtures/` in the repository. Both sides read the same JSON files and compare case by case.

**Behavior is defined by the current server implementation and its unit tests.** When a document and the implementation differ, keep the existing behavior and record the difference and its source in the domain reference. To change behavior, update the specification and the fixtures first, then both implementations.

## Directory

Each domain has a reference here and a data directory at `spec/fixtures/<domain>/`.

| Domain | What it pins |
| --- | --- |
| [continuity](continuity.md) | Chat sync: continuous positions, gap filling after a lost batch, history changes, the three paging states, reconnects, fold replacement and expansion |
| [answer](answer.md) | Replies and interactions: how an answer is formed and gated |
| [approval](approval.md) | The approval policy table: for an entry point, an interaction kind and a lock state, the available actions |
| [question-review](question-review.md) | The review step of a question card with several questions |
| [wire](wire.md) | Wire JSON samples that the server decodes |
| [injected](injected.md) | How the server recognizes the messages it injects for the model (task notifications, scheduled tasks, ...) |
| [comments](comments.md) | The `> Comment N` / `Code comment N` / `Element comment N` blocks a message leads with, written and read back by the web app |
| [sync](sync.md) | Stories of one chat on one or more devices (sends, cards, reconnects, hub restarts, wakes, long chats) with faults, checked at every step by Go, the web app and the end-to-end runs |
| [fold-changes](fold-changes.md) | The files a run of work changed, counted by the hub for a fold and by the web app for the same calls unfolded |
| [fold-sources](fold-sources.md) | The web pages a run of work used, read the same two ways |
| [graph-layout](graph-layout.md) | An extension view's `graph`: slots, edges, reading order, fold counts and group frames, written by `scripts/gen/graph_layout.py` and checked by the web app and the hub |
| [input-clip](input-clip.md) | The whole-input bound after the hub's and the runtime SDK's string passes |
| [attention](attention.md) | Persona Link's "Needs you" summary against the web badge |
| [entries](entries.md) | Which of the Assistant's two composer entries (Needs you, In progress) each task, Agent, plan and message card goes to |
| [cockpit](cockpit.md) | One invented day with a row for every state the cockpit's rail draws, read by the web app's tests |
| [waits](waits.md) | One `schedule` call followed from the transcript to 等待中 on the page, each step checked by the side that owns it |
| [todo-view](todo-view.md) | The view the manager works out for each to-do (phase, section, reason, line, asks), held to `schema/wire/todo-view.schema.json` |
| [todo-counts](todo-counts.md) | A To-dos list's counts, its places and the order within each section, with the same schema |
| [todo-rounds](todo-rounds.md) | A to-do's conversation in rounds, its results and what changed since the owner looked |
| [supervision-log](supervision-log.md) | What a to-do's supervision came to: its ledger, the verdicts read from it, the one that stands, and their words on the page |
| [todo-writes](todo-writes.md) | How a to-do's message or answer that carries the owner's words ends: the manager's status and code, the hub's final `todo_send_state` and receipt |
| [todo-push](todo-push.md) | A decision's push: what the manager sends, and the push's category, `mutable-content` and `todo` |
| [provider-import-link](provider-import-link.md) | Provider import links: what the web app builds and what the hub reads |
| [deep-links](deep-links.md) | The route table of `AGENTS/protocol/deep-links.md`: the paths the hub writes and the page each client opens |
| [agent-names](agent-names.md) | What every client calls each coding agent |
| [permission-modes](permission-modes.md) | What every client calls each permission mode, in English and Simplified Chinese |
| [chat-search](chat-search.md) | What chat search and the assistant's chat index find of each item |
| [chat-export](chat-export.md) | A conversation exported as Markdown |
| [session-search](session-search.md) | Ranked runtime-Agent search, query operators and shared local/server matching |
| [session-rows](session-rows.md) | How a sessions query selects, orders and counts the pushed rows, written by the hub's index and read by the web app |
| [side-fold](side-fold.md) | Side sessions folded under their parent's row |
| [inbox](inbox.md) | The inbox list behavior |
| [recents](recents.md) | New Agent's recent setups |
| [forward](forward.md) | Forwarded messages |
| [task-repositories](task-repositories.md) | Repository references of a task, shared by the manager and the web app |
| [screen-video](screen-video.md), [screen-tiers](screen-tiers.md) | The live screen's video wire and quality tiers |
| [file-types](file-types.md) | A `.ts` file's type from its bytes: TypeScript or an MPEG transport stream |
| [review](review.md) | What the node's `git.review` answers (empty fields left out) |

`assistant-launchers`, `launchers` (the launchers of a computer as the web gets them, one of each CLI), `work-reports` and `workspace-naming` hold fixtures without a separate reference. A few files directly under `spec/fixtures/` (`agent-sharing.json`, `repository-remotes.json`) are single-purpose fixtures read by their tests.

See also the [transcript](transcript-testdata.md), [screen](screen-testdata.md) and [AGY](agy-testdata.md)
guides for server-side test data.

## Fixture conventions

- Fixtures live in `spec/fixtures/<domain>/*.json`: UTF-8, two-space indent, a trailing newline, split by topic.
- For each documented domain, keep one reference here with one sentence per rule with its source and the names of the cases that cover it; the JSON structure, defaults, how results are compared, the verification commands and how to add a case.
- Every case has `name`, `description`, `source`, `input` and `expected`. `name` is unique within the domain, in English snake_case; across domains refer to a case as `<domain>/<name>`. `description` is one sentence.
- `source` records a findable origin for the rule: a Go or TypeScript file and function, a unit test, a document section. A case taken straight from an existing unit test adds `from_test`; a boundary case derived from the implementation adds `derived: true` and says how it was checked against the implementation. When a case extends an existing test scenario, keep the test source and say what was added.
- `input` and `expected` are defined by each domain and do not depend on Go or TypeScript runtime types. Keep the order of arrays and the difference between a missing field, `null`, `false` and `0`; any difference that does not affect behavior must be stated in the domain reference.
- Wrap the cases of one topic as `{"version": 1, "cases": [...]}`; a domain that uses another top-level shape says so in its reference. When a format changes, update every consumer, so that no reader silently skips an unknown event or an empty case set.
- All data is made up. Messages, identifiers, paths, addresses and times use plain example values: `/home/user/project` for paths, `example.com` for domains, documentation ranges for IP addresses. Nothing is copied from a real session.
- Where a Go implementation exists, a Go test reads the fixtures; where only the web app implements a rule, a web test reads them. List every assertion that an existing unit test makes and every verification limit that cannot be covered.
- Run `python3 scripts/privacy_check.py --staged` before committing and scan the commit message.

## Adding a case

Consumers discover the JSON of their domain recursively and run each case independently from its own initial state. An event sequence compares state and actions at every step, not only the final result, and never skips a failed step.

To add a case, find the server or web function or unit test it concerns, make up the smallest input and write an explicit expected value. Update the domain's rule index and run the existing implementation against it and the related tests. Never generate the expected value from the implementation under test and accept it as passing.
