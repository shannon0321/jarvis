# Front-end development

> How the web app in `web/` is built, and the rules that keep it fast and consistent. Read this before you add a
> page, a dialog, a component, a request to the hub, or any style. You usually arrive from core constraint 9 of
> `AGENTS.md`.

---

## Shape of the app

| Piece | Where | Notes |
| --- | --- | --- |
| Client entry | `web/index.html` → `src/main.tsx` → `src/App.tsx` | The import order in `main.tsx` is load-bearing: tokens in the URL are read before `App` |
| Admin pages | `web/admin/index.html` → `src/admin/` | Own router and own `admin-*` text namespaces; served only to allowed sources. Keep admin code and strings inside `src/admin/` |
| Public share viewer | `web/public-share/` | A separate document without React. It may import nothing outside its own allowlist; the build fails otherwise |
| Service worker | `src/sw.ts` | A classic worker with no imports that emit a chunk; never touches `/api` |
| Live screen | `src/screen/` | A branch of `main.tsx` that never loads `App` |
| Development pages | `showcase.html`, `assistant-cards.html`, `html-runtime-lab.html` → `src/showcase/` | Fake data for looking at components. Not shipped |

There is no router, state or test-rendering library. The router (`src/lib/router.ts`), the store
(`src/lib/store.ts`) and the test setup are written here; use them, do not add a library beside them.

## Directories

| Directory | Holds | Imports |
| --- | --- | --- |
| `src/views/<area>/` | Screens and their parts (`PascalCase.tsx`), with hooks only they use | `ui`, `lib`, `i18n` |
| `src/ui/` | Shared presentational components and design-system pieces | `lib`, `i18n` |
| `src/lib/` | Everything that is not visual (`kebab-case.ts`): store, API, router, drafts, formatting, per-feature logic | `i18n` |
| `src/features/<name>/model/` | A feature's model when it is large enough to stand alone | `lib` |
| `src/i18n/` | `t()`, formatters, catalogs | nothing above it |

Imports point downward from `views` through `ui` to `lib`. The dependency check rejects reverse static imports.
Keep reusable interaction and rendering in `ui`. Adapt it to the current conversation, route or feature in `views`.

The production graph must have zero cycles through static runtime imports and re-exports. Use explicit type-only
imports for type references and dynamic imports for lazy loading. The architecture check resolves imports with the
web TypeScript config and checks the client, admin, screen, worker and public-share source, including lazy modules.

| Layer | Forbidden direct static imports |
| --- | --- |
| HTTP and WebSocket transport and its API adapters | UI components and screen, feature or route composition |
| Transcript reducers and projection helpers | Transport, UI components and composition |
| All shared UI, including primitives, media and stream rendering helpers | Transport and composition |

## Conversation boundaries

- Keep `store.ts` as the public interface and event router. `store-state.ts` publishes snapshots and notifies
  selectors. `store-socket.ts` owns connection lifetime and replay. Retire old reads and sockets together on
  credential changes. Apply a resolution and the matching card removal in one published update.
- Decode wire collections at the adapter boundary. The transcript controller
  owns coverage, replay and page ordering. Keep its cursor, the opaque upsert cursor and history generation distinct.
  The hook binds React and disposes the watch. A partial page cannot confirm delivery or replace a complete snapshot.
- Route reads by public conversation address. Compare explicit logical input positions across handoffs. Native
  turn and revision counters can restart. Keep segment namespaces when grouping blocks of one input.
- Classify an input, a tool step or a supervision round in the pure model once. Prefer explicit metadata. Keep
  legacy recognition beside the decoder with shared fixtures. A delivery ID alone says nothing about authorship.
  Use the existing Step and ChatLine unions and exhaustive renderer dispatch. Layout and rendering use the same
  projection. Keep optional panels and recovery actions lazy.
- Navigation and search resolve the final displayed rows, after grouping and visibility. Wait for the page's
  committed projection and mount its actual row. Cancel stale requests on scope changes. Expansion, fold search
  and revision reads share range progress rules while retaining their different completion semantics.
- A distant indexed jump reads a bounded window around the logical sequence. Keep the visible window separate
  from the live tail until the two have proven continuous coverage. Use the live tail for send reconciliation,
  interrupt and completion. While away from it, withhold read receipts and keep live decorations off historical
  rows. Scrolling forward loads adjacent data. An explicit return cancels outstanding navigation.
- Keep composer drafts and attachments scoped to their conversation. Send and retry through Outbox with the
  original operation ID. Reconcile unknown delivery before resending. Interpret structured plan and task
  receipts at the adapter boundary. Bind cards by confirmed identifiers, never by proximity or title.
