// ---- external A2A (server/internal/assistant/peera2a types.go): Agents outside Persona and the tasks delegated to them ----

export type A2ATaskState = "pending" | "accepted" | "needs_input" | "completed" | "failed" | "cancelled" | "blocked_dlp";

/** How Persona reaches a peer: a Standard A2A v1.0 client, a private Agent that pulls its tasks under a lease, or the
 *  older persona.a2a.v1 push. A manager before Standard A2A sends none: persona-push-v1. */
export type A2ABinding = "standard-a2a-v1" | "reverse-pull-lease" | "persona-push-v1";
/** Paired: an Agent the owner runs; external: anyone else's. */
export type A2ATrustZone = "paired" | "external";
/** Which addresses the peer's interface may resolve to (server/internal/egressguard). */
export type A2AEgressPolicy = "public_only" | "allow_private" | "allow_loopback";
/** How the card's JWS signature is checked, and what the check found. */
export type A2AJWSMode = "off" | "verify_if_present" | "required";
export type A2AJWSStatus = "off" | "unsigned" | "verified" | "failed";
/** The write-only credential kinds a supported security scheme takes. */
export type A2ACredentialKind = "bearer" | "basic" | "api_key" | "oauth2_client_credentials";

export interface A2ASkill {
  id: string;
  name: string;
  description?: string;
  tags?: string[];
}

/** One security scheme of a peer's card; `detail` is the scheme's own words (bearer, basic, "header X-API-Key", a token
 *  URL); `warning` a code (lib/peer-a2a.ts a2aWarning). */
export interface A2ASecurityScheme {
  id: string;
  kind: "apiKey" | "httpAuth" | "oauth2" | "openIdConnect" | "mtls" | string;
  detail: string;
  supported: boolean;
  warning?: string;
}

/** What the manager holds for a scheme. Never the secret: whether one is set, its 8-hex fingerprint, its expiry. */
export interface A2ACredentialSummary {
  scheme_id: string;
  kind: A2ACredentialKind | string;
  has_credential: boolean;
  interface_origin: string;
  fingerprint?: string;
  expires_at?: string;
  token_url_confirmed?: boolean;
}

export interface A2AJWSInfo {
  mode: A2AJWSMode | string;
  status: A2AJWSStatus | string;
  kid?: string;
  thumbprint?: string;
  pinned_thumbprint?: string;
  error?: string;
}

/** A card whose security-critical parts changed since the owner approved it pauses the peer (pending_review). */
export interface A2AReview {
  state: "approved" | "pending_review" | string;
  /** interfaces | securitySchemes | securityRequirements | signers */
  changed?: string[];
  detected_at?: string;
}

export interface A2ALeaseInfo {
  /** "a2a.lease:<id>" */
  scope: string;
  active_leases: number;
  last_pull_at?: string;
}

export interface A2APeer {
  managed?: boolean;
  id: string;
  name: string;
  description?: string;
  endpoint_url: string;
  card_url?: string;
  capabilities: string[];
  has_auth_token: boolean;
  enabled: boolean;
  max_per_hour?: number;
  card_checked_at?: string;
  card_error?: string;
  created_at: string;
  updated_at: string;
  // Standard A2A and pull-lease peers (absent from older managers)
  binding?: A2ABinding | string;
  trust_zone?: A2ATrustZone | string;
  egress_policy?: A2AEgressPolicy | string;
  interface_url?: string;
  protocol_binding?: "JSONRPC" | "HTTP+JSON" | string;
  skills?: A2ASkill[];
  security_schemes?: A2ASecurityScheme[];
  credentials?: A2ACredentialSummary[];
  jws?: A2AJWSInfo;
  card_sha256?: string;
  approved_sha256?: string;
  review?: A2AReview;
  lease?: A2ALeaseInfo;
}

/** POST /a2a/discover: the card read with no credential, for the owner to review before adding the peer. */
export interface A2ADiscoveryRequest {
  url: string;
  egress_policy?: A2AEgressPolicy;
  jws_mode?: A2AJWSMode;
  pinned_thumbprint?: string;
}

export interface A2ADiscoveryInterface {
  url: string;
  protocol_binding: string;
  protocol_version: string;
  supported: boolean;
}

