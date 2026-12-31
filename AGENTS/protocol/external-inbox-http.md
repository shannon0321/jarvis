# External Inbox HTTP Ingestion API

This document specifies the minimal, standardized HTTP API for pushing external
messages into Persona from user scripts, webhooks, cron jobs, or any external
program without maintaining channel plugins.

## Design principles

1. **Single category (`inbox`)**: Every ingested message lands directly in the
   unified **Inbox** with zero background model calls (`triaged_by: "rules"`,
   `tier: "action"`).
2. **Explicit opt-in to the main conversation**: By default
   (`deliver_to_main: false`), a push requests no direct delivery. Approved Inbox hooks can route it independently. When the caller
   explicitly sets `deliver_to_main: true`, Persona also forwards the message
   into the existing main conversation as an Inbox message with source attribution and
   canonical provenance envelope so it never impersonates an owner instruction.
3. **Least-privilege authentication**: Reuses Persona's Hub Bearer token and
   scoped device credential system (`inbox.ingest`).
4. **Durable idempotency**: Deduplicated atomically on `(source, external_id)`
   in SQLite (`inbox_http_ingests`), preventing duplicate Inbox items and
   duplicate main-conversation deliveries across retries and restarts.

## Approved routing

**Rule.** The manager evaluates `InboxReceived` gates at arrival in the owner's timezone. A gate can change
the tier seen by subsequent gates and observers. A cooldown starts with the first matching source, adapter,
sender and title. During the window a repeat is archived. Filing suppresses automatic delivery, including
a requested direct send. Distinct external IDs still have their own receipts.

An approved observer can send a batch to Main or a dedicated Agent. For quiet triage keep `deliver_to_main`
false and use one specialist observer. A reuse key keeps the Agent across runs. Without a key each batch
gets a fresh session. Only a question or block about an assigned item goes to Main. See the
[hook settings](../../server/internal/prompts/assistant/settings_hooks.md) for the rule format.

**Rule.** A dedicated Codex observer uses a read-only sandbox with approvals disabled, including when its
model tier specifies full access. The worker role can still mark assigned items through Persona. Use
`role: "read_only"` to withhold that tool as well.
**Reject** reusing a session with interactive or writable shell access or a stale runner. A new assignment can
start fresh. An uncertain delivery stays bound to its original session. The
[native replay](../../server/internal/node/harness/codex/companion_store_test.go) checks start and resume.

**Reject** treating sender-supplied identity or trust as authorization, giving a worker unrelated items,
or forwarding a routine completion. The [delivery replay](../../server/internal/assistant/inbox_observe_test.go)
checks the handoff, including the external lineage of an escalation.

## Authentication and token issuance

All requests authenticate with a standard Hub Bearer token:

```http
Authorization: Bearer <token>
```

Use a dedicated least-privilege scoped token carrying only the `inbox.ingest`
scope. A token with `scopes: ["inbox.ingest"]` can call only
`POST /api/v1/inbox/messages`; every other Hub endpoint (reading Inbox, reading
or controlling Agent sessions, WebSocket streams, settings, token management)
returns `403 permission_denied`.

### Issuing an `inbox.ingest` token

- **Hub CLI**: On the Hub host, run:

  ```sh
  personad hub token create --name "Monitoring alerts" \
    --scope inbox.ingest --out-file ./inbox-credential.json
  ```

  Repeat `--scope` to combine grants. The command writes the token to a new
  private JSON file and prints the credential ID and scopes. Sign the credential
  out in **Settings › Devices** to revoke it.

- **HTTP API** (using the Hub master token or any full paired device token):

```bash
curl -X POST 'https://hub.example.com/api/v1/auth/tokens' \
  -H 'Authorization: Bearer <full-or-master-token>' \
  -H 'Content-Type: application/json' \
  -d '{
    "name": "Monitoring alerts",
    "kind": "other",
    "scopes": ["inbox.ingest"]
  }'
```

Response (`200 OK`):

```json
{
  "id": "dev_example123",
  "token": "jd_example_secret_token",
  "role": "scoped",
  "name": "Monitoring alerts",
  "scopes": ["inbox.ingest"]
}
```

Verify `"role": "scoped"` and `"scopes": ["inbox.ingest"]` before placing the
token in an external script.

