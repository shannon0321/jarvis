# Prompts and agent tools

> How text for models is written, rendered, tested and recognised, and how a tool the assistant can call is defined.
> Read this before you touch `server/internal/prompts`, add or change an MCP tool, or change any text Persona sends
> to a model or types into a conversation. You usually arrive from core constraint 6 of `AGENTS.md`.

---

## Where model-facing text lives

Every prompt, injected notice and tool description is a template under `server/internal/prompts/`. Go code outside
that package never builds prompt text from string literals: it calls a typed render function.

| Piece | Location | Rule |
| --- | --- | --- |
| Template | `prompts/<scene>/<name>.md` | One prompt per file, Go `text/template`, `missingkey=error`. The file's last newline is not part of the prompt |
| Render function | `prompts/<scene>.go`, or a new `prompts/assistant_<topic>.go` | Typed data struct in, string out: `func RenderX(d X) string { return render("scene/name", d) }` |
| Shared parts | `prompts/shared/` | Included with `{{template "shared/name" .}}` |
| Tool description | `prompts/mcp/<scene>/<tool>.md` | A description paragraph, a blank line, a fenced `json` block with the input schema |

A new top-level scene directory must be added to the `//go:embed` list in `prompts/prompts.go`. A render error
panics: a model never receives half a prompt.

- Callers fill data and call the render function. A default wording lives in the template
  (`{{or .Owner "the user"}}`), not in the caller.
- Every template file ends with a newline and is used by some render function; tests fail otherwise. A literal
  `{{` is written `{{"{{"}}`.

## English only

Templates are written in English and contain no branches on language. The owner's language enters in exactly one
way: where the model must answer or write in it, the template prints its name.

```
Write the title in {{lang .Language}}, at most 30 characters.
```

`lang` (`prompts.AnswerLanguage`) prints `Simplified Chinese` or `English`. The guard
`scripts/ci/prompt_language_ratchet.py` (run by `scripts/test/check-fast.sh`) fails on any CJK
character in a template, with an exception for a source marker held in old inbox items. Schedule migration data lives
with the schedule domain and is matched against saved defaults before replacing them with the current English prompt.

Text for a model is never taken from the i18n catalogs, and text for a person is never written into a template (`08`).
MCP descriptions and input schemas are identical for every locale. Where an argument is meant to be read by the
owner, the tool can refer to the owner's language.

## Other people's text inside a prompt

Anything a person or another program wrote (a message, a file name, a title) goes through the template function
`ctx`, which keeps it from closing the `<persona-context>` block it sits in; attribute values go through `attr`. The
caller clips long text (`textfmt.Clip`, `textfmt.OneLine`) before rendering. Treat such text as data in the wording
around it too: say whose words they are.

## Goldens

Rendered prompts are pinned byte for byte in `testdata/prompts/*.golden` of the package that renders them
(`assistant`, `hub`, `node`, `voice`). Keep one golden per scenario. Check reply-language substitutions with explicit
assertions.

| You changed | Then |
| --- | --- |
| A template or its data | `UPDATE_GOLDEN=1 go test ./internal/<package> -run Golden`, and read the diff: it is the review of your prompt change |
| A tool description or schema | `UPDATE_GOLDEN=1 go test ./internal/hub -run TestGoldenMCPTools` (also `extmgr`, `mail` for their tools) |
| Nothing in prompts | The goldens must not change. A golden that moves in a refactor means behaviour moved |

You never edit a golden by hand, and you use placeholder data in them (the privacy scan reads them).

A prompt that makes a judgement (is the task done, should this be delegated, how urgent is this message) has live
cases in `assistant/testdata/judge/`. Before and after you edit one, run its live test against a real model
(`PERSONA_LIVE_AI='{"base_url":"...","api_key_file":"...","model":"..."}' go test -run 'JudgeLive' -v
./internal/assistant`) and compare how many cases pass. The golden shows what you changed; only the live run shows
whether the model still decides well.

## Messages Persona types into a conversation

