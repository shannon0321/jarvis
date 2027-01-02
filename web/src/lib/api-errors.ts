// API errors projected from transcript notices and from the legacy text still stored in history.
import { t } from "../i18n";
import type { Item } from "./types";

export interface APIErrorInfo {
  status?: number;
  /** One line, in words. */
  reason: string;
  /** Likely to pass if tried again later (5xx, rate limits, timeouts); false when someone has to act (login, a bad
   *  request); undefined when the text does not say. */
  transient?: boolean;
  requestId?: string;
  session?: string;
  /** What to fix, when the words say (not_logged_in / auth_failed / model_route / tool_search_unsupported): the hub's
   *  turn_error_code for the same turn wins over it. */
  code?: string;
  raw: string;
}

/** Two errors are "the same" for folding when these match. */
export function errorSignature(e: APIErrorInfo): string {
  return `${e.code ?? ""}|${e.status ?? 0}|${e.reason}`;
}

/** The starts of Claude Code's answer when the model call itself failed, besides "API Error:" (the hub's
 *  APIErrorMarkers): the turn did not run. */
const MODEL_MARKERS = ["There's an issue with the selected model", "Failed to authenticate", "OAuth token has expired", "Invalid API key", "Not logged in ·", "Request too large"];

/** What a gateway that can't take Claude Code's on-demand tool loading names in its 400 (the hub's
 *  tool_search_unsupported, read here too for an older hub). */
const TOOL_SEARCH = ["toolsearch", "tool_search", "tool search", "defer_loading", "tool_reference"];
const STATUS_400 = /^\s*400\b/;

/** Model API failures caused by accumulated pictures in a conversation exceeding API size/count/dimension limits (#13045). */
const IMAGE_LIMIT_MARKERS = ["request too large", "request_too_large", "could not be processed and was removed", "many-image requests"];

export const IMAGE_LIMIT_CODE = "images_too_large";

/** Whether the failed turn's text describes an image-limit failure (#13045). */
export function imageLimitError(text?: string): boolean {
  const s = (text ?? "").toLowerCase();
  return IMAGE_LIMIT_MARKERS.some((m) => s.includes(m));
}

function fixCode(s: string, status?: number): string | undefined {
  if (s.includes("direct_owner_input_required")) return "direct_owner_input_required";
  if (s.includes("safeguards flagged this message") || s.includes("[frontier_llm]")) return "safeguards";
  if ((STATUS_400.test(s) || status === 400 || s.includes("not representable")) && TOOL_SEARCH.some((m) => s.includes(m))) return "tool_search_unsupported";
  if (imageLimitError(s)) return IMAGE_LIMIT_CODE;
  if (s.trimStart().startsWith("not logged in")) return "not_logged_in";
  if (s.includes("issue with the selected model")) return "model_route";
  if (s.includes("invalid api key") || s.includes("failed to authenticate") || s.includes("oauth token has expired")) return "auth_failed";
  return undefined;
}