## Endpoint

```http
POST /api/v1/inbox/messages
Content-Type: application/json
Authorization: Bearer <token>
```

- Maximum request body size: **256 KiB** (larger bodies return `413 payload_too_large`).
- Unknown top-level JSON fields are rejected (`400 invalid_json`); place custom
  fields inside `metadata`.

### Request fields

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `source` | string | Yes | External source identifier (`1-64` chars, lowercased, matching `^[a-z0-9][a-z0-9._-]{0,63}$`, e.g. `ci-alerts`, `billing.webhook`). |
| `external_id` | string | Yes | Caller-defined unique message ID within `source` (`1-256` chars, no control characters). Together `(source, external_id)` is the idempotency key. |
| `sender` | string or object | Yes | Sender label as a string (`"Alert Bot"`) or object `{"id?","name?","handle?"}` with at least one non-empty string field (each at most `160` chars). |
| `title` / `subject` | string | No | Optional short title (`<= 240` chars, single-line normalized). Either `title` or `subject` may be provided; providing different values for both returns `400 conflicting_fields`. Defaults to the first non-empty line of `content` (clipped to 80 chars). |
| `content` / `text` | string | Yes | Message body (`1-64000` chars, no NUL bytes). Either `content` or `text` may be provided; providing different values for both returns `400 conflicting_fields`. |
| `timestamp` | string | No | Optional RFC3339 / RFC3339Nano timestamp (converted to UTC). Defaults to server receive time. |
| `metadata` | object | No | Optional JSON object (`<= 32 KiB` compacted, no NUL bytes) stored verbatim on the Inbox item. If `metadata.url` is a valid `https://` URL without userinfo (`<= 2048` bytes), it is surfaced as the Inbox item's open link. |
| `deliver_to_main` | boolean | No | Default `false`. When `true`, Persona also forwards the message to the existing main conversation as an Inbox message with source attribution. |
| `adapter_id` | string | No | The channel adapter that received the message (`1-64` chars, `^[a-z0-9][a-z0-9._-]{0,63}$`). Every field below needs it. A scoped credential must also hold the adapter's identity scope `outbox.dispatch:<adapter_id>` (the name issued credentials already carry), so one adapter cannot speak for another (`403 adapter_not_authorized`). |
| `account_id` | string | No | The adapter's account (one bot of several). |
| `channel_kind` | string | No | `im_dm`, `im_group`, `im_topic`, `email` or `webhook`. |
| `conversation` | object | No | `{id, name?, thread_id?, root_message_id?, parent_message_id?, url?}`. |
| `mentions` / `attachments` | array | No | At most 100 / 20 entries, stored as given. |
| `quote` / `reply_target` | object | No | Stored as given. |
| `can_reply` | boolean | No | Default `true`. Stored as given. |
| `trust_level` | string | No | `owner_verified`, `external_untrusted` or `system`. The adapter may omit this metadata. `owner_verified` in an `im_dm` marks the thread as the owner's. |

The channel fields are stored on the item as `metadata.channel` (a request may not set `metadata.channel` itself).

### Response body

- `201 Created`: Newly ingested message persisted to Inbox (and main delivery
  attempted if `deliver_to_main: true`).
- `200 OK`: Duplicate `(source, external_id)` detected; no duplicate Inbox item
  was created and main delivery was not re-triggered.

```json
{
  "item_id": "http:5f7c2b0e91a4d3c812ab45cd67ef8901",
  "source": "ci-alerts",
  "external_id": "build-20261208-42",
  "category": "inbox",
  "duplicate": false,
  "deliver_to_main": false,
  "main_delivery": {
    "requested": false,
    "status": "skipped"
  }
}
```

#### `main_delivery` object

| Field | Type | Description |
| --- | --- | --- |
| `requested` | boolean | Mirrors the original request's `deliver_to_main`. |
| `status` | string | `"skipped"` (when `deliver_to_main` is `false` or a gate archives the item), `"delivered"`, or `"failed"`. |
| `machine_id` | string | Present when `status == "delivered"`. |
| `session_id` | string | Present when `status == "delivered"`. |
| `code` | string | Present when `status == "failed"`: `no_main_conversation`, `work_assistant`, `main_unavailable`, or `main_delivery_failed`. |
| `error` | string | Short failure description when `status == "failed"`. |