Some templates produce messages that arrive in a conversation as if typed: task notices, scheduled runs, supervision
digests, relays between conversations, answers to a question asked earlier. The server and the web app must recognise
them later in transcripts, so each has a recogniser in `prompts/injected.go` (and `web/src/lib/injected.ts`), tested by
rendering the template and parsing the result, with shared cases in `spec/fixtures/injected/`.

- If you change the first lines or the marker of such a template, you change its recogniser in the same commit.
- Transcripts written earlier still hold the old shapes, some of them Chinese. The recognisers named `legacy...`
  keep reading those. You do not delete a legacy recogniser to tidy up.

## Agent-to-agent messages

For peer messaging, use the canonical `a2a` envelope (`prompts.RenderA2AMessage`,
`prompts/agents/a2a_message.md`), which names the sending session and tells the recipient how *it* can answer with
`a2a_send`: the tool, or its node's program from a terminal without Persona's MCP tools (the session's `persona_mcp`
harness capability decides). Nothing waits for an answer and nothing is a task: the recipient answers when it judges
it should, and no hook prods it. An `a2a` envelope is the sender's words, never an injected notice. When you add a way
for agents to talk, reuse this envelope and the `a2a_*` tools (`server/internal/assistant/agents`) instead of adding a
parallel channel.

For managed work, follow the [supervision and context rules](design/agent-harness.md).

- **Rule.** Share [peer guidance](../server/internal/prompts/agents/interactive_a2a.md) across harnesses. Prefer
  Persona MCP for collaboration and allow direct shell use when the task involves the CLI itself.
- **Reject.** Turning a delegation preference into a ban on testing, benchmarking or operating agent CLIs.
  See the [rendered guidance test](../server/internal/prompts/a2a_message_test.go).

## Defining a tool

1. Write `prompts/mcp/<scene>/<tool>.md`. The description says what the tool does, when to use it and what comes
   back, in plain sentences; parameter descriptions say what a value means, not its type. Write for a model that has
   never seen Persona.
2. Add the name to the tool list of the conversation kind that gets it (`toolNames` in `assistant/tools.go`, or the
   list of a narrower kind). The MCP server declares its own catalog tool, `persona_call`, from the authorized
   session snapshot. `TestEveryMCPToolIsUsed` fails for a description no Go code names. A tool waits behind
   `persona_call` unless the kind's table in `assistant/sessioncap`, or the owner's tool policy over it, declares
   it up front.
3. Handle it in the domain: decode with `strictParams(name, args, &p)` (unknown fields are refused), return
   `(string, error)`. Results are text for a model: English, short, with the ids it needs for the next call; errors
   say what to do differently, and quote or bracket what somebody wrote, since the record of tool use keeps the rest of
   their first line (`assistant/tooluse`).
4. Regenerate the tool goldens.

When a tool offers native interruption plus an optional follow-up, document the no-message call in its schema and standing instructions. The control-only call must never submit a prompt.

A tool name is a wire name: other versions, stored transcripts and extensions know it. You do not rename a tool; you
add one, or remove a tool whose feature is gone together with every mention of it.

- A connector whose feature is off or unused on an install reports `not_configured`. The assistant lists its core
  tools with a revision tied to their definitions.
- A tool that is deleted is deleted whole: its description file, handler, registration, tests, goldens and every
  mention in a prompt, a skill, a document and the web app go together, and no alias, retired list or "still answered"
  route stays for a conversation that learned the name before.
- A family of tools becomes one with an `action` or a parameter. The one tool dispatches to each implementation
  directly (`assistant/tools.go`), keeps the checks and refusals each had, and refuses a shape that could mean two
  operations rather than guessing. A new action or tool is welcome only by retiring at least as many, and a merged
  tool joins the declared core only on its own use.

Mounted knowledge tools share the definitions under `prompts/mcp/knowledge` with the stdio and HTTP
hosts. Preserve the four direct tools under declaration pressure. Only `knowledge_scan` uses
progressive discovery inside Persona.

## Minimal tool schemas

