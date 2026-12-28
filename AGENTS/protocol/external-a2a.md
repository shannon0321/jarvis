# External Agents over A2A v1.0

Persona talks to every other agent through one engine (`server/internal/a2aengine`), inside the owner's machines and
out of them alike. An exchange is an envelope: sender, receiver, an A2A v1.0 message (`server/internal/a2awire`,
the Linux Foundation `lf.a2a.v1` model), the binding that carries it and the receiver's trust zone. The engine refuses
at the outbound red line every part bound for a paired or external agent that holds a credential or a private path,
hands the rest to the binding and audits each exchange (its shape, never its content) in `a2a_audit` for 30 days.

[Chinese version / 中文版](external-a2a.zh-Hans.md)

## Bindings and trust zones

| Binding | Reaches | Notes |
| --- | --- | --- |
| `internal-runtime` | An Agent session on the owner's computers | The existing `a2a_send` delivery (node socket, mid-turn steer, echoed receipt) runs unchanged as the binding. A session is projected as an A2A Agent Card with one `PERSONA-RUNTIME` interface at `persona://session/<machine>/<session>`, made when asked and never stored. Trust zone `owner`. |
| `standard-a2a-v1` | A standard A2A v1.0 agent over HTTPS | JSON-RPC 2.0 or HTTP+JSON, `A2A-Version: 1.0` on every request, `SendStreamingMessage` (SSE) when the card streams, `GetTask` polling with a doubling gap (2 s to 5 min), `CancelTask`, `INPUT_REQUIRED` answered on the same task and context. Phase 1 opens no public webhook. |
| `reverse-pull-lease` | A private agent behind a firewall | The agent pulls its tasks with a scoped credential; nothing is posted to it. |
| `persona-push-v1` | A peer of Persona's original protocol | `persona.a2a.v1` push with callbacks, unchanged. |

A peer is `paired` (an agent the owner runs elsewhere) or `external` (anyone else's). Both are outbound zones.

## Registering a standard agent

1. `POST /api/v1/a2a/discover` `{url, egress_policy?, jws_mode?, pinned_thumbprint?}` reads
   `https://<host>/.well-known/agent-card.json` with no credential of any kind (no `Authorization`, no cookie, no API
   key) and answers the card checked: interfaces, skills, security schemes with what Persona can satisfy, the
   signature check, warnings and `card_sha256` (SHA-256 of the RFC 8785 canonical card).
2. `POST /api/v1/a2a/peers` `{id, binding: "standard-a2a-v1", card_url, trust_zone, egress_policy, jws_mode,
   pinned_thumbprint?, approved_sha256}` reads the card again and refuses it with `a2a_card_changed` unless its hash is
   still the one the owner approved. The peer's interface is the card's first https `JSONRPC` or `HTTP+JSON`
   interface of protocol version 1.
3. `PUT /api/v1/a2a/peers/{id}/credentials/{scheme_id}` stores the credential of one security scheme of the approved
   card (below). `POST /api/v1/a2a/peers/{id}/test` reads the card again and tries the credential.

### Card safety

- A card is at most 64 KiB, 16 levels deep and 64 skills. Its text is cleaned of control, bidi and zero-width
  characters. Whatever an agent says about itself or produces reaches a model wrapped in
  `<external-agent-card trust="untrusted" peer="…">`, which its content cannot close.
- Signatures (`jws_mode`): `off`, `verify_if_present` (default; an unsigned card is accepted, a signature that fails is
  not) or `required`. A signature is a JWS over the card's RFC 8785 canonical form without `signatures`
  (ES256, ES384, EdDSA, RS256, PS256). The key is a `jku` key set on the card's own https origin, or a header `jwk`
  only when its RFC 7638 thumbprint equals the pinned one; a pinned thumbprint also binds the `jku` key.
- Rug-Pull: the card is read again every 6 hours, on probe and on test. A change of its interfaces, security schemes
  or requirements, or signers, or a signature that no longer verifies, pauses the peer (`review.state:
  pending_review`, `review.changed`) until `POST /api/v1/a2a/peers/{id}/approve-card {card_sha256}` approves the
  card the owner saw. Other changes are taken as they come. A paused peer is offered no task.

### Egress

Every request to a standard agent, its card, its key set and its token endpoint goes through
`server/internal/egressguard`: the name is resolved once and the connection goes to the address that was checked
(DNS rebinding safe); TLS 1.2 or later; no proxy; never `InsecureSkipVerify`. Unspecified, link-local, cloud metadata,
multicast and reserved addresses are always refused. The peer's `egress_policy` decides the rest: `public_only`
(default), `allow_private` (RFC 1918, ULA, CGNAT) or `allow_loopback`. A card follows at most 3 redirects on its own
origin; an RPC follows none.

### Credentials

| Scheme on the card | Credential kind | Body of `PUT …/credentials/{scheme_id}` |
| --- | --- | --- |
| `httpAuthSecurityScheme` Bearer | `bearer` | `{kind, token}` |
| `httpAuthSecurityScheme` Basic | `basic` | `{kind, username, password}` |
| `apiKeySecurityScheme` header, cookie or query | `api_key` | `{kind, key}` (query is marked weak) |
| `oauth2SecurityScheme` `clientCredentials` | `oauth2_client_credentials` | `{kind, client_id, client_secret, scopes?, confirm_token_url?}` |

`implicit` and `password` flows are refused (`a2a_scheme_unsupported`). A token URL must be https and pass the egress
guard; on another site than the agent's interface it needs `confirm_token_url: true` (else 409
`a2a_token_url_unconfirmed`). Tokens are renewed 60 seconds before they expire. Secrets and tokens are sealed with the
manager's key in `a2a_peer_credentials` (listed in `db/sealed.go`, so key rotation re-seals them). Nothing of a
secret is ever answered: a peer lists `has_credential`, `scheme_id`, `interface_origin`, an 8-hex `fingerprint` and
`expires_at`. A credential is bound to `(peer, scheme, interface origin)` and is sent only to that exact origin.

