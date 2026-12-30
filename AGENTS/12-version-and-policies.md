# Version control and policies

> How work moves through git here, what must never be committed, and the full prohibited and required lists. Read
> this before your first commit in a session and whenever you are unsure whether you may do something. You usually
> arrive from project principle 5 and engineering constraints 11 and 14 of `AGENTS.md`.

---

## The workflow

| Step | Rule |
| --- | --- |
| Trunk | `main`, the only long-lived branch. The repository configured as `origin` is the shared remote. The project this one was forked from (`NOTICE`) is not tracked |
| Your branch | `task/<short-slug>` cut from local `refs/heads/main`, in a worktree of its own. One task per branch |
| While working | Keep commits on your task branch. Hand off the revision and test evidence to the integrator |
| Verify | Follow [Single-Pass Test Ownership](design/agent-harness.md#single-pass-test-ownership) on the build machine (`09`). The integrated commit goes straight to `release-gate.sh --mode fast`, with an optional quick build only for an edited conflict |
| Publish | Push only to `origin`, and only when the owner asks. Releasing, which is fast-forwarding `main`, pushing it and deploying, also requires the owner's request and is one command (`10`). So does deleting branches |
| Afterwards | Once merged, remove the worktree and the branch. Leftover branches and worktrees are clutter the owner has to clean |

There are no claims, hosted CI lanes or releases. Issue numbers in comments and documents belong to the history this
repository began with; anything there that tells you to open or follow one is history.

## Commits

- Conventional Commits in English: `feat(assistant): ...`, `fix(node): ...`, `refactor(web): ...`, `test: ...`,
  `docs: ...`, `chore: ...`. The subject says what changes for a reader of the log; the body says why, and what was
  verified when that is not obvious.
- No attribution or co-author trailers.
- Stage only your task's paths. Never commit generated caches, build output, editor files or anything you did not
  mean to change.
- A commit builds. A commit that knowingly leaves a test red is `wip:` and says which.

## What never enters the repository

The prohibition applies to all tracked content, including code, configuration, tests, fixtures, goldens, comments
and documentation, as well as commit messages and log output.

- Company-specific coupling includes names of specific employers, companies or organizations, internal domains and
  network URLs, private development, release or monitoring platforms, proprietary internal CLIs and toolchains, and
  private business terms, project names and team names.
- Personal coupling includes real names, usernames, email addresses and messages, absolute paths to a person's home
  directory, personal hostnames and local network addresses, machine-specific layouts and hard-coded personal
  workflows. The repository's Git author identity convention applies only to Git identity metadata.
- Private credentials include tokens, passwords, cookies, keys and connection strings that contain credentials.

Use portable interfaces and defaults, local configuration for environment-specific values, and synthetic fixtures
with reserved example domains and placeholder user names (`me`, `alice`).

The privacy check carries no names of its own. Keep yours (employer, internal projects, people) in
`~/.config/persona/private-words.txt`, or a file `PRIVACY_CHECK_WORDLIST` names, never in the repository; with
`PRIVACY_CHECK_REQUIRE_WORDLIST=1` in its environment the check refuses to run without one.

## Pre-commit self-check

1. Review the complete `git diff --cached`, including filenames, and read the entire proposed commit message.
   Check for every kind of coupling and private data listed above, even when automation reports a clean result.
2. Let the [pre-commit hook](../scripts/hooks/pre-commit) run `scripts/privacy_check.py` and
   `scripts/test/check-fast.sh` once for the commit. Both must pass.
3. Resolve every violation before committing. Generalize the implementation, move environment-specific values to
   untracked local configuration, or remove them. Stage the correction and repeat the self-check. Repeat it whenever
   the staged content or proposed message changes, including for amendments.

Enable the repository hooks with `git config core.hooksPath scripts/hooks` once per clone. The `pre-commit` hook
scans the index and runs `check-fast.sh` (which needs Go, Node and `web/node_modules`), `commit-msg` scans only the
proposed message, and `pre-push` scans the outgoing range and, for `main` on the public origin, wants a passing release
gate for that code (`09`). Both the hooks
and the self-check are mandatory.

**Rule.** The public main push needs a full pass or a bounded fast pass with full verification running on
the exact tree. The tested interval must cover the previous remote tip. Shared protocol, migrations, database,
Hub core, lifecycle, gate, toolchain, dependency and concurrency escalations require full verification first.
**Reject** stale, failed or partial evidence and any fast pass outside its tested interval. Optional signed
tags do not grant publication rights or impose a consumer prerequisite.

Never use `--no-verify`, disable a hook, or weaken the scan to get a commit through.

`.gitignore` already covers build outputs: `web/dist/`, `web/node_modules/`,
`server/internal/hub/webdist/*`, generated WebAssembly under `web/public/pake/`, Python caches. If `git status` shows
one of those as new, something was built in the wrong place.

## Falsifiable design rules

Write `Rule + Reject`. Say when to choose an approach, name a realistic alternative it rules out and cite the code
or review that explains why. When an owner override settles a recurring choice, update the guide that owns it.
Keep one-off exceptions out of general rules.

### Harness design and retirement

- **Rule.** Put mechanical action authorization where the runtime can verify and prevent the action before it
  happens. Use credential isolation, platform gates or an interceptor on the execution path. The
  [sandbox boundary test](../server/internal/extension/sandbox/agent_linux_test.go) exercises an actual restriction
  on execution.
- **Reject.** Server-side self-declarations, hardcoded action verbs or approval-reference validators in planning
  payloads (such as `effects`, `acts` or standing-grant tables) for actions the server cannot independently inspect
  or block. An omitted declaration bypasses the check. Reject a post-hoc closeout detour presented as enforcement
  of an action that already ran.

- **Rule.** Before redesigning harness behavior, measure real ledger and transcript outcomes and replay the state
  transitions in isolation against the baseline and a simpler alternative. Follow the
  [measurement rules](09-testing.md#empirical-spikes-and-outcome-measurements). Delete zero-use abstractions and
  their call sites outright. Keep unreferenced database tables in the rollback allowlist for one release after
  their last reader goes and until the Owner approves dropping their data.
  [Migration policy](04-database.md#migrations) · [Rollback table check](../server/internal/db/unused_tables_test.go)
- **Reject.** A redesign based on assumed needs, a replacement defensive layer with no measured use, a parallel
  dead path, or a table drop before the rollback window and Owner approval.

## Prohibited (the complete list)

| No. | You must not |
| --- | --- |
| F1 | put product logic, a product table, a model call or a manager import into `internal/hub` |
| F2 | add a feature as new files in `assistant`, `node` or `hub`; or import a root or a sibling domain from a domain package |
| F3 | add a line to an allowlist, baseline or golden to make a test pass |
| F4 | rename or reuse a route, RPC method, event type, tool name, JSON field, error code, text key in use, table, column or setting key |
| F5 | edit, rename or delete an applied migration, or put a migration in the wrong set |
| F6 | build prompt text in Go string literals outside `internal/prompts`, or write a prompt template in a language other than English |
| F7 | hard-code text a person reads, in any language, instead of using the catalogs; or use a catalog key in a prompt |
| F8 | edit a generated file, a golden, a wire sample or a baseline by hand |
| F9 | call `net.Listen`, package-level `regexp.MustCompile`, or `time.Local` / the machine's zone; start a child before `osproc.ReapInherited` |
| F10 | run a whole big package with plain `go test`, run unrequested whole-module or broad `-race` suites over unchanged modules or verified zero-conflict integrations (beyond what law 5 of `AGENTS.md` and the release gate require), or report a run made without the test database as passing |
| F11 | send a chat message from the web app with a bare `api()` post, write `/api/...` URLs by hand, or use raw `localStorage` for a persisted key |
| F12 | statically import a lazy page from first-screen code, or add first-screen strings without building |
| F13 | read, edit or print the owner's live configuration, data directory or secrets; restart or signal a running service |
| F14 | merge into `main`, deploy, force-push, or delete branches without being asked; open issues or pull requests anywhere |
| F15 | commit company-specific or personal content, or bypass the pre-commit self-check or Git hooks |
| F16 | add a compatibility path, a fallback or an option "in case" without a caller that needs it today |
| F17 | keep code, tests, fixtures, text keys or documents of a feature you removed |
| F18 | add a document, report or plan file that the task did not ask for |
| F19 | invent a baseline, count activity as an outcome or weaken tests or targets after a failure |

## Required (the complete list)

| No. | You must |
| --- | --- |
| M1 | put a new feature in a domain package with one constructor, narrow interfaces it declares, no package state and an injected clock |
| M2 | register routes, node methods, capabilities, scopes and feature flags from the domain's own file |
| M3 | gate every new thing a peer must understand behind a capability or feature flag, and keep working when it is absent |
| M4 | bound request bodies, validate on the node, check the caller's role in the handler |
| M5 | return errors a person reads as `i18n.Err`, with a stable `code` when a client must branch |
| M6 | add text for people to both languages, and delete a key when its last use goes |
| M7 | keep templates under `internal/prompts`, render through a typed function, and regenerate goldens with the documented switch |
| M8 | update a recogniser in the same commit as the injected message it recognises, keeping the legacy shapes |
| M9 | name a migration by its UTC second and make its DDL idempotent and backward compatible |
| M10 | change the Go type, the wire sample and `web/src/lib/types.ts` together when a client-visible shape changes |
| M11 | make new pages and dialogs lazy, use tokens and the components of `src/ui/`, and look at the change in light and dark on a phone and a desktop width |
| M12 | run only the checks assigned to your role under [Single-Pass Test Ownership](design/agent-harness.md#single-pass-test-ownership) |
| M13 | compare every failure with the trunk before calling it yours or not yours, and report results exactly |
| M14 | write code comments, documents, prompts and commit messages in English |
| M15 | update the rule file that owns a pattern when your change alters that pattern (the tables in `AGENTS.md` say which) |
| M16 | leave no branch, worktree, scratch file or build directory behind when the task is done |
| M17 | complete the [pre-commit self-check](#pre-commit-self-check) before every commit |
| M18 | test unknowns before building, measure outcomes and guardrails (`09`) and make [design rules falsifiable](#falsifiable-design-rules) |

## When a rule and the task collide

The owner's request in the conversation outranks these files. If the request needs something a rule forbids, say
which rule and why before you do it; do not quietly bend the rule, and do not quietly drop the request.