- Choose a full snapshot, a server summary or a local patch explicitly. Clear omitted fields owned by a server
  projection. Preserve detail outside its scope. Derive row marks and counts from the same published ownership.
  Bind drafts to the question version the owner saw. Apply successful answers even if a later batch fails.
- Show speed in the model pill and choose it in the model panel. A draft uses the selected model's start speeds, and
  a running session uses its own advertised service tiers and acknowledged active speed. Reject borrowing speed
  support from a highlighted row, the model's name or another launcher's catalog.
- Test observable behavior with real wire samples or synthetic events. Exercise out-of-order HTTP and WS, history
  replacement, two segments, optimistic updates and partial failures. Check loading boundaries on the dependency
  graph. Replace tests tied to a file layout during moves while retaining their behavioral coverage.

### Conversation and owner action invariants

1. Render active Agent operations in WorkGroup, including retries and failed results. Associate a call and its
   receipts by stable operation, input, plan or task IDs. Keep the delivery outcome separate from evidence quality.
2. Render the final meaningful reply in Main independently of its source. Fold long source text and the internal
   process. Main draws every supervision wake as its supervision-report card, internal ones too: in progress while the
   round runs, then handled, or interrupted if it was cut off, with the report folded. Never draw the raw input or a
   sending line for one. Elsewhere an internal round may stay out or fold. Source kind, delivery transport, visibility
   and push policy are separate facts.
3. Include an item in Needs you only when a current, authorized owner action has a valid target, stable identity
   and revision. Exclude answered, cancelled, delegated, expired and closed-worker requests. Personal to-dos enter the queue at their
   reminder time. Personal to-dos without a due reminder stay in the task area. The badge and every Needs you group
   count the same actions.
4. Count each operation once, and give each request one place to act. Use a common projection for snapshots, pushes,
   physical history and replay. Dates and display labels can order or describe rows. Use stable IDs for association.
5. Ask `src/lib/conversation-role.ts` what a conversation is. A route, a panel or a cached page names a machine and a
   session and never passes a role along. Every address of one conversation shows the same page, on a cold load too.
   `src/AppConversationEntry.test.tsx` holds each entry to this with the real `ChatView`.

The projection boundary reads old envelopes and normalizes wire values. TimelineRow and OwnerActionRow render
through exhaustive dispatch. Work operation cards take typed data from their model, and the dependency check
protects their boundary from tool-result parsing.

## Pages, dialogs and the first screen

Run `npm run build` to measure startup assets. Only this release build (`--mode release`) writes the Brotli copies
and checks both tiers in `web/src/startup-preload.ts`; `build:development` skips both. The first screen counts the
emitted Brotli copies, using the original size for files served as written. Each language includes only its own startup catalog. The idle tier counts additional
files fetched by `lazyPage` with `idle: true`, once each, at their gzip or uncompressed size.

| Tier | Warn at | Fail above |
| --- | ---: | ---: |
| First screen per language | 615,000 B | 640,000 B |
| Idle | 96,000 B | 128,000 B |

Keep ordinary chat rows, inline media and their decoders synchronous. When growth triggers a warning, look
for heavy libraries and optional features pulled in through static imports. Small size fluctuations do not
justify splitting a renderer or passing a loaded module through state. Keep full-screen viewers, editors,
terminal runtimes and optional apps lazy.

- The assistant's menu and ⌘K list the pages from one place (`useNavPages`, `src/views/SidebarParts.tsx`). Every address is a page of the middle: give
  a new route its case in `Shell` (`src/App.tsx`). What stands in the right column is in the history entry (`src/lib/entry.ts`): `openTask`,
  `openAgent` (`src/lib/handoff.ts`) and `openPanel` (`src/lib/panel.ts`) write it, and `useColumn` reads it. Keep no copy of it: a
  state beside the history is wrong after the next Back or reload.
- A page's header is `PageHead`, a panel's `PanelHeader` (`src/ui/`). They draw the way back, named by the `PageBar` around them, so a page
  has no close button of its own. `src/lib/phone-pages.ts` says what lies under a page.
- What a surface says about tasks comes from the mission (`src/views/cockpit/mission-context.tsx`), never from the store
  directly, so counts cannot differ. A task's state is `useTaskState(id)`, on every surface. `useMission()` draws again
  at every change of any task: read one part of it with `useMissionPart(pick)` where many are on screen, as in the chat.
