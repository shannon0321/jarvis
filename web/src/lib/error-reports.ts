// The page's own errors, sent to the hub's error reports (AGENTS/protocol/protocol.md "Error reports").
// Captured: uncaught errors, unhandled rejections, what the page boundaries catch, and a main thread blocked for 5 seconds
// or more (one anr warning per page load, lib/freeze-watch.ts). Sent only while the hub's hello `features` has
// `error_reports`; kept in localStorage until a 2xx (at most 50, at most 7 days); dropped as soon as a hello says the
// feature is off. Nothing the user wrote goes in: an error's name, message and stack (with URLs cut to their path), a
// freeze's script paths, and breadcrumbs of code-chosen text (a route's name, a failed request's method, path pattern and status).
// Reporting never throws and never reports itself.

import { errorCategory, webBuild } from "./error-diagnostics";
import type { ErrorBreadcrumb, ErrorException, ErrorFrame, ErrorLevel, ErrorReport } from "./extension-wire";

export const ERROR_REPORTS_FEATURE = "error_reports";
export const LOCAL_WEB_REPORTS_FEATURE = "web_error_reports";
export const QUEUE_KEY = "persona.errorReports";
export const MAX_QUEUE = 50;
export const MAX_AGE_MS = 7 * 24 * 3600_000;
export const BATCH = 20;
export const MAX_BREADCRUMBS = 30;
export const FLUSH_DELAY_MS = 2_000;
export const DEDUPE_MS = 5_000;
/** A main-thread block of this long, or longer, is one anr warning (lib/freeze-watch.ts). */
export const FREEZE_MS = 5_000;
const MAX_MESSAGE = 1024;
const MAX_FRAMES = 50;

// ── scrubbing ──────────────────────────────────────────

