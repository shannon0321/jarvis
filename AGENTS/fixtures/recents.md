# Recent setups fixtures

Fixture directory `spec/fixtures/recents/`.

The rules for New Agent's recent setups: the web (`web/src/lib/recent-setups.ts`) reads `recent_setups.json` in its tests. Machines, folders, launchers and models are made up.

## A setup

`{machine, cwd, launcher, model, agent_type, mode, effort, at}`, all strings:

- `machine`: the client's machine key (the web's machine id).
- `launcher`: `""` follows the model configuration ("跟随配置").
- `model`: `""` is the launcher's default.
- `agent_type`: `claude`, `codex` or another runtime; `mode` and `effort` are `""` unless it is `claude`.
- `at`: RFC 3339, when it started.

Only these ids are kept, on the device, per hub; never a message.

## Rules

| Rule | Cases |
| --- | --- |
| **Record** a setup that started an Agent: drop any entry with the same machine, cwd, launcher, model, agent type, mode and effort (`at` is not compared), put the new one first, keep the first 20. | `record_into_empty`, `record_moves_the_same_setup_first`, `record_keeps_twenty`, `record_differs_by_model` |
| **Presets**: once a machine is picked, its entries' configurations (launcher, model, agent type, mode, effort), in order, each once whatever the folder, at most 3. | `presets_of_the_machine`, `presets_once_per_configuration`, `presets_at_most_three`, `presets_unknown_machine` |
| **A machine's model**: when New Agent picks a machine (and its remembered launcher), the model is the one of that machine's latest entry with the same launcher; none: `""` (the default). | `model_of_the_latest_same_launcher`, `model_other_launcher_is_default`, `model_unknown_machine` |

`record` cases give `before` and `setup` and expect `after`; `presets` cases give `entries` and `machine` and expect `presets` (indexes into `entries`); `model` cases give `entries`, `machine` and `launcher` and expect `model`.

# Recently opened conversations

The conversations opened on a device, in the order they were opened, not by their last activity: the web's ⌘K
shows them first (`web/src/lib/recent-chats.ts`). `recent_conversations.json` holds the rules.

## An entry

A string, the conversation's key as the client keys it; the rules compare keys only. The web: `s:<machine>/<session>`
for an Agent's conversation, `j:<session>` for one of Persona's (⌘K's row keys). Only keys are kept, never a title or a message;
on the device, per hub; never sent to the hub or synced.

## Rules

| Rule | Cases |
| --- | --- |
| **Open**: the conversation shown goes first; one already there moves (no second entry); the 10 newest stay; an empty key changes nothing. | `open_*`, `keeps_ten`, `ignores_empty` |
| **Shown**: the entries the client still has (`existing`), without the one on the page (`current`, `""` for none), in order, at most `limit` (`palette`: 5, `home_screen`: 1). The first is the one to go back to. A missing entry stays in the list until newer ones push it out. | `shown_*` |

`open` cases give `before` and `opened` and expect `after`; `shown` cases give `entries`, `current`, `existing` and `limit`
and expect `shown`.