When `deliver_to_main: true` fails (for example, no main conversation exists or
its host is offline), the HTTP status is still **`201 Created`** because the
message was durably saved to Inbox. Persona never auto-starts a new main
conversation from an external push.

## Inbox message provenance (`deliver_to_main: true`)

External HTTP deliveries retain the original sender and Inbox provenance:

- The payload is wrapped in a canonical `<persona-envelope>` (`channel: "inbox"`,
  `kind: "external_message"`) with embedded Persona envelope and context tags escaped.
- The message is sent with `VerbatimText: true` (no `@workspace` expansion),
  `resume_only: true`, `message_source.kind = "inbox"`, and a deterministic
  `once_id`, with **no** `client_msg_id` and **no** owner-authored provenance.
- Turn tracking classifies it as `system` (preemptible by the owner), and UI
  transcripts render it as an external Inbox notice.
- The message asks the conversation to get the owner's authorization for
  destructive, irreversible or privileged actions.

## Examples

### 1. Push into Inbox only (default)

```bash
curl -X POST 'https://hub.example.com/api/v1/inbox/messages' \
  -H 'Authorization: Bearer jd_example_secret_token' \
  -H 'Content-Type: application/json' \
  -d '{
    "source": "ci-alerts",
    "external_id": "run-10482",
    "sender": {
      "name": "CI Bot",
      "handle": "@ci-bot"
    },
    "title": "Main branch tests failed",
    "content": "Suite unit-tests failed with 2 errors on commit abc1234.",
    "timestamp": "2026-12-08T05:00:00Z",
    "metadata": {
      "url": "https://ci.example.com/runs/10482",
      "branch": "main"
    }
  }'
```

### 2. Push into Inbox and forward to main conversation

```bash
curl -X POST 'https://hub.example.com/api/v1/inbox/messages' \
  -H 'Authorization: Bearer jd_example_secret_token' \
  -H 'Content-Type: application/json' \
  -d '{
    "source": "uptime-monitor",
    "external_id": "inc-20261208-01",
    "sender": "Uptime Monitor",
    "title": "API gateway 5xx rate above 5%",
    "content": "Error rate reached 7.4% over the last 3 minutes on eu-west.",
    "metadata": {
      "url": "https://status.example.com/incidents/20261208-01",
      "severity": "critical"
    },
    "deliver_to_main": true
  }'
```

Example response (`201 Created`):

```json
{
  "item_id": "http:9c3b8e04f1a2d7e583b4190c6a2f1d74",
  "source": "uptime-monitor",
  "external_id": "inc-20261208-01",
  "category": "inbox",
  "duplicate": false,
  "deliver_to_main": true,
  "main_delivery": {
    "requested": true,
    "status": "delivered",
    "machine_id": "home-server",
    "session_id": "ses_example_main"
  }
}
```

## Error codes

| HTTP Status | `code` | Meaning |
| --- | --- | --- |
| `400` | `invalid_json` | Malformed JSON, unknown field, or trailing tokens |
| `400` | `invalid_source` | Missing or malformed `source` |
| `400` | `invalid_external_id` | Missing, overlong, or control-char `external_id` |
| `400` | `invalid_sender` | Missing or invalid `sender` |
| `400` | `invalid_content` | Missing, NUL-containing, or overlong `content` / `text` |
| `400` | `invalid_title` | Overlong or control-char `title` / `subject` |
| `400` | `invalid_timestamp` | Non-RFC3339 `timestamp` |
| `400` | `invalid_metadata` | Non-object, NUL-containing, or `> 32 KiB` `metadata` |
| `400` | `conflicting_fields` | Both `content` & `text` or both `title` & `subject` given with different values |
| `400` | `invalid_channel` | A channel field without `adapter_id`, or a malformed channel field |
| `403` | `adapter_not_authorized` | The credential does not dispatch for `adapter_id` |
| `401` | `invalid_token` | Missing, invalid, or revoked Bearer token |
| `403` | `permission_denied` / `forbidden` | Credential lacks `inbox.ingest` scope or disallowed role |
| `413` | `payload_too_large` | Request body exceeds 256 KiB |
| `503` | `assistant_offline` / `inbox_unavailable` | Manager offline or Inbox storage unavailable |
