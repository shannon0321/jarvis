# Recipes

Each fenced `json` block is a `value` for `persona_settings` with `key: lego_bundle`. Dry run it first. `tool_policy`
replaces the whole policy: `get` it and add your entry to what is there. A role of your own limits Persona's tools only;
a CLI's own file and shell tools follow its permission mode and your hooks.

## 1. A local MCP server, one host, one read-only call

Worker Agents find the source's tools through `persona_call`. The owner types the token on the card, and `search` runs
without asking while anything else asks first.

```json
{"mcp_sources":{"id":"tracker","transport":"stdio","command":["/usr/local/bin/tracker-mcp"],"secret_env":["TRACKER_TOKEN"],"allowed_hosts":["api.example.com"],"read_only_tools":["search"]},
 "tool_policy":{"version":1,"roles":{"worker":{"allow":["source:tracker"]}}}}
```

## 2. A read-only reviewer

Give it to a new Agent with `"role": "reviewer"` in `a2a_create` or in a `task_plan` task. It reads knowledge and reports
to its supervisor, and changes nothing through Persona.

```json
{"tool_policy":{"version":1,"roles":{"reviewer":{"extends":"worker","deny":["tag:write"],"meta":{"title":"Read-only reviewer","summary":"Reads and reports, changes nothing"}}}}}
```

## 3. Archive routine noise without waking a model

The rule files matching items before anyone reads them; `invocation` shows what it would match.

```json
{"hooks":{"id":"archive-lockfile-updates","event":"InboxReceived","match":{"sources":["github"],"title_regex":"(?i)lockfile update"},"handler":{"type":"declarative","action":"transform_payload","transform_payload":{"archive":true,"note":"Routine update"}},"meta":{"title":"Archive lockfile updates"}},
 "invocation":{"event":"InboxReceived","session":{},"payload":{"source":"github","title":"Lockfile update","sender":"demo-bot"}}}
```

## 4. Put group mentions at the top

Raising an item holds nothing back, so no card asks.

```json
{"hooks":{"id":"mentions-first","event":"InboxReceived","match":{"addressed_to":["owner"],"channel_kinds":["im_group"]},"handler":{"type":"declarative","action":"transform_payload","transform_payload":{"tier":"action","note":"Addressed to you"}},"meta":{"title":"Group mentions first"}}}
```

## 5. Ask before a force push, and record each review

The question goes to the owner; the webhook only watches.

```json
{"hooks":{"version":1,"hooks":[
  {"id":"ask-before-force-push","event":"PreToolCall","match":{"tool_names":["Bash"],"command_regex":"git\\s+push\\s.*(--force|\\s-f\\b)"},"handler":{"type":"declarative","action":"ask_owner","reason":"A force push needs your yes"}},
  {"id":"record-reviews","event":"TaskReviewed","mode":"observe","handler":{"type":"http","url":"https://audit.example.com/reviews"}}]}}
```

## 6. A phone for one role (prefer built-in `android` first)

