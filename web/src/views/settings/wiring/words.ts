// The words for the codes Settings › Wiring is sent. A code with no words of its own shows as it is only where the
// details are opened; a row says something a person can read.
import { formatNumber, t } from "../../../i18n";
import { duration } from "../../../lib/format";
import type { WiringRow } from "../../../lib/types";

const known = (key: string, fallback: string) => {
  const words = t(key);
  return words === key ? fallback : words;
};

const EVENT_ALIAS: Record<string, string> = {
  BeforeToolCall: "PreToolCall",
  AfterToolCall: "PostToolCall",
};

const TOOL_ACRONYMS = new Set([
  "adb", "api", "cpu", "csv", "dns", "dom", "gpu", "html", "http", "https",
  "id", "ids", "ip", "json", "mcp", "mr", "os", "pdf", "pr", "qr", "ram",
  "rpc", "sdk", "sql", "ssh", "ssl", "tls", "ui", "uri", "url", "urls",
  "usb", "uuid", "vpn", "wifi", "xml",
]);

function stripToolPrefix(raw: string, prefix: string): string {
  if (!prefix) return raw;
  const lower = raw.toLowerCase();
  const p = prefix.toLowerCase();
  for (const sep of ["_", "-", ":", "."]) {
    if (lower.startsWith(p + sep) && raw.length > p.length + 1) {
      return raw.slice(p.length + 1);
    }
  }
  return raw;
}

/** Human-readable name for a tool: catalog translation first, else a natural phrase stripped of redundant source prefixes. */
export function toolDisplayName(name: string, sourceId?: string): string {
  const translated = known(`wiring.tool_${name}`, "");
  if (translated) return translated;
  let s = name.trim();
  if (!s) return name;
  if (sourceId) s = stripToolPrefix(s, sourceId);
  if (!sourceId || sourceId === "android") {
    s = stripToolPrefix(s, "android");
    s = stripToolPrefix(s, "mobile");
  }
  const words = s
    .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .replace(/([A-Z]+)([A-Z][a-z])/g, "$1 $2")
    .split(/[\s_.:/-]+/)
    .filter(Boolean);
  if (words.length === 0) return name;
  return words
    .map((w, i) => {
      const lower = w.toLowerCase();
      if (TOOL_ACRONYMS.has(lower)) return lower === "wifi" ? "Wi-Fi" : lower.toUpperCase();
      return i === 0 ? lower[0].toUpperCase() + lower.slice(1) : lower;
    })
    .join(" ");
}

export const kindName = (kind: string) => known(`wiring.kind_${kind}`, kind);
export const toolName = (name: string) => toolDisplayName(name);
export const eventName = (event: string) => known(`wiring.event_${EVENT_ALIAS[event] ?? event}`, t("wiring.event_other"));
export const effectName = (action?: string, handler?: string) => known(`wiring.effect_${action || handler}`, t("wiring.effect_declarative"));
export const outcomeName = (outcome: string) => known(`wiring.outcome_${outcome}`, outcome);
export const channelState = (state: string) => known(`wiring.channel_${state}`, state);
export const runState = (state: string) => known(`wiring.run_${state}`, state);
export const runReason = (reason: string) => known(`wiring.reason_${reason}`, "");

export function stageName(stage?: string): string {
  if (!stage) return "—";
  switch (stage) {
    case "gate": return t("wiring.mode_gate");
    case "observe": return t("wiring.mode_observe");
    case "pre_tool": return t("wiring.event_PreToolCall");
    case "post_tool":
    case "after_tool": return t("wiring.event_PostToolCall");
  }
  return known(`wiring.stage_${stage}`, stage);
}

/** Sub-second durations stay in milliseconds instead of rounding to 0s; non-positive values are omitted. */
export function traceDuration(ms?: number): string {
  if (ms === undefined || !Number.isFinite(ms)) return "";
  const rounded = Math.round(ms);
  if (rounded <= 0) return "";
  return rounded < 1000 ? t("wiring.duration_ms", { ms: rounded }) : duration(rounded);
}

export function sourceTitle(row: WiringRow): string {
  switch (row.server_id) {
    case "persona": return t("wiring.source_persona");
    case "cua": return t("wiring.source_computer");
    case "ego": return t("wiring.source_browser");
    case "android": return t("wiring.source_android");
  }
  return row.title;
}

/** The builtin inbox rules have their own words; an owner's rule is shown as it is named. */
export function ruleTitle(rule: string): string {
  if (rule === "builtin/deliver-to-main") return t("wiring.rule_deliver_to_main");
  if (rule === "builtin/owner-send") return t("wiring.rule_owner_send");
  return rule;
}

/** A source's health or a definition's state that is worth a word; "" for one that is just as it should be. */
export function stateWords(state: string, health?: string): string {
  switch (state) {
    case "paused": return t("wiring.state_paused");
    case "awaiting_approval": return t("wiring.state_awaiting_approval");
    case "definition_changed": return t("wiring.state_definition_changed");
    case "held": return t("wiring.state_held");
    case "tripped": return t("wiring.state_tripped");
    case "invalid": return t("wiring.state_invalid");
    case "disabled": return t("wiring.state_disabled");
    case "attention": return t("wiring.state_attention");
  }
  if (health && health !== "ready") return known(`wiring.health_${health}`, health);
  return "";
}

export const transportName = (transport?: string, runOn?: string) => {
  switch (transport) {
    case "builtin": return t("wiring.transport_builtin");
    case "connector": return t("wiring.transport_connector");
    case "extension": return t("wiring.transport_extension");
    case "stdio": return t("wiring.transport_stdio");
    case "script": return t("wiring.transport_script");
    case "streamable-http":
    case "streamable_http":
      return t(runOn === "computers" ? "wiring.transport_loopback" : "wiring.transport_streamable");
  }
  return "—";
};

export function originName(origin?: string): string {
  if (!origin) return "—";
  if (origin === "builtin") return t("wiring.from_builtin");
  if (origin === "store") return t("wiring.from_store");
  if (origin === "custom_mcp") return t("wiring.from_custom_mcp");
  if (origin.startsWith("extension:")) return t("wiring.from_extension", { name: origin.slice("extension:".length) });
  return origin;
}

/** Sizes as the caps are stated: thousands of bytes. */
export const kb = (bytes: number) => `${formatNumber(bytes / 1000, { minimumFractionDigits: 1, maximumFractionDigits: 1 })} KB`;
