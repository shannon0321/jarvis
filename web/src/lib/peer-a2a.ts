// External A2A (server/internal/assistant/peera2a): the Agents outside Persona the owner registered, and the tasks
// Persona delegated to them, with where each report went back to. Three bindings reach a peer: a Standard A2A v1.0
// client (the card is read with no credential, reviewed, and pinned by its hash: a later change to its security-critical
// parts pauses the peer until the owner approves it again), a private Agent that pulls its tasks under a lease, and the
// original push protocol.
import { api, ApiError, enc, errorText } from "./api";
import { BASE } from "./base";
import { t } from "../i18n";
import type {
  A2AArtifact, A2AArtifactPart, A2ACredentialInput, A2ACredentialKind, A2ACredentialSummary, A2ADiscovery,
  A2ADiscoveryRequest, A2ALeasePeerInput, A2APeer, A2APeerTestResult, A2ASecurityScheme,
  A2AStandardPeerInput, A2ATask, A2ATaskDetail,
} from "./types";

/** The collaboration view's filters, each a set of task states. */
export const A2A_FILTERS = {
  all: [] as string[],
  active: ["pending", "accepted", "needs_input"],
  completed: ["completed"],
  stopped: ["failed", "cancelled", "blocked_dlp"],
} satisfies Record<string, string[]>;

export type A2AFilter = keyof typeof A2A_FILTERS;

export const A2A_FILTER_ORDER: A2AFilter[] = ["all", "active", "completed", "stopped"];

export function listPeers(): Promise<{ peers: A2APeer[] }> {
  return api("/a2a/peers");
}

export function listA2ATasks(filter: A2AFilter): Promise<{ tasks: A2ATask[] }> {
  const q = new URLSearchParams({ limit: "200" });
  const states = A2A_FILTERS[filter];
  if (states.length) q.set("state", states.join(","));
  return api(`/a2a/tasks?${q.toString()}`);
}

export function getA2ATask(id: string): Promise<A2ATaskDetail> {
  return api(`/a2a/tasks/${enc(id)}`);
}

export function cancelA2ATask(id: string): Promise<A2ATask> {
  return api(`/a2a/tasks/${enc(id)}/cancel`, { method: "POST", json: {} });
}

/** Reads a card with no credential (the owner reviews it before anything is stored). */
export async function discoverA2A(req: A2ADiscoveryRequest): Promise<A2ADiscovery> {
  const d = await api<A2ADiscovery>("/a2a/discover", { method: "POST", json: req });
  return { ...d, interfaces: d.interfaces ?? [], skills: d.skills ?? [], security_schemes: d.security_schemes ?? [], warnings: d.warnings ?? [] };
}

export function createA2APeer(peer: A2AStandardPeerInput | A2ALeasePeerInput): Promise<A2APeer> {
  return api("/a2a/peers", { method: "POST", json: peer });
}

export function updateA2APeer(id: string, patch: { enabled?: boolean }): Promise<A2APeer> {
  return api(`/a2a/peers/${enc(id)}`, { method: "PUT", json: patch });
}

/** Stores a scheme's secret; the answer says only whether one is set and its fingerprint. */
export function putA2ACredential(peer: string, scheme: string, credential: A2ACredentialInput): Promise<A2ACredentialSummary> {
  return api(`/a2a/peers/${enc(peer)}/credentials/${enc(scheme)}`, { method: "PUT", json: credential });
}

/** Approves the card a peer was paused on (its security-critical parts changed), by the hash the owner saw. */
export function approveA2ACard(peer: string, cardSHA256: string): Promise<A2APeer> {
  return api(`/a2a/peers/${enc(peer)}/approve-card`, { method: "POST", json: { card_sha256: cardSHA256 } });
}

export function testA2APeer(peer: string): Promise<A2APeerTestResult> {
  return api(`/a2a/peers/${enc(peer)}/test`, { method: "POST", json: {} });
}

/** The scope of a credential a pull-lease peer works with: it reaches that peer's tasks only. */
export function leaseScope(peer: string): string {
  return `a2a.lease:${peer}`;
}

