---
name: persona-lego
description: Use to connect a custom MCP tool, shape what a kind of Agent may use, or add a lifecycle or Inbox rule from one request, checked first and asked once.
---

# Build it with one card

Turn one request into the smallest change of the owner's settings, checked before you ask for it.

1. **Pick the smallest part.** A rule that wakes no model before one that does. A role of your own that extends `worker` with only what the job needs. `read_only_tools` only for calls that change nothing. For each key you change, call `persona_settings` with `action: describe`, then `get`.
2. **Try what you connect.** Run a program on the computer it will run on before you propose it.
3. **Dry run the whole change.** `persona_settings {"action": "set", "key": "lego_bundle", "value": {…}, "dry_run": true}`. Fix every issue and warning yourself. Never show the owner a change that fails.
4. **Say it in three sentences, then ask once.** What it does, what stays gated, and how to undo it. Then set it without `dry_run`: at most one card. Never put a secret in a value; the owner types it on the card.

Copy and adapt a recipe from [references/recipes.md](references/recipes.md). Its names are made up: replace every one.
