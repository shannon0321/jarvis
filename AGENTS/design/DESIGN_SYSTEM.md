# Persona design system

Reference for the web app in `web/`, the only client. It describes what the code does; where the two differ, the code
wins. The binding rules are in `AGENTS/07-frontend-development.md` (design rules) and `AGENTS/08-text-and-languages.md`
(text); this document gives the values and patterns behind them. Product reasoning is in `AGENTS/design/PRINCIPLES.md`.
"Principle N" below refers to its numbering.

## Reading route

| You are building | Read |
| --- | --- |
| A list of sessions or pending requests | 3.3, 5.6 |
| A pending request: a question, a plan, a tool approval | 4.5 |
| A button or a row of buttons | 1.2 rule 3, 3.5 |
| A chip, a badge, a count, a state mark | 3.6; principle 4 for what a number counts |
| A card, a dialog or another surface | 3.2 |
| An empty, loading or failed state | 3.8 |
| The butler and the other faces, the app icon or a tab's icon | 3.9 |
| A confirmation or an Undo | 4.3 |
| Words: labels, errors, notifications | 5 |
| A colour, font, radius, size or animation | 2 |
| A field for a secret | 1.2 rule 4 |
| Any UI change | the owner's eight questions and the self-check at the end |

## 1. Sources of truth and rules

### 1.1 Where each thing lives

| Concern | Where |
| --- | --- |
| Tokens, keyframes, utilities | `web/src/styles.css` (hand-written; nothing generates it) |
| Shared components | `web/src/ui/` (`atoms.tsx` holds `Button`, `IconButton`, `Dialog`, `Menu`, `Switch`, `Collapse`, `toast`) |
| Screens | `web/src/views/<area>/` |
| Theme choice | `web/src/views/theme.ts`; `web/index.html` sets the class before first paint |
| Text catalogs | `web/src/i18n/locales/<lang>/<namespace>.json` |

### 1.2 Rules

1. UI code uses tokens: role colours, `rounded-chip|control|card`, `text-title|section|reading|card-title|meta|label`,
   the shadow tokens. A literal pixel value is for lines of 4 px or less and for the few sizes this document names.
2. The product has one look; there are no parallel styles. A change to the default look is allowed when the owner
   approved it, is made in the tokens or the shared component so every screen follows, and is recorded here. Work that
   was not asked to restyle a screen does not; bringing a screen in line with this document is a fix.
3. A button label stays on one line at every width. When it would not fit, in order: (a) shorten the copy in every
   language; (b) ask whether a button is the right control, since long or user-supplied text belongs in a row, a list
   or the body, and a set of actions that does not fit goes into a menu; (c) stack the whole group vertically, primary
   first, each label still on one line, where a label would not fit its share of the row (decided by measured width).
   An owner-decision row on a narrow container puts its text on the full width, its secondary buttons together in one
   row below it and the primary button alone on the last, full-width line; it has no actions menu.
4. Tokens and keys use a secret field, not a plain one (`SECRET_INPUT` in `atoms.tsx`). A key that a secret provider's
   reference can replace uses `KeyField` (`views/settings/`): its **Use a reference** switch sits in the key's own label
   row, and a reference is typed in plain text, never masked. The client never guesses reference mode from an `op://`
   prefix.
5. Documents are English. Visible strings go through the catalogs (5.5).

### 1.3 Enforcement

| Test | What it guards |
| --- | --- |
| `web/src/ui/theme-contrast.test.ts` | 4.5:1 for the text tokens on every background in both schemes; the tints stay pale; error and selection fills stay neutral; bubble, quote and `--danger-wash` text |
| `web/src/lib/busy-motion.test.ts` | every looping busy animation carries `busy-motion` |
| `web/src/ui/quiet-surface-scope.test.ts` | quiet surfaces stay in their scope |
| `web/src/ui/butler/{butler,Butler,app-icons}.test.*`, `lib/main-pose.test.tsx` | the butler's states read without colour, his body stands still, his films keep the beat, his small head is seen moving; he thinks up to a turn's first tool and works to its end; the icon files are his drawing, pixel by pixel |
| `web/src/i18n/catalog.test.ts` | catalog agreement and hard-coded text (`AGENTS/08`) |

Nothing tests hit-area size or spoken labels; check them by hand. Two browser scripts measure what no unit test can:
`web/e2e/focus-ring-room.mjs` focuses every control of the main views and fails when a ring is clipped or painted over,
and `web/e2e/chat-end-clearance.mjs` checks that the chat's last line clears the fade with every kind of dock (2.9,
3.1). Run them when a change touches focus, clipping, the chat's scroller or what sits over the composer.

## 2. Design tokens

Colours are light/dark pairs. The scheme is a `dark` class on the root element (`@custom-variant dark`). The user's
choice is System, Light or Dark (`persona.theme`, `views/theme.ts`); `web/index.html` applies it before first paint and
sets `color-scheme`. A terminal pane can hold one scheme whatever the page's: `[data-terminal-scheme]` redefines the
tokens on that element.

### 2.1 Colour

Roles (`:root` / `.dark` in `styles.css`; each is a Tailwind colour through `@theme inline`, such as `bg-surface`):

| Token | Light / dark | Use |
| --- | --- | --- |
| `--page` | `#faf9f5` / `#1f1e1d` | the page in the middle |
| `--canvas` | `#f4f3ee` / `#1f1e1d` | the columns beside it; a hairline tells them from the page |
| `--side-well`, `--side-hover`, `--side-on` | `#ebe8df`, `#ebe8df`, `#ffffff` / `#191918`, `#2d2c2a`, `#30302e` | in a column: what is let into it and so lies deeper, the search field (`side-well`), a row under the pointer, the entry that is open. Only that one is raised; `--side-well-edge` and `--side-on-edge` are their hairlines. The last is the same in every list; in a menu or a panel, whose ground it would be, it is `--accent-tint` |
| `--plate`, `--veil` | see `styles.css` | a line that has the keyboard, the wash under a row the pointer is on (4.8) |
| `--card`, `--glass` | see `styles.css` | a raised card, a tip's frosted ground |
| `--amber` | `#b46d11` | a mark that means "you" (a state mark, the pill's dot, a decision's edge), 3:1 on every surface; never text, whose colour is `--attention` |
| `--lit`, `--lit-ring`, `--lit-needs*` | from `--hue-blue`, `--amber` | the light a task's line in the chat and its row in the column share under the pointer |
| `--surface` | `#ffffff` / `#30302e` | cards, dialogs, raised controls |
| `--inset` | `#f0eee6` / `#232321` | wells, code blocks, settled bars, list columns |
| `--hover`, `--hover-2` | `#ebe8df`, `#e3e0d6` / `#2d2c2a`, `#383734` | hover and pressed fills |
| `--field` | `#efece4` / `#2c2c29` | chips, input fills |
| `--btn-bg`, `--btn-bg-hover`, `--btn-bg-active` | `#f6f5f0`, `#ebe8df`, `#e3e0d6` / `#363532`, `#403f3b`, `#2b2a28` | a secondary button's face at rest, under the pointer and pressed. In dark it rests a step above `--surface`, so it never sinks into its card; in light it is not the field's colour |
| `--btn-border`, `--btn-border-hover` | `#dcd8cd`, `#c9c4b8` / `#4a4944`, `#5a5852` | the 1 px line of a secondary button (and, at rest, of a segmented thumb) |
| `--seg-thumb-bg` | `#ffffff` / `#393834` | the chosen segment's thumb: a step above the card it stands on |
| `--ink-hover`, `--ink-active` | `#2b2a28`, `#3a3936` / `#e5e4dd`, `#d5d3ca` | the primary button under the pointer and pressed |
| `--ink`, `--ink-2`, `--ink-3` | `#141413`, `#45443f`, `#63625c` / `#f5f4ee`, `#d0cec4`, `#a3a198` | primary, secondary, quiet text; `--ink-2` and `--ink-3` stay 1.5:1 apart |
| `--line`, `--line-strong` | `#e5e2d9`, `#d4d0c5` / `#383733`, `#474641` | hairlines |
| `--accent` | `#c96442` / `#d97757` | the brand's orange: Send, a switch that is on, the focus ring |
| `--accent-ink` | `#9a4022` / `#f0a386` | the same in words: a link, a file or a task that a press opens |
| `--accent-tint` | `#e3e0d6` / `#383734` | selection fill (neutral by design) |
| `--green`, `--orange`, `--red` | `#186f46`, `#9e4812`, `#b5352a` / `#74d89c`, `#f2aa72`, `#f79b92` | positive, extension caution, failure; each is text-safe. `--orange` is not a status colour |
| `--green-tint`, `--orange-tint` | `#e8f3ec`, `#fbf0e6` / `#3dbb7224`, `#d9775724` | pale status tints for compact tags only (never whole cards or banners) |
| `--red-tint` | `#f0eee6` / `#232321` | stays neutral: error fills are not red |
| `--danger-fill` | `#b5352a` both | the danger button |
| `--danger-wash` | `--red` at 12% | the removed lines of a diff; cards and rows never use full-card red or orange washes |
| `--attention` | `#884e0e` / `#f0bd74` | the sole warm attention role for what waits for the owner |
| `--ai` | `#5b47c9` / `#b3aaff` | what the AI runs on its own (workflows) |
| `--tooltip-bg`, `--tooltip-fg`, `--tooltip-muted`, `--tooltip-border` | dark in both schemes | tooltips and toasts |

Text tokens (`--ink`, `--ink-2`, `--ink-3`, `--accent-ink`) keep 4.5:1 on every background token; a new text role is
added to `theme-contrast.test.ts`. Red is for failures and destructive actions only, and neither red nor orange ever
fills a whole card or notice banner: every card and notice stays on neutral `--surface` with a semantic icon and label.

**Black and grey, and orange only in words** (the owner, 2026-12-25). Every ground is neutral: no brown, no cream, no tint, and what is open or
chosen is a lighter grey, never orange (`theme-contrast.test.ts` holds it). A page is flat: plain grounds, crisp hairlines, no gradient and no
shadow for decoration. A state has a colour with one meaning, on a mark or a word, so that a glance finds it (odc_76a3a6b060a9):

| Meaning | Colour |
| --- | --- |
| It can be pressed and leads somewhere: a link, a web address in the owner's own message, a file or a path (in a tool's row and in the card of changed files too), a page a reply used, a task or an Agent that is named in a chat, in code font too | the brand's orange, `--accent-ink` (`text-link`); words that cannot be pressed never have it |
| It is open or chosen | a lighter grey, `--side-on` or `--accent-tint`, and ink; a tick is ink |
| A switch that is on; Send once there is something to send | the brand's orange, `--accent` |
| Needs you | amber `--amber` for marks and `--attention` for words |
| Working | a blue mark (`--status-working`), its words in neutral ink |
| Finished, not opened yet; a computer or a service that is there | `--green` |
| How much of a quota is used | `--green`, amber from 80 %, `--red` from 90 %, number and line alike; at the foot of the sidebar each has its line under the maker's logo and the number, and the dock shows the one nearest its limit |
| Runs by itself, in the background | violet, `--ai` |
| Failed | `--red`, always with an icon and a word |
| Done, waiting on others | quiet ink (`--ink-3`) |

A maker's logo has its maker's colours wherever it is drawn (`AgentMark`, `BrandMark`). `--orange` is a warning and stays apart from the brand's orange by
its icon; extensions use it too.

Other families:

| Group | Tokens |
| --- | --- |
| Agent state | `--status-needs` (= `--amber`), `--status-working` (= `--hue-blue`, cool blue), `--status-waiting` (`--status-working` mixed with `--ink-3`), `--status-unread` (= `--green`), `--status-idle` and `--status-offline` (= `--ink-3`), `--status-error` (= `--red`, gated by the 5-condition rule). They never follow a style |
| Hues, for categories on marks only | `--hue-red`, `-orange`, `-amber`, `-yellow`, `-green`, `-teal`, `-blue`, `-indigo`, `-purple`, `-pink`, `-gray` |
| Permission modes | `--mode-plans` (teal), `--mode-acts` (= `--hue-purple`); full access uses `--red`; none is a state colour |
| Bubbles | `--user-bubble` `#f0eee6` / `#30302e`, `--neutral-bubble` `#ebe8df` / `#2b2b28` |
| Trace and diff | `--tool-ink`, `--tool-rail`, `--thinking-ink`, `--tool-hover`, `--diff-add-fg|bg|word`, `--diff-del-fg|bg|word` |
| Where an agent was opened | `--source-terminal`, `--source-desktop` |
| Token usage | `--usage-input`, `--usage-output`, `--usage-cache-write`, `--usage-cache-read` (checked for colour-blind readers; the legend always writes the numbers) |
| Switch | `--switch-on` `#c96442` / `#d97757`, `--switch-off` translucent stone, `--shadow-knob` |
| Segmented control | `--seg-track`, `--seg-thumb-bg` |
| Image markup | `--mark-red|yellow|green|blue|white|black`, the same in both schemes |