/** A URL (or a path) cut to its path: no scheme, host, query or fragment. Anything that isn't one stays as it is. */
export function urlPath(raw: string): string {
  const s = raw.trim();
  const m = /^[a-z][a-z0-9+.-]*:\/\/[^/?#\s]*([^?#\s]*)/i.exec(s);
  if (m) return m[1] || "/";
  return s.replace(/[?#].*$/s, "");
}

/** First-pass scrub of free text (an error message): URLs become their path, queries and fragments go, so do e-mail
 *  addresses. The hub scrubs again. */
export function scrubText(text: string): string {
  return text
    .replace(/\b[a-z][a-z0-9+.-]*:\/\/[^\s'"<>()]+/gi, (u) => urlPath(u))
    .replace(/(\/[^\s'"<>()?#]*)[?#][^\s'"<>()]*/g, "$1")
    .replace(/[\w.+-]+@[\w-]+(?:\.[\w-]+)+/g, "<email>");
}

const truncate = (s: string, n: number) => (s.length > n ? s.slice(0, n - 1) + "…" : s);

// The words of the hub's API paths; any other segment (a machine, session, item id, a name) becomes `:id`.
const API_WORDS = new Set(
  ("accounts agents archive assistant attach auth auto-upgrade before bind binding blob blocked bots browser bulk catalog " +
    "channels chats check claude-dirs close code comments computer config connectors contributions conversations convert create " +
    "current data days decisions deploy diff dirs discover dismiss doc doctor documents done draft enabled engine error-reports " +
    "events extensions file files find fix flags fork fresh fs full git health herdr history hub image import inbox info install " +
    "interactions interrupt items lark launchers log login logout looks machines mail managers markets memory messages " +
    "metrics missing model-config modes moments move mutes notify oauth owner pair pair-codes panes people personas pinned pins posts " +
    "prefs prepare presets preview providers purposes queue quick quota raw reactions read reconnect refresh reject rename replies " +
    "reply resolve restore retry rewind route run runs screen secrets seen send sessions settings show skills spaces split start " +
    "status step suggestion tabs task-plans tasks thread thumb today todos token tokens trash tree triage ui unarchive " +
    "update upgrade upgrades usage windows workspaces worktree").split(" "),
);

/** An API path as a pattern: no query, every segment that isn't one of the API's own words `:id`. */
export function pathPattern(path: string): string {
  const p = urlPath(path).replace(/^\/api\/v1(?=\/|$)/, "");
  return p.split("/").map((seg) => (seg === "" || API_WORDS.has(seg) ? seg : ":id")).join("/") || "/";
}

// ── stacks ─────────────────────────────────────────────

// V8: "    at fn (url:1:2)", "    at url:1:2", "    at async fn (url:1:2)"
const V8 = /^\s*at (?:(.+?) \()?(.+?):(\d+):(\d+)\)?\s*$/;
// Firefox / Safari: "fn@url:1:2", "@url:1:2"
const GECKO = /^\s*(.*?)@(.+?):(\d+):(\d+)\s*$/;

function frameFile(url: string, origin: string): { file: string; inApp: boolean } {
  let sameOrigin = false;
  try {
    const u = new URL(url, origin || undefined);
    sameOrigin = !!origin && u.origin === origin;
  } catch {
    // not a URL: "<anonymous>", "native"
  }
  const file = urlPath(url);
  return { file, inApp: sameOrigin && /\/(?:assets|src)\//.test(file) };
}

/** An Error.stack as frames, innermost last (the order of ErrorException.frames). */
export function parseStack(stack: string | undefined, origin = pageOrigin()): ErrorFrame[] {
  if (!stack) return [];
  const frames: ErrorFrame[] = [];
  for (const line of stack.split("\n")) {
    const m = V8.exec(line) ?? (line.includes("@") ? GECKO.exec(line) : null);
    if (!m) continue;
    const [, fn, url, ln, col] = m;
    if (url.startsWith("eval at ")) continue;
    const { file, inApp } = frameFile(url, origin);
    const frame: ErrorFrame = { file, line: Number(ln), column: Number(col), in_app: inApp };
    const name = (fn ?? "").replace(/^async /, "").trim();
    if (name) frame.function = truncate(name, 200);
    frames.push(frame);
    if (frames.length >= MAX_FRAMES) break;
  }
  return frames.reverse();
}

/** Same-origin built asset locations from an exception, innermost last. Skip the full V8 message header. */
export function exceptionFrames(error: unknown, origin = pageOrigin()): ErrorFrame[] {
  if (!(error instanceof Error) || !error.stack) return [];
  const header = Error.prototype.toString.call(error) + "\n";
  return localExceptionFrames(parseStack(error.stack.startsWith(header) ? error.stack.slice(header.length) : error.stack, origin));
}

function localExceptionFrames(frames: readonly ErrorFrame[] = []): ErrorFrame[] {
  return frames.flatMap(({ in_app, function: name, file, line, column }) => {
    const path = in_app && file?.startsWith("/") && file.match(/\/assets\/[\w.-]{1,100}-[\w-]{8,32}\.js$/)?.[0];
    if (!path || !line || !column || line < 1 || line >= 1e8 || column < 1 || column >= 1e8) return [];
    return [{ file: path, line, column, in_app, function: /^[$A-Za-z_][\w$.]{0,79}$/.test(name ?? "") ? name : undefined }];
  }).slice(-5);
}

function localFreezeFrames(frames: readonly ErrorFrame[] = []): ErrorFrame[] {
  return frames.flatMap(({ in_app, function: name, file }) => {
    const path = in_app && file?.startsWith("/") && file.match(/\/assets\/[\w.-]{1,100}-[\w-]{8,32}\.js$/)?.[0];
    if (!path) return [];
    return [{ file: path, in_app: true, function: /^[$A-Za-z_][\w$.]{0,79}$/.test(name ?? "") ? name : undefined }];
  }).slice(-5);
}

type WindowError = Pick<ErrorEvent, "error" | "message" | "filename" | "lineno" | "colno">;

// Use fixed descriptions even for browser-generated messages that have no Error or script location.
const windowReasons = {
  resize_observer_loop: /^ResizeObserver loop (?:limit exceeded|completed with undelivered notifications\.?)$/,
  not_callable: / is not a function\b/,
  not_defined: / is not defined\b/,
  stack_overflow: /Maximum call stack size exceeded/,
  dom_mutation: /Failed to execute '(?:removeChild|insertBefore)'/,
};

function windowReason(message: string): string {
  return Object.entries(windowReasons).find(([, pattern]) => pattern.test(message))?.[0] ?? "other";
}

function eventFrame(event: WindowError, origin: string): ErrorFrame | null {
  const source = scriptFrame(event.filename, origin);
  return source && { ...source, line: event.lineno, column: event.colno };
}

function localExceptionCategory(error: unknown, mechanism?: string): string {
  const cat = errorCategory(error);
  if (cat !== "render") return cat;
  if (mechanism === "unhandledrejection") return "rejection";
  if (mechanism === "onerror") return "uncaught";
  return cat;
}

function freezeCategory(durationMs: number): string {
  if (durationMs >= 5_000) return "freeze_5s";
  if (durationMs >= 2_000) return "freeze_2s";
  if (durationMs >= 1_000) return "freeze_1s";
  if (durationMs >= 500) return "freeze_500ms";
  return "freeze_250ms";
}

/** A React component stack (ErrorInfo.componentStack) as frames, innermost last: one per component, with its file and
 *  position where the stack has them; a component or host element React gives no position (`at div (<anonymous>)`)
 *  keeps its name. */
export function componentFrames(stack: string | null | undefined, origin = pageOrigin()): ErrorFrame[] {
  if (!stack) return [];
  const frames: ErrorFrame[] = [];
  for (const line of stack.split("\n")) {
    if (!line.trim()) continue;
    const [frame] = parseStack(line, origin);
    const name = frame ? undefined : /^\s*(?:at )?([^\s@(]+)/.exec(line)?.[1];
    if (frame) frames.push(frame);
    else if (name) frames.push({ function: truncate(name, 200) });
    if (frames.length >= MAX_FRAMES) break;
  }
  return frames.reverse();
}

/** A script URL as one frame of a freeze report: the path only. No host, query, fragment, element id or name, and no
 *  `data:`, `blob:` or `javascript:` URL. `fn` is kept only when it is a function name. */
export function scriptFrame(url: string, origin: string, fn?: string): ErrorFrame | null {
  const raw = url.trim();
  if (!raw || raw.startsWith("//") || /^(?:data|blob|javascript):/i.test(raw)) return null;
  if (!raw.startsWith("/") && !/^https?:\/\//i.test(raw)) return null;
  const { file, inApp } = frameFile(raw, origin);
  // "/" is the document itself: an inline script's sourceURL. It carries no host or query.
  if (!file.startsWith("/") || file.startsWith("//") || file.includes("@") || file.includes("://") || /[?#]/.test(file)) return null;
  const frame: ErrorFrame = { file, module: file, in_app: inApp || sameOriginDocument(raw, origin, file) };
  const name = (fn ?? "").trim();
  if (/^[$A-Za-z_][\w$.]*$/.test(name)) frame.function = truncate(name, 200);
  return frame;
}

/** An inline script whose URL is the document (`https://host/` → `/`) is this page's own code. */
function sameOriginDocument(raw: string, origin: string, file: string): boolean {
  if (file !== "/" || !origin) return false;
  try {
    return new URL(raw, origin).origin === origin;
  } catch {
    return false;
  }
}

function pageOrigin(): string {
  try {
    return typeof location === "undefined" ? "" : location.origin;
  } catch {
    return "";
  }
}

// ── the platform ───────────────────────────────────────

/** The system coarsely: macos, windows, linux, ios, android, and its major version when the user agent says it. */
export function osOf(ua: string, platform?: string): { os?: string; os_version?: string } {
  const p = (platform ?? "").toLowerCase();
  let m: RegExpExecArray | null;
  if ((m = /Android (\d+)/.exec(ua)) || p === "android") return { os: "android", os_version: m?.[1] };
  if ((m = /(?:iPhone|iPad|iPod).*? OS (\d+)/.exec(ua)) || p === "ios") return { os: "ios", os_version: m?.[1] };
  if ((m = /Windows NT (\d+)/.exec(ua)) || p === "windows") return { os: "windows", os_version: m?.[1] };
  if ((m = /Mac OS X (\d+)/.exec(ua)) || p === "macos") return { os: "macos", os_version: m?.[1] };
  if (/Linux|X11|CrOS/.test(ua) || p === "linux" || p === "chrome os") return { os: "linux" };
  return {};
}

// ── the reporter ───────────────────────────────────────

export interface Stored {
  report: ErrorReport;
  /** It was kept by an earlier page load (sent with previous_launch). */
  earlier?: boolean;
}

/** What the POST answered: ok (2xx, with whether the feature is on), or a status (0: network). */
export type SendResult = { ok: true; enabled: boolean } | { ok: false; status: number };

export interface ReporterDeps {
  storage: Pick<Storage, "getItem" | "setItem" | "removeItem"> | null;
  send: (reports: ErrorReport[]) => Promise<SendResult>;
  now: () => number;
  uuid: () => string;
  origin: string;
  platform: { os?: string; os_version?: string };
  setTimer: (fn: () => void, ms: number) => unknown;
  clearTimer: (t: unknown) => void;
}

type Gate = "unknown" | "on" | "local" | "off";

export class ErrorReporter {
  private deps: ReporterDeps;
  private gate: Gate = "unknown";
  private queue: Stored[] = [];
  private crumbs: ErrorBreadcrumb[] = [];
  private recent = new Map<string, number>();
  private busy = false;
  private sending = false;
  private timer: unknown = null;
  /** The freeze still in the queue. Cleared once a 2xx takes it; a drop tells the watch to try again. */
  private freezeId: string | null = null;
  private onFreezeDropped: (() => void) | null = null;

  constructor(deps: ReporterDeps) {
    this.deps = deps;
    this.queue = this.load().map((s) => ({ ...s, earlier: true }));
    this.save();
  }

  /** The hub's features from a hello: on sends what is kept, off drops it and keeps nothing more. */
  setFeatures(features: readonly string[]) {
    this.guard(() => {
      if (features.includes(ERROR_REPORTS_FEATURE)) {
        this.gate = "on";
        this.schedule(0);
      } else if (features.includes(LOCAL_WEB_REPORTS_FEATURE)) {
        this.gate = "local";
        this.queue = this.queue.flatMap(({ report, earlier }) => {
          const safe = localReport(report);
          return safe ? [{ report: safe, earlier }] : [];
        });
        this.save();
        this.schedule(0);
      } else {
        this.off();
      }
    });
  }

  breadcrumb(category: string, message: string, level: "info" | "warning" | "error" = "info") {
    this.guard(() => {
      this.crumbs.push({ time: new Date(this.deps.now()).toISOString(), category, message: truncate(message, 200), level });
      if (this.crumbs.length > MAX_BREADCRUMBS) this.crumbs.splice(0, this.crumbs.length - MAX_BREADCRUMBS);
    });
  }

  captureWindowError(event: WindowError) {
    if (!event.error && /^Script error\.?$/.test(event.message)) return;
    this.capture(event.error ?? event.message, { mechanism: "onerror", event });
  }

  /** Reports an error (anything thrown). Never throws; an error while reporting is not reported. `componentStack`:
   *  where in the component tree a boundary caught it (React's ErrorInfo). */
  capture(error: unknown, opts: { level?: ErrorLevel; mechanism?: string; componentStack?: string | null; event?: WindowError } = {}) {
    if (this.busy || this.gate === "off") return;
    this.guard(() => {
      const { mechanism, event } = opts;
      const source = event && eventFrame(event, this.deps.origin);
      const reason = event && windowReason(event.message);
      let report: ErrorReport | null;
      if (this.gate === "local" || (this.gate === "unknown" && (mechanism === "page_boundary" || mechanism === "row_boundary"))) {
        const frames = exceptionFrames(error, this.deps.origin);
        if (!frames.length && source) frames.push(source);
        report = localReport({
          id: this.deps.uuid(), time: new Date(this.deps.now()).toISOString(), source: "web", kind: "exception", level: "error",
          release: typeof document !== "undefined" ? webBuild(document) : "",
          tags: { mechanism: mechanism ?? "", category: localExceptionCategory(error, mechanism),
            ...(reason && { reason }) },
          exceptions: [{ type: error instanceof Error ? error.name : "Error", frames }],
        });
      } else {
        report = this.build(error, opts.level ?? "error", mechanism, opts.componentStack);
        const inner = report?.exceptions?.at(-1);
        if (inner && !inner.frames?.length && source) inner.frames = [source];
        if (report?.tags && reason) report.tags.reason = reason;
      }
      if (!report) return;
      const key = [mechanism, report.message, report.tags?.reason, report.exceptions?.at(-1)?.type, topFrame(report)].join("|");
      const now = this.deps.now();
      for (const [k, at] of this.recent) if (now - at > DEDUPE_MS) this.recent.delete(k);
      if (this.recent.has(key)) return;
      this.recent.set(key, now);
      this.queue.push({ report });
      this.trim();
      this.save();
      this.schedule(FLUSH_DELAY_MS);
    });
  }

  /** One frozen page: the main thread blocked for FREEZE_MS or more. `kind: "anr"`, `level: "warning"`, with the
   *  breadcrumbs already kept. Frames are script paths only (scriptFrame again, so a full URL cannot ride along).
   *  `false` when the feature is off or it is under the threshold, so the caller can report a later freeze. */
  captureFreeze(hit: { durationMs: number; mechanism: string; frames: ErrorFrame[]; startedAt?: number }): boolean {
    if (this.busy || this.gate === "off") return false;
    if (!Number.isFinite(hit.durationMs) || hit.durationMs < FREEZE_MS) return false;
    let queued = false;
    this.guard(() => {
      if (this.gate === "off") return;
      const frames = cleanFreezeFrames(hit.frames, this.deps.origin);
      const when = typeof hit.startedAt === "number" && Number.isFinite(hit.startedAt) ? hit.startedAt : this.deps.now();
      let report: ErrorReport | null;
      if (this.gate === "local") {
        const mechanism = hit.mechanism === "long-animation-frame" || hit.mechanism === "longtask" ? hit.mechanism : "freeze";
        report = localReport({
          id: this.deps.uuid(),
          source: "web",
          kind: "anr",
          level: "warning",
          time: new Date(when).toISOString(),
          release: typeof document !== "undefined" ? webBuild(document) : "",
          tags: { mechanism, category: freezeCategory(hit.durationMs) },
        }, localFreezeFrames(frames));
      } else {
        const text = truncate(`Main thread blocked for ${Math.round(hit.durationMs)}ms`, MAX_MESSAGE);
        const exception: ErrorException = { type: "ANR", value: text };
        if (frames.length) exception.frames = frames;
        report = {
          id: this.deps.uuid(),
          source: "web",
          kind: "anr",
          level: "warning",
          time: new Date(when).toISOString(),
          ...this.deps.platform,
          message: text,
          exceptions: [exception],
        };
        if (this.crumbs.length) report.breadcrumbs = this.crumbs.slice();
        if (hit.mechanism === "long-animation-frame" || hit.mechanism === "longtask") report.tags = { mechanism: hit.mechanism };
      }
      if (!report) return;
      const key = `anr|${report.message}|${topFrame(report)}`;
      const now = this.deps.now();
      for (const [k, at] of this.recent) if (now - at > DEDUPE_MS) this.recent.delete(k);
      if (this.recent.has(key)) {
        queued = true;
        return;
      }
      this.recent.set(key, now);
      this.queue.push({ report });
      this.freezeId = report.id;
      this.trim();
      this.save();
      this.schedule(FLUSH_DELAY_MS);
      queued = true;
    });
    return queued;
  }

  /** The queued freeze was deleted (the feature turned off) and was not delivered. The watch may try again. */
  setFreezeDropListener(fn: (() => void) | null) {
    this.onFreezeDropped = fn;
  }

  /** Sends what is kept, BATCH at a time, while the feature is on. */
  async flush(): Promise<void> {
    if (this.sending || (this.gate !== "on" && this.gate !== "local")) return;
    this.sending = true;
    try {
      while (this.gate === "on" || this.gate === "local") {
        this.trim();
        const batch = this.queue.slice(0, BATCH);
        if (!batch.length) break;
        let res: SendResult;
        try {
          res = await this.deps.send(batch.map((s) => (s.earlier ? { ...s.report, previous_launch: true } : s.report)));
        } catch {
          res = { ok: false, status: 0 };
        }
        if (res.ok && !res.enabled) {
          this.off();
          break;
        }
        // 2xx: taken (or dropped by the hub, not to be sent again); 4xx other than 408 / 429: never takes them
        const done = res.ok || (res.status >= 400 && res.status < 500 && res.status !== 408 && res.status !== 429);
        if (!done) break; // network or 5xx: kept for the next hello or report
        const sent = new Set(batch.map((s) => s.report.id));
        if (this.freezeId && sent.has(this.freezeId)) this.freezeId = null;
        this.queue = this.queue.filter((s) => !sent.has(s.report.id));
        this.save();
      }
    } finally {
      this.sending = false;
    }
  }

  /** For tests. */
  pending(): ErrorReport[] {
    return this.queue.map((s) => s.report);
  }

  private off() {
    const dropped = this.freezeId;
    this.freezeId = null;
    this.gate = "off";
    this.queue = [];
    if (dropped) {
      try {
        this.onFreezeDropped?.();
      } catch {
        // the watch must not break reporting
      }
    }
    if (this.timer !== null) this.deps.clearTimer(this.timer);
    this.timer = null;
    try {
      this.deps.storage?.removeItem(QUEUE_KEY);
    } catch {
      // no storage
    }
  }

  private schedule(ms: number) {
    if (this.gate !== "on" && this.gate !== "local") return;
    if (this.timer !== null) this.deps.clearTimer(this.timer);
    this.timer = this.deps.setTimer(() => {
      this.timer = null;
      void this.flush().catch(() => {});
    }, ms);
  }

  private guard(fn: () => void) {
    if (this.busy) return;
    this.busy = true;
    try {
      fn();
    } catch {
      // reporting must never become an error of its own
    } finally {
      this.busy = false;
    }
  }

  private build(error: unknown, level: ErrorLevel, mechanism?: string, componentStack?: string | null): ErrorReport | null {
    let type: string;
    let value: string;
    let frames: ErrorFrame[] = [];
    if (error instanceof Error || (error && typeof error === "object" && "message" in error)) {
      const e = error as Error;
      type = typeof e.name === "string" && e.name ? e.name : "Error";
      value = typeof e.message === "string" ? e.message : String(e.message);
      frames = parseStack(typeof e.stack === "string" ? e.stack : undefined, this.deps.origin);
    } else {
      type = mechanism === "unhandledrejection" ? "UnhandledRejection" : "Error";
      value = typeof error === "string" ? error : error === undefined ? "undefined" : safeString(error);
    }
    type = truncate(scrubText(type), 200);
    value = truncate(scrubText(value), MAX_MESSAGE);
    const exception: ErrorException = { type, value };
    if (frames.length) exception.frames = frames;
    const exceptions = [exception];
    // where a boundary caught it, as the outer exception: the error stays the innermost cause the hub fingerprints by
    const components = componentFrames(componentStack, this.deps.origin);
    if (components.length) exceptions.unshift({ type: "ComponentStack", value: `caught by ${mechanism ?? "a boundary"}`, frames: components });
    const report: ErrorReport = {
      id: this.deps.uuid(),
      source: "web",
      kind: "exception",
      level,
      time: new Date(this.deps.now()).toISOString(),
      ...this.deps.platform,
      message: truncate(`${type}: ${value}`, MAX_MESSAGE),
      exceptions,
    };
    if (this.crumbs.length) report.breadcrumbs = this.crumbs.slice();
    if (mechanism) report.tags = { mechanism };
    if (mechanism === "page_boundary" || mechanism === "row_boundary") {
      report.tags = { mechanism, category: errorCategory(error) };
      if (typeof document !== "undefined") report.release = webBuild(document);
    }
    return report;
  }

  private trim() {
    const cutoff = this.deps.now() - MAX_AGE_MS;
    this.queue = this.queue.filter((s) => Date.parse(s.report.time) >= cutoff);
    if (this.queue.length > MAX_QUEUE) this.queue = this.queue.slice(this.queue.length - MAX_QUEUE);
  }

  private load(): Stored[] {
    try {
      const raw = this.deps.storage?.getItem(QUEUE_KEY);
      const list: unknown = raw ? JSON.parse(raw) : [];
      if (!Array.isArray(list)) return [];
      const cutoff = this.deps.now() - MAX_AGE_MS;
      return list
        .filter((s): s is Stored => !!s && typeof s === "object" && !!(s as Stored).report?.id && typeof (s as Stored).report.time === "string")
        .filter((s) => Date.parse(s.report.time) >= cutoff)
        .slice(-MAX_QUEUE);
    } catch {
      return [];
    }
  }

  private save() {
    try {
      if (!this.deps.storage) return;
      if (this.queue.length) this.deps.storage.setItem(QUEUE_KEY, JSON.stringify(this.queue));
      else this.deps.storage.removeItem(QUEUE_KEY);
    } catch {
      // full or no storage: what is in memory is still sent
    }
  }
}

/** The local sink takes bounded error/freeze classifications and shipped script locations. Strip other fields from queued reports. */
function localReport(report: ErrorReport, frames?: ErrorFrame[]): ErrorReport | null {
  const release = /^[\w-]{8,32}$/.test(report.release ?? "") ? report.release : undefined;
  if (report.kind === "anr") {
    const rawMechanism = report.tags?.mechanism;
    const mechanism = rawMechanism === "long-animation-frame" || rawMechanism === "longtask" || rawMechanism === "freeze" ? rawMechanism : "freeze";
    let category = report.tags?.category;
    if (!category) {
      const m = /blocked for (\d+)ms/.exec(report.message ?? "");
      if (m) category = freezeCategory(Number(m[1]));
    }
    if (category !== "freeze_250ms" && category !== "freeze_500ms" && category !== "freeze_1s" && category !== "freeze_2s" && category !== "freeze_5s") {
      return null;
    }
    const usedFrames = frames ?? localFreezeFrames(report.exceptions?.at(-1)?.frames);
    return {
      id: report.id, source: "web", kind: "anr", time: report.time, release,
      level: "warning", message: category, tags: { mechanism, category },
      ...(usedFrames.length ? { exceptions: [{ type: "ANR", frames: usedFrames }] } : {}),
    };
  }
  const mechanism = report.tags?.mechanism;
  if (mechanism !== "page_boundary" && mechanism !== "row_boundary" && mechanism !== "onerror" && mechanism !== "unhandledrejection") return null;
  const category = report.tags?.category ?? localExceptionCategory(report.message ?? "", mechanism);
  if (category !== "chunk_load" && category !== "null_access" && category !== "react_render" && category !== "render" && category !== "uncaught" && category !== "rejection") {
    return null;
  }
  const inner = report.exceptions?.at(-1);
  const usedFrames = localExceptionFrames(inner?.frames);
  const type = inner && /^(?:(?:Type|Reference|Range|Syntax|URI|Eval)Error|DOMException)$/.test(inner.type) ? inner.type : "Error";
  const reason = mechanism === "onerror" && report.tags?.reason;
  const tags: Record<string, string> = { mechanism, category };
  if (reason && (reason === "other" || Object.hasOwn(windowReasons, reason))) tags.reason = reason;
  return {
    id: report.id, source: "web", kind: "exception", time: report.time, release,
    level: category === "chunk_load" || mechanism === "row_boundary" ? "warning" : mechanism === "onerror" || mechanism === "unhandledrejection" ? "error" : "fatal",
    message: category, tags,
    ...(usedFrames.length || mechanism === "onerror" ? { exceptions: [{ type, ...(usedFrames.length > 0 && { frames: usedFrames }) }] } : {}),
  };
}

function topFrame(r: ErrorReport): string {
  const f = r.exceptions?.[0]?.frames?.at(-1);
  return f ? `${f.file}:${f.line}:${f.column}` : "";
}

/** Freeze frames, scrubbed again: a path only, at most MAX_FRAMES, innermost last as given.
 *  A path is not resolved against the page origin: `/assets/vendor.js` from another host must stay `in_app` false. */
function cleanFreezeFrames(frames: ErrorFrame[], origin: string): ErrorFrame[] {
  const out: ErrorFrame[] = [];
  for (const f of frames) {
    if (typeof f.file !== "string") continue;
    const pathOnly = f.file.startsWith("/") && !f.file.startsWith("//");
    const frame = scriptFrame(f.file, pathOnly ? "" : origin, f.function);
    if (!frame) continue;
    if (pathOnly) frame.in_app = f.in_app === true;
    out.push(frame);
    if (out.length >= MAX_FRAMES) break;
  }
  return out;
}

function safeString(v: unknown): string {
  try {
    return String(v);
  } catch {
    return "?";
  }
}

// ── the page's reporter ────────────────────────────────

let reporter: ErrorReporter | null = null;

/** Breadcrumb: the page shown (a route's name, never its ids or query). */
export function navigationCrumb(name: string) {
  reporter?.breadcrumb("navigation", name);
}

/** Breadcrumb: a request to the hub failed (status 0: it did not get there). Its own reports are left out. */
export function requestCrumb(method: string, path: string, status: number) {
  if (!reporter) return;
  const pattern = pathPattern(path);
  if (pattern === "/error-reports") return;
  reporter.breadcrumb("http", `${method.toUpperCase()} ${pattern} ${status || "network"}`, status >= 500 || status === 0 ? "error" : "warning");
}

/** What an error boundary caught, with its component stack. A chunk that would not load (a redeployed hub) is a
 *  warning, a render crash fatal. */
export function reportBoundary(error: unknown, boundary: string, chunk: boolean, componentStack?: string | null) {
  reporter?.capture(error, { level: chunk ? "warning" : "fatal", mechanism: boundary, componentStack });
}

export function reportRowError(error: unknown, componentStack?: string | null) {
  reporter?.capture(error, { level: "warning", mechanism: "row_boundary", componentStack });
}

export function reportError(error: unknown, mechanism?: string) {
  reporter?.capture(error, { mechanism });
}

/** A frozen page, through the page's reporter. `false` when reporting is off or nothing was queued. */
export function reportFreeze(hit: { durationMs: number; mechanism: string; frames: ErrorFrame[]; startedAt?: number }): boolean {
  return reporter?.captureFreeze(hit) ?? false;
}

/** The queued freeze was dropped because the feature turned off. */
export function setFreezeDropListener(fn: (() => void) | null) {
  reporter?.setFreezeDropListener(fn);
}

/** Starts reporting for this page: the window's error events, and the hub's features from the store. */
export function startErrorReports(opts: {
  send: ReporterDeps["send"];
  subscribe: (l: () => void) => unknown;
  features: () => { online: boolean; features: readonly string[] };
  uuid: () => string;
}) {
  if (reporter || typeof window === "undefined") return;
  let storage: ReporterDeps["storage"] = null;
  try {
    storage = window.localStorage;
  } catch {
    // storage blocked: keep in memory only
  }
  const nav = navigator as Navigator & { userAgentData?: { platform?: string } };
  reporter = new ErrorReporter({
    storage,
    send: opts.send,
    now: Date.now,
    uuid: opts.uuid,
    origin: location.origin,
    platform: osOf(nav.userAgent ?? "", nav.userAgentData?.platform),
    setTimer: (fn, ms) => setTimeout(fn, ms),
    clearTimer: (t) => clearTimeout(t as ReturnType<typeof setTimeout>),
  });
  window.addEventListener("error", (e) => reporter?.captureWindowError(e));
  window.addEventListener("unhandledrejection", (e: PromiseRejectionEvent) => {
    const r = e.reason;
    if (r instanceof DOMException && r.name === "AbortError") return;
    reportError(r, "unhandledrejection");
  });
  // The features a hello brings (each hello sets a new array): on or off from there on.
  let seen: readonly string[] | null = null;
  const check = () => {
    const { online, features } = opts.features();
    if (!online || features === seen) return;
    seen = features;
    reporter?.setFeatures(features);
  };
  opts.subscribe(check);
  check();
}

/** For tests: the page's reporter. */
export function setReporterForTest(r: ErrorReporter | null) {
  reporter = r;
}