## Reverse pull-lease

Register with `{id, binding: "reverse-pull-lease", name, trust_zone}` and mint a scoped device credential holding
`a2a.lease:<peer_id>` (never bare). The agent then calls, with that credential:

| Route | Body | Answer |
| --- | --- | --- |
| `POST /api/v1/a2a/lease/{peer_id}/pull` | `{max?: 1..10, lease_seconds?: 30..3600}` | `{leases: [{lease_id, lease_expires_at, task, skill_hint?}]}`; `task` is an A2A Task whose `history` holds Persona's messages |
| `POST /api/v1/a2a/lease/tasks/{task_id}/renew` | `{lease_id, lease_seconds?}` | `{lease_expires_at, cancel_requested}` |
| `POST /api/v1/a2a/lease/tasks/{task_id}/report` | `{lease_id, status: TaskStatus, artifacts?: [Artifact], append?}` | `{task_id, state, cancel_requested}` |

A lease that runs out puts its task back in the queue; after 5 lapses the task fails. `TASK_STATE_INPUT_REQUIRED`
waits for the delegating Agent's answer, which the next pull carries. When the owner cancels, renew and report answer
`cancel_requested: true`; report `TASK_STATE_CANCELED` to confirm. Artifacts are at most 256 KiB each and 4 MiB per
task.

The credential may also come first. An agent that holds a credential whose only scope is `a2a.lease:<peer_id>` asks
to be registered with `POST /api/v1/a2a/lease/{peer_id}/pairing` `{name?, description?}` (`personad hub a2a-pair
--token-file <file>` sends it). The answer is `{peer_id, state: "pending_approval" | "registered", duplicate?,
expires_at?}`. The request lives in memory for 24 hours and grants nothing: the peer does not exist until the owner
approves it with `POST /api/v1/a2a/pairing-requests/{peer_id}/approve` (owner only; listed by
`GET /api/v1/a2a/pairing-requests`). Approval checks that the asking credential is still live and registers a
`reverse-pull-lease` peer in the `paired` zone, exactly as the form above. `…/reject` drops the request and blocks the
id for 10 minutes. A waiting request is answered unchanged, each id may ask 6 times a minute, and at most 20 requests
wait (`429 a2a_pairing_limited`).

## persona-push-v1 callbacks

A callback credential is bound to one peer: `a2a.callback:<peer_id>` reports only on that peer's tasks; a report on
another peer's task is refused with 403 before anything about it is told. The bare `a2a.callback` of older
credentials still works for every peer and is marked broad in the web app. A task of another binding takes no
callback. When a push peer's `card_url` is not on its endpoint's origin, its token is not sent with the card read.

## The four A2A tools

The tools stay four (`a2a_sessions`, `a2a_read`, `a2a_send`, `a2a_create`); what they show of an external agent grows
only as asked:

| Call | Shows | Budget |
| --- | --- | --- |
| `a2a_sessions` | each enabled peer on one line (`kind`, `session_id`, `title`, `about`, `status`, `skills`), at most 20 and a `more` line | 180 B a peer |
| `a2a_sessions query=…` | the five best skills, a local deterministic word match over the approved cards | 600 B |
| `a2a_read peer:<id>` | the card in short, recent tasks | 6 KB |
| `a2a_read peer:<id>#skill:<sid>` | one skill in full | 2 KB |
| `a2a_read xa2a_…` | a delegated task | 3 KB |
| `a2a_read xa2a_…#artifact:<aid>` | one artifact, cut | 32 KiB |
| `a2a_send peer:<id>#skill:<sid>` | delegates with `metadata.skillHint` | |
| `a2a_send xa2a_…` | answers an agent waiting for input (standard, pull-lease) | |
| `a2a_send xa2a_… cancel:true` | withdraws the task (`CancelTask` for a standard agent) | |