Agent states and their marks (`StatusMark`, `lib/state-labels.ts`, `AGENTS/protocol/agent-states.md`):

| State | Mark | Colour |
| --- | --- | --- |
| Needs you | glowing dot with a ring (`alert`) | `--status-needs` (`--amber`, sole warm emphasis) |
| Working | turning arc | `--status-working` (`--hue-blue`, cool blue) |
| Waiting | clock (`wait`), still | `--status-waiting` (cool blue mixed with `--ink-3`) |
| Unread, Just finished, Finished not opened | plain solid dot | `--status-unread` (`--green`) |
| Seen, including a turn awaiting reply | empty slot with the spoken state | — |
| Ended unexpectedly (red dot) | alert dot (`ended_unexpectedly`) | `--red`, strictly gated by all 5 checks: abnormal stop, open linked to-do, no newer task successor, unviewed, non-restart |
| No turn yet or unknown / Interrupted (demoted) | plain dot / muted second-line text | `--status-idle` / `--ink-3` |
| Offline | hollow ring | `--status-offline` |

**Rule.** Main, room chats, Agents and completed tasks share one unread dot. Viewing the latest result clears it.
**Reject** a permanent completion tick or a green mark on a read row. The same task has the same receipt in every list.
Task views stay in the browser, scoped to the signed-in manager and result revision. A view never answers Ship or Leave.
Progress totals and computer presence describe separate facts.

The shapes differ so a state never rests on colour alone. Cool blue (`--status-working`) keeps active work distinct from
warm `--attention` (Needs you) and `--red` (gated failure). State words come from `stateName` in
`web/src/lib/state-labels.ts`; no screen invents its own. Quick filters and a heading's counts (`StateTally`) show
an Agent that waits with the clock, not as Working. The filters for Needs you, Working and the supervisors
carry no number: the right column counts those, in tasks. Never show red error tallies on folded group
headers or block folder/machine auto-folding because of an ended-unexpectedly session.

### 2.2 Typography

| Token | Size | Use |
| --- | --- | --- |
| `text-title` | 22 px | page titles |
| `text-section` | 16 px | section and dialog titles |
| `text-reading` | 15 px | reading text |
| `text-card-title` | 14 px | card and row titles |
| `text-meta` | 13 px | interface text, meta lines, buttons |
| `text-label` | 12 px | chips, labels, secondary meta |

`text-submeta` is 12 px too and goes once its call sites use `text-label`.

They set the font size only; line height comes from the context. The chat reads at `--chat-body` 15 px and
`--chat-secondary` 14 px, 16 and 15 px on a phone (`text-[length:var(--chat-body)]`); Markdown replies use `.prose-j`
(14 px, line height 1.7). Fonts are `--font-sans` and `--font-mono`; a reply's prose is `--font-serif`, except in
the Chinese interface, which reads in the sans throughout. **Rule.** Keep the document language in sync with the interface.
Use `hanLang` on the visible text of messages, titles and fields, including folded titles and mention mirrors.
Use the current value during composition and the placeholder only while the field is empty. Keep the same
Simplified Chinese faces in prose and code. **Reject** letting a separate quote or emoticon change the language
of Chinese prose (see `web/src/lib/fonts.test.ts`), waiting for blur, relying on font names alone on Android
or changing the page locale, which also changes English numerals (see `web/e2e/chat-column.mjs`).
Older code still has many `text-[Npx]` sizes. Do not add more. On touch screens every input is at least 16 px
so the browser does not zoom (`styles.css`). There is no text-size setting.

### 2.3 Spacing and layout

Spacing is Tailwind's 4 px scale (`--spacing`). Values this document names:

| Value | Where |
| --- | --- |
| `--sidebar-row` 30 px, 44 px on coarse pointers | a row of the left column (`rowClass`, `views/SidebarParts.tsx`), open or folded to the dock |
| 720 px (520–1080) | Main and Agent conversations share one centered column for prose, rich content and the composer. The pane keeps 32 px on each side, 16 px on phones. |
| 372 px (300–560) | the right column with a task until its left edge is dragged, as the sidebar's right one is (284, 240–480; `ColumnResize.tsx`); in a smaller window it gives way first, then the sidebar, never the chat's 440. Under 1280 px (`RAIL_FITS`) it is a 32 px strip, and floats at the right edge once opened |
| 600 px (344 and more) | the right column with a file, Git or a link; under 1024 px it floats, 520 px wide |
| 48 px | the one row over every page, in the middle, in the column and on a phone |
| `--chat-scrollbar-fade` 220 ms | the chat scrollbar's thumb |
| `--spacing-ring` 4 px | room for focus rings in a box that clips (`p-ring`, given back with `-m-ring`; `scroll-p-ring`), 2.9 |
| `--spacing-fade` 36 px | the fade over a scroller's end (`h-fade`, `ScrollFade`) |
| `--spacing-fade-end` 44 px | a scroller's end padding: the fade and 8 px (`pb-fade-end`, `scroll-pb-fade-end`) |

Breakpoints: `xs` 340 px, `sm` 768 px (phone below it: `PHONE`), 64 rem / 1024 px (the shell's side-by-side columns;
`NARROW` below it). The row under the message box goes by the width of its own box instead (3.1). Hover-only behaviour
is also gated on `(hover: none)` and `(pointer: coarse)`.

### 2.4 Radius

| Token | px | Use |
| --- | --- | --- |
| `rounded-chip` | 6 | chips, badges; the focus ring of a control with no radius of its own (2.9) |
| `rounded-control` | 8 | buttons, inputs, code blocks, wells |
| `rounded-card` | 10 | cards, groups |
| `--radius-nav-preview` | 16 | the navigator's preview |

A nested corner is concentric: its radius is the outer one less the room between them, so a thumb in an 8 px track with
2 px of padding is 6 px (`rounded-chip`). The 28 px `Button` (`size="sm"`) is 7 px. Notices, popovers and pills also use
Tailwind's `rounded-xl` and `rounded-full`.

### 2.5 Sizes

- Hit target: 44 px. `touch-hit` adds an invisible 44 px square centred on a control on coarse pointers without
  changing how it looks; `touch-hit-corner` does it for a ✕ in a tile's corner, growing out of the corner and at most
  `--hit-in-x` / `--hit-in-y` (6 px) into the tile. Icon buttons packed 4 px apart take a real 44 px box on coarse
  pointers instead, since centred `touch-hit` squares would overlap.
- `Button` is 32 px tall, 28 px with `size="sm"`. `Switch` is 38 × 22 with an 18 px knob.
- Status marks: dot 7 px (`sm` 6), turning arc 9 px (8), clock 12 px (11), set by `--mark-*` in `styles.css`.
- Icons are 15 px by default (2.3).

### 2.6 Shadow and elevation

`--shadow-hairline` and `--shadow-card` (a 1 px `--line` ring), `--shadow-btn` and `--shadow-inset-field` (an inset
1 px `--line-strong`), `--shadow-raised`, `--shadow-overlay`, `--shadow-nav-preview`, and `--shadow-knob` for the
switch. Static cards use a single hairline; editable fields have a flat inset edge and take the accent on focus;
elevation marks popovers, menus and other floating surfaces. A few inline shadows remain in older code.

**What stands on the page is flat**: a ground of its own and a hairline, no shadow and no lit edge, also the tray of questions (4.8), a receipt and
the entry of a list that is open. A shadow is for what floats over the page: a menu, a dialog, a pill over the chat, a floating column.

### 2.7 Motion

Three durations on one curve, `--ease-out-strong` (`cubic-bezier(0.22, 1, 0.36, 1)`; `EASE` in `atoms.tsx`):
`--dur-touch` 120 ms (the answer to a touch), `--dur-state` 200 ms (a state changes), `--dur-layout` 280 ms (the layout
moves). New entrances and signals of life use a utility:

| Utility | Motion |
| --- | --- |
| `motion-arrive` | something new is here: fade and 4 px rise, `--dur-state` |
| `motion-wait` | a page or a conversation is on its way: its loader shows after 250 ms |

One event is one movement:

1. What opens brings its content with it. The content does not play an entrance of its own inside.
2. What joins a list arrives at once. Its place in the list is never a delay.
3. A loader for a page or a conversation waits (`motion-wait`). The answer to the owner's own action shows at once.
   The first words of a conversation are seen together with the lines and cards between them, 250 ms after them at most.
4. What was not on screen while something went on does not come for its end.
5. No blur behind the palette or a dialog: it covers the whole window and is drawn again on every frame of the way in.
6. A page turns: the new one comes over the old one from the right while that gives way by 24 %, on `--spring-settle`, and Back is the
   same the other way. On a phone that is the screen (`ui/page-turn.ts`), else the right column alone (`ColumnTurn.tsx`), and nothing
   beside it moves. When the middle changes too, both are simply there.

| Where | Value |
| --- | --- |
| Button and icon-button state | `--dur-touch` |
| `Switch` knob | `--dur-press` on `--spring-press` |
| `Segmented` thumb (`--seg-dur`) | 200 ms |
| `Collapse` | `--dur-layout` |
| A line of a list that opens | `--sidebar-fold-open` 220 ms ease-out, `--sidebar-fold-close` 170 ms, same curve |
| Exits (`EXIT_MS` in `ui/atoms/overlay-exit.ts`) | card 150, sheet 210, toast 150, glide 200 ms |
| Reply bar after the pointer leaves | stays 250 ms, fades over 250 ms (`REPLY_BAR_LINGER_MS`, `REPLY_BAR_FADE_MS` in `ui/motion.ts`) |

What has weight moves on a spring, one of these, and nothing else does. A large surface never overshoots; only what is under
40 px may. CSS reads the token and script the same curve from `views/cockpit/motion.ts`; a test holds the two together.

| Spring | Time | For |
| --- | --- | --- |
| `--spring-press` | 190 ms | a press, and what follows the pointer or a finger |
| `--spring-settle` (`DEPTH`) | 440 ms | whatever changes the layout: a list closing up, the right column coming, going or turning, a phone's page |
| `--spring-land` (`LAND`) | 480 ms, 1.5 % over | something small that arrives: an Agent on the dock, its ring turning |

`GLIDE` is the pull-out's own (4.8). Everything else uses the curve above. The layout itself changes once, before anything
moves; what moves is `transform` and `opacity`, and a `clip-path` only where nothing beside it has to keep step, since it is
drawn a frame behind them. Under `prefers-reduced-motion` every animation and transition drops to 1 ms and one iteration,
except an element with `busy-motion` (`lib/busy-motion.ts`): spinners, the working mark and the loader keep turning
at 2.4 s, because frozen would not read as busy. Spinners use `spinStyle`, which turns 100 times per cycle so React's
root listener is not woken every turn, and take their angle from the page's clock, so one that takes another's place goes on
turning. Scripted scrolling goes through `scrollBehavior()` and expanding through
`Collapse`.

### 2.8 Icons

`Icon` in `web/src/ui/icons.tsx` draws one set, by hand, from `web/src/ui/icons/drawings.ts`: a grid of 16 units, round caps and
joins, `currentColor`, default size 15 px. The line runs between 1.75 and 14.25, straight strokes stand on quarter units so that
their edges meet whole pixels, a frame's corner is 2.5 and a small part's 1.25. The size decides the weight, 1.5 px at 16 px and a
little less below, so that an icon is as heavy as the type beside it; no call site sets one. One glyph per meaning; beside text,
size an icon with the text. Decorative marks are hidden from the accessibility tree.