- A new page is lazy: `lazyPage(() => import("./views/X").then((m) => m.X), { routes: ["x"] })` in `src/App.tsx`.
- A new dialog or popover that opens on a click is `lazyDialog` or `lazyOverlay` (`src/ui/LazyOverlay.tsx`). So is a
  leaf that can come right after the first paint (the attention signals, the notices over the Agents list).
- Whatever loads a chunk stands in a boundary: `PageBoundary` round a page or a column, `PartBoundary` round a card or a
  section, `lazyOverlay` for what a click opens. Chromium keeps a failed import for as long as the page lives, so where a
  chunk did not come they offer a reload, never another try.
- Nothing that stands between the words of a conversation comes after them. A part of it that is lazy is `lazyPage`, never `lazy`: the
  first draw waits for its code (`AwaitedCode`, `ChatTimeline`). What Main is made of besides its transcript is in the page the
  browser keeps of it (`src/lib/feed-cache.ts`), and without one the first draw waits for it as well (`partial`).
- In a chat the cards of questions come with the first question; `InteractionCardSlot` keeps what is asked in place until then.
  The tray over Main brings the code of its cards along (`NeedCard`), so a question is there at its whole height at once.
- Code reachable from `main.tsx` must not statically import a lazy page's module. Add the boundary to `boundaries` in
  `web/scripts/dependency-graph.mjs`; `npm run check:architecture` checks it.
- Strings of a lazy page live in their own text namespace, not one listed in `src/i18n/startup-namespaces.json`.
- Every path goes through `BASE` (`src/lib/base.ts`): the app can be hosted under a sub-path. You never write
  `/api/...` or `/assets/...` by hand.
- An open overlay closes on the browser's Back before the page changes: call `useCloseOnBack(open, onClose)`. A page has its
  own entry instead: `navigate` opens it, `leavePage` goes back to what it was opened from, and `pushInner` (`src/lib/entry.ts`)
  adds an entry inside it. What was open already when the page changed takes no entry: one added then wipes out the page Forward goes to.
- Going back is asynchronous: after `goBack`, `closePanel` or a click on "‹" a test waits for `popstate`, and it leaves an entry of its own
  (`history.pushState(null, "", "/")`) for the next one.
- An address with the device token (`fileDownloadURL`, `imageURL`, `withToken`) is for the page alone. What is copied or
  dragged out goes through `src/lib/leaving-page.ts`, and so does any new way to hand such an address on.

## Data

| Need | Use | Rule |
| --- | --- | --- |
| Read shared state | `useStore(selector)` | The selector's result is compared shallowly: return existing objects or a flat new array, not freshly nested objects |
| Call the hub | `api<T>(path, options)` from `src/lib/api.ts`, wrapped in a function of the feature's `lib` module | Path is relative to `/api/v1`; build path pieces with `enc()` and `sessionPath()`; show failures with `errorText(e)` |
| A list the hub pushes row by row (sessions, to-dos, decisions, pairing requests) | The one copy in `src/lib/rows/`: a store selector, a `SessionList`, `selectSessions(query)`, `useDecisions`, `usePairingRequests` | Work every list, count and badge out of it. Do not read the list again after a push, on a timer or on focus. A request answers only what the rows cannot (words, history, a hub or manager without `rows_v1`). A new kind is a table there and a selector, never a second copy |
| React to pushes | `dispatchFrame` in `store.ts` and domain handlers in `store-*.ts` | Pushes render once per frame. Code that needs the page right after its own request calls `flushPushes()` |
| Send a message | The outbox (`src/lib/outbox.ts`) | Never a bare `api()` post: the bubble shows Sending at once, Processing when the hub has it, and a failed send stays with Retry. An uncertain send is never repeated as a new message |
| Keep something in the browser | `storedValue` / `storeValue` from `src/lib/compatibility.ts` | Not raw `localStorage`: old key names are mirrored there, and a full store gives up kept pages and sent-message lists before any draft. A small choice goes through `keepChoice`, which never throws |
| Types of what the hub sends | Generated `*-wire.ts` for schema-backed fields, normalized client types in `src/lib/types.ts` | Change the Go type, the sample and `types.ts` together (`06`); never edit a generated file |

Validate HTTP responses and pushed frames before publishing them to the store. Deliver the same decoded
batch to transcript and message feedback listeners. Use the owning transcript module for each operation,
including `turn-segments` for grouping and `transcript-items` for page updates. The architecture check
(`web/scripts/dependency-graph.mjs`) rejects chained assertions and casts to `any` in production.