/** The routes a pull-lease peer calls, as full addresses on this hub ({task_id} is the leased task's). */
export function leaseEndpoints(peer: string, origin = typeof location === "undefined" ? "" : location.origin): { pull: string; renew: string; report: string } {
  const root = `${origin}${BASE}/api/v1/a2a/lease`;
  return { pull: `${root}/${enc(peer)}/pull`, renew: `${root}/tasks/{task_id}/renew`, report: `${root}/tasks/{task_id}/report` };
}

const FINAL = new Set(["completed", "failed", "cancelled", "blocked_dlp"]);

/** Whether a task can still change (and so be cancelled). */
export function a2aActive(state: string): boolean {
  return !FINAL.has(state);
}

export type A2ATone = "wait" | "attention" | "bad" | "ok" | "plain";

/** A task badge's tone: waiting on the peer or Persona, needing someone, a failure, done, or neutral. */
export function a2aTone(state: string): A2ATone {
  switch (state) {
    case "pending":
    case "accepted":
      return "wait";
    case "needs_input":
      return "attention";
    case "failed":
    case "blocked_dlp":
      return "bad";
    case "completed":
      return "ok";
    default:
      return "plain";
  }
}

/** The text key of a known state, or "" for one a newer manager added. */
export function a2aStateKey(state: string): string {
  return ["pending", "accepted", "needs_input", "completed", "failed", "cancelled", "blocked_dlp"].includes(state) ? state : "";
}

const V1_STATES = ["submitted", "working", "input_required", "auth_required", "completed", "failed", "canceled", "rejected"];

/** An A2A v1.0 state's (TASK_STATE_WORKING…) text key, or "" for one this page doesn't know. */
export function a2aV1StateKey(state: string | undefined): string {
  const key = (state ?? "").replace(/^TASK_STATE_/, "").toLowerCase();
  return V1_STATES.includes(key) ? key : "";
}

export function a2aV1Tone(state: string | undefined): A2ATone {
  switch (a2aV1StateKey(state)) {
    case "submitted":
    case "working":
      return "wait";
    case "input_required":
    case "auth_required":
      return "attention";
    case "failed":
    case "rejected":
      return "bad";
    case "completed":
      return "ok";
    default:
      return "plain";
  }
}

/** A peer's binding; a manager before Standard A2A sends none, and every peer it has is a push one. */
export function peerBinding(peer: Pick<A2APeer, "binding">): string {
  return peer.binding || "persona-push-v1";
}

const BINDING_KEYS: Record<string, string> = { "standard-a2a-v1": "standard", "reverse-pull-lease": "lease", "persona-push-v1": "push" };

/** The text key of a binding (outbox.a2a_binding_<key>), or "" for one a newer manager added. */
export function a2aBindingKey(binding: string | undefined): string {
  return BINDING_KEYS[binding || "persona-push-v1"] ?? "";
}

/** A peer the manager paused because its card's security-critical parts changed since the owner approved it. */
export function pendingReview(peer: A2APeer): boolean {
  return peer.review?.state === "pending_review";
}

const CHANGED_PARTS: Record<string, string> = {
  interfaces: "interfaces", securitySchemes: "security_schemes", securityRequirements: "security_requirements", signers: "signers",
};

/** The text key of a changed card part (outbox.a2a_changed_<key>), or "" for one this page doesn't know. */
export function a2aChangedKey(part: string): string {
  return CHANGED_PARTS[part] ?? "";
}

const SCHEME_KEYS: Record<string, string> = { apiKey: "api_key", httpAuth: "http_auth", oauth2: "oauth2", openIdConnect: "open_id_connect", mtls: "mtls" };

/** The text key of a security scheme kind (outbox.a2a_scheme_<key>), or "". */
export function a2aSchemeKey(kind: string): string {
  return SCHEME_KEYS[kind] ?? "";
}

/** The credential a supported scheme takes; null when Persona can't sign in with it. */
export function credentialKindFor(scheme: A2ASecurityScheme): A2ACredentialKind | null {
  if (!scheme.supported) return null;
  switch (scheme.kind) {
    case "apiKey":
      return "api_key";
    case "oauth2":
      return "oauth2_client_credentials";
    case "httpAuth":
      return /^\s*basic\b/i.test(scheme.detail) ? "basic" : "bearer";
    default:
      return null;
  }
}