- **Rule.** Put planner judgment in `prompt` and success criteria in `done_when`. Add a control parameter only when
  execution needs a distinct machine-readable choice. Omit `agent` to start a new Agent and pass a session ID to reuse
  one. Give Main and Supervisor the same parameter semantics and advertise only what each can use. At the wire
  boundary, accept and silently ignore retired fields that have no remaining semantics, while validating current
  inputs. See the [plan decoder tests](../server/internal/assistant/planwire/plandecode/decode_test.go) for the split
  between schema validation and planner context.
- **Reject.** A parameter that repeats a planner instruction, a one-value enum such as `phase` after its paired
  phase is gone, a magic justification like `new: <why>`, a role schema advertising unusable fields, or a refusal
  loop such as `Nothing started` that forces retry turns over a reuse choice the planner can make from visible
  context. Reject breaking an in-flight call solely because it still sends an inert retired field.

## Size is a cost

Every always-loaded instruction and tool description is paid for in every turn of every conversation. Put what only
some turns need behind a skill (`server/internal/assistantskills/builtin/`) or a tool the model can call, state a
rule once, and delete a sentence before you add one.

- **Rule.** Keep standing rules and `done_when` criteria clear and complete, including operative exceptions. Any
  byte, character or item limit on them needs a demonstrated resource boundary and room for ordinary complete input.
  Check that standing rules reach the model intact across launchers using the
  [standing-rule tests](../server/internal/assistant/rules_test.go).
- **Reject.** An arbitrary low limit that makes a valid rule or criterion fail, lose an exception, or require
  cryptic shorthand to fit.
- **Rule.** Every active standing rule goes to every Agent in full, under a heading that names its scope; a
  `dispatch` rule only to whoever hands out work. Words only suggest knowledge pages, never rules.
- **Reject.** Choosing rules by counting words or by the session's earlier work, or adding a field for the reader of a
  plan to fill in so that rules can be chosen.

Count rounds before bytes. A round sends the whole context again, a few hundred thousand tokens for the main
conversation, so a message that asks for an action carries all that the action needs. Leave out what its reader does
not act on, and never cut a part of what it does: it reads the rest first. A stopped worker's last reply therefore goes
whole into the message about it (`prompts.SuperviseRepliesBytes`), with the path of its page: Main sends the owner to a
long one instead of telling it again (`reply_link` in `assistant/supervise_signal.md`). It reads that rule beside the
reply, in `agent_read` too, and not in a description that every request carries. A request for one call to a tool behind
`persona_call` shows the whole call (`assistant/session_rollover_request.md`).

`assistant/rules.md` renders the shared standing rules. The node writes them to `AGENTS.md` and writes
`CLAUDE.md` as a one-line import of that file. While live conversations hold a directory, saved About me notes and
reply-language changes keep disk `AGENTS.md` frozen and reach running conversations through a one-off receipt-backed
notice. Only a conversation with a long context cached holds it (`rulefiles.Cached`): disk files catch up once every
such one has compacted, ended or gone quiet, and for a conversation's next native segment.

Claude Code finds a folder's instruction files and skills by itself only with the project setting source. A launcher
can leave that source out, and it also switches on a repository's settings, hooks and MCP servers, so Persona never
asks for it. Every Claude that Persona runs itself, a guest's excepted, is handed them instead, once on every launcher
(`node/harness/claude/instructions.go`):

| Start in | Instruction files | Skills |
| --- | --- | --- |
| The assistant's directory | That directory with `--add-dir` and the switch that reads an added folder's `CLAUDE.md` (`DirectoryInstructions`) | Its `.claude/skills`, a plugin as it is (`assistantSkillsPlugin`), with `--plugin-dir`; not while a setting, a rule or a policy limits skills, which a plugin's do not follow |
| A folder of the owner's | The same for a folder of Persona's own whose `CLAUDE.md` imports the repository's files, `CLAUDE.md` or else `AGENTS.md` and the `.claude/rules` for every file, from its root down to the folder (`ProjectInstructions`) | An Agent has Persona's (`agent-plugin`); the repository's stay as the launcher has them |

