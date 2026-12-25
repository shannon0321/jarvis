# Hub wire schemas

JSON Schemas for the wire shapes of domains the shared fixtures (`spec/fixtures/`) already pin.
Each `<domain>.schema.json` generates the types with `scripts/gen/extension_schema.py`, the same generator and
subset as `AGENTS/contracts/extension.md`; the file's `x-out` names the generated TypeScript (`ts`), Go (`go`) and
JavaScript (`js`) files it wants. JavaScript exports a frozen array of known values per enum, with no types.
A Go file takes the package of the directory it is written to (the generator checks that the files already there
say the same), gets no package doc and names its registry of definitions after the schema (`todoViewDefs`), since it
shares its package with hand-written code. Go is generated only for a schema whose `x-out` names it.

```sh
python3 scripts/gen/extension_schema.py --wire-only  # only schema/wire changed
python3 scripts/gen/extension_schema.py           # when the extension SDK is affected
python3 scripts/gen/extension_schema.py --check   # compare only
python3 scripts/test/test_wire_schema.py          # --check, fixture samples hold to the schema, no hand-written copy
```

| File | Domain | Generated |
| --- | --- | --- |
| `core.schema.json` | Producer shapes derived from Go protocol records, including transcript items and work receipts | `web/src/lib/core-wire.ts` |
| `continuity.schema.json` | Logical input positions, handoffs and decision receipts | `web/src/lib/continuity-wire.ts`, `server/internal/proto/continuity_gen.go` |
| `envelope.schema.json` | Persona-authored message metadata (`spec/fixtures/envelope`) | `web/src/lib/envelope-wire.ts`, `server/internal/proto/envelope_gen.go` |
| `harness-caps.schema.json` | Advertised harness capabilities (`spec/fixtures/harness-caps`) | `web/src/lib/harness-caps-wire.ts`, `server/internal/proto/harnesscaps_gen.go` |
| `recents.schema.json` | `RecentSetup`, New Agent's recent setups (`spec/fixtures/recents`) | `web/src/lib/recents-wire.ts` |
| `request-state.schema.json` | Decision identity and state, interaction routing and resolutions | `web/src/lib/request-state-wire.ts` |
| `session-state.schema.json` | Session summary state, task association, workflow progress and model choice | `web/src/lib/session-state-wire.ts` |
| `transcript.schema.json` | HTTP history, item frames, fragments, live text, turn boundaries and input positions (`spec/fixtures/wire`) | `web/src/lib/transcript-wire.ts` |
| `turn-model.schema.json` | Canonical item and session facets (`spec/fixtures/turn-model`) | `web/src/lib/turn-model-wire.ts`, `server/internal/proto/turnmodel_gen.go` |
| `todo-view.schema.json` | To-dos: a row's view (`TodoSummary`) and its asks (`OwnerAsk`), the list's counts (`TodoCounts`) (`spec/fixtures/todo-view`, `spec/fixtures/todo-counts`); a to-do's conversation in rounds (`TodoTimeline`), its results (`TodoResult`) and what changed since the owner looked (`TodoRecap`) (#10465, `spec/fixtures/todo-rounds`); what its supervision came to (`TodoSupervisionLog`, `spec/fixtures/supervision-log`); what `GET /api/v1/todos/{id}` carries of them beside the row (`TodoItemDetail`); a decision push's `todo` (`TodoDecidePush`, #10465, `spec/fixtures/todo-push`) | `web/src/lib/todo-view-wire.ts`, `server/internal/assistantwire/todo_view_gen.go` |

The wire generator runs `server/internal/proto/wireschema` to derive the core schema.
The producer tests exercise populated and zero values, custom encoders, and optional pointers to nil collections.
A property can be present with a null value. Readers of earlier protocol versions can also encounter missing fields.
Transcript pages reference the core item definition. The Hub adds compact list state to session records.
The session generator combines the state schema with the populated and cleared rows in
`sessions_summary_ownership` to generate `SESSION_SUMMARY_STATE_KEYS`. Only these keys clear on omission
when overlaying a compact update on a retained session.

Every sample a fixture holds for a definition must name exactly the schema's fields, at any depth, and every definition
must be reached by some sample (`test_wire_schema.py`). The Go test (`server/internal/assistantwire/todo_view_gen_test.go`)
writes each sample back through the generated type and compares the JSON values; Go also holds what it writes to the
schema with `server/internal/jsonsubset`, as the tests of the code that builds these values should, since a nil slice or
map writes `null`. A sample writes an optional boolean only when it is true and leaves an empty list or map out, as Go's
`omitempty` does, and a time as Go writes it.

Hand-written copies of a generated type may not return: the test fails when a tracked file declares one of a schema's
names outside its generated files, in every language its `x-out` names. `x-reserved` lists names a later stage will
define, guarded from now on.