const STATUS_RE = /^\s*(\d{3})\b/;
const HTTP_STATUS_RE = /\b(?:HTTP|unexpected\s+status)\s+(\d{3})\b/i;
const RETRY_ATTEMPT_RE = /^API\s+error\s*\(\s*attempt\s+(\d+)\s*\)\s*:\s*([\s\S]*)$/i;
const REQUEST_RE = /\b(?:req(?:uest)?(?:[ _-]?id)?)[:=\s"]+([A-Za-z0-9_-]{8,})/i;
const SESSION_RE = /\bsession(?:[ _-]?id)?[:=\s"]+([A-Za-z0-9_:-]{6,})/i;

/** Permanent conversation failures take precedence over generic upstream statuses and retry hints. */
export function unrecoverableError(text?: string): boolean {
  const s = (text ?? "").toLowerCase();
  return s.includes("compacted natively") && s.includes("compaction is sealed") && s.includes("to that account");
}

export function parseAPIError(text?: string): APIErrorInfo | null {
  const raw = (text ?? "").trim();
  const body = legacyAPIErrorBody(raw);
  return body === undefined ? null : describeAPIError(body, raw);
}

function legacyAPIErrorBody(text: string): string | undefined {
  if (text.startsWith("API Error:")) return text.slice("API Error:".length);
  if (text.startsWith("API 错误：")) return text.slice("API 错误：".length); // i18n-ignore: legacy Hub wire text
  if (MODEL_MARKERS.some((marker) => text.startsWith(marker))) return text;
  if (unrecoverableError(text) && text.toLowerCase().startsWith("this conversation was compacted natively by ")) return text;
}

/** A typed notice owns classification even when its display text was localized. */
export function isTerminalAPIErrorNotice(item: Item): boolean {
  if (item.kind !== "notice") return false;
  const notice = item.facets?.notice;
  if (notice) {
    // This native event reports an attempt. Claude emits a separate result when it gives up.
    return notice.code === "api_error" && item.facets?.native?.type !== "stream_event.error";
  }
  const text = item.text?.trim() ?? "";
  if (RETRY_ATTEMPT_RE.test(text)) return false;
  // i18n-ignore: legacy transcript notice
  return !text.endsWith("（正在重试）") && legacyAPIErrorBody(text) !== undefined;
}

/** Formats an in-progress retry attempt line such as `API error (attempt N): ... HTTP 503` into plain words. */
export function formatRetryAttemptNotice(text?: string): string | null {
  const raw = (text ?? "").trim();
  const m = RETRY_ATTEMPT_RE.exec(raw);
  if (!m) return null;
  const attempt = Number(m[1]);
  const body = m[2].trim();
  const statusMatch = STATUS_RE.exec(body) ?? HTTP_STATUS_RE.exec(body);
  const status = statusMatch ? Number(statusMatch[1]) : undefined;
  const normalized = body.toLowerCase();
  if (status === 503 || status === 529 || normalized.includes("capacity") || normalized.includes("overloaded") || normalized.includes("service unavailable") || normalized.includes("no available gpu")) {
    return t("lib-api-errors.retry_capacity_attempt", { attempt });
  }
  const info = describeAPIError(body, raw);
  return t("lib-api-errors.retry_reason_attempt", { reason: info.reason, attempt });
}

/** Maps known raw protocol/retry error strings (`direct_owner_input_required`, `API error (attempt N): ...`) to plain copy. */
export function formatPlainErrorNotice(text?: string): string | null {
  const raw = (text ?? "").trim();
  if (!raw) return null;
  if (/direct_owner_input_required/i.test(raw)) return t("lib-api.direct_owner_input_required");
  return formatRetryAttemptNotice(raw);
}

export function itemAPIError(item: Item): APIErrorInfo | null {
  if (item.kind === "notice") {
    if (!isTerminalAPIErrorNotice(item)) return null;
    const raw = (item.facets?.notice?.args?.error || item.text || "").trim();
    return describeAPIError(legacyAPIErrorBody(raw) ?? raw, raw);
  }
  return item.kind === "text" && item.role === "assistant" && !item.facets?.notice
    ? parseAPIError(item.text)
    : null;
}

function describeAPIError(body: string, raw: string): APIErrorInfo {
  const m = STATUS_RE.exec(body) ?? HTTP_STATUS_RE.exec(body);
  const status = m ? Number(m[1]) : undefined;
  const normalized = body.toLowerCase();
  const code = fixCode(normalized, status);
  const [reason, transient] = explain(normalized, status, code);
  return {
    status,
    reason,
    transient,
    requestId: REQUEST_RE.exec(body)?.[1],
    session: SESSION_RE.exec(body)?.[1],
    code,
    raw,
  };
}

/** A retry banner carries the same error without Claude's final-answer prefix. Normalize only that new input shape;
 * keep the observed text as the detail and leave final-answer parsing unchanged. */
export function parseRetryAPIError(text?: string): APIErrorInfo | null {
  const raw = (text ?? "").trim();
  if (!raw) return null;
  const attempt = RETRY_ATTEMPT_RE.exec(raw);
  const body = attempt ? attempt[2].trim() : legacyAPIErrorBody(raw) ?? (raw === "API Error" ? "" : raw);
  return describeAPIError(body, raw);
}

function explain(s: string, status?: number, code?: string): [string, boolean | undefined] {
  if (code === "direct_owner_input_required") return [t("lib-api.direct_owner_input_required"), false];
  if (unrecoverableError(s)) return [t("lib-api-errors.conversation_invalid"), false];
  if (code === "safeguards") return [t("lib-api-errors.safeguards"), false];
  if (code === IMAGE_LIMIT_CODE) return [t("lib-api-errors.images_too_large"), false];
  if (code === "not_logged_in") return [t("lib-api-errors.not_logged_in"), false];
  if (s.includes("invalid api key")) return [t("lib-api-errors.bad_key"), false];
  if (code === "model_route") return [t("lib-api-errors.bad_model"), false];
  if (s.includes("no available gpu")) return [t("lib-api-errors.no_gpu"), true];
  if (status === 503 || s.includes("no capacity")) return [t("lib-api-errors.no_capacity"), true];
  if (s.includes("overloaded") || status === 529) return [t("lib-api-errors.overloaded"), true];
  if (code === "auth_failed" || status === 401 || status === 403 || s.includes("authentication") || s.includes("/login") || s.includes("login expire")) {
    return [t("lib-api-errors.login_expired"), false];
  }
  if (status === 429 || s.includes("rate limit") || s.includes("rate_limit")) return [t("lib-api-errors.rate_limited"), true];
  if (s.includes("timed out") || s.includes("timeout")) return [t("lib-api-errors.timeout"), true];
  if (s.includes("connection")) return [t("lib-api-errors.no_connection"), true];
  if (code === "tool_search_unsupported" || status === 400) return [t("lib-api-errors.bad_request"), false];
  if (status !== undefined && status >= 500 && status < 600) return [t("lib-api-errors.unavailable"), true];
  const temporary = s.includes("temporary") || s.includes("try again");
  return [t("lib-api-errors.failed"), temporary ? true : undefined];
}

/** Whether the card's "Retry" can help: a login or a bad request is not fixed by trying again. */
export function retryable(e: APIErrorInfo): boolean {
  return e.transient !== false;
}

// i18n-ignore: what a person types to ask for a retry, in any language
const RETRIES = new Set(["继续", "重试", "再试一次", "continue", "retry", "go on"]);

/** A message that only asks to try again ("Continue"): between two of the same error it folds into the card. */
export function isRetryText(text: string): boolean {
  return RETRIES.has(text.trim().toLowerCase());
}