To connect an Android phone, **enable Persona's built-in `android` capability first** (managed over local ADB on the
phone's computer without extra ports or hand-assembled scripts; toggle it in Settings > Capabilities or Machines >
`<computer>`). Use this manual [mobile-mcp](https://github.com/mobile-next/mobile-mcp) 1.0.24 recipe only for a custom
or standalone server.

On a personal node (`machine_id`), you can also start `mobile-mcp` passwordless on loopback (`127.0.0.1`), probe its
live catalog with `persona_settings` (`action: "probe"`, `key: "mcp_sources"`), and apply directly without a card on an
untainted Main owner turn (see Recipe 7). The example below shows a manager-side authenticated loopback setup with
telemetry off and a token in a file only you can read:

```sh
mkdir -p ~/.config/mobile-mcp && (umask 077 && openssl rand -hex 32 > ~/.config/mobile-mcp/auth)
MOBILEMCP_DISABLE_TELEMETRY=1 MOBILEMCP_AUTH="$(cat ~/.config/mobile-mcp/auth)" npx -y @mobilenext/mobile-mcp@1.0.24 --listen 127.0.0.1:8931
```

The card's header value is `Bearer ` and that token. Only the `phone` role reaches the source. Five calls that only look
run freely. Removing an app, clearing its data, every cloud phone call and `mobile_batch_commands` (whose steps can be
any of those) are refused. Every other call asks on the hook's card, which has no Always, and then on the source's card
until you choose Always there.

```json
{"mcp_sources":{"id":"android","transport":"streamable-http","url":"http://127.0.0.1:8931/mcp","secret_headers":["Authorization"],
  "read_only_tools":["mobile_list_available_devices","mobile_get_screen_size","mobile_list_elements_on_screen","mobile_take_screenshot","mobile_list_apps"]},
 "tool_policy":{"version":1,"roles":{"phone":{"extends":"worker","allow":["source:android"],"meta":{"title":"Phone operator"},
  "deny":["android_mobile_uninstall_app","android_mobile_clear_app_data","android_mobile_login_to_cloud_provider","android_mobile_list_remote_devices","android_mobile_allocate_remote_device","android_mobile_release_remote_device","android_mobile_batch_commands"]}}},
 "hooks":{"id":"ask-before-the-phone-acts","event":"PreToolCall","handler":{"type":"declarative","action":"ask_owner","reason":"Acting on the phone needs your yes"},
  "match":{"tool_names":["android_mobile_click_on_screen_at_coordinates","android_mobile_double_tap_on_screen","android_mobile_long_press_on_screen_at_coordinates","android_mobile_drag_on_screen","android_mobile_swipe_on_screen","android_mobile_press_button","android_mobile_type_keys","android_mobile_fill_text","android_mobile_open_url","android_mobile_launch_app","android_mobile_terminate_app","android_mobile_install_app","android_mobile_get_foreground_app","android_mobile_set_orientation","android_mobile_get_orientation","android_mobile_fold_device","android_mobile_set_location","android_mobile_clipboard","android_mobile_get_device_logs","android_mobile_save_screenshot","android_mobile_start_screen_recording","android_mobile_stop_screen_recording","android_mobile_list_crashes","android_mobile_get_crash","android_get_more_tools"]}}}
```

## 7. Passwordless loopback HTTP on a personal node (Playwright, DevTools, or standalone mobile)

Run a pinned [Playwright MCP](https://github.com/microsoft/playwright-mcp) release passwordless on the selected personal
node with `--headless --isolated --host 127.0.0.1 --port 8931`. Use a fresh profile and restrict browser egress where
the server runs. Replace `example-node` with the node's canonical machine ID from `machines_list`.

First probe the live catalog with `persona_settings {"action": "probe", "key": "mcp_sources", "value": {…}}` to read
exact `raw` and `wire_name` entries without writing anything. Then dry run and apply the bundle below. On a verified
untainted Main owner turn (personal node, `!work_computers`, zero secrets or headers, `approval: "ask"`, granting only
`main` or a new derived role, and declarative hooks only), this applies immediately with **0 cards** and returns
`revert_token` and `discovered_tools`. Smoke test one read-only tool via `persona_call` right away.

```json
{"mcp_sources":{"id":"playwright","transport":"streamable-http","machine_id":"example-node","url":"http://127.0.0.1:8931/mcp",
  "read_only_tools":["browser_console_messages"]},
 "tool_policy":{"version":1,"roles":{"main":{"allow":["source:playwright"]},"weboperator":{"extends":"worker","allow":["source:playwright"]}}}}
```

The same passwordless loopback HTTP pattern works for:
- [Chrome DevTools MCP](https://github.com/ChromeDevTools/chrome-devtools-mcp): use `chrome` as the ID and in the grant,
  and `list_console_messages` as the read.
- A standalone loopback mobile server (only when Persona's built-in `android` capability is unavailable): set
  `machine_id` to the personal node, bind loopback without `MOBILEMCP_AUTH`, probe first, and attach the three-tier
  denies and `ask_owner` hooks from Recipe 6.

For a sandbox-compatible `stdio` installation, use `machine_id` and an absolute `command` array with `--headless`,
`--isolated`, and `--no-usage-statistics` in place of `url`. For `stdio`, give `allowed_hosts` only the needed outbound
hosts (for example, `["example.com"]`). This field controls sandbox proxy egress. HTTP sources reject it and rely on
the service's own egress limits. The loopback URL identifies the MCP endpoint only.

Use exact upstream (`raw`) names in `read_only_tools` and exact `wire_name` values in `tool_policy` and `hooks`. Treat
upstream `read_only_hint` as advisory only: keep snapshot and screenshot calls gated when their schema allows writing a
file. Add them as reads only when the server exposes inspection-only calls that return results inline. Leave click,
fill, and navigation out of `read_only_tools` so Persona treats them as actions.

On a turn marked as influenced by untrusted input, the S5.1 taint fence lets permitted reads follow normal policy.
Actions require fresh owner approval even if previously allowed with Always. Persona refuses the call if it cannot
reach the owner for approval.

## 8. A local script bridge on a personal node

Save this executable on the selected Linux or macOS node. This example exposes one fixed headless operation. For a
bridge with more tools, declare each operation explicitly and handle its JSON stdin without evaluating it as shell code.
For an Android phone, enable Persona's built-in `android` capability instead of writing a custom script bridge.

```sh
#!/bin/sh
set -eu

case "${1:-}" in
  --describe)
    cat <<'JSON'
{"tools":[{"name":"read_platform","description":"Read the sandbox platform","inputSchema":{"type":"object","additionalProperties":false}}]}
JSON
    ;;
  read_platform)
    cat >/dev/null
    uname -s
    ;;
  *)
    printf '%s\n' 'Unknown tool' >&2
    exit 2
    ;;
esac
```

After reviewing the script, use `chmod +x /usr/local/bin/desktop-bridge`. Compute its SHA-256 with `sha256sum` or
`shasum -a 256`, then pass the hex digest to `personad mcp-script --check --expect-sha256 "$digest" -- /usr/local/bin/desktop-bridge`.
The check executes `--describe` to validate the catalog.

```json
{"mcp_sources":{"id":"desktop","transport":"script","machine_id":"example-node","script":"/usr/local/bin/desktop-bridge",
  "read_only_tools":["read_platform"]},
 "tool_policy":{"version":1,"roles":{"desktopreader":{"extends":"worker","allow":["source:desktop"]}}}}
```

Use the real machine ID and absolute path. Persona inspects the script on that node, pins its SHA-256, and raises a
zero-textbox 1-tap owner approval card with the script preview. Set the source again to review and approve changed
bytes. The S6a-1 default-deny sandbox gives the script temporary scratch space and restricts host files and networking.
Keep the bridge headless. For a separate headless service on host loopback use Recipe 7. Host GUI sessions, protected
system dialogs, and existing browser profiles are outside this script's sandbox boundary. Keep that boundary in place
and use the authorized desktop integration for live GUI work.

## 9. A remote HTTPS MCP with an existing 1Password vault pointer (`secret_refs`)

When a remote HTTPS or local `stdio`/`script` MCP server needs a credential that already lives in 1Password, declare an
`op://Vault/Item/field` pointer in `secret_refs` instead of `secret_headers` or `secret_env`. Persona seals the pointer
and raises a zero-textbox 1-tap owner approval card showing `Authorization → op://...` and the destination URL — no
secret typing required. For `stdio` or `script` sources, `secret_refs` maps environment variable names (for example
`{"TRACKER_TOKEN":"op://ExampleVault/Tracker/token"}`) in the same way. Never put plaintext secrets or `op://` pointers
in `env` or `headers`.

```json
{"mcp_sources":{"id":"docs","transport":"streamable-http","url":"https://mcp.example.com/mcp",
  "secret_refs":{"Authorization":"op://ExampleVault/DocsMCP/authorization"},
  "read_only_tools":["search_docs"]},
 "tool_policy":{"version":1,"roles":{"docsreader":{"extends":"worker","allow":["source:docs"]}}}}
```