export function credentialFor(peer: A2APeer, scheme: string): A2ACredentialSummary | undefined {
  return peer.credentials?.find((c) => c.scheme_id === scheme);
}

/** What the owner typed for one scheme in the Add Agent dialog (secrets included: kept only until they are stored). */
export interface A2ACredentialDraft {
  token?: string;
  username?: string;
  password?: string;
  key?: string;
  client_id?: string;
  client_secret?: string;
  /** space- or comma-separated */
  scopes?: string;
}

const DRAFT_FIELDS: Record<A2ACredentialKind, (keyof A2ACredentialDraft)[]> = {
  bearer: ["token"],
  basic: ["username", "password"],
  api_key: ["key"],
  oauth2_client_credentials: ["client_id", "client_secret"],
};

/** Whether a scheme's required fields are all empty (skipped), all filled, or only some. */
export function draftState(kind: A2ACredentialKind, draft: A2ACredentialDraft | undefined): "empty" | "partial" | "complete" {
  const filled = DRAFT_FIELDS[kind].filter((f) => (draft?.[f] ?? "").trim() !== "").length;
  return filled === 0 ? "empty" : filled === DRAFT_FIELDS[kind].length ? "complete" : "partial";
}

/** The write-only body for a completed draft; null when it isn't complete. A token or a secret is sent as typed (only
 *  surrounding spaces off); `confirmTokenURL` is the owner's yes to a token URL on another site. */
export function credentialInput(kind: A2ACredentialKind, draft: A2ACredentialDraft | undefined, confirmTokenURL = false): A2ACredentialInput | null {
  if (!draft || draftState(kind, draft) !== "complete") return null;
  const v = (f: keyof A2ACredentialDraft) => (draft[f] ?? "").trim();
  switch (kind) {
    case "bearer":
      return { kind, token: v("token") };
    case "basic":
      return { kind, username: v("username"), password: v("password") };
    case "api_key":
      return { kind, key: v("key") };
    case "oauth2_client_credentials": {
      const scopes = v("scopes").split(/[\s,]+/).filter(Boolean);
      return {
        kind, client_id: v("client_id"), client_secret: v("client_secret"),
        ...(scopes.length ? { scopes } : {}), ...(confirmTokenURL ? { confirm_token_url: true } : {}),
      };
    }
  }
}

/** The host an OAuth token URL on another site is on, for the owner's confirmation: from the manager's 409 when it
 *  names it, else from the scheme's detail (its token URL); "" when neither does. */
export function a2aTokenHost(e: unknown, scheme?: A2ASecurityScheme): string {
  const body = e instanceof ApiError ? e.body : {};
  for (const v of [body.token_host, body.token_url, scheme?.detail]) {
    if (typeof v !== "string" || !v.trim()) continue;
    try {
      return new URL(v.trim()).host;
    } catch {
      if (/^[a-z0-9.-]+(:\d+)?$/i.test(v.trim())) return v.trim();
    }
  }
  return "";
}

/** A warning code's words (outbox.a2a_warn_*): `strong` ones are drawn as a warning box. Null for an unknown code, which
 *  the page shows as it came. */
export function a2aWarning(code: string): { key: string; vars: Record<string, string>; strong: boolean } | null {
  const at = code.indexOf(":");
  const head = at < 0 ? code : code.slice(0, at);
  const arg = at < 0 ? "" : code.slice(at + 1);
  switch (head) {
    case "api_key_in_query":
      return { key: "outbox.a2a_warn_api_key_in_query", vars: {}, strong: true };
    case "no_supported_binding":
      return { key: "outbox.a2a_warn_no_supported_binding", vars: {}, strong: true };
    case "deprecated_oauth_flow":
      return { key: "outbox.a2a_warn_deprecated_oauth_flow", vars: { flow: arg || code }, strong: false };
    case "unsupported_scheme":
      return { key: "outbox.a2a_warn_unsupported_scheme", vars: { scheme: arg || code }, strong: false };
    default:
      return null;
  }
}