Fold searches pause after 20 pages or 4 MiB of UTF-8 text and tool input. Let in-flight pages settle.
Resume from the next cursor in the same history generation. Replacing the transcript cancels prior reads
even when the history string stays the same. Opening a search hit can read through the end of its range.

A set of pushed rows is unknown until its owner has reported it: keep what is on screen, and take a missing row for
gone only once its set is loaded (`setLoaded`, `computerListed`). A write the hub confirmed stays over its row until the
push that carries it.

The hub's `hello` lists features. Where the store has a path for a hub without a feature, keep it: the page in a
browser can be newer than the hub.

## Design rules

The full reference is `AGENTS/design/DESIGN_SYSTEM.md` and the reasoning is `AGENTS/design/PRINCIPLES.md`; read the
relevant section before you change a screen. The principles in one breath: common tasks work with untouched
settings; advanced options are off by default and live in Settings; every setting that changes behaviour is visible
and reversible, a reversible action offers Undo and an irreversible one asks first; one label means one thing on
every screen; you can show evidence (a screenshot, a test, a command's output) for each rule you claim to meet.
Above them stand the owner's eight questions of taste, at the end of the design system: a change that cannot answer yes
to all eight does not ship.

What you must not break:

1. **Tokens, not literals.** Colours are the role tokens of `src/styles.css` (`bg-surface`, `text-ink-2`,
   `border-line`, `text-accent-ink`), radii `rounded-chip|control|card`, text sizes `text-title|section|reading|card-title|meta|label`.
   No raw hex and no new `text-[13px]` in new code. Do not reformat the `:root {` lines of `styles.css`: a script
   reads them.
2. **One look.** A change to the default look needs the owner's approval, is made in the tokens or the shared
   component, and is recorded in `DESIGN_SYSTEM.md`; there are no parallel styles. You do not restyle what you were
   not asked to change.
3. **A button label stays on one line.** Shorten the words in every language first, then reconsider the control.
4. **One solid primary button per group. Red only for errors and destructive actions.** Requests that wait for the
   owner use neutral surfaces with amber details.
5. **A control is at least 44 by 44** (`touch-hit`), has a spoken label, and never shows state by colour alone.
6. **Text contrast is 4.5:1 in light and dark.** A new text role is added to `src/ui/theme-contrast.test.ts`.
7. **Motion respects reduced motion.** Busy animations carry `busy-motion`; scripted scrolling goes through
   `scrollBehavior()`; expanding uses `Collapse`.
8. **Phones are first-class.** The layout is narrow below 1024 pixels. On a phone, below 768 (`PHONE`), one page fills
   the screen under one row that begins with the way back, and at most one light layer stands over it: a menu, or a
   dialog narrower than 480 pixels. A wider dialog is a page there. Inputs use at least 16 pixel text, safe areas and
   the soft keyboard are respected, nothing depends on hover.
9. **Lists stay put.** Opening or closing something in a chat keeps the tapped row where it was. Tool activity is
   collapsed by default. Primary screens show no raw model ids, paths or session ids.
10. **Words follow the glossary** in `AGENTS/protocol/i18n.md` (Computer, not Machine or Node; Assistant, not manager)
    and every visible string goes through `t()` in both languages (`08`).
11. **A first-screen control is our own.** `Switch`, `UnderlineTabs`, `FloatingSegment`, `Disclosure` and
    `useAnimatedPresence` are plain elements on the pieces of `src/ui/`: `SegmentedTrack`, `arrowKeys`
    (`radio-keys.ts`), `Collapse`, `useExit`. `@ui-sdk` backs only `UiTooltip`, which places itself, in lazy chunks:
    its smallest control costs the first screen 10 KB. Never import it or `UiTooltip` from code the first screen
    loads, and keep `@layer ui-sdk;` at the top of `src/styles.css`.
12. **A focus ring is drawn whole.** Buttons, links and summaries get the one ring of `styles.css`, built from
    `--focus-ring-width`, `--focus-ring-offset` and `--focus-ring-color`; any other focusable takes `focus-ring`. The
    ring follows the control's own radius. A box that clips (any `overflow` but visible, `truncate`, `line-clamp`,
    paint containment) keeps `p-ring` between its edge and the controls that reach it and gives it back with
    `-m-ring`, plus `scroll-p-ring` when it scrolls. A row flush with such an edge rings inward instead
    (`focus-ring-inset`). Text is cut on the text: `truncate` goes on the `<span>` inside a control, never on a box
    around one. `web/e2e/focus-ring-room.mjs` focuses every control of the main views and fails on a cut ring.