Only the conversation that delegated a task, or one of the assistant's, may answer or cancel it.

`a2a_send` to an external agent answers as it does for an Agent of this hub: `delivery` (`waiting` while pending,
`delivered` once the peer took it, `failed` when it was refused, blocked before it left or withdrawn earlier; a
withdrawal that went through reads `delivered`) and `title`, the agent's name, beside `task_id`, `session_id` and
`state`. The transcript reads an older answer, which has no `delivery`, by its `state`.

## Supervision as A2A tasks

`GET /api/v1/a2a/projections?limit=` (owner only) projects supervised to-dos as A2A Tasks without storing anything:
`todo:<id>`, the state from the to-do and its review, the supervisor reports as history, and one artifact per
criterion with evidence plus a `review` artifact. The read-only projection remains available to older clients.
Manage connections under Settings → External assistants (/settings?tab=connections). Select a row with
&connection=ID. Tasks → Delegated (/todos?view=external) lists only delegated tasks. Old /outbox/a2a
and /outbox?view=a2a links open this view. A task parameter selects its detail or the internal to-do
for a todo: address.

## Connection lifecycle

The Manager checks the configuration version and identity generation when it applies a change.
A stale writer receives HTTP 409 with `a2a_connection_changed`. A pull records contact in the
same transaction as its grants without changing the configuration version. Disabling a connection
stops new leases and renewals. An existing lease may finish before its current deadline.

Removing a connection closes its outstanding work, erases the local credentials and retires the
identity. Historical tasks remain readable. Use a new ID for manual registration. Removal does not
revoke the device token at its issuer or undo work already delivered to another system.

Existing unbound connections keep their scoped access. A registration bound to a device credential
requires trusted proof from its issuer. Its first matching pull verifies contact and grants no work.

### Pairing from main chat

The deferred `persona_settings` declaration for main chat adds the resource `connections.a2a`.
Use `get` for input fields or a peer's current version. `add`, `test`, `set` and `remove` prepare an
operation. A proposal returns only the interaction ID, operation ID, state and expiry. The runtime must
attest the active session and call. The manager also checks the current main chat, its instance,
the local owner input ID, the applied transcript and the corresponding top-level tool call.
An unsupported runtime cannot propose a change. Manual setup remains available in Settings.

The owner reviews a `connection_approval` permission card within ten minutes. The native client sends
`allow` and the selected digest in `action` to `POST /api/v1/interactions/{id}/resolve` with
`X-Persona-Connection-Approval: connection_approval_v1`. The Hub verifies the full device again and
binds the decision to the interaction and manager over the bus. A capability header alone grants
nothing. Standing permissions, channel replies and notification shortcuts cannot resolve this card.
A pending in-memory decision is lost on restart. Read back the state before preparing another.

For a pull connection, `credential_ref: existing-match` reuses one active device grant with exactly
`a2a.lease:<peer_id>`. With multiple matches the owner selects a specific grant. Legacy device
grants cannot be attributed automatically when more than one manager is installed. With no match,
or an explicit `new` request, approval creates a disabled reservation. Only the approving device
requests one scoped credential directly from `POST /api/v1/auth/tokens`. Within two minutes it sends
only the new credential ID in `credential_id` to `POST /api/v1/a2a/connection-operations/{id}/attach`
with the same capability and manager. The secret is available for explicit copying outside the chat.
The panel clears it on copy, page exit, device or manager change, or after one minute. If a response
is lost, check Settings before issuing again. Revoke any unused credential in Devices.

Registration and an explicit pull check open a two-minute observation window. The matching request
commits the observation and returns an empty lease list even with work queued. The next normal pull
can take work. A local condition wakes only the originating main chat, once per operation. A timeout
means no contact in that window. A later request can verify the identity without repeating the wake.
Replacing a credential requires no open work and closes the previous generation immediately.
The client revokes that exact credential at the issuer and checks the result separately.

For standard HTTPS connections the owner authorizes anonymous discovery, then reviews the selected
interface. Registration reads the card again and checks the reviewed hash. A legacy push endpoint
requires an explicit HTTPS destination. Neither workflow submits a business task. A verified card
does not establish that the task interface accepts credentials or can complete work. Use manual
setup for direct connections requiring provider-specific secrets.