- The repository's own folder is never added: that could let its settings switch something on.
- Claude Code imports nothing from above the folder it works in, so a file there is a link in a folder of its own. What
  such a file imports stays out, but for an `AGENTS.md`. With the owner's `claudeMdExcludes` set, linked files stay out.
- Files outside the repository stay out, above it (as with Codex) or behind a link in it, and so do the rules for some
  files (`paths`) and the files of folders below the start where the launcher leaves the project source out.
- A Claude in a terminal is handed nothing: there it stops at every start to ask the person about an added folder, so it
  has the files only where its launcher keeps the project source.
- What a conversation loaded is what its runtime reports (`SessionFacets.instruction_files`), never what a folder has.

An assistant directory that negotiates instruction sync puts About me after all system and extension instructions
and any track's local `SPACE.md`. The marked block and text appended at EOF are editable. The Node proposes those
edits against the notes version last rendered there. The Manager saves an uncontested proposal as About me, then
the existing receipt and compaction rules apply. A live conversation keeps its legacy layout until its hold releases.
The Node recreates a missing `AGENTS.md` and saves unexpected edits to `AGENTS.md.bak` before restoring the managed
text. Main can send while a refresh reports a conflict. A new Main or automatic continuation may use a
prepared directory when an About me edit conflicts. Preserve both edits and report the conflict on refresh.
Reject starting without a prepared directory or treating a managed-file failure as a notes conflict.
Keep track-only instructions in `SPACE.md` and keep the generated Claude import intact.
Extension instructions require a tool owned by the enabled extension in the main session's Persona MCP catalog.
The first turn of a runtime conversation adds a command mapping
only when gated CLI commands are installed. The model reads the shared memory directory on demand.

Worker and Supervisor rules travel in a hidden `<persona-context kind="conversation-role">` block on the first
task message. Ordinary turns carry recovery, rule notices, view feedback and Main's board of open work (whole or as its
changes, replacing the `[Tasks Watch]` line) only when due. The transcript
recognisers still strip historical snapshots and read historical closeouts.

Standing Knowledge rules carry the complete instruction and its conditions into handouts and
context recovery. Reject byte or count budgets that omit applicable rules or cut their text. The dispatch
and recovery regression in `assistant/knowledge_rules_test.go` checks the full rule at those boundaries.

A compaction, a rollover and an engine switch are one event: the conversation keeps its public id and loses its
context. A store that leaves out what a conversation was already told registers its reset with `continuity.Memory`
(`newContinuity`), never on one delivery path. The records it goes on from have one source and one layout
(`continuity.Domain`, `assistant/recovery_records.md`), whichever message carries them.

`TestLeanBudgets` (`assistant/lean_budget_test.go`) holds shrink-only ceilings for what every request carries: the
standing rules, the tool counts, the role rules an Agent gets with a task, and each conversation kind's eager tools,
measured with a knowledge store mounted. A signal's handling rule travels with the supervision message that carries the signal
(`assistant/supervise_signal.md` and `agents/worker_supervise_signal.md`).

A supervisor Agent lists and runs only its scoped tool profile. A test checks the tool names in its prompts against
that profile. On supervised work, report a question one hop up and answer one hop down. A Supervisor uses
`ask_escalate` to ask Main about a card it retains. Main asks the owner via `decision_request` with the task ID.
Reject instructions to forward a raw card or answer past the current supervisor.

Apply simplicity first when reviewing plans and code or requesting rework. Push for root-cause fixes that
remove unnecessary defensive checks and branches.

A tool description stands alone: what the tool does, when to use it, what each field takes and the mistakes calls
make. A model in another CLI reads no skill, so no description sends it to a skill's file (`TestMCPToolsStandAlone`);
longer procedures, examples and shared workflow guides live in `server/internal/assistant/tooldocs/tool_docs/` and are
served through the read-only MCP tool `tool_info(name, topic?)` across all roles. A rule the code enforces is explained
by its refusal, which says what to do instead.