export interface A2ADiscovery {
  card_url: string;
  card_sha256: string;
  security_sha256: string;
  suggested_id: string;
  name: string;
  description: string;
  version: string;
  provider?: string;
  interfaces: A2ADiscoveryInterface[];
  skills: A2ASkill[];
  security_schemes: A2ASecurityScheme[];
  jws: A2AJWSInfo;
  streaming: boolean;
  /** Codes (lib/peer-a2a.ts a2aWarning); an unknown one is shown as it is. */
  warnings: string[];
}

/** POST /a2a/peers for a Standard A2A peer: `approved_sha256` is the discovery's card_sha256 (409 a2a_card_changed when
 *  the card changed since). */
export interface A2AStandardPeerInput {
  id: string;
  name?: string;
  binding: "standard-a2a-v1";
  card_url: string;
  trust_zone: A2ATrustZone;
  egress_policy: A2AEgressPolicy;
  jws_mode: A2AJWSMode;
  pinned_thumbprint?: string;
  approved_sha256: string;
}

/** POST /a2a/peers for a private Agent that pulls its tasks with a lease credential. */
export interface A2ALeasePeerInput {
  id: string;
  name: string;
  description?: string;
  binding: "reverse-pull-lease";
  trust_zone: A2ATrustZone;
}

/** GET /a2a/pairing-requests: an Agent holding the lease credential the owner issued (its only scope
 *  a2a.lease:<peer_id>) asks to be added. It can do nothing until the owner approves (POST …/{peer_id}/approve adds a
 *  paired pull-lease peer) or rejects (POST …/{peer_id}/reject) it. `credential_hint`: the credential's last characters. */
export interface A2APairingRequest {
  peer_id: string;
  name: string;
  description?: string;
  state: "pending_approval" | (string & {});
  credential_hint?: string;
  requested_at: string;
  expires_at: string;
}

/** PUT /a2a/peers/{id}/credentials/{scheme_id}: write-only; the answer is the summary, never the secret. */
export type A2ACredentialInput =
  | { kind: "bearer"; token: string }
  | { kind: "basic"; username: string; password: string }
  | { kind: "api_key"; key: string }
  | { kind: "oauth2_client_credentials"; client_id: string; client_secret: string; scopes?: string[]; confirm_token_url?: boolean };

/** POST /a2a/peers/{id}/test */
export interface A2APeerTestResult {
  ok: boolean;
  card: "ok" | "changed" | "error" | string;
  auth: "ok" | "missing" | "error" | "none" | string;
  detail?: string;
}

export interface A2ACallbackRef {
  kind: "todo" | "decision" | "inbox" | "conversation" | string;
  id: string;
}

export interface A2ATask {
  task_id: string;
  idempotency_key: string;
  epoch: number;
  peer_id: string;
  intent: string;
  instruction: string;
  input: Record<string, unknown>;
  constraints: { autonomous_send: boolean; allow_broadcast: boolean };
  callback_ref: A2ACallbackRef;
  origin_kind: string;
  machine_id?: string;
  session_id?: string;
  state: A2ATaskState | string;
  external_task_id?: string;
  summary?: string;
  output?: Record<string, unknown>;
  error?: string;
  policy_rule?: string;
  attempt: number;
  next_attempt_at?: string;
  route_target?: string;
  routed_at?: string;
  created_at: string;
  updated_at: string;
  finished_at?: string;
  // Standard A2A (absent from older managers)
  binding?: A2ABinding | string;
  /** The peer's own A2A v1.0 state (TASK_STATE_*). */
  a2a_state?: string;
  context_id?: string;
  skill_hint?: string;
  artifact_count?: number;
}

/** One part of an artifact: text, structured data, a link, or bytes (only their count comes to the page). */
export interface A2AArtifactPart {
  kind: "text" | "data" | "url" | "raw" | string;
  text?: string;
  data?: unknown;
  url?: string;
  media_type?: string;
  bytes?: number;
}

export interface A2AArtifact {
  artifact_id: string;
  name?: string;
  description?: string;
  parts: A2AArtifactPart[];
  updated_at: string;
}

export interface A2AEvent {
  seq: number;
  source: string;
  state: string;
  summary?: string;
  error?: string;
  http_status?: number;
  at: string;
}

export interface A2ATaskDetail extends A2ATask {
  events: A2AEvent[];
  artifacts?: A2AArtifact[];
}