/** Whether a warning code is one the page draws as a warning box. */
export function a2aStrongWarning(code: string | undefined): boolean {
  return !!code && (a2aWarning(code)?.strong ?? false);
}

/** A warning code in words, or the code itself when this page doesn't know it. */
export function a2aWarningText(code: string): string {
  const w = a2aWarning(code);
  return w ? t(w.key, w.vars) : code;
}

const ERROR_CODES = [
  "a2a_invalid", "a2a_not_found", "a2a_peer_unknown", "a2a_peer_exists", "a2a_card_failed", "a2a_card_changed",
  "a2a_card_review", "a2a_jws_failed", "a2a_egress_refused", "a2a_token_url_unconfirmed", "a2a_scheme_unsupported",
  "a2a_forbidden", "a2a_unavailable",
];

/** The manager's stable A2A error code of a failed request ("a2a_card_changed"…), or "". */
export function a2aErrorCode(e: unknown): string {
  return e instanceof ApiError && e.code && ERROR_CODES.includes(e.code) ? e.code : "";
}

/** What a failed A2A request means, in words: the page's own for a known code, else the hub's. */
export function a2aErrorText(e: unknown): string {
  const code = a2aErrorCode(e);
  return code ? t(`outbox.a2a_err_${code.slice("a2a_".length)}`) : errorText(e);
}

// ---- artifacts ----

/** The most of a text or a JSON value an artifact part shows. */
export const A2A_PART_CLIP = 4000;

export interface A2APartView {
  kind: "text" | "data" | "url" | "raw";
  /** text, pretty JSON or the address, clipped */
  text: string;
  clipped: boolean;
  /** the address of a link, only http(s) */
  href?: string;
  bytes?: number;
  mediaType?: string;
}

export interface A2AArtifactView {
  id: string;
  name?: string;
  description?: string;
  parts: A2APartView[];
}

export function clipText(text: string, max = A2A_PART_CLIP): { text: string; clipped: boolean } {
  if (text.length <= max) return { text, clipped: false };
  const chars = Array.from(text);
  return chars.length <= max ? { text, clipped: false } : { text: chars.slice(0, max).join(""), clipped: true };
}

function pretty(value: unknown): string {
  try {
    return JSON.stringify(value, null, 2) ?? String(value);
  } catch {
    return String(value);
  }
}

/** A link's address when it is a web one; "" for anything else (javascript:, data:…), which is shown as text only. */
export function safeHref(url: string | undefined): string {
  if (!url) return "";
  try {
    const u = new URL(url);
    return u.protocol === "https:" || u.protocol === "http:" ? u.href : "";
  } catch {
    return "";
  }
}

function dataView(json: string, mediaType?: string): A2APartView {
  return { kind: "data", ...clipText(json), ...(mediaType ? { mediaType } : {}) };
}

/** A delegated task's artifact part as the page draws it. */
export function a2aPartView(part: A2AArtifactPart): A2APartView {
  const mediaType = part.media_type || undefined;
  switch (part.kind) {
    case "data": {
      if (part.data !== undefined) return dataView(pretty(part.data), mediaType);
      try {
        return dataView(pretty(JSON.parse(part.text ?? "")), mediaType);
      } catch {
        return dataView(part.text ?? "", mediaType);
      }
    }
    case "url":
      return { kind: "url", ...clipText(part.url ?? "", 2000), href: safeHref(part.url) || undefined, ...(mediaType ? { mediaType } : {}) };
    case "raw":
      return { kind: "raw", text: "", clipped: false, bytes: part.bytes ?? 0, ...(mediaType ? { mediaType } : {}) };
    default:
      return { kind: "text", ...clipText(part.text ?? "") };
  }
}

export function a2aArtifactViews(artifacts: A2AArtifact[] | undefined): A2AArtifactView[] {
  return (artifacts ?? []).map((a) => ({ id: a.artifact_id, name: a.name, description: a.description, parts: (a.parts ?? []).map(a2aPartView) }));
}
