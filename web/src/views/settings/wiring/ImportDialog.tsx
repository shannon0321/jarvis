// Paste-and-validate modal for standard mcpServers or Lego bundle JSON, loaded lazily from the Capabilities menu.
// Validates via POST /api/v1/assistant/wiring/dry-run (<= 8 KiB) without mutating state, never echoes plaintext
// secrets, and hands off only the backend-sanitized configuration to Main chat for approval or direct apply.
import { useEffect, useId, useRef, useState } from "react";
import { formatList, formatNumber, t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { prefillPersona } from "../../../lib/outbox";
import type { WiringDryRun, WiringPreflightRequest, WiringValidationIssue } from "../../../lib/types";
import { preflightWiringImport, WIRING_DRY_RUN_MAX_BYTES } from "../../../lib/wiring";
import { Button, cx, Dialog, SECRET_INPUT } from "../../../ui/atoms";
import { Notice } from "../../../ui/ErrorNotice";
import { Icon } from "../../../ui/icons";
import { Chip } from "./parts";
import { kindName, transportName } from "./words";

const PLACEHOLDER = '{\n  "mcpServers": {\n    "demo": { "url": "https://example.com/mcp" }\n  }\n}';

const utf8Encoder = new TextEncoder();

function utf8Bytes(text: string): number {
  return utf8Encoder.encode(text).length;
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const raw = bytes / 1024;
  // Round up once past the limit so 8193 B never displays as 8.0 KiB.
  const kib = bytes > WIRING_DRY_RUN_MAX_BYTES ? Math.ceil(raw * 10) / 10 : raw;
  return `${formatNumber(kib, { minimumFractionDigits: 1, maximumFractionDigits: 1 })} KiB`;
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function stringList(v: unknown): string[] {
  return Array.isArray(v) ? v.filter((item): item is string => typeof item === "string") : [];
}

function readIssues(v: unknown): WiringValidationIssue[] {
  if (!Array.isArray(v)) return [];
  const out: WiringValidationIssue[] = [];
  for (const item of v) {
    if (!isRecord(item) || typeof item.issue !== "string") continue;
    out.push({
      path: typeof item.path === "string" ? item.path : "",
      issue: item.issue,
      expected: typeof item.expected === "string" ? item.expected : undefined,
      example: typeof item.example === "string" ? item.example : undefined,
    });
  }
  return out;
}

type ImportKind = "mcp_import" | "lego_bundle";

interface SourcePreviewItem {
  id: string;
  transport: string;
  runOn: "manager" | "computers";
  target: string;
  removed: boolean;
  secrets: string[];
  roles: string[];
}

interface PreviewSummary {
  kind: ImportKind;
  requiresApproval: boolean;
  unchanged: boolean;
  sources: SourcePreviewItem[];
  sanitizedSources: Record<string, unknown>[];
  sanitizedById: Map<string, Record<string, unknown>>;
  notices: WiringValidationIssue[];
  warnings: WiringValidationIssue[];
  policyChanged: boolean;
  hooksSaved: string[];
  hooksRemoved: string[];
}

function detectKind(doc: Record<string, unknown>): ImportKind {
  if ("mcp_sources" in doc || "tool_policy" in doc || "hooks" in doc) return "lego_bundle";
  return "mcp_import";
}

function buildPreflightRequest(kind: ImportKind, doc: Record<string, unknown>): WiringPreflightRequest {
  return kind === "lego_bundle" ? { lego_bundle: doc } : { mcp_import: doc };
}

function parseSourcesBlock(raw: unknown): {
  sources: SourcePreviewItem[];
  sanitizedSources: Record<string, unknown>[];
  sanitizedById: Map<string, Record<string, unknown>>;
  notices: WiringValidationIssue[];
  requiresApproval?: boolean;
} {
  if (!isRecord(raw)) return { sources: [], sanitizedSources: [], sanitizedById: new Map(), notices: [] };
  const rolesMap = isRecord(raw.roles_on_discovery) ? raw.roles_on_discovery : {};
  const notices = readIssues(raw.notices);
  const sources: SourcePreviewItem[] = [];
  const sanitizedSources: Record<string, unknown>[] = [];
  const sanitizedById = new Map<string, Record<string, unknown>>();
  if (Array.isArray(raw.changes)) {
    for (const item of raw.changes) {
      if (!isRecord(item) || typeof item.id !== "string") continue;
      const after = isRecord(item.after) ? item.after : null;
      if (after) {
        sanitizedSources.push(after);
        sanitizedById.set(item.id, after);
        if (typeof after.id === "string" && after.id) sanitizedById.set(after.id, after);
      }
      const transport = after && typeof after.transport === "string" ? after.transport : "";
      const runOn: "manager" | "computers" =
        after && ((typeof after.machine_id === "string" && after.machine_id !== "") || after.work_computers === true)
          ? "computers"
          : "manager";
      const command = after ? stringList(after.command) : [];
      const target =
        after && typeof after.url === "string" && after.url
          ? after.url
          : after && typeof after.script === "string" && after.script
            ? after.script
            : command[0] ?? "";
      const secretRefs = after && isRecord(after.secret_refs) ? Object.keys(after.secret_refs) : [];
      const secrets = [
        ...new Set([
          ...(after ? stringList(after.secret_env) : []),
          ...(after ? stringList(after.secret_headers) : []),
          ...secretRefs,
        ]),
      ];
      sources.push({
        id: item.id,
        transport,
        runOn,
        target,
        removed: after === null,
        secrets,
        roles: stringList(rolesMap[item.id]),
      });
    }
  }
  return {
    sources,
    sanitizedSources,
    sanitizedById,
    notices,
    requiresApproval: typeof raw.requires_approval === "boolean" ? raw.requires_approval : undefined,
  };
}

function summarizePreview(kind: ImportKind, preview: unknown): PreviewSummary {
  const root = isRecord(preview) ? preview : {};
  const sourceBlock = kind === "lego_bundle" ? parseSourcesBlock(root.mcp_sources) : parseSourcesBlock(root);
  const warnings = kind === "lego_bundle" ? readIssues(root.warnings) : [];
  const policy = kind === "lego_bundle" && isRecord(root.tool_policy) ? root.tool_policy : null;
  const policyChanged = Boolean(policy && policy.unchanged !== true);
  const hooks = kind === "lego_bundle" && isRecord(root.hooks) ? root.hooks : null;
  const hooksSaved = hooks ? stringList(hooks.saved) : [];
  const hooksRemoved = hooks ? stringList(hooks.removed) : [];
  const requiresApproval =
    typeof root.requires_approval === "boolean"
      ? root.requires_approval
      : (sourceBlock.requiresApproval ?? true);
  const hasAnyDiff =
    sourceBlock.sources.length > 0 ||
    policyChanged ||
    hooksSaved.length > 0 ||
    hooksRemoved.length > 0 ||
    sourceBlock.notices.length > 0;
  const unchanged = root.unchanged === true || (isRecord(preview) && !hasAnyDiff && !isRecord(root.roles_on_discovery));
  return {
    kind,
    requiresApproval,
    unchanged,
    sources: sourceBlock.sources,
    sanitizedSources: sourceBlock.sanitizedSources,
    sanitizedById: sourceBlock.sanitizedById,
    notices: sourceBlock.notices,
    warnings,
    policyChanged,
    hooksSaved,
    hooksRemoved,
  };
}

function noticedKeysFor(notices: WiringValidationIssue[], prefix: string, bag: "env" | "headers"): string[] {
  const head = `${prefix}.${bag}[`;
  const keys: string[] = [];
  for (const n of notices) {
    if (!n.path.startsWith(head) || !n.path.endsWith("]")) continue;
    try {
      const key: unknown = JSON.parse(n.path.slice(head.length, -1));
      if (typeof key === "string" && key) keys.push(key);
    } catch {
      // Ignore non-JSON path indices.
    }
  }
  return keys;
}

/** Strips any secret keys reported in notices from an unchanged entry if the backend omitted an `after` block for it. */
function stripNoticedFromEntry(entry: Record<string, unknown>, prefix: string, notices: WiringValidationIssue[]): Record<string, unknown> {
  const envKeys = noticedKeysFor(notices, prefix, "env");
  const headerKeys = noticedKeysFor(notices, prefix, "headers");
  if (envKeys.length === 0 && headerKeys.length === 0) return entry;
  const next: Record<string, unknown> = { ...entry };
  const stripBag = (bag: "env" | "headers", secretField: "secret_env" | "secret_headers", keys: string[]) => {
    if (keys.length === 0) return;
    if (isRecord(next[bag])) {
      const kept = { ...next[bag] };
      for (const k of keys) delete kept[k];
      if (Object.keys(kept).length > 0) next[bag] = kept;
      else delete next[bag];
    }
    const existing = stringList(next[secretField]);
    next[secretField] = [...new Set([...existing, ...keys])];
  };
  stripBag("env", "secret_env", envKeys);
  stripBag("headers", "secret_headers", headerKeys);
  return next;
}

/**
 * Builds a Main-chat prefill using backend-sanitized source definitions while preserving exact update semantics:
 * - `mcp_import` always instructs Main to run `action: "import"` (additive, never deletes unlisted existing sources).
 * - `lego_bundle` preserves the caller's `mcp_sources` shape:
 *   - single-source object stays a single-source object (never wrapped into whole-table `{ version: 1, sources }`);
 *   - whole-table `{ version: 1, sources: [...] }` merges sanitized `after` entries by id while keeping unchanged sources
 *     and explicit omissions intact;
 *   - standard `{ mcpServers }` keeps additive semantics (single changed source becomes a single-source object; multiple
 *     changed sources with stripped secrets split into additive `mcp_sources` `import` + `lego_bundle` for policy/hooks).
 */
function buildMainHandoff(kind: ImportKind, parsed: Record<string, unknown>, summary: PreviewSummary): string {
  if (kind === "mcp_import") {
    if (summary.sanitizedSources.length > 0) {
      const json = JSON.stringify({ version: 1, sources: summary.sanitizedSources }, null, 2);
      return t("wiring.import_handoff_mcp", { json });
    }
    return t("wiring.import_handoff_plain");
  }

  const bundle: Record<string, unknown> = {};
  if ("tool_policy" in parsed) bundle.tool_policy = parsed.tool_policy;
  if ("hooks" in parsed) bundle.hooks = parsed.hooks;

  let splitImportSources: Record<string, unknown>[] | null = null;
  if ("mcp_sources" in parsed && parsed.mcp_sources !== null) {
    const raw = parsed.mcp_sources;
    if (isRecord(raw) && "mcpServers" in raw && raw.mcpServers !== null) {
      if (summary.sanitizedSources.length === 1) {
        // Single-source object inside lego_bundle updates only that source and never deletes others.
        bundle.mcp_sources = summary.sanitizedSources[0];
      } else if (summary.notices.length === 0) {
        bundle.mcp_sources = raw;
      } else if (summary.sanitizedSources.length > 1) {
        // Multi-server mcpServers with stripped secrets must not become a whole-table `set` document.
        splitImportSources = summary.sanitizedSources;
      }
    } else if (isRecord(raw) && raw.version === 1 && Array.isArray(raw.sources)) {
      const merged = raw.sources.map((entry, idx) => {
        if (!isRecord(entry)) return entry;
        const id = typeof entry.id === "string" ? entry.id : "";
        const sanitized = id ? summary.sanitizedById.get(id) : undefined;
        return sanitized ?? stripNoticedFromEntry(entry, `$.sources[${idx}]`, summary.notices);
      });
      bundle.mcp_sources = { ...raw, version: 1, sources: merged };
    } else if (isRecord(raw)) {
      const id = typeof raw.id === "string" ? raw.id : "";
      const sanitized = (id ? summary.sanitizedById.get(id) : undefined)
        ?? (summary.sanitizedSources.length === 1 ? summary.sanitizedSources[0] : undefined);
      if (sanitized) {
        bundle.mcp_sources = sanitized;
      } else if (summary.notices.length === 0) {
        bundle.mcp_sources = raw;
      }
    }
  }

  if (splitImportSources) {
    const sourcesJson = JSON.stringify({ version: 1, sources: splitImportSources }, null, 2);
    if (Object.keys(bundle).length === 0) {
      return t("wiring.import_handoff_mcp", { json: sourcesJson });
    }
    return t("wiring.import_handoff_bundle_split", {
      sources: sourcesJson,
      bundle: JSON.stringify(bundle, null, 2),
    });
  }
  if (Object.keys(bundle).length === 0) return t("wiring.import_handoff_plain");
  return t("wiring.import_handoff_bundle", { json: JSON.stringify(bundle, null, 2) });
}

interface CheckState {
  kind: ImportKind;
  parsed: Record<string, unknown>;
  response: WiringDryRun;
}

export function ImportDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const inputId = useId();
  const hintId = useId();
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [localError, setLocalError] = useState("");
  const [bodyOversize, setBodyOversize] = useState(false);
  const [checked, setChecked] = useState<CheckState | null>(null);
  const abortRef = useRef<AbortController | null>(null);

  const reset = () => {
    abortRef.current?.abort();
    abortRef.current = null;
    setText("");
    setBusy(false);
    setLocalError("");
    setBodyOversize(false);
    setChecked(null);
  };

  useEffect(() => () => { abortRef.current?.abort(); }, []);

  const close = () => {
    reset();
    onClose();
  };

  const trimmed = text.trim();
  const bytes = utf8Bytes(trimmed);
  const oversize = bytes > WIRING_DRY_RUN_MAX_BYTES || bodyOversize;

  const onChangeText = (next: string) => {
    abortRef.current?.abort();
    abortRef.current = null;
    setText(next);
    setBusy(false);
    setLocalError("");
    setBodyOversize(false);
    setChecked(null);
  };

  const runCheck = async () => {
    if (!trimmed || oversize || busy) return;
    let raw: unknown;
    try {
      raw = JSON.parse(trimmed);
    } catch {
      setLocalError(t("wiring.import_parse_error"));
      return;
    }
    if (!isRecord(raw)) {
      setLocalError(t("wiring.import_parse_error"));
      return;
    }
    const kind = detectKind(raw);
    const req = buildPreflightRequest(kind, raw);
    if (utf8Bytes(JSON.stringify(req)) > WIRING_DRY_RUN_MAX_BYTES) {
      setBodyOversize(true);
      setLocalError("");
      setChecked(null);
      return;
    }
    abortRef.current?.abort();
    const controller = new AbortController();
    abortRef.current = controller;
    setBusy(true);
    setLocalError("");
    setChecked(null);
    try {
      const response = await preflightWiringImport(req, controller.signal);
      if (controller.signal.aborted) return;
      setChecked({ kind, parsed: raw, response });
    } catch (e) {
      if (!controller.signal.aborted) setLocalError(errorText(e));
    } finally {
      if (!controller.signal.aborted) setBusy(false);
    }
  };

  const validation = checked?.response.validation;
  const issues = validation?.issues ?? [];
  const valid = Boolean(checked && (validation ? validation.valid && issues.length === 0 : true));
  const summary = valid && checked ? summarizePreview(checked.kind, checked.response.preview) : null;
  const canCheck = Boolean(trimmed) && !oversize && !busy;
  const canSendMain = Boolean(valid && checked && summary && !summary.unchanged);

  const sendToMain = () => {
    if (!checked || !summary) return;
    const prompt = buildMainHandoff(checked.kind, checked.parsed, summary);
    close();
    void prefillPersona(prompt);
  };

  const askOversizeInMain = () => {
    close();
    void prefillPersona(t("wiring.import_oversize_chat_text"));
  };

  const footer = (
    <>
      <Button tone="quiet" onClick={close}>{t("wiring.import_cancel")}</Button>
      {oversize ? (
        <Button tone="primary" icon="chat" onClick={askOversizeInMain}>{t("wiring.import_ask_main")}</Button>
      ) : canSendMain ? (
        <Button tone="primary" icon="chat" onClick={sendToMain}>{t("wiring.import_send_main")}</Button>
      ) : (
        <Button tone="primary" busy={busy} disabled={!canCheck} onClick={() => void runCheck()}>{t("wiring.import_check")}</Button>
      )}
    </>
  );

  return (
    <Dialog open={open} onClose={close} held={Boolean(trimmed)} title={t("wiring.import_title")} width={560} footer={footer}>
      <div data-wiring-import="" className="flex flex-col gap-3">
        <p id={hintId} className="text-label leading-relaxed text-ink-2">{t("wiring.import_hint")}</p>

        <div className="flex flex-col gap-1.5">
          <div className="flex items-baseline justify-between gap-2">
            <label htmlFor={inputId} className="text-label font-medium text-ink-2">{t("wiring.import_label")}</label>
            {bytes > 0 && (
              <span data-import-size="" className={cx("text-label tabular-nums", oversize ? "text-red" : "text-ink-3")}>
                {t("wiring.import_size", { used: formatBytes(bytes) })}
              </span>
            )}
          </div>
          <textarea
            id={inputId}
            aria-describedby={hintId}
            aria-invalid={Boolean(localError || oversize || issues.length > 0) || undefined}
            value={text}
            rows={7}
            placeholder={PLACEHOLDER}
            autoFocus
            {...SECRET_INPUT}
            autoComplete="off"
            onChange={(e) => onChangeText(e.target.value)}
            onKeyDown={(e) => {
              if ((e.metaKey || e.ctrlKey) && e.key === "Enter" && !e.nativeEvent.isComposing) {
                e.preventDefault();
                if (canCheck) void runCheck();
              }
            }}
            className="w-full resize-y rounded-control bg-field px-3 py-2 font-mono text-meta leading-relaxed text-ink shadow-inset-field outline-none placeholder:text-ink-3 focus:shadow-[inset_0_0_0_1px_var(--accent)] disabled:opacity-60"
          />
        </div>

        {oversize && (
          <Notice tone="attention" compact role="status" data-import-oversize="" message={t("wiring.import_oversize")} />
        )}

        {localError && (
          <Notice tone="danger" compact role="alert" data-import-error="" message={localError} />
        )}

        {checked && !valid && (
          <div data-import-issues="" className="flex flex-col gap-2">
            <Notice tone="danger" compact role="alert" message={t("wiring.import_invalid", { count: issues.length })} />
            {issues.length > 0 && (
              <ul className="divide-y divide-line overflow-hidden rounded-control bg-inset shadow-hairline">
                {issues.map((item, i) => (
                  <li key={`${item.path}:${i}`} className="flex flex-col gap-0.5 px-3 py-2">
                    {item.path && <span className="font-mono text-label text-ink-3 break-all">{item.path}</span>}
                    <span className="text-meta text-ink break-words">{item.issue}</span>
                    {item.expected && <span className="text-label text-ink-2 break-words">{t("wiring.import_expected", { expected: item.expected })}</span>}
                    {item.example && <code className="mt-0.5 block truncate font-mono text-label text-ink-3">{item.example}</code>}
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}

        {summary && (
          <div data-import-preview="" className="flex flex-col gap-2.5">
            <div role="status" className="flex items-center gap-2 text-meta font-medium text-ink">
              <Icon name="check" size={14} className="shrink-0 text-green" />
              <span>{t(summary.unchanged ? "wiring.import_unchanged" : "wiring.import_valid")}</span>
            </div>

            {summary.notices.length > 0 && (
              <Notice
                tone="attention"
                compact
                data-import-redacted=""
                message={t("wiring.import_secrets_stripped", { count: summary.notices.length })}
                description={summary.notices.map((n) => n.path).filter(Boolean).join(" · ") || undefined}
              />
            )}

            {summary.warnings.length > 0 && (
              <Notice
                tone="attention"
                compact
                data-import-warnings=""
                message={t("wiring.import_warnings", { count: summary.warnings.length })}
                description={summary.warnings.map((w) => w.issue).join(" · ")}
              />
            )}

            {(summary.sources.length > 0 || summary.policyChanged || summary.hooksSaved.length > 0 || summary.hooksRemoved.length > 0) && (
              <ul className="divide-y divide-line overflow-hidden rounded-control bg-inset shadow-hairline">
                {summary.sources.map((src) => (
                  <li key={src.id} className="flex flex-col gap-1 px-3 py-2">
                    <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                      <span className="min-w-0 truncate text-meta font-medium text-ink">{src.id}</span>
                      {src.removed && <Chip tone="attention">{t("wiring.import_removed")}</Chip>}
                      {!src.removed && src.transport && <Chip>{transportName(src.transport, src.runOn)}</Chip>}
                      {src.secrets.length > 0 && <Chip>{t("wiring.secret_isolated")}</Chip>}
                    </div>
                    {src.target && <span className="truncate font-mono text-label text-ink-3">{src.target}</span>}
                    {src.secrets.length > 0 && (
                      <span className="text-label text-ink-2 break-words">
                        {t("wiring.import_secret_keys", { keys: formatList(src.secrets, { type: "conjunction", style: "narrow" }) })}
                      </span>
                    )}
                    {src.roles.length > 0 && (
                      <span className="text-label text-ink-3 break-words">
                        {t("wiring.import_roles", { roles: formatList(src.roles.map(kindName), { type: "conjunction", style: "narrow" }) })}
                      </span>
                    )}
                  </li>
                ))}
                {summary.policyChanged && (
                  <li className="px-3 py-2 text-meta text-ink">{t("wiring.import_policy_changed")}</li>
                )}
                {summary.hooksSaved.length > 0 && (
                  <li className="px-3 py-2 text-meta text-ink">{t("wiring.import_hooks_saved", { count: summary.hooksSaved.length })}</li>
                )}
                {summary.hooksRemoved.length > 0 && (
                  <li className="px-3 py-2 text-meta text-ink">{t("wiring.import_hooks_removed", { count: summary.hooksRemoved.length })}</li>
                )}
              </ul>
            )}

            {!summary.unchanged && (
              <p className="text-label text-ink-3">
                {t(summary.requiresApproval ? "wiring.import_needs_approval" : "wiring.import_direct_apply")}
              </p>
            )}
          </div>
        )}
      </div>
    </Dialog>
  );
}