13. **A scroller's last line clears its fade, and the dock never covers the chat.** A fade over a scroller's end is
    `ScrollFade` (`h-fade`). The content ends with `pb-fade-end` and the scroller has `scroll-pb-fade-end`, so the
    last line rests above where the fade begins. What sits under a chat (the dock) is the chat's flex sibling, never
    an overlay on it: the chat shrinks as the dock grows, so no measured dock height is needed. No box of the dock
    reaches up into the chat's area, where the chat's positioned fade is painted over it.
    `web/e2e/chat-end-clearance.mjs` measures both.

Use `ui/Select` for a single choice from a list. The architecture check rejects native select elements in production JSX.
Keep editable suggestions in a text field with a datalist.

Use the components of `src/ui/` (`Button`, `IconButton`, `Dialog`, `Menu`, `Switch`, `Segmented`, `StatusMark`,
`SearchField`, `ErrorNotice`, `Collapse`, `toast`) before you write a new one.

## Checking your work

Run web checks and builds only when your diff touches `web/` or shared `spec/`/`schema/` wire contracts (see `09`).
Keep `vitest` scoped to the affected test files rather than running the full web suite unless shared frontend
infrastructure or dependencies changed, or the owner asks for a full run.

```bash
cd web && npm ci --no-audit --no-fund
npx tsc -b            # tests and app (tsconfig.test.json); unused locals and parameters are errors
npm run check:architecture
npx vitest run src/views/<the files you touched>
npm run build         # app types only (tsconfig.app.json), the first-screen budget and the startup text list; needs Go
```

- The architecture check runs in lint, build and the Vitest suite. ESLint itself covers a short file list with six rules.
  Also run `tsc`, the build, and only the source-scan tests relevant to what you changed (catalog, contrast, motion or
  lazy-boundary regressions).
- Node tests load the real Simplified Chinese catalog on first import of i18n. Node tests of admin copy import
  `src/i18n/test-setup.ts` first for the admin namespaces. DOM tests preload both catalogs. Component tests use
  `createRoot` and `act` directly and mock `../lib/store` with `vi.mock`; a DOM test starts with
  `// @vitest-environment jsdom`.
- Look at the change in a browser against made-up data, in light and dark, at 390 and 1440 pixels wide:

```bash
PORT=18760 python3 -I scripts/mock/mock_hub.py                      # any token signs in; MOCK_* variables add scenarios
cd web && PERSONA_HUB_URL=http://127.0.0.1:18760 npx vite --port 5173 --strictPort
```

  `web/e2e/` holds about fifteen browser smoke checks of the core flows (conversation send and receive, task dispatch
  and acceptance, settings, file preview, connection approval); each script's header gives its command.
  Run the one covering the flow you changed. Cover a new view with vitest, not a new script.

## Traps

- A new static import or a new key in a startup namespace can break only `npm run build`.
- Deleting the last use of a text key fails the catalog test until the key is removed from both languages;
  a key used only through a computed name is reported as unused.
- `eslint-disable react-hooks/...` comments are inert: the rules are not enabled. Do not rely on lint for hooks.
- An ancestor with `overflow-hidden` becomes the scroll container that `position: sticky` refers to; use
  `overflow-clip`. A collapsed grid row (`0fr`) still holds focusable elements: add `inert`.
- A positioned box is painted after every in-flow box beside it. Room that a negative margin pushes past a parent's
  edge into a positioned neighbour (a `relative` wrapper with an `absolute` fade, a sticky heading) is painted over.
  So the dock's room for its first row's rings stays inside the dock.
- The focus rule is unlayered: `outline-none` and `focus-visible:outline-*` do nothing to a button or a link, and
  `ring-*` adds a second ring beside the outline. Change a ring through its variables (`focus-ring-inset` sets
  `--focus-ring-offset`), not with outline utilities.
- A focused terminal (xterm) swallows the keys it handles, so a window-level Esc or arrow listener never sees them.
- Do not put a `confirm()` in front of a step that can be undone, such as replacing a draft: do it and offer Undo
  for everything the step dropped.
- A form keeps what the user changed, not the whole form: store the edit with the configuration it was made on and
  re-apply only the changed fields, or Save silently reverts a change made on another device.
- What a control says and what it does come from one condition: when the composer says Working, Interrupt and Esc
  are derived from the same state as that label.
- Vitest stops at start when an installed dependency differs from `package-lock.json`: run `npm ci`.
- Comments in old files compare with the removed iOS and Android apps. They are history; do not add new ones and do
  not treat them as requirements.