A drawing names the one part of it that does the work. `live` moves that part while the work goes on, on the line that says what is
going on now and nowhere else. A loop moves by `transform` and `opacity` alone, it begins and ends at the drawing at rest, and with
reduced motion the icon stands still and breathes (`web/src/ui/icons/icons.css`, held by `icons.test.tsx`).

Where a task or an Agent stands is `StateGlyph` (`web/src/ui/icons/StateGlyph.tsx`), on the same grid. **A ring is a task, a dot is somebody:
an ink one an Agent, the orange one you.** It is the same dot in every state, and where it is says how it goes: by itself (`idle`), on its way round
(`live`), hanging where the ring is open (`quiet`: begun, and waits), or in the middle (`needs`). A broken ring is a task nobody is on (`next`), a pale
ring with a tick `done`, with a cross `refused` (checked, and it
did not pass), with a dash `undone`, a broken one with a tick `claimed`; a red diamond is `failed`, an empty small ring `away`. With `share` the ring is
filled as far as a task's parts are done. A mark stands still unless it `turns`. A clock (`clock`) is a time, or how long, and before a task or an Agent it says
that it waits (`ui/WorkMark.tsx`); with its bells (`alarm`) it is a check that is set.

`NavIcon` is the same drawing at 18 px, for a place of the app in the sidebar, the dock, a header and ⌘K; its closed shapes take a tone under
the pointer and keep it while the place is open, in ink. The main conversation is a calm, square speech bubble with nothing in it, unlike the round one of
any other (`chat`). A computer is drawn as what it is (`lib/computer-icon.ts`): a server where Linux runs, a laptop, a small box or a screen on a desk.
A folder is one drawing in two states: `<Icon name="folder" open>` tips its front about the edge it shares with the back.

**An icon moves because it is touched, or because what it stands for has changed; never by itself** (`web/src/ui/icons/turn.css`, `IconTurn.tsx`).

- Under the pointer it sets out the way the press will take it and holds there (`--hold`); the press takes it a little on. Only where the way it moves
  says something, only the icon of what is pressed, and never so far that it looks like its other state: after the press the pointer is still on it.
- Where the press changes what it stands for, the same lines travel to the other drawing, on the settling spring: `IconTurn` with `copy-check`, `send-stop`
  or `fold-unfold`. Two drawings are never swapped in sight, nor faded over each other. Pressed again on the way, they turn round where they are.
- What opens in place has `Chevron`: before its words to the right and then down, after them (`from="down"`) down and then up, at the pace of what it opens.
- A button that copies has `icon="copy"` and calls `copyText` in the press itself: its mark is a tick for a moment. A toast says it only where the button
  does not stay in sight. One that loads again has `icon="retry"` and `busy`: a round for the press, on while it loads, and it stops at the top.
- It moves by `transform` and `opacity`. The keyboard's focus changes the colour alone, and with reduced motion the other drawing is simply there.

### 2.9 Focus rings

