# Persona's settings with `persona_settings`

The tool's description holds what every call needs. This page holds the rest: what the settings cover, extensions, model uses and standing authorizations. A refusal says what to change; never send the same call again unchanged.

## Reading and changing

- `list` (the default) names the domains (`assistant`, `agents`, `models`, `ui`, `extension`, …) with how many keys each has; `list` with `prefix` (such as `assistant.`) names that domain's keys and their actions. Neither shows a value.
- `describe` one key before changing it: its description, value and JSON Schema, its risk, when a change applies, what is checked first, how it is undone and the value in effect. `get` reads one whole. Reading is free.
- Risks: `normal` applies at once; `sensitive` waits for the owner's native card; `self` (the main conversation's own model, launcher or computer) is checked live before it is saved, stays on probation until the next main turn succeeds and goes back to the last known good configuration when that turn fails; `secret` is typed by the owner on a protected card, never in chat.
- `set`, `add` and `remove` apply immediately for non-secret settings and end with a `receipt:` line: `key`, `before`, `after`, `applies` and, where the old value can be set again, a `revert_token`. `{"action":"revert","value":"<revert_token>"}` sets the old value again through the same checks. `dry_run: true` checks a change, card text included, without saving it; settings the hub or an extension owns take no dry run and no receipt (their answer shows before → after).
- Sensitive launcher changes, external connections and secret inputs (such as adding a mail account) use native owner cards; secrets are entered on that card only.
- Change only what the owner asked for.

## What the settings cover

- Assistant behavior (`assistant.*`): tasks, supervision and close-out, idle compaction and release, folds, and the computer and launcher the main conversation runs on.
- Session triage (`agents.triage.*`), About Me, saved prompts, the start page and sidebar.
- The Inbox's sorting rules (`inbox.rules`), mail accounts (`mail.accounts`).
- Extensions (`extension.<id>`, channels and connectors included) and their download mirrors.
- The hub's update channel and auto-update (`hub.*`), device notifications (`notifications.devices`), each agent CLI's own settings per computer (`agent_settings.<cli>`), and muted Claude config directories.
- Computers (`machines.*`): a computer's name, which manager carries it, its botmux switch, and the shared resources registry; how the apps list Agents (`agents.display`); the knowledge store (`knowledge.store`, never with credentials).
- Routines and follow-ups have their own tools.

## Extensions

- An extension has its own switch, `enabled`, apart from its settings: `list` shows `enabled: true` or `enabled: false` as its current value, and `get` starts with it. While an extension is switched off it runs nothing and offers no tools, whatever its settings say: a computer listed in its settings does not get its tools (`machines_list` then shows that feature off).
- `set` takes an object of only what changes: `{"enabled": true}`, a field or several, or both, such as `{"enabled": true, "machines": ["<machine id>"]}`. `null` puts a field back to its default. An extension without a settings form has only its switch: `set` takes `{"enabled": true}` or `{"enabled": false}`.
- The extension is switched immediately as on the Settings page, and the answer names the tools it brought or took away. Running conversations are sent their new tool list. An extension that others need is switched off only after them; a pack is switched on the Settings page, which switches its members with it.

## Managed launchers in the main conversation

Use `key: "launchers"` on a direct owner request. `list` or `get` returns the managed providers and catalog counts. Use `value: {"name":"example"}` for a single `get`, `sync` or `remove`. Sync reads the gateway model list and merges it with saved entries. A failed refresh leaves the saved catalog intact.

- `add` takes `name`, `base_url` and `model` plus optional `display_name`, `agent`, `kind`, `api`, `auth` and the scope options below (`share: "selected"` defaults `own_service` to `"use"` unless explicitly set). The owner enters the API key on the native card. For a loopback gateway that ignores credentials, use `key_mode: "placeholder"`.
- `set` takes `name` and changed fields. Display name, `catalog_only`, `share` (all, selected, none), `scope_machines`, `own_service` (skip or use) and `delivery` (push or on_demand) apply immediately. Pair a machine list with `share: "selected"` to restrict distribution.
- `set` and `add` also take the provider editor's settings: `models` (the list; a listed model keeps the saved values it leaves out), the tier models, `timeout_ms` and the context sizes apply like the scope; `proxy` and `no_proxy` wait for the owner's card like an address change. `header_names`, `env_names` and `machine_key_modes` name only what the owner then types on the card: each header's or variable's value, each computer's own key or reference. `key_mode: "reference"` takes a secret reference there instead of a key.
- `restore` shows a hidden shell launcher again (`list` names the hidden ones). `import` with `{"machine"}` lists that computer's importable shell aliases; with an `alias` (and `hide_aliases`) it imports one after the owner's card, its key read from that computer.
- Add, removal, import, gateway changes, header, variable and computer key changes and `key_mode: "owner"` (replace the key) require a fresh owner decision. An address change keeps credentials unless a new key mode is specified. Never send a credential in chat or tool arguments. Wait for the card result. A saved change with failed discovery can be refreshed with `sync`.

## Model uses

`models.<use>` (`models.assistant`, `models.assistant.main`, `models.agent.new`, `models.kb`, …) is what Settings › Models › Model configuration sets for that use. `get` returns the effective binding, its revision, whether it inherits and the compatible `provider_ids`. `set` takes an object of only the fields to change (`provider`, `model`, `effort`, `permission_mode`, …; `null` clears one, `inherit: true` follows the parent again) and goes through the same checks and revision as the page; a changed provider clears the old model, effort and permission mode. `permission_mode: "bypassPermissions"` waits for the owner's card. A use without its own binding (`models.conversation.handoff`, `models.schedule`, …) follows its category: change that key. `test` takes one listed provider ID and only checks the connection, without saving; an unverified or offline provider may still be saved.

`model_config.kb` keeps its older form: `set` and `test` take one provider ID from `purpose.provider_ids`.

## Tool policy

`tool_policy` says which Persona tools each kind of conversation may call, declares up front and asks the owner before running. `describe` it first; `set` takes the whole document. `dry_run: true` shows each kind's added and removed tools, its up-front bytes and whether the owner's card is needed. A change that only narrows saves at once with a `revert_token`; a wider one waits on the card while the policy in force stays.

## Lifecycle hooks

`hooks` are rules run at lifecycle events: they deny or ask about a tool call, run a command or post to a webhook. `describe` it first. `set` takes one rule or `{"version":1,"hooks":[…]}`; `remove` takes its `id`. `dry_run: true` with an `invocation` shows which rules would match it, and runs nothing. A change that only adds a refusal or a question saves at once; one that runs, sends, rewrites, adds model text, keeps a turn going, weakens a guard, or stands between the owner and an Agent (their messages, cards and escalations) waits on the owner's card. A rule that keeps failing is paused (a closed one still refuses): change it or remove it, or set one the manager paused again to resume it.

## Standing authorizations

`assistant.standing_authorizations`: only the main conversation may replace the list, at its current revision; changes apply immediately and return before → after. Each grant names `machine_id`, an absolute `directory`, `actions` (merge, push, deploy-test, deploy-production, send, delete, spend), `conditions`, the owner's exact `quote`, `source` and `reversible`.

- `get` first. Keep unchanged grants by their ID. To change one, remove it and add it again without an ID; to revoke one, replace the list without it.
- Never invent a quote or widen a grant's scope.
- Only conditions that can be checked independently may let Persona answer for the owner. Tool permissions are never approved automatically.
