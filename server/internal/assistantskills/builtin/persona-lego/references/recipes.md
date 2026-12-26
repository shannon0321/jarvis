# Recipes

Each block is a `value` for `persona_settings` with `key: lego_bundle`. Dry run it first. `tool_policy` replaces the whole
policy: `get` it and add your entry to what is there. A role of your own limits Persona's tools only; a CLI's own file
and shell tools follow its permission mode and your hooks.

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

## 6. A phone for one role

[mobile-mcp](https://github.com/mobile-next/mobile-mcp) 1.0.24 drives an Android phone over local ADB. Run it on the
computer of Persona's manager, on loopback only, with telemetry off and a token in a file only you can read:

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