One ring marks keyboard focus everywhere: an outline `--focus-ring-width` (2 px) wide, `--focus-ring-offset` (1 px)
outside the border, in `--focus-ring-color` (the accent unless a surface sets it, as your own bubble sets `--ink`).
Buttons, links and summaries get it from the unlayered rule in `styles.css`, which no utility can remove; another
focusable (a field's frame, a row with `tabindex`) takes `focus-ring`. The ring follows the control's own radius: a
pill stays a pill, and a control without a radius of its own is rounded to 6 px (the base layer).

A ring reaches 3 px past its control, so it is drawn whole only where nothing clips or covers those 3 px:

- A box that clips its content (any `overflow` but visible, `truncate`, `line-clamp`, paint containment) and holds
  controls that reach its edges keeps `p-ring` (4 px) on those sides and gives it back with `-m-ring`, so nothing
  moves; a box that scrolls adds `scroll-p-ring`, so a control focused at its edge is scrolled in with its ring.
  A full-width row flush with a clipping edge rings inward instead (`focus-ring-inset`).
- A row of the right column rings inward (`.ck-row`). A heading that gets the keyboard as its page comes has no ring: it is no control.
- Text is cut on the text: `truncate` and `line-clamp` go on the `<span>` inside a control, never on a box around one.
- Where one word gives way before the word beside it, its shrink ratio is a million (`YIELDS`, `ComposerBar.tsx`). A thousand still takes a
  few hundredths of a pixel from the other, which then ends in "…" with room to spare.
- Room never crosses into a positioned neighbour (a fade, a sticky heading): that neighbour is painted later, over it.
- `Collapse` clips tightly while it moves and keeps `--spacing-ring` around its content once open.

## 3. Components

Use the design-system component, not a lookalike. Features keep a few local pieces of the same family (`Tag`, `Chip`,
`Pill`, `Segmented` in `views/assistant/parts.tsx`, `views/inbox/InboxParts.tsx`, `views/settings/SettingsParts.tsx`);
a new screen reuses the one beside it.

### 3.1 Chat surfaces

- **Rule.** In Main, Assistant conversations and shared rooms, place a neutral hairline and label above
  the first unread message. When it is above the viewport, the count jumps back to that line in one
  press. Seeing that line and returning to the end marks the thread read. **Reject** covering the header or composer, counting work
  steps, or clearing the boundary on entry. See `views/chat/UnreadBoundary.tsx`.

- On desktop, the resize grips sit in the side margins, leaving 14 px beside the text for selection. Hover or keyboard focus
  reveals a neutral line in the center of each grip. Dragging moves both edges equally.
  Arrow keys adjust the width, Home and End reach its limits, and a double-click or Enter restores 720 px. The choice stays in this
  browser across conversations. A narrower pane only limits what fits on screen. The message navigator stays in the right margin.

- Composer (`views/chat/Composer.tsx`): one text field that grows with the draft, what is attached to it, `+`, and send or stop. Its
  overlays are `ComposerPanel.tsx` (`+` and `@`) and `SlashPalette.tsx` (`/`). They open above whatever the chat keeps over the box
  (the tray, a goal), never across it. From `+` with a mouse on a wide screen and nothing over the box it grows out of the box; on a
  finger's screen it too stands above the box and the row under it, and has a ✕.
- **The row under the box** (`ComposerBar.tsx`) keeps the context ring, model, thinking effort and permission together
  in Main and Agent chats (the owner's ask, 2026-12-27). Only an unsent New Agent draft has computer and directory
  pickers on the left. CLI quota stays at the foot of the sidebar, including in the phone drawer.
- The row stays on one line of 28 px at every width. It is flat, with no frame or ground at rest.
- The 18 px context ring opens Session info in the right column or on its own phone page. Below context usage,
  show the work computer, full working directory and branch when present. Open the computer or project files from
  their values. Long paths wrap and copy in full.
  The arc is blue, orange from 80% or during compaction, and red from 90% or on a mismatch. A broken circle means
  the share is unknown. Its tip and spoken label give token counts and rollover state without a percentage.
  Main starts on Tasks. Task pages have no session status button.
  Session info groups subagents and background tasks once each, with finished work folded and empty groups hidden.
- The permission is the symbol its row in the menu has, an open padlock for Full access.
  Its tip says its name and what it means. Full access is red, and the modes that act or plan by themselves have their own colour.
- In a narrow box, shrink spacing and type to fit. In drafts the directory gives way before the computer.
  A long model name shortens last. Effort and permission stay whole.
- A small chevron marks what can be chosen, and what can only be read has none and quieter ink. The permission has none, nor has anything in a
  narrow box. A clock stands before what waits for the next message.
- Bubbles: the user's own message is `--user-bubble`; a relayed message and a tool's inline detail stay
  `--neutral-bubble`. Replies are unboxed.
- **Rule.** Shared chats show public messages, one-line task links and a dashed frame for the owner's actual
  private messages and decisions. Show shared goals and their participant steps in the task column.
  An assistant at work has a bubble after the messages, in the place and the frame of its next one, with the blue mark
  and the word of all work under way (the owner's asks, 2026-12-30 and 2026-12-31). The reply takes its place in one
  step. It folds away when no more words come. A private question has the same mark in its dashed frame.
  **Reject** saying in either conversation what the assistant does (tool calls, steps, thinking), a bubble for one that
  waits for its owner, or expanding task progress in the message stream. See `web/src/views/people/chat.test.tsx`
  and `around.test.tsx`.
- **Rule.** A shared chat's message is answered under its bubble, or from the card a finger's hold opens.
  **Reject** actions in sight at rest, beside the bubble or on the name's line, a gap that opens on hover,
  and a backdrop that changes the ground. See `web/src/views/people/ChatRows.tsx` and `LineCard.tsx`.
- Reply bar (`ReplyBar.tsx`): only under a finished turn's last words, never under its earlier words or a reply still
  streaming; after the time it says how long the turn worked. The pointer over the reply or keyboard focus shows it, and it lingers
  250 ms. A reply cut short by an error carries a line saying so.
- On a touch screen the chat's last reply alone has copy and ⋯ under it. Any reply that is held is lit, with its menu right under
  it: copy, quote, select (and on an Agent's reply **Hand to Main chat…**), then **More…**, and at its foot when it came, how long it worked and what it used.
- A link to an Agent's own words (`ui/ReplyLink.tsx`), which Main gives instead of telling a long reply again, has a line to
  itself: a card of the receipt family (3.2) with the Agent's glyph and ›. It says what Main calls it, else the Agent's title,
  never an address or an id.
- Changes to the knowledge base stand with the work before the reply (`chat/MemoryRuleReceipt.tsx`). A single rule
  starts open with a bookmark and Undo so the rule in force stays in sight. A knowledge page starts folded with a
  book icon. One downward chevron opens the thin tool rail, where View opens the page even when it has only a title.
  Consecutive changes of one kind fold together. A rule and a page always have separate lines.
- A link stands in the brand's orange with a hairline under it (`text-link`), whatever it leads to: a page, a file, a task or an Agent; without a
  frame or an arrow. A file named in a row of work has the orange too, since the row opens it.
- What the owner is taken to (a search hit, a link to a message, a task's row) is lit in the accent for three seconds: a ring
  around what has a box of its own, a 2 px line down the left of a reply, which has none. A chat opened at a message stays
  out of sight until it stands there, two seconds at most.
- Dividers: `ModelChangeDivider`, `EngineSwitchDivider` and `ModeChangeDivider` are hairlines either side of one line
  of words, `role="separator"`, not controls.
- One line says what goes on, and it is the conversation's last (`LiveWorkLine`, 4.4): the turn at work, a retry, the context
  being compacted, or, once the turn is over, the workflow, subagents or command it left behind. Nothing over the message box
  says it again. With the hub out of reach its mark and its clock stand still. What goes on behind the turn is a control: it
  opens the Background tasks panel, or the card in the chat of a subagent that is not listed there.
- A Persona conversation names no tool and no model id in primary text (5.6).
- The chat's end and its dock: the transcript scrolls in its own box, and the dock (what sits over the composer and
  the composer) is its flex sibling below it, never an overlay, so a taller dock shrinks the chat instead of covering
  it. The transcript fades over its last `h-fade`, and its content ends with `pb-fade-end` (the scroller has
  `scroll-pb-fade-end`): scrolled to the end, the last reply's time and work time rest 8 px above where the fade
  begins. The dock's room for its rows' rings stays inside the dock (2.9).

### 3.2 Cards and surfaces

| Surface | Look |
| --- | --- |
| Card (`CardFrame`) | `rounded-card bg-surface shadow-card`; never filled with red or orange washes (`bg-danger-wash` / `bg-orange-tint`) |
| Inset well / settled bar | `rounded-control bg-inset shadow-hairline` (code, briefs, review checklists); `StreamSettledBar` uses `rounded-card bg-inset shadow-hairline` |
| Notice (`Notice` / `ErrorNotice`) | `rounded-card border border-line bg-surface` (`p-3` card or `px-3 py-2` compact dock bar), three tones: `info` (neutral `info` mark), `attention` (amber `warning` mark), `danger` (red `alertCircle` mark); always paired with explicit next-step actions and optional collapsible details / ✕ (`onDismiss`) |
| `Dialog` | a centred card (440 px default); on a phone a page from 480 px on, else a bottom sheet (`SHEET_QUERY`); focus is trapped and returns to the opener |
| Single choice | `ui/Select` shows the current value and a turning `Chevron` in a `rounded-control` surface. The trigger follows Button heights (32 px, 28 px for `sm`, at least 44 px on touch). Focus stays on it while the shared menu panel presents a listbox, with a tick for the saved value and a highlight for navigation. |
| Popover, menu | `--shadow-overlay`; `Menu` (208 px default) |
| Side panel | `PanelHeader` plus a body, in the right column; opened by hand |

All stream and pending cards belong to three families on the unified `CardFrame` (`ui/StreamCard.tsx`, strictly
`rounded-card bg-surface shadow-card`) sharing one four-part skeleton — **identity row → full wrapping title + reason
(never silently truncated) → collapsible evidence → actions**:

- **Ask cards** (`kind="ask"`): the only card family carrying the warm `--attention` mark (`StatusMark state="needs_you"`).
  Covers every Needs-you shell (`InteractionCardFrame`, `DecisionCards`, `TaskDecision`, `PersonalTaskActionRow`,
  `A2APairingTray`, `TerminalWaitRow` and `TodoActionPanel`). Option lists share the single
  `Choice` row grammar (`views/chat/Choice.tsx`): one mark per option, its digit where a key picks it. Once handled, every Ask card collapses in place into a single-line
  gray `StreamSettledBar` (`✓ You chose “...” · HH:MM`) and never emits a synthetic right-aligned user bubble in the
  chat stream (`lib/card-action-input.ts`). One answered in the tray over Main becomes its receipt there instead (4.8).
- **Receipt cards** (`kind="receipt"`, `AgentLinkCard`, `WorkProcessCard`, `StreamSettledBar`): neutral single-line
  jumpable records without status fills. Work process cards (`ui/WorkProcessCard.tsx`) keep settled dispatches, Agent
  creation, collaboration messages and scheduled follow-ups in their work group; self-healed dispatch retries collapse
  cleanly. Unresolved failures lead the heading. The steps stay in execution order and raw errors open only on request.
- **Notice cards** (`kind="notice"`, `ui/ErrorNotice.tsx` `Notice` / `ErrorNotice`, `FailedTaskRow`, `ModelFallbackCard`,
  `RefusalNotice`, `ContextRestartNotice`, `StoppedAgentLine`, `ListError`): neutral surface with one of three tone
  marks (`info` / `attention` / `danger`) and an explicit next-step action. `ChatTimelinePills` and `ConnectionPill`
  follow the same three tones (`data-notice-tone`).
- **Scheduled wakeups** show the trigger, collapsible work and reply in one transcript row. Unanswered questions
  from the run are actionable in that row.
- **Turn and task summaries**: `CloseoutCard` (a stopped session's own report, with what the hub checked beside each
  claim), `TurnChanges` (changed files of a finished turn), `TaskCard` (a subagent or workflow call), `PlanCard`. A
  status tint never covers a whole card: the status is a mark and a word.

The shell is three columns (4.8): the sidebar, the page and the right column, divided by hairlines. The two at the sides stand on
`--canvas`, whatever they show, and the page between them on `--page`. The right one comes and goes as
one edge, and the page slides after it (`right-column.ts`); with another page it stands at once. Under 64 rem the sidebar is a
drawer and the column floats; on a phone each is a page (3.4). Both keep their ground there.

### 3.3 Lists and rows

- Row height is at least 32 px on desktop, 30 in the left column, and 44 px on touch.
- A section's rows show only while there are three or fewer; from four the section folds to one summary row with its
  count and the one or two facts that need attention. Long lists of records show the first five with **Show all N**.
- **The left column is names, in groups that fold** (`views/agents/AgentList.tsx`). An Agent is one line over the whole width: its
  maker's logo, its mark, its name, and at the end, only while it rests, for how long, or when its usage limit lets it go on. Nothing
  else is drawn on it: the rest is in its tip, and what can be done with it is in its menu. That opens on a right click, under a finger
  that rests on it (`ui/context-menu.ts`), and from a `…` at the row's end. The `…` is there while the pointer or the keyboard is at the row, while the
  menu is open, and on the row that is open. It takes the place of the time, so that nothing in the row moves when it comes; a finger never sees it.
- **An Agent has one menu**, word for word the same from its row and from the title of its conversation (`agentMenuGroups` in `views/AgentMenus.tsx`), in three
  groups: what it is for elsewhere (Reference in Main chat, the message that started it), how it stands in the list (pin, mute), and what becomes of
  it (rename, archive, details). Reference in Main chat puts the Agent over Main's message box, goes there and leaves the keyboard in the box; nothing is sent,
  since what is wanted of it is the owner's to write. There the Agent is its row in small, logo and name (`views/link/AgentRef.tsx`), with a × and no word for what
  it is there; with the message that was sent it stands the same way and is a link to it.
- **There is one way out of the list, Archive.** It closes no Agent, can be taken back at once, and is found again under the `…` over the list. Delete
  stands in the menu only where there is no archive to go to.
- Pinned Agents stand directly under **Agents**, newest pin first. Both views group the remaining Agents, and the
  counts describe those groups. **By folder** (`lib/agent-projects.ts`) each computer has a heading, where
  the Agents are on several, and under it each project: the folder of its main checkout, never a worktree, a branch or an id; the folder
  above follows where two have one name. The computers stand in the hub's order and the projects by name, so that a heading is found where
  it was. **By time** (`lib/agent-times.ts`) stands who is under way, then today, yesterday, the last 7 days and earlier.
- **A heading folds what is under it with one press, and stays as the owner left it**, each view for itself: after a reload, and while
  new Agents come. It says how many stand under it and, folded, marks that one of them asks. A folded group keeps the row of the open
  conversation in sight, and does not open for it. A computer out of reach, the last 7 days and earlier start folded.
- Computer, folder and row are three steps on one left edge, without a strip, a box or an indent, told apart by icon, weight and the room over them. A
  **computer** has its own icon (2.8) at 18 px and a semibold name, 14 px clear of what is over it; on the icon's corner a green dot says that it is there, and a
  hollow one that it is not, with **Offline** and for how long where the number stands. A **folder**, or a time, has a 16 px icon in quiet ink and a name of medium
  weight, 6 px clear; the folder is drawn open while its Agents are shown. The arrow follows the name, so that all icons are in line with the logos of the Agents.
- Over the list stands one quiet line, **Agents**, and at its end Collapse all and, under **+**, a `…` that is always in sight. Its menu has the two views and the archived Agents. No switch
  stands in the column (the owner, 2026-12-25): what is chosen once in a while does not take a line of its own. Between that line and the list there is no
  edge: rows fade where they scroll under (`sidebar-scroll`).
- **An Agent's row stays where it is, whatever the Agent does.** By folder the one started last is first in each folder. In
  sight is who asks, works or goes on by itself, who is open, and who did something within a day (a folder with more than twelve
  in sight keeps the six of these that did something last); the others are one line at the end of their project, **Earlier** and their
  number, and projects with nobody in sight the last line of their computer. By time a row moves only when its Agent starts or comes to
  rest, or a day ends. Nobody leaves or moves while the pointer or the focus is there.
- One chevron button (`FoldAllButton`) is a list's only Collapse all / Expand all and shows the next action. A flat list gets
  no invented heading. A fold is a button with `aria-expanded`; a destination is a link with `aria-current` when selected.
- A row shows its most urgent state once, and one that needs the user is in sight without opening anything. A child or side
  session folded under its parent is never a row or a count of its own; the parent carries its state.
- The work-item row: a source mark with the state mark on its corner; line 1 the title and the time; line 2, only when
  there is one, why it stands still (a quota, an interruption; `lib/row-line.ts`); line 3 optional metadata. A row never
  shows raw model ids, session ids or engine badges, and carries at most one count badge.
- **No list quotes an Agent.** A piece of what it said, reported or asks stands on no row or tip of an Agent or its task, and not
  as the place where a search found it (`views/agent-rows.test.tsx` draws every such surface). The words are in its
  conversation, and a question on the card that takes the answer.
- **An Agent has one name: its title in the sidebar** (`sessionTitle`; by its id, `lib/agent-title.ts`), wherever it is listed
  or linked to. One without a title goes by its folder, an archived one by the title its task has kept.
- Row actions live in a context menu or a row-end ⋯ `Menu`, never a button on every row. Several at once: checkboxes
  with a select-all box.
- One grouping control per list. A thing has one name in every list.
- List controls are four kinds, each looking like itself:

| Control | Decides | Rule |
| --- | --- | --- |
| Scope | which computers or hub | a menu that names what is shown |
| Filter | which states, sources or dimensions show | each active filter is a chip that removes it; Reset clears all |
| Grouping and display | how rows are grouped, sorted, drawn | a grouping control or the ⋯ menu, never a filter chip |
| Navigation entry | opens another page | a row or the sidebar, never chip-shaped |

- A filter hides rows; rows that need the user must stay visible.
- A list keeps no standing search field beside the app's search (⌘K). A row found by what is inside it shows the
  matching sentence in place of its second line.
- To-dos are a read-only progress view. `web/src/lib/todo-place.ts` `placeOf` files every to-do by whose move it is, from
  the manager's view, and `web/src/lib/mission.ts` `missionOf` makes the one record of it that every surface draws: the
  right column, its strip, the chat's anchors and ⌘K. **Needs you** holds only questions the
  owner can answer now. A task with work under way stands in **In flight**, every other open one in **Waiting**, whatever
  for: its row says what for and when it is looked at again (`lib/waits.ts`), and one long past its check says so there. **Done today** also
  lists what was called off or superseded, after what was done and with a dash for its mark. What can wait, what was set
  aside and older work are found in ⌘K.
- **One row for all work** (`views/cockpit/Row.tsx`), in the list of everything and inside a goal: a 16 px mark, the name, and at the
  right edge what neither the mark nor the branch says: when it closed, which task it waits for, how many of a goal's parts are at work.
- **A task that has begun has a second line, always, and it says who has the baton** (`BatonLine.tsx`, `lib/baton.ts`; the owner on 2026-12-25:
  a task that is handed in looked dead). Overview rows omit the curved tree elbow under the status mark so they align cleanly; tree
  connectors live on the task detail page (`UnifiedTree.tsx`, `unified-tree.css`). At its start, lit, whoever has it: the Agent's logo or Main's bubble, the blue arc while they are at it,
  and how they stand: directory · model · level (never execution progress, the owner on 2026-12-25), "Main chat is checking it · 6 min", the question in amber, what it
  waits for. At its end, at half strength, the other of the two, with a tick once it has done its part. When the task is handed on the two trade
  places in one move (`--dur-layout`); the words and the arc leave and come back once they have landed, and nothing else moves.
- **A goal has a dot for each part on its branch** (`PartsStrip`): over is green, at work blue, yours amber, failed red, not begun hollow, in
  this order. Over 36 parts what is over is one green bar by its share. The numbers are in the tip, and beside the dots on the goal's own page.
  Nobody has to work out a fraction. At its end, at half strength as on a part's branch, is who checks its parts: the supervisor Agent on the goal,
  else Main (`goalCheck`, `lib/task-tree.ts`); nothing where nobody checks a part.
- **Only tasks stand in this column, and only they are counted** (the owner, 2026-12-25). An Agent that no open task has, one started by hand
  or from a chat app, is the left column's alone, open or folded (`Mission.agents`). One that goes on after its subtask was closed stands in
  its goal as one node like the others (4.8): the arc, its name, and under it what it runs on and that it goes on after close.
- **A row opens what it names.** For a mouse the branch is a target of its own and goes to whoever has the task, the Agent or the place in Main,
  and the mark of one that asks goes to its question. A finger has the one target. Nothing beside a row says once more that it opens: no arrow,
  no "Details", no menu with one entry.
- **What is under way stands on a ground of its own** (`.ck-ground`): `--rail-tint`, 14 px round, 8 px from the column's edges, flat,
  with a hairline between two rows. So do the parts of a goal that ask or are under way, and who is on a task. The rest is on the
  column itself: what waits in `--ink-2`, reminders and what is over in `--ink-3`. A zone is a heading over its rows
  (`Zone`); a long one shows its first rows and one line for the others.
- **A goal counts each part once** (`countParts`, `lib/mission.ts`): it needs the owner, is at work, waits, or is done. One that was
  called off or taken over is no part any more. A part with parts of its own, a topic, is counted by theirs. A goal has the mark of a part
  that asks, at whatever depth, which leads to that part's question.
- A question is one skeleton whatever asks it (`NeedCard.tsx`): whose it is, the question, its evidence, the options or a
  field, then the actions as verbs. One is open at a time. A shared card gives up its own frame there: the group is it.
- A goal is one row in the list of everything. On its own page its parts stand as the same rows: what asks or failed and what is
  under way, and behind the root's dots what waits and what is over (the task tree below). A part's way back is named after its goal.

### 3.4 Navigation

- The sidebar (`views/Sidebar.tsx`) is the one column on the left: the assistant, search and beside it a new Agent, the main
  conversation, then the Agents (3.3). A row opens its Agent in the middle of the page and is lit while it is there, wherever it
  was opened from. Up and Down go from row to row. The column folds to the dock (`⌘⌥B`) and is a drawer on narrow screens.
- **Nothing stands over a page but one light layer**: a menu, a dialog, the palette. A task opens in the right column, a page and Settings
  in the middle.
- **"‹" and the name of what it leads to is the one way out** (`BackButton`, `ui/PageHead.tsx`), one step at a time: from a file to the task
  it stands on, from a part to its goal, from a task to the list. No bar has a ×. The name of the page has the room first; the label of the
  way back is cut, and gives way to its chevron, before that loses a letter. A page inside a panel has the same one row.
- In the middle there is no way back from 1024 px up, where the sidebar has Main over its Agents. Below it every page but Main has
  "‹ Main chat" after the sidebar's button.
- **On a phone one page fills the screen**, and each of these is one. Back is named after the page under it, which is what the browser's
  Back shows, and the row ends with the way to Main where that lies further down.
- The dock (`SidebarRail.tsx`, 56 px) keeps every icon where the open sidebar has it, 28 px from the window's edge. Under Main
  stand the Agents that ask something, then those at work, each a letter no other has, in its place while it is listed, and last
  the button for a new one. Their ring is no spinner: it takes a quarter turn when the Agent has done something and stands still
  otherwise. Closed and amber it asks, hollow it is out of reach.
- Folding moves no icon (`sidebar-fold.ts`): the words leave, the edge sweeps in and the page slides after it.
- The dock has one tip, which slides from icon to icon and says the name and what is true now. Its icons have no `title`.
- **A conversation's title is the button of its menu** (`views/chat/ConversationTitle.tsx`), Main's and an Agent's, on a phone too.
  The header has no other menu, and beside it one button, the column's. An Agent's menu has first where the conversation works (its files, its
  terminal, find in it) and then what its row's menu has, in the same words and order (3.3); its details are last. Each action is in one place: what it
  runs on and what it may do are under its box (3.1), and what is rarely wanted, and all there is to copy, is in the details. What the hub cannot do is
  left out, and what it would refuse while an answer is on its
  way is disabled and says until when. A phone has no column beside an Agent, so its task is a row there, before its files, and
  its name is changed in the details.
- The count of what needs you is amber, on the tray over Main's message box, on Main's row wherever Main is not on the screen or
  lies under this column (a phone, a drawer), and in the browser tab's title.
- Back on a list, scroll and focus return to the row that was opened.
- The assistant heads the sidebar, and its menu has the pages (`views/AssistantSwitcher.tsx`): the other assistants where there
  are any, then Inbox, Scheduled tasks, Machines, Terminals, those of the extensions and Settings, which ⌘K finds as well. A line
  stands under the name only while the hub or the assistant is out of reach. Another assistant that has something for the owner has
  an amber dot, no number: its own page counts. With several assistants the main conversation's title is the assistant's name.

### 3.5 Buttons and controls

- `Button` tones: `primary` (`bg-ink text-page`), `secondary` (`--btn-bg` with a `--btn-border` line), `quiet` (text,
  fill on hover), `danger` (`--danger-fill`, white text), `accent`. All are flat: no shadow, no lit edge and no filter;
  hover and press are a step of the tone (of opacity on `accent` and `danger`). Words in a button or a segment are
  `leading-tight`, a cut label `leading-snug`; the side with an icon has 2 px less padding. A row's end action is
  `secondary`, not `quiet`, so that it reads as a button beside the row's plain words. Props include `icon`, `busy` (a
  spinner, `aria-busy`), `href` (opens a new tab) and `size="sm"`.
- A group of actions has at most one solid primary button. A recommended choice is outlined and tagged
  (`RecommendedTag`), not a second solid button. Red is for failure and destructive actions only.
- `IconButton` frames a smaller glyph; icon-only controls always have a spoken label.
- A tool approval's buttons are Deny (quiet), Always allow (secondary, only where offered) and Allow (primary).
  High-risk actions offer no "always".
- `Switch` (role `switch`) is the only on/off control: the brand's orange when on (`--switch-on`), a translucent grey track off, a
  white knob with `--shadow-knob`; the focus ring follows the pill and shows on keyboard focus only. Pages never draw
  their own track and knob. Pills that toggle a mode are not switches.
- `Segmented` and `FloatingSegment` have one thumb that slides under the chosen segment (`SegmentedTrack`).
  `UnderlineTabs` draws a line under the choice. `SearchField` is the one search box (`surface` on a page, `inset` in a
  list column); Esc empties a field with text and is spent on that.
- `Menu` shows one state mark per item; long names wrap on touch. A value at a row's end is cut before it takes the label's room,
  and a sentence stands under both.

### 3.6 Chips, badges, marks

- `CountBadge` (`ui/CountBadge.tsx`): tones `needs` (`--attention` on `--field`), `neutral` and `accent`; nothing at
  zero, "99+" past 99, 18 px high (16 px `dense`); the exact number is spoken unless the host's label already says it.
- `StatusMark` is the one place an agent's state is drawn; `StateTally` is a folded group's tally.
- `AgentMark`, `BrandMark`, `AssistantAvatar` (a rounded square with the name's first letter).
- **Shape tells who.** A person is a circle (a photo, else two letters of their name), an assistant a rounded square (`ASSISTANT_SHAPE`, 26 %),
  whatever it wears: one of the eight faces, a monogram, an uploaded picture, 团子. The two of one installation are on one colour, the
  owner's `hue` (`ui/Faces.tsx`). An assistant named beside colleagues says whose it is. Offline, its eyes are shut.
  An agent named by its kind reads the same everywhere (`spec/fixtures/agent-names/names.json`). Permission mode names
  come from `spec/fixtures/permission-modes/names.json`.
- Chips are text-only and read as their text.

### 3.7 Code blocks, inline code and quotes in replies

| Piece | Look and behaviour |
| --- | --- |
| Code block | a title bar with the fence's language and Copy, then the code in the mono face on `--inset`, scrolling sideways (`ui/ReplyBlocks.tsx`, `ui/Markdown.tsx`) |
| Inline code | no background or border; mono at 0.94 em in an ink a step quieter than the body; a click copies it (`copyInlineCode`), except inside a link, where it follows the link |
| Quote | a neutral bar (`--line-strong`) down its left, no card; longer than about four lines it folds (`ReplyQuote`); a reply still being written never folds |

### 3.8 Empty, loading and error states

| Case | Component |
| --- | --- |
| Loading | `Loading` (a spinner and a shimmering label, `role="status"`); `Spinner` inside a busy button |
| List read failure | `ListError`: compact `Notice` (`tone="danger"`, `role="alert"`) saying what could not be read, with **Retry**, in place of the rows. A failed read never leaves a list blank or on Loading |
| A short server-driven process | `Steps`: one line per step, the current one with a spinner and `aria-current="step"`, done ones ticked, a stop crossed. The step comes from what the hub pushes, never a local timer |
| Chat / dock notices | Unified three-tone `Notice` (`info` / `attention` / `danger`) and `ErrorNotice` (`danger` default); `ModelFallbackCard`, `RefusalNotice`, `ContextRestartNotice`, `StoppedAgentLine` all share it |
| Connection & timeline pills | `ConnectionPill` and `ChatTimelinePills` (`EarlierFailure`) map phases to the same three tones with explicit recovery actions (`Reconnect now`, `Retry`) |
| Offline assistant | `OfflineState` replaces a merged list's empty state |

The error the chat stopped on is the banner over the composer with its actions (Retry, Fix it, Edit last message) and a
✕ (`role="status"`); an older error is the same card as a record in the chat, without those actions. While a model
request is retrying, the live line says the plain reason and the attempt count instead, never what the service wrote.

There is no shared empty-state component outside the admin app; an empty state says what is missing and what to do
next in one or two lines.

Toasts (`toast(text, tone, action?)`): one stack of at most three; 2.8 s, 5.2 s for an error, 6 s with an action; a
mouse pointer or focus on one holds its time. At every width they sit in the part a soft keyboard leaves visible, 4 px
over the dock or an open sheet's footer (`--toast-lift`, `ui/toast-lift.tsx`).

### 3.9 The butler and the other faces

The product's own face is a butler in pixels (the owner's choice of 2026-12-25, `odc_0173e1cfb9dd`): black coat, white shirt, and a bow tie that
is his one sign and the only orange on him. The owner can give the assistant one of seven more pixel faces instead (`ui/assistant-faces.ts`,
sixteen pixels, told apart by outline first); nothing else is drawn in pixels, and whatever stands round them is calm lines, flat ground and
letters. A face is not an icon: a row, a button or a task has a mark of 2.8, and Main's row its bubble.

| Where | Drawing | Size |
| --- | --- | --- |
| The head of the left column, the dock, a phone's bar; an exported picture | the head, 16 pixels | 32; 16 |
| An empty Main | the figure from the waist up, 24 pixels | 72 |
| His own page (`/assistant`) | the figure on a tile of 128, on its lower edge (another look is as large, so that nothing moves when one is chosen); his five states below | 96; 48 |
| The Names and welcome pages, the lines a colleague reads | a photo cropped to a rounded square, or the butler or one of seven faces on the owner's hue | 64; 32 |
| The app icon, the sign-in page | the figure rising from the lower edge of `#1f1e1d`, four fifths of it, in both themes | |
| A browser's tab | the head, light and dark; with the letter while something waits (the count stands in the title; a badge would hide his face) | 16 and 32 |

- **Whole pixels only.** Both sizes are drawn by hand (`web/src/ui/butler/butler-figure.ts`), and `Pixels` shows a drawing at the largest whole number of the
  screen's pixels that fits, at any zoom. Give him a multiple of his 16 or 24 pixels; between two of them he is smaller, never soft.
- His colours are his own (`butler.css`): neutral black, ivory, one step of grey, the orange. On a dark ground a rim of light parts him from it,
  on a light one a line of shade. The pixels that tell a state have the page's colour for it.
- A state is a pose, told by its still picture and without colour (`FILMS`, `HEADS`):

| State | Pose | Moves |
| --- | --- | --- |
| Idle | looks at you | blinks once in 6 s |
| Thinking | head a pixel aside, eyes up, three dots over him | one, two, three dots in a beat of 1.5 s; the small head goes aside with the second one |
| Working | eyes down, both gloves on the desk, its lamps blue | types for two thirds of a beat |
| Needs you | an amber letter on a tray, held out | lifts it three times, then holds it |
| Offline | eyes shut, a z, grey all over | nothing |

- He moves like a film (`PixelFilm`): whole pictures, an eighth of a second or longer, on the page's clock, with no motion between two of them.
  His body stays where it stands. On his own page and at the head of the column, the dock and a phone's bar he does what Main does (`useMainPose`). The
  small head moves while Main thinks or works, as the figure does (the owner, 2026-12-25), and stands in the other states: nothing loops there while
  nothing is under way. With reduced motion he is the still picture everywhere.
- **He thinks until Main's turn calls its first tool, and works from there until the turn is over** (the owner, 2026-12-25): also while Main reasons over
  what a tool said, and while it writes the answer. A turn of words alone is thinking. Most calls are over within a second and rows are samples, so Main's
  open chat tells him of a call, and Main's row does on every other page (`lib/main-pose.ts`). The word on his own page is that of his pose.
- What moves at 32 px has to be more than a pixel: there a dot is 2 px of the page, and ivory gloves on a light ground are not seen without black round them.
- The icon files in `web/public/` are made from the drawing; after a change of it: `UPDATE_ICONS=1 npx vitest run src/ui/butler/app-icons.test.ts`.
- Another look (one of the seven faces, a picture the owner uploaded, an extension's, or 团子, the default before him) takes his place
  everywhere but in the installed app's icon, in a rounded square. The seven stand still; only whoever wears one, or chooses, loads them.

## 4. Interaction patterns

### 4.1 Gestures

Every gesture-only action has a plain alternative for screen readers and keyboards: a visible control, a menu item or a
key.

### 4.2 Message feedback

A send shows **Sending** at once from local state, then **Processing** when the hub has it (`message_send_state`),
without waiting for the model's first token. The state is said once, by the status line under the last message; the
pending bubble only dims. A failed send stays with Retry, and an uncertain one is never repeated as a new message.
Receipt alone enables no Stop. Wire and reconnect rules: `AGENTS/protocol/protocol.md`. Principle 7 says how to measure
it.

### 4.3 Confirmation and undo

1. Reversible: do it and offer Undo in a toast (`ToastAction`).
2. Destructive with one object: a confirmation `Dialog` whose destructive button repeats the verb, a message that says
   what is lost, and Cancel.
3. Needs extra choices (keep or remove the worktree): a dialog with those choices, kept branch by default.
4. A short prompt or text entry: a small dialog.

A busy Agent's **Close…** is not greyed out: the confirmation starts with one line naming what closing interrupts and
the button reads **Close anyway**. Actions that cost nothing (sending a queued message now, Esc, Stop) act at one
press with a tooltip that says what happens. Clearing the main chat's context is on the reversible rung without a
toast: the chat empties in place and the old chat is archived.

### 4.4 Tool execution collapsed

From one message to the next the agent gives one answer, the same for every agent type: its words in the order it
wrote them, nothing replaced as it goes on, and between them each stretch of tool activity as one quiet summary line
that says in words what was done ("Ran 3 commands · Edited 2 files"), never opens by itself and expands by hand to its
steps on one rail (`WorkGroup.tsx`, `Collapse`). It names three kinds of work at the most, those there were most of. What only the
machine does (it loads tools, keeps notes, holds a resource) is told nowhere, neither in the line nor among the steps, unless it
failed: then in words that say so. One of Persona's own tools is said by what it did and to what ("Read
agent chat", then the chat's title), never by its name or an id; a stretch that got nothing done says what it tried. On an
Agent's page a stretch whose only call ran a command says which, by its name (`npm test`), with that call's own time. The
name holds the program, the plain words after it and names of files, never a value: nothing an option or a script was
given, no variable, quoted text, address or id (`web/src/lib/command-name.ts`). A command that cannot be read this way, a
second call and Main keep the kind of work. Its own background work reporting back continues the same answer, with
no divider. While it works, the stretch at work is the answer's one live line: a spinner in its mark's place, words and a
clock. In Main it names its latest call in the words of that call's row, and the clock is the wait so far, which the
finished stretch will read. On an Agent's page it names the call that is running once that has lasted a second, with the
call's own time; else it says the kind of work it is at and the wait so far. Words and clock are one thing: the time beside a
name is always that call's, and stands at its length once it has ended. What the line says stands for two seconds at least
and then gives way to whatever is true by then: it does not flash by, and is never further behind the work. Words written after it end it (its mark comes back) and
stream with nothing under them; work after them is a new live stretch under them. With nothing live to show (the
message just went, or words landed half a second ago, which may have been the last) a line that says "In progress"
stands, with the clock, where the next stretch comes; while the context is compacted, the compaction's line in the same shape is the live one. How
long the finished turn worked is said once, after the time under its answer, never on a stretch. Rows lead with the file, query
or command; a call's own elapsed time is a quiet suffix on wide rows and the row's title on compact ones (nothing for
sub-second or unfinished calls). A failed call's red ✕ and output stay; a call that was denied,
refused or interrupted gets a gray mark with its word (Denied, Did not run, Interrupted) because it is not an error.
The end of a row reads mark, then its word, exit code or changed lines, then the time, so that the times of all rows end in
one column; a row with nothing to say there keeps no room for it.

Opening or closing anything in a chat keeps the tapped row where it was on screen: what opens grows below it. The chat
keeps one place still, its end or a row, whatever changes around it (`web/src/views/chat/use-chat-scroll.ts`, the only
code that corrects the offset). Tapped at the newest end, the chat goes on following if the end is still near once the row
has opened, else ↓ shows and the list holds still until the user scrolls, taps ↓ or sends. A new expander uses this; it
never animates its own height or scrolls the list itself. A conversation come back to opens where it was left.

Edit diffs open in the Changes panel at that file, not in a modal.

### 4.5 Pending requests

Kinds: questions, plan approvals, tool approvals, secret entry, MCP forms, a terminal prompt, waiting for a reply.

- Main's own decisions stand in one tray over its message box (4.8) and nowhere
  else. A draft survives moving between cards (`lib/decision-drafts.ts`).
- Supervised cards stay with the direct supervisor. A standalone Agent's chat stacks its cards above the composer, which stays usable. A request that blocks the Agent stays
  visible until it is answered or folded, and says why the Agent waits. Cards stack while they fit in half the page, then
  scroll under "N pending". Each folds to one line; any can be folded to answer later.
- A decision never answers itself on a timer. To answer later, or to ask first, the owner folds the tray and writes.
- A queue that could not be read says so with Retry. Nothing then says there is nothing to do.
- Every handled Ask card collapses in place into a single-line gray `StreamSettledBar` (`✓ You chose “...” · HH:MM`); one
  answered in the tray leaves it and becomes its receipt in Main (4.8).
- A card its session does not let this client answer is disabled with one line in the attention tone saying why; it
  never greys silently (`CardBlockedLine.tsx`).
- One count, of questions: the tray, Main's row and the tab's title read the same list (`lib/needs-you.ts`).
- Card text: the title names the request and what happens next, in the words of 5.6; the body gives only what the
  decision needs. Commands render formatted, never as raw JSON. A file edit's approval shows the change as the chat
  draws the call.
- Questions are one at a time with single choice, multiple choice and Other. An unsent answer is kept as a draft per
  request. A single-select pick moves to the next question after a short pause, once, and Previous / Next cancel it.
  Dragging through choices only scrolls.
- Rows that wait for the owner on a narrow container stack: the text on the full width, the secondary buttons in one
  row, the primary alone on the last line.
- The first decision on any surface wins; every other entry updates at once.
- A record of something that went wrong says what became of it once known, in a gray line; the danger colour is only
  for what is still pending.

### 4.6 Keyboard and overlays

- Esc undoes one thing at a time, innermost first: a search field with text clears, a menu's rename returns to the
  menu, a menu closes onto its button, then the topmost overlay closes (`useEscapeClose`, for everything that closes on
  Esc: no listener of its own). A modal closes on Esc from anywhere inside it and returns focus to what opened it. The
  side panel closes from anywhere on the page; from words half written in it, the first Esc only leaves the field.
- One press takes one step. Held down, Esc goes on to nothing under it, and never to the running turn; nor does the rest of a double
  click, or a held Enter, open what a page that turned has put under it (`endPress`), nor a second press while a Back is on its way.
- Esc stops the running turn only from an empty message box. With something in the box, Send stands in Stop's place, and
  Esc stops nothing and keeps what is written.
- What stops, starts or allows something never takes the key or click meant for what stood there before: Stop ignores the
  clicks that go on from Send, and a held Enter answers no second card.
- A dialog with something typed in it, or a secret shown only once, is `held`: a press outside, Esc and a sheet's Back
  leave it open, and only its close button and footer close it. One that holds nothing closes on any of them at once.
- An open overlay closes on the browser's Back before the page changes (`useCloseOnBack`).
- Tab stays inside a modal and reaches every control (`trapTabIn` in `ui/overlay.ts`). One modal at a time from the keyboard.
- A menu is as tall as the window allows; one taller is cut, with a fade at the cut edge (`data-menu-more`) and the
  keyed row scrolled into view.
- ⌘↩ / Ctrl+↩ submits a dialog or box from its multi-line field; Enter alone is a new line, and the Enter that ends an
  IME composition does neither.
- Date and time fields save once the value is entered (on leaving or Enter, or at once for a picker pick), never per
  typed segment, and never disable the field while saving.
- A choice kept in the browser (theme, language) reaches every open tab through the `storage` event.

### 4.7 Sharing a conversation publicly

Everything that widens exposure (more messages, work details, future messages, a longer lifetime) goes through a
preview and an explicit confirmation; narrowing and revoking need no preview, and revoking confirms as a destructive
action. Defaults are the narrowest. The link is shown once with a copy action. The public viewer (`web/public-share/`)
is a separate read-only document with the same palette tokens. Code: `web/src/sharing/`.

### 4.8 The cockpit

Three columns stand beside each other and nothing lies over them: the sidebar, the page in the middle, and the right column with the work.
A click changes one of them and leaves the others as they are, their scroll and their focus too. The middle shows how the work goes, the
right column what it is. Every state it draws has a row in one invented day of work, [`rail.json`](../fixtures/cockpit.md), which its
tests read and a preview can serve.

- **The history says what is on the screen** (`lib/entry.ts`), and nothing else does. The address says what has the middle; the entry says
  what stands in the right column, how far down that was, and what the page was opened from. So Back, Forward and a reload are right by
  themselves: the task an Agent was opened from is there again, at its place, with the keyboard on the row that was pressed.
- **The right column** (`RailHost.tsx`) shows the list of everything, a goal or a task, and on that a file, Git or a link. It stands beside
  every page but the terminals. `⌘\` and the button at the end of the header fold it to a strip, one line under the header over the whole
  width: the task at hand and its state, never the name the header has already. That it is under way its mark says, without a word. On Main
  it never names the task whose question is open over the message box, nor a goal that waits for nothing but that. Opened
  from there, or where it has no room, it floats at the right edge.
- **It follows the middle only when asked by the page itself.** Main starts it from the list, and an Agent opened anywhere else than in the
  column from the task it is on (`TurnToItsTask`), its own first where it had several. An Agent opened from a task leaves the column as it is.
- **The list** (`MissionRail.tsx`) has every task, from what is under way to what can wait. It asks nothing: a task that waits for the
  owner stands first with the orange mark, one that broke off or never began with the red one, and the question is over the message box.
- **An Agent stands where the task it had last does** (`taskOfAgent`, `lib/agent-tasks.ts`). One that goes on after its part was accepted,
  called off or given to another is listed in that goal, never on a row of its own beside it, and keeps the goal in progress. Once no goal
  is open over it, it has a row of its own.
- With no work there is no strip, and before the first task no column and no button for one: the first page stands in the middle. `⌘J`
  goes to the next question everywhere: Main comes to the middle and its tray opens; the terminal of an Agent's page is on `⌥⌘J`.
- **One number of what needs the owner**: the tray's, repeated in the tab's title and on Main's row. A heading of the
  Agents list marks that some of its Agents wait and never puts a second number beside it.
- **The tray** (`DecisionDock.tsx`) over Main's message box is the one place everything that waits for the owner is answered. While
  nothing waits it is not there at all. It comes up by itself, never opens over anything and never takes the keyboard; only a
  question that was asked for (`revealNeed`) does. Its card is at most 38 % of the visible height, its head and foot stay in place. On a
  phone an answer is a row of 44 px; under 400 px of width the card may take 44 %, so that a question with four answers, its risk and its
  evidence line is seen whole.
- **Its head** is the owner's orange dot, "To decide" and the name of what the question is about, which opens it; a question Main asks for
  itself names nobody. Nothing on the card says once more that it waits.
  A worker's question has "Hand to Main" there: it puts the task and the question in Main's box, unsent, and folds the tray.
- **Its colour** is the theme's orange, for what the owner has done and where they are; the rest is grey, whatever a card would paint
  elsewhere. Red stays red and says one of two things: an answer did not go through, or a choice destroys.
- **One question** is a card with two lines of why and its answers. A click or its digit sends it, except where the answer is dangerous or
  asks to be confirmed: that takes one more press on the card's own button. Whoever asks, the answers are numbered, the owner's own words
  last; what is chosen has a tick. The button comes with the answer it sends, a choice to confirm, several ticks or the first of the owner's own
  words, and goes with it: under a question there is no button that cannot be used. Only a form keeps its own, grey until it is filled in.
- **A question that ran out** (`lib/late-question.ts`) is the same card with the same receipt. It waits on a to-do of its own, which names it, so
  the head names nothing. One grey line under the question says the one thing the owner has to know: that answering still helps. Where the
  conversation that asked is gone, the receipt says that Main picks it up.
- **What a card asks and what answers it are always there.** In a card taller than the tray only what stands between the title and the buttons
  scrolls, all of it in one go, a command of forty lines too. Both lie on the card's own ground, with a line where something is behind them,
  so nothing is ever printed over anything, and the last line scrolls clear of the buttons. With them stand what "Always allow" covers, the
  way back to the computer and why an answer did not get through. Of a title of more than about five lines the last ones stay.
- **Several** are asked one at a time. A click or a digit chooses and sends nothing; the choice is seen for a moment, then the next question
  with no answer comes. The line in the head is the questions, a piece for each: grey while it waits, dark for the open one, orange once it has
  its answer. A piece, the arrow keys or a finger that takes the card aside (`use-swipe.ts`) go to any of them. The open one's place in the run,
  "2/5", opens all of them, the most pressing first; under 400 px the pieces are marks alone and the place is pressed.
  The foot is there from the first choice to the last one taken back: "Clear" and "Send chosen (K)",
  "Send all (N)" once all are, which then has the keyboard for one Enter. A held Enter never sends.
- **The tray's height has one owner** (`growth.ts`, called by `carry.ts` alone). Under words that are being read the tray comes from
  nothing, opaque and with its card in it from the first frame; the next question, the field for the owner's own words, the button that
  sends them, the foot and the fold take it from the height it was seen with to its new one. All on `--spring-settle`, with the words on
  its edge in every frame; only a phone's keyboard cuts it short. The field being written in stays in sight. While a card flies to Main or
  back the dock moves with that card alone: a question that comes meanwhile waits until it has landed. What waited as the chat was opened
  stands there with it.
- **Esc or the arrow folds the tray to one line** and gives the message box the keyboard, so the owner can ask first. What was
  chosen or half written stays. That is also how a question is put off: it goes on waiting and counting.
- **What does not arrive comes back**, with its choice and the reason; the rest are in. A question that changed
  meanwhile shows the old choice and counts it only once it is chosen again; one that no longer waits stands until it is read.
- **An answer becomes its receipt** (`carry.ts`, `lib/decision-echo.ts`). The question leaves the tray in the frame its answer is
  given, before the hub has said anything, and is never seen in both places: one plate goes from the tray to the end of Main on
  `--spring-settle`, the orange dot leading, its old look gone before the new one is read. The dock closes behind it and the words over
  the dock glide along on the same spring. A card open in a tray that stays leaves it alone, and an answer given on a card that does not
  show comes out from behind the tray. Once it has landed, one orange light runs along its hairline (750 ms). Refused, it goes back
  the same way. With reduced motion every state is simply there.
- **The receipt is one card, whoever tells it** (`chat/DecisionReceipt.tsx`): this page as the answer sets off, the hub's record in
  Main's feed, or the message Main hears the answer by. So a round trip, a reload or a turn under way changes nothing on screen. It
  stands on the owner's side, at most 420 px wide, on the tray's own surface: the orange dot, "Decided", the task it was about, and its
  state ("Sending" as the dot breathes, then a tick in ink). One answer shows what was asked in grey over the choice in ink. Several
  sent together are one card, a line each, which opens to the whole of them. What somebody else settled is not the owner's word: it
  stands in the middle, with a grey dot.
- **A task that did not start, or stopped, is given to Main with one press** (`to-main.ts`). It opens nothing: the message in Main is its
  receipt. Once the hub has that, the manager says whose the question is, on every device alike. While it is Main's, the task's row says
  that Main is handling it and nothing about it is orange or red. It is back in the tray when Main's turn is over and nothing has
  changed, and as soon as the task fails anew. Refused, it is back as it was: the message says why, with Retry and Delete.
- **After an answer** the next question gets the keyboard if the answered one had it, on the card itself, never where one more
  Enter would start, allow or send something. Past the last one it is the first again.
- **An answer counts once the hub has it** (`lib/seal.ts`). Until then its question is held in the list everything counts from, so
  every number and the task change in one frame, and one pass of blue light goes over the row of the task that goes on. No toast
  repeats what the receipt says.
- **One mark, one word and one line for where work stands** (`taskLook`, `lib/mission.ts`), wherever a task is named:
  its page, the Agent's, the strip, ⌘K, a list, the chat and a task's name in a reply, its hover card too. No view has a
  table of its own. A task needs the owner when the tray asks them a question about it (`lib/mission-store.ts`), never
  because of how the hub filed it: a question its supervisor or Main still holds is work under way everywhere. Work
  under way is blue: the task detail heading turns while the task is live, compact summaries may use a dot, and a ring
  shows a handoff to whoever checks it (`handed`). A working Agent's row keeps turning when its conversation opens.
  **Reject** a static working mark caused by selection, focus or a read receipt. Work nobody is at
  has a still clock (`ui/WorkMark.tsx`), also where nobody can say what for. A hollow ring says one thing alone: nobody
  can reach it. An Agent with nothing of its own goes by the task it has (`lib/agent-look.ts`). A task for which nobody set
  the next step waits, and says so in words, while the hub asks its supervisor; it has failed once that changed nothing (`stalledLine`).
- **Nothing pretends to go on.** Out of the hub's reach, or on a computer that is offline, marks are hollow and spinners
  stand still. An Agent's page names its offline computer where one would write to it, and offers no Stop.
- **Who has it now** is a live line at the end of an Agent's conversation (`LiveWorkLine`): the supervisor or Main at work
  on what it handed in, or what a terminal waits for the owner to type and the way in (`TerminalWaitLine.tsx`). Main ends
  in its last reply and the box: the tasks under way stand in the right column alone.
- **A task that comes in to be supervised and the work it starts are one line** (`SupervisionReportCard.tsx`, drawn by `WorkGroup.tsx`), the
  same in Main and in every supervisor Agent's chat, there from the message that gives it its tasks. It says what it is before it names the task
  (the owner, 2026-12-25: a bare title told a new reader nothing), in the quiet ink of the verb of a task handed out: "Supervision · Question".
  Each reason has its one word in `lib/supervision-signals.ts`, which the log on the task's page reads too; on a phone the English line has the
  reason alone. After the name a word stands only where the mark cannot say what was decided (sent back and in which round, cancelled, cannot be
  done, stopped). Its mark is what the turn came to, by the table of the task's page and its log (`VerdictMark.tsx`): a green tick where it
  passed, an alarm clock where the next check is set, a red cross where it was sent back or closed without its result, a question mark where it
  asked the owner (a supervisor Agent asks Main), a paper plane where it only wrote to an Agent, an eye where it only looked. The
  line tells what was done then, and nothing that becomes of the task later changes it; so it is never amber, which is for a question that still
  waits for the owner. While Main is at work the spinner stands in the mark's place and the running step
  follows the name; once it is over, only a task it handed out, or could not, does. Where the line is cut, that gives way
  before the name. It opens to what the Agent said and then to the steps, on one rail, and stays as the reader left it. So
  there is at most one line for the work a report starts. A report joining ongoing work or sharing a step with a plan for
  another task stands separately, with the work in its own row. The reply always stands by itself. With several reports each has its
  line, and a step is on the line of the task it names, by itself or by its Agent; the rest is on the last. **No line claims a
  time it cannot know**: what a compact range holds is told apart once it is opened, and until then these lines have none.
- **A voice call goes on over other pages** (`VoiceAway`), with its bar and the way back. It ends only by being ended.
- **A claim is not a check**: what an Agent reports of its own work, what its supervisor found and what Main accepted are
  distinct wordings and marks from `checkStanding` (`lib/supervision.ts`) and the recorded criterion author. A separate
  Persona conversation is named with a link to its chat. A count of
  one never holds the other: "checked 1/3 · reported 2".
- **Reminders** are the personal to-dos with no reminder or a future one, the soonest first. Completing and rescheduling
  take the place of the time while a row is pointed at. At its time a reminder asks from the tray too, and keeps its line.
- **A task never changes the address.** Opened anywhere in the app it turns the right column. A link to it, or to the old task list, is Main
  with that beside it.
- **A task's page has one order** (`TaskBrief.tsx`), with parts or without: its mark and its name, what it waits for, who is on it, its parts,
  what it must meet, what it delivered, and last, folded, the record of its supervision and the details: decisions, related tasks, and the order
  as it was given. Nothing says that it is empty, and nothing is said twice. When it was created leads to where Main gave it out.
- **A wait on another task or Agent is a row that leads there** (`lib/wait-chain.ts`: prerequisites, the task a park hands over to, the Agents the
  task's Agents wait for). On the task's page the rows stand under its name on one flat `--rail-tint` band (`WaitChain.tsx`), no border, no
  arrow, the worst first: mark, name, one line (who does it, its goal, or that it ended without being done) and a word only where the mark does not
  say enough; while the band stands, no other line of the page says that wait. The word of work under way goes where the band is under 320 px,
  by the band's own width. In the tree a waiting subtask's second line, not the end of its first, says "Waits ● name +N"; a mouse lights and opens
  what is waited for, never whoever waits, and a finger has the whole node. A helper that waits for another Agent says the same on its own line.
- **What is wrong is said in words at the end of the name**: that it needs the owner, in amber, or what failed, in red (a goal that failed by its parts
  says how many did), and the words lead to the question in the tray, else to the first part that failed.
  A task with a tree puts the question above it, with a direct way to answer. A finished task has the
  time it closed there. What it must meet stands open while the task is under way and has no parts. Of a finished one what came out of it stands
  first, how it went out, its pull request and the files its checks name, and what it had to meet is one line, "checked 3/3": once Main
  says no more than one sentence of finished work, this page is where its proof is. A fold stays as it was left (`DetailFold`).
- **A task's Agents are one tree** (`UnifiedTree.tsx`, `taskTeam`): whoever checks the task, whoever does the work, and under each the Agents it brought
  in; those that wait or are through fold behind their owner's dots.
  - *One supervisor root per assignment*. A goal keeps its supervisor, icon, trunk and branches. So does a standalone task or one
    with a different supervisor. A worker page skips that root only when its direct parent has the same current supervisor session
    (computer and session for Agents). Its sole worker starts on the first axis. Peers branch from the task mark and helpers stay
    under their worker. Task-wide folds and the menu move to the heading. If Back leads elsewhere, Details keeps the parent link.
    **Reject** a flat parent list or a repeated root on a shared worker page. The owner wants the branch lines preserved.
  - *One node each, and a branch only to what it owns* (`TreeRows.tsx`): a subtask or an Agent is one state mark on the trunk's axis and its
    name, and flush under the name its maker's logo and what it runs on, or what holds it. The one Agent of a subtask is never a branch of it;
    only the Agents it brought in are.
  - *A topic, a subtask with subtasks of its own, is one node that opens where it stands* (`TreeGroupRow`): a still mark (only what is at
    work turns), its name, done of all, and a button to its own page, always there. Shut, its second line is its dots and whom they wait
    for; open, it lists all of its subtasks one axis further in, at work, then waiting, then done: it is itself the fold, and has no
    dots. By itself it is open while work is under way in a small goal (two topics and eight parts at work at most), and in a larger
    one only where it asks, failed or has the Agent in the middle; a press stands.
  - *No row is there only to be pressed* (`FoldDots`): what waits and what is over folds behind a dot each at the end of its owner's
    first line. Each worker holds its helpers. The task holds unassigned helpers and closed workers. In a
    goal the root holds waiting and finished subtasks and topics. A finished task or Agent keeps its green dot only until read.
    The empty slot keeps the title aligned. An empty session
    stays grey, an unreachable Agent has a hollow ring and a cancelled task a dash. The most urgent come first, one each up to five.
    Past five, four stand for the most urgent states, followed by `+N`. A press opens them where they hang, and the dots give way
    to an arrow that shuts them, at the same width. They open
    by themselves where they hold the Agent in the middle, and the root's also where nothing under it is at work; a press stands.
  - *Who checks it*. The root links the current name to its chat. Scope, current state and the next scheduled check belong below
    that name. A subtask with a shared supervisor shows an active check beside its title and the next check on the Supervision
    disclosure below the checklist. It opens to the chat link and history. With a root, the disclosure holds history alone.
    Answers and verdicts, including earlier reviewers, belong in that record. An owner question always stays visible.
    **Reject** a log excerpt as a title or a historical reviewer as evidence of the current assignment.
  - *Who does the work*. A worker row opens its session. Show its canonical title when distinct, then computer · folder and
    maker's logo · model · thinking effort on separate lines. Both wrap at the column width. Show only known facts.
    Fold controls take their own space beside the text. **Reject** fixed width estimates and overlays that let the dots
    cover the effort or let a long model name run outside the column.
  - *A helper goes by its name*, and under that by what it runs on that the one above it does not. A second line is there only for news: that it
    waits, that it handed in, that it is out of reach, why it did not start (never execution progress).
- **One mark turns of the two: whoever has the baton** (`agentNodes`). The worker while it builds, its supervisor or Main while they check, and
  nobody while the owner has it. A look at work that goes on is only said. In a list a task's own mark is still, and the arc on its branch turns.
- **Passed is green, sent back, closed without a result and failed red, yours amber, at work blue, a set check the paler blue of waiting.** The colour
  is the mark's; the words stay ink.
- **The log of a supervision has verdicts, not turns** (`SupervisionLog.tsx`): looks in a row that concluded nothing are one quiet line, and a line
  opens to its evidence.
- **A task's Agents have one order** (`byPart`, `lib/todo-members.ts`), in every list and for whom to name first: who does the
  work, then who was brought in to help, each by when it joined, and last who checks it. The one in the middle is marked, and marking it moves nothing.
- **One box at a task's foot** (`TaskComposer.tsx`), and it talks to Main, on finished work too. It is a field, on `--card` with a
  hairline, and its words are the message before it is sent: the bubble's padding, type and address line, which must stay equal.
  Pictures pasted into it stand over the words, as they do over the bubble, and need none. It is the chat's own intake
  (`useComposerAttachments`). It proposes nothing to say: the ready-made phrases over it are gone by the owner's wish (2026-12-25).
  What scrolls away under it fades out before it, over 12 px (`ScrollFade`).
- **The column is narrow in the widest window**, so nothing in it asks how wide the window is (`sm:`, `md:`): two groups stand one
  under the other, each the whole width (`TodoDecisions.tsx`).
- **A message about a task** (`chat/TaskRef.tsx`) names it on the bubble's first line: its live mark, its title now, a
  chevron that leads to it. It is an address, never a card: no progress, counts, status words or frame. A message
  right after another about the same task keeps the mark alone.
- **The pull-out** (`pull-out.ts`): sent words travel from the box to their bubble in about 540 ms, then the address and the task's row light for 1.2 s. The bubble
  is laid out first and stays unseen; a copy moves, by `transform` and `opacity` alone. Phones and reduced motion have
  the message in place at once. Main always goes to its end for it, and a floating column makes way so that nothing lies over
  it.
- **An execution row is one line with one arrow** (`WorkGroup.tsx`): the whole row opens its steps, its words are cut at
  the end, and it carries no mark of the task it handed out. That task's card among the steps leads to it.
  One click opens it and the next closes it: `useWorkOpen` (`expanded.ts`) keeps one ordered record of what was opened
  and closed, by the row and by the folded range its steps come from, and the last word holds. A run that ends closes, except
  a report's: its words may be being read.
- **What started a turn of Main never decides how the turn is drawn**: a supervisor's report, a schedule, another
  conversation, an answered decision and the owner's own message all head the same words and the same execution rows. The
  trigger's own card or line says what came in and folds nothing but its own text; a report heads the first row only for work it starts.
- **Dispatch anchors** (`TaskAnchor.tsx`): each of several tasks handed out is one line under the row, which leads to it. Its end says
  where it runs and why a named Agent was replaced when the plan records a reason. A phone leaves that to the
  title. The card of a single task says the reason under its title. The pointer on
  it, on its row or on its mark in the strip lights all of them.
- **Historical Agent offers** appear as grey steps that open to the recorded offer. The execution row identifies the follow-up plan.
- **Motion** says what happened and nothing else: a row glides to its new place (`Glide.tsx`) and lies over no other on the way; finished
  work shows its unread dot, stands 2.3 s, then folds into today's count, which rolls over. Under `prefers-reduced-motion` places change without travel.
- **Unknown is not empty.** While a list loads, could not be read, or belongs to an offline assistant, no surface says
  that nothing runs or needs you (`MissionView.known`). Nor is a part a count: the list draws no row and no number until
  every list it is made of was read, or had 1.5 s to be.
- A popover is at most `calc(100vw - 24px)` wide and stays inside the window down to 320 px.

## 5. Content

### 5.1 Voice and tone

Calm, direct, second person, like a capable teammate. Contractions in English ("can't", "didn't"). No exclamation
marks, emoji, "Oops" or "Sorry". The assistant says "I" only in its own chat surfaces; elsewhere the product is
"Persona" and agents are named in the third person.

### 5.2 Capitalization and punctuation

- Sentence case for buttons, titles, menu items, descriptions, empty-state lines, section headings and accessibility
  labels. State names in prose: "Needs you", "Working", "Unread", "Seen".
- One ellipsis character, for actions that open another step and for in-progress states.
- Complete sentences end in a period; labels and titles do not.
- A heading that holds a name (a space, a computer, a project) is drawn as written: `uppercase` is for label headings
  only (`Menu`'s `headerAsWritten`, the palette's `sectionAsWritten`).

### 5.3 Error messages

1. What happened: "Couldn't + verb + object". "Can't" only for something not possible.
2. What is safe: "What you've typed is kept."
3. One next step: "Check the connection and try again."

No HTTP codes, key algorithms, CLI flags or raw error text in the primary line; raw detail goes under **Error
details**. One generic fallback: "Something went wrong. Try again."

### 5.4 Buttons, confirmations, notifications

- Verb first, one to three words. "Retry", "Deny".
- Delete destroys data; Remove detaches from a list; Discard throws away unsaved edits; Forget removes a pairing or
  credential; Clear is a bulk reset.
- A confirmation's title is a question ("Delete this chat?"); its body states the loss and whether it can be undone.
- Notification titles name the actor and the need ("{name} needs your permission", "{name} has a question"); one
  wording per event on every surface. Never include secrets or commands.

### 5.5 Glossary and localization

| Term | Rule |
| --- | --- |
| Hub | the product term |
| Computer | the user's own machine; never "Node" in user-facing English |
| Agent | lowercase mid-sentence; "Agents" for the page |
| Session | what an Agent runs; "task" names the work Persona hands out |
| Assistant | one of the hub's assistants (`manager` in code); zh-Hans 助手; never "manager" in user-facing text |
| Persona | the product and the main assistant; never translated |

The full glossary is `AGENTS/protocol/i18n.md`. Languages are en and zh-Hans; do not concatenate sentences
(`AGENTS/08`).

### 5.6 Objects, titles and state words

| Object | Called | Title |
| --- | --- | --- |
| Assistant conversation | conversation | its title, generated or renamed |
| Agent session | session | what it is doing, from the first message or a rename; never the repository or tab |
| Pending request | Needs you | the thing wanted: the plan's title, the command or the question |
| Inbox item | message | the sender or group, and a summary |
| Computer | computer | the user's name for it |

Titles of requests are the same on every screen that names one:

| Request | en |
| --- | --- |
| Plan | Plan awaiting approval |
| Tool or command | Waiting for your approval |
| Question | {agent} has a question |
| Terminal prompt | Terminal needs you |
| A kind the client does not know | Needs you |

- Primary screens (list rows, top-bar titles, the Assistant home, notifications) never show raw model ids, session
  ids, paths or engine names; a row may name the model by its short name.
- Views grouped by location may show workspaces, tabs, worktrees and branches; each level says something its heading
  does not.
- An Agent page says the agent's state once: the chat's live line while it works, the pending cards while it needs
  you. The top bar shows no state.
- A failed run has no state of its own; its row's second line says what failed.
- A waiting to-do has one word, **Waiting**, and a line that says what for (`lib/waits.ts`); what waits for the owner is
  Needs you, never Waiting.

## 6. Accessibility baseline

Every component meets these:

1. Hit area at least 44 × 44 px, including icon buttons whose visual is smaller (`touch-hit`).
2. Every control has a spoken label; icon-only buttons never rely on the glyph name.
3. Selected, expanded and busy state is exposed with roles or values, not only colour or shape.
4. State never rides on colour alone: pair it with text or a mark shape.
5. A gesture-only action has a visible control or an alternative.
6. Transitions and press effects respect reduced motion; every loop except a busy indicator stops.
7. Text contrast at least 4.5:1 in light and dark (3:1 for non-text marks); composite cases need a test.
8. Transient messages are announced; headers carry the heading role; modals trap focus.
9. Layouts survive 200% zoom and a phone's width without clipping or hover-only controls.
10. The keyboard focus ring is drawn whole on all four sides: nothing clips or covers it (2.9).

## UI change self-check

For a change that adds or changes UI or an interaction, answer the owner's eight questions, mark each item of the two
lists done, not applicable or deviated with the reason, and attach the evidence principle 6 asks for.

**The owner's taste** (theirs, approved 2026-12-25). These eight stand above every other line of this document and above
`PRINCIPLES.md`; where they differ, these win. A change ships when every answer is yes.

1. **For a person, not for the system.** Can somebody who never used a terminal say within ten seconds what the screen is
   about and whether they have to act? Is there no id, address, path, variable or internal word on it until a detail is
   opened?
2. **Less means gone.** Does the change delete more than it adds, and leave nothing behind a switch? If something was
   called ugly: was leaving it out tried before drawing it better?
3. **What is in force is in sight, a rare choice is behind the `…`.** Does everything that says "this is how it is now"
   stand where it acts (model and level in chat, computer and folder in drafts and Session info, quota in the sidebar)?
4. **Who has the baton is always in sight, and it is true.** With the title covered, does every piece of work under way
   say who has it and whom it waits for next? Do the parts add up to the total? A page that says what is not so is an
   incident, not a blemish.
5. **A fact is said once.** Does each fact stand on the screen only once, and has each thing one name everywhere? Does a
   new store say what becomes of the old one?
6. **One step, no layer between.** Is it at most two presses from the wish to the result, with nothing over what is being
   read? Does a control do what it says and no more? Is nobody asked about what can be undone: it is done as recommended
   and told in one line?
7. **Black, grey, flat, clearly built; colour only speaks.** Are the grounds the values of section 2, to the letter? Can
   each colour be put into a word: orange opens or is on, blue is at work, amber waits for you, green is done, red did
   not work? Does the structure stand without colour?
8. **What is good stays, and "restore" means the same as before.** Were the owner's words about this part looked up first
   ("the owner's ask" in the code)? Beside the build before: does everything that is missing have the owner's word?

**Principles**

- [ ] Defaults first: works on a fresh install with untouched settings.
- [ ] User control: a new behaviour-changing setting is visible, changeable and reversible; a change of permissions or
  access, and whatever cannot be undone, waits for a confirmation.
- [ ] Consistency: reuses existing components, patterns and count definitions; anything new has its reason written
  here.
- [ ] Model and product stay separate: names which of speed, model, presentation or features it touches.
- [ ] Fast, local-first and stateful: local Sending is immediate, hub receipt shows Processing, failure recovers.

**Rules**

- [ ] Only tokens and `src/ui/` components: no raw hex, no new `text-[Npx]`, no lookalike components.
- [ ] Screens change their look only as 1.2 rule 2 allows.
- [ ] Controls are at least 44 × 44 with a spoken label; nothing shows state by colour alone or depends on hover.
- [ ] Destructive actions confirm if irreversible and offer Undo if reversible (4.3).
- [ ] Motion respects reduced motion; busy animations carry `busy-motion` (2.7).
- [ ] Focus rings are drawn whole and a scroller's last line clears its fade (2.9, 3.1; `focus-ring-room.mjs`,
  `chat-end-clearance.mjs`).
- [ ] Opening or closing in a chat keeps the tapped row where it was (4.4).
- [ ] A session that needs the user is visible in every grouping (3.3, 5.6).
- [ ] New copy follows section 5 and ships in `en` and `zh-Hans`.
- [ ] Looked at in light and dark at 390 and 1440 px wide against made-up data (`AGENTS/07`).
