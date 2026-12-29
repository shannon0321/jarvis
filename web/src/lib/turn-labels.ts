import { t } from "../i18n";
import { PERSONA_SERVERS, canonicalTool } from "./compatibility";
import { parseCallArgs, personaToolAddress, toolString } from "./persona-tool-address";
import { isPersonaTool, mcpServer } from "./tool-identity";
import { canonicalizeMcpToolName, describeTool } from "./tool-registry";
import type { Item } from "./types";
import type { Activity } from "./work-groups";

const VIDEO = ["mp4", "m4v", "mov", "webm", "mkv"];
const AUDIO = ["mp3", "m4a", "aac", "wav", "flac", "ogg", "opus"];
const IMAGE = ["png", "jpg", "jpeg", "gif", "webp", "heic", "svg"];
const DOCS = ["pdf", "docx", "doc", "pptx", "ppt", "xlsx", "xls", "rtf", "csv", "ipynb", "html", "zip", "key", "pages", "numbers"];

/** What a file is for its card: video / audio play in place, the rest open in the viewer. */
export function mediaKindOf(path: string): string {
  const ext = path.split(".").pop()?.toLowerCase() ?? "";
  return VIDEO.includes(ext) ? "video" : AUDIO.includes(ext) ? "audio" : IMAGE.includes(ext) ? "image" : "file";
}

/**
 * Absolute paths (/… or ~/…) to media and documents an answer names, in order, at most 8: shown as cards under it when
 * they exist on the machine. Code files are left to the path links in the text, and what the reply draws (`![](…)`) is there.
 */
export function replyPaths(text: string): string[] {
  const exts = [...VIDEO, ...AUDIO, ...IMAGE, ...DOCS].join("|");
  // i18n-ignore: CJK punctuation around paths in the agent's reply
  const re = new RegExp(`(?:^|[\\s\`'"(（「:：])((?:~/|/(?!/))[^\\s\`'"()（）<>「」，。；！？]*\\.(?:${exts}))(?=$|[\\s\`'")）」，。；！？.,:;!?])`, "gim");
  const out: string[] = [], drawn = new Set([...text.matchAll(/!\[[^\]]*\]\(([^)\s]+)/g)].map((m) => m[1]));
  for (const m of text.matchAll(re)) if (!drawn.has(m[1]) && !out.includes(m[1]) && out.length < 8) out.push(m[1]);
  return out;
}

/** 1:05, 12:00:03 */
export function formatDuration(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds)); // down, as players show it (2.5 s is 0:02)
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const pad = (n: number) => String(n).padStart(2, "0");
  return h ? `${h}:${pad(m)}:${pad(s % 60)}` : `${m}:${pad(s % 60)}`;
}

// The first line worth showing for a tool call: the command, the file, the pattern…
export function toolChip(use: Item): string {
  const inp = (use.tool_input ?? {}) as Record<string, unknown>;
  const pick = (...keys: string[]) => {
    for (const k of keys) {
      const v = inp[k];
      if (typeof v === "string" && v.trim()) return v.trim();
    }
    return "";
  };
  const name = canonicalizeMcpToolName(use.tool_name) ?? "";
  const tool = name.startsWith("mcp__") && !isPersonaTool(name) ? "" : name;
  const newer = ownEntry(CLAUDE_TOOL_CHIP, tool);
  const desc = describeTool(use.tool_name ?? "");
  let v = "";
  if (newer) v = newer(inp, pick);
  else if (desc.isCommand) v = pick("description", "command", "cmd");
  else if (desc.kind === "read" || desc.kind === "edit" || desc.kind === "write") v = shortFile(pick("file_path", "notebook_path"));
  else if (desc.kind === "search") v = pick("pattern");
  else if (desc.kind === "fetch") v = pick("url");
  else if (desc.kind === "web_search") v = pick("query");
  else if (desc.kind === "agent") v = pick("description", "prompt");
  else if (desc.kind === "plan") v = t("lib-turns.update_todos");
  else v = pickSubject(inp);
  if (!v && Array.isArray(inp.command)) v = (inp.command as unknown[]).join(" ");
  return v.split("\n").map((l) => l.trim()).find(Boolean)?.slice(0, 200) ?? "";
}

/** The fields that say what an unknown tool's call is about, the most telling first (iOS ToolNaming.subjectKeys). */
export const SUBJECT_KEYS = ["description", "title", "subject", "name", "file_path", "filePath", "notebook_path", "path", "url", "uri", "query", "pattern", "command", "prompt"];
const PATH_KEYS = new Set(["file_path", "filePath", "notebook_path", "path"]);

/** The first of SUBJECT_KEYS an input has, a path by its file's name. */
function keySubject(inp: Record<string, unknown>): string {
  for (const k of SUBJECT_KEYS) if (toolString(inp[k])) return PATH_KEYS.has(k) ? baseFileName(toolString(inp[k])) : toolString(inp[k]);
  return "";
}

/** An unknown tool's subject: the first of SUBJECT_KEYS it has, else its first string by field name. */
export function pickSubject(inp: Record<string, unknown>): string {
  return keySubject(inp) || Object.keys(inp).sort().map((k) => toolString(inp[k])).find(Boolean) || "";
}

const baseFileName = (p: string) => p.split(/[/\\]/).filter(Boolean).pop() ?? p;

type PickToolField = (...keys: string[]) => string;
/** What Claude Code's newer tools are about (iOS ToolPresentation.subject). */
const CLAUDE_TOOL_CHIP: Record<string, (inp: Record<string, unknown>, pick: PickToolField) => string> = {
  TaskGet: (inp) => (inp.taskId != null ? `#${String(inp.taskId)}` : ""),
  TaskList: () => "",
  ListAgents: () => "",
  CronList: () => "",
  ExitWorktree: () => "",
  TaskStop: (_, pick) => pick("task_id", "shell_id"),
  KillShell: (_, pick) => pick("shell_id", "task_id"),
  KillBash: (_, pick) => pick("shell_id", "task_id"),
  TaskOutput: (_, pick) => pick("task_id"),
  BashOutput: (_, pick) => pick("bash_id", "task_id"),
  SendMessage: (_, pick) => [pick("to", "recipient"), pick("summary") || pick("message", "content").split("\n")[0]].filter(Boolean).join(" · "),
  Monitor: (inp, pick) => pick("description", "command") || String((inp.ws as Record<string, unknown> | undefined)?.url ?? ""),
  ScheduleWakeup: (_, pick) => pick("reason"),
  CronCreate: (_, pick) => [pick("cron"), pick("prompt").split("\n")[0]].filter(Boolean).join(" · "),
  CronDelete: (_, pick) => pick("id"),
  RemoteTrigger: (_, pick) => [humanizeTool(pick("action")), pick("trigger_id")].filter(Boolean).join(" · "),
  LSP: (inp, pick) =>
    inp.operation === "workspaceSymbol" && pick("query") ? pick("query") : [baseFileName(pick("filePath")), inp.line != null ? String(inp.line) : ""].filter(Boolean).join(":"),
  EnterWorktree: (_, pick) => pick("name") || baseFileName(pick("path")),
  SendUserFile: (inp, pick) => {
    const list = [inp.files, inp.file_paths, inp.paths].find(Array.isArray) as unknown[] | undefined;
    const paths = (list ?? []).map((f) => (typeof f === "string" ? f : String((f as Record<string, unknown>)?.path ?? (f as Record<string, unknown>)?.file_path ?? ""))).filter(Boolean);
    if (pick("file_path", "path")) paths.push(pick("file_path", "path"));
    return paths.length ? paths.map(baseFileName).join(", ") : pick("caption");
  },
  Artifact: (_, pick) => pick("title") || baseFileName(pick("file_path")) || pick("url"),
  PushNotification: (_, pick) => pick("message"),
  ReportFindings: (inp) => {
    const findings = Array.isArray(inp.findings) ? (inp.findings as Record<string, unknown>[]) : [];
    if (findings.length === 1) return String(findings[0]?.short_summary ?? findings[0]?.summary ?? "");
    return findings.length ? t("lib-turns.findings", { count: findings.length }) : "";
  },
  ToolSearch: () => "",
  WaitForMcpServers: (inp, pick) => (Array.isArray(inp.servers) ? (inp.servers as unknown[]).map(String).join(", ") : pick("server")),
  ListMcpResourcesTool: (_, pick) => pick("server"),
  ReadMcpResourceTool: (_, pick) => pick("uri", "server"),
  Skill: (_, pick) => pick("skill", "command"),
};

/** A table's entry for a key that comes from data (a tool's name, a word of it): its own entries only, so a tool or a
 *  word called "constructor" or "toString" is not mistaken for one of Object's methods. */
export function ownEntry<T>(table: Record<string, T>, key: string): T | undefined {
  return Object.hasOwn(table, key) ? table[key] : undefined;
}

/** Words spelled their own way wherever they show up in a name (iOS ToolNaming.spelled). */
// i18n-ignore-start: product names and acronyms, the same in every language
const SPELLED: Record<string, string> = {
  api: "API", ai: "AI", aws: "AWS", ci: "CI", cli: "CLI", csv: "CSV", devtools: "DevTools", dns: "DNS", gcp: "GCP", github: "GitHub",
  gitlab: "GitLab", graphql: "GraphQL", html: "HTML", http: "HTTP", https: "HTTPS", id: "ID", ids: "IDs", ide: "IDE", ios: "iOS",
  json: "JSON", llm: "LLM", lsp: "LSP", macos: "macOS", mcp: "MCP", oauth: "OAuth", openai: "OpenAI", pdf: "PDF", pr: "PR", prs: "PRs",
  sdk: "SDK", sql: "SQL", ssh: "SSH", ui: "UI", uri: "URI", url: "URL", urls: "URLs", youtube: "YouTube",
};
// i18n-ignore-end
const SPELLED_VALUES = new Set(Object.values(SPELLED));

/** An identifier cut into words at _ - . / : and spaces, and where camel case turns ("getPRComments": get, PR, Comments). */
function nameWords(id: string): string[] {
  return id
    .split(/[_\-./: ]+/)
    .flatMap((part) => part.split(/(?<=[a-z0-9])(?=[A-Z])|(?<=[A-Z])(?=[A-Z][a-z])/))
    .filter(Boolean);
}

/** An identifier in words, the first capitalized: "create_issue" is "Create issue", "getPRComments" "Get PR comments" (iOS ToolNaming.humanize). */
export function humanizeTool(id: string): string {
  const words = nameWords(id).map((w) => ownEntry(SPELLED, w.toLowerCase()) ?? (w.length > 1 && /^[A-Z0-9]+$/.test(w) ? w : w.toLowerCase()));
  if (!words.length) return "";
  const [first, ...rest] = words;
  return [SPELLED_VALUES.has(first) ? first : first.charAt(0).toUpperCase() + first.slice(1), ...rest].join(" ");
}

/** An MCP server's name as a name: "github" is "GitHub", "chrome-devtools" "Chrome DevTools"; a plugin's server and a
 *  claude.ai connector read as their own name, once (iOS ToolNaming.serverName). */
export function mcpServerName(server: string): string {
  let s = server;
  for (const prefix of ["plugin_", "claude_ai_"]) if (s.startsWith(prefix) && s.length > prefix.length) s = s.slice(prefix.length);
  let words = nameWords(s);
  const half = words.length / 2;
  if (half >= 1 && Number.isInteger(half) && words.slice(0, half).join(" ").toLowerCase() === words.slice(half).join(" ").toLowerCase()) words = words.slice(0, half);
  return words.map((w) => ownEntry(SPELLED, w.toLowerCase()) ?? w.charAt(0).toUpperCase() + w.slice(1)).join(" ");
}

function shortFile(p: string) {
  const parts = p.split("/");
  return parts.length > 3 ? `…/${parts.slice(-2).join("/")}` : p;
}

/** Map each canonical ToolKind to its i18n short label. Unknown kinds fall through to the tool's own name. */
const TOOL_LABEL_BY_KIND: Record<string, string> = {
  execute: t("lib-turns.tool_run"),
  read: t("lib-turns.tool_read"),
  edit: t("lib-turns.tool_edit"),
  write: t("lib-turns.tool_write"),
  search: t("lib-turns.tool_search"),
  find: t("lib-turns.tool_find_files"),
  fetch: t("lib-turns.tool_open_web_page"),
  web_search: t("lib-turns.tool_search_web"),
  agent: t("lib-turns.tool_subagent"),
  plan: t("lib-turns.tool_todos"),
  skill: t("lib-turns.tool_skill"),
  ask: t("lib-turns.tool_question"),
};

export function toolLabel(rawName?: string, kind?: string): string {
  if (rawName === "ToolSearch") return t("lib-turns.tool_load_tools");
  const i18nLabel = ownEntry(TOOL_LABEL_BY_KIND, kind ?? describeTool(rawName ?? "").kind);
  if (i18nLabel) return i18nLabel;
  if (!rawName) return t("lib-turns.tool");
  const name = canonicalizeMcpToolName(rawName);
  // mcp__<server>__<tool>, and the server may have underscores itself (mcp__plugin_x_y__tool), like the apps
  if (name?.startsWith("mcp__")) return name.slice(name.lastIndexOf("__") + 2).replace(/_/g, " ");
  // Unknown legacy tools stay as their written name — not the generic "Tool" title.
  return rawName;
}

/** The MCP server's name as shown: Persona's own server keeps its old id `persona` (allow lists and hooks match it). */
export function mcpServerLabel(server: string): string {
  const s = server.replace(/^plugin_/, "");
  return PERSONA_SERVERS.has(s) ? "Persona" : s;
}

/** A tool's name for a sentence (a permission card): Persona's own MCP tool as "Persona · mail send", another server's
 *  in words ("GitHub · Create issue", #2986), others as written. */
export function toolDisplayName(rawName?: string): string {
  const name = canonicalizeMcpToolName(rawName);
  const server = mcpServer(name);
  if (server === null) return name || toolLabel();
  const raw = name!.slice(5 + server.length + 2);
  if (PERSONA_SERVERS.has(server.replace(/^plugin_/, ""))) return raw ? `Persona · ${raw.replace(/_/g, " ")}` : "Persona";
  const tool = humanizeTool(raw);
  return tool ? `${mcpServerName(server)} · ${tool}` : mcpServerName(server);
}

/** A tool in the words of the chat's rows: one of Persona's by what it does, another server's as "<Server> · <Tool>". */
export function toolWords(rawName?: string, kind?: string): string {
  return personaToolVerb(rawName)?.verb ?? (mcpServer(rawName) !== null ? toolDisplayName(rawName) : toolLabel(rawName, kind));
}

/** The tool a card asks about, for its title: the manager's name for its own tools when it gave one (tool_title). */
export function cardToolName(ix: { tool_name?: string; tool_title?: string }): string {
  return ix.tool_title || toolDisplayName(ix.tool_name);
}

/** One of Persona's own tools, as the owner reads it. */
interface PersonaTool {
  /** What its row leads with (a lib-turns key). It claims no success, so a stretch's line says it of a tool that has no
   *  kind of work below, and of one that failed. */
  verb: string;
  /** The kind of work a stretch's line counts it as. */
  did?: Activity;
  /** It does no work of its own (it loads tools, keeps a run's notes, holds a resource): it is told only where it failed
   *  (work-groups.ts), and `verb` says that it did. */
  aside?: true;
  /** It calls another tool: by its name alone nobody can say what it did. */
  wraps?: true;
  /** The input that says what the call is about, where SUBJECT_KEYS do not. */
  about?: string;
  /** That input is an address, and the row says the name of what it stands for: an Agent's chat or a task by the title the
   *  store has (never the id), a page of the knowledge base by its file. */
  of?: "session" | "todo" | "page";
  /** What a call's input changes of the above. By its name alone, what stands above holds either way. */
  by?: (input: Record<string, unknown>) => Partial<PersonaTool>;
}

const AGENT = { about: "session_id", of: "session" } as const;
/** persona_settings applies these at once, with no card. */
const SETTINGS_CHANGES = new Set<unknown>(["set", "add", "remove", "revert"]);

/** Persona's own tools by their bare name: every one the server offers (persona-tools.test.ts), and those of older
 *  transcripts. */
const PERSONA_TOOLS: Record<string, PersonaTool> = {
  // Agents on the owner's computers, and Agents talking to each other
  agent_read: { verb: "persona_agent_read", did: "agents", ...AGENT },
  a2a_read: { verb: "persona_agent_read", did: "agents", ...AGENT },
  agents_list: { verb: "persona_agents_list", did: "agents" },
  a2a_sessions: { verb: "persona_agents_list", did: "agents" },
  agent_archive: { verb: "persona_agent_archive", did: "agents_change", ...AGENT, by: ({ restore }) => restore === true ? { verb: "persona_agent_restore" } : {} },
  agent_send: { verb: "persona_agent_send", ...AGENT, by: (input) => !toolString(input.session_id) && toolString(input.todo_id) ? { about: "todo_id", of: "todo" } : {} },
  a2a_send: { verb: "persona_agent_send", ...AGENT },
  agent_create: { verb: "persona_agent_create" },
  agent_start: { verb: "persona_agent_create" },
  a2a_create: { verb: "persona_agent_create" },
  interaction_answer: { verb: "persona_interaction_answer", ...AGENT },
  report_to_supervisor: { verb: "persona_report_supervisor", did: "report", about: "text" },
  // tasks, and what is asked of the owner
  task_plan: { verb: "persona_agent_start" },
  task_review: { verb: "persona_task_review", did: "tasks_review", about: "todo_id", of: "todo" },
  todo_get: { verb: "persona_task_read", did: "tasks", about: "id", of: "todo" },
  todo_list: { verb: "persona_tasks_list", did: "tasks" },
  todo_create: { verb: "persona_task_create", did: "tasks_change" },
  todo_update: { verb: "persona_task_update", did: "tasks_change", about: "id", of: "todo" },
  decision_request: { verb: "persona_decision_ask", did: "asked", about: "question" },
  ask_user: { verb: "persona_ask_user", did: "asked", about: "question" },
  ask_escalate: { verb: "persona_escalate", about: "reason" }, // to Main from a supervisor, to the owner from Main
  decision_get: { verb: "persona_decision_read" },
  decision_complete: { verb: "persona_decision_close", about: "summary" },
  notify_user: { verb: "persona_notify_user", about: "message" },
  inbox_list: { verb: "persona_inbox_read" },
  inbox_get: { verb: "persona_inbox_read" },
  inbox_mark: { verb: "persona_inbox_sort", about: "triage_note" },
  // the chats shared with colleagues
  room_read: { verb: "persona_chat_read", did: "chat" },
  room_send: { verb: "persona_chat_write", did: "chat_change", about: "text" },
  room_confirm: { verb: "persona_chat_ask", did: "chat_change", by: ({ answer }) => answer ? { verb: "persona_chat_answer" } : {} },
  // the knowledge base
  knowledge_search: { verb: "persona_kb_search", did: "knowledge" },
  knowledge_scan: { verb: "persona_kb_search", did: "knowledge", about: "match" },
  knowledge_read: { verb: "persona_kb_read", did: "knowledge", about: "ref", of: "page" },
  knowledge_create: { verb: "persona_kb_write", did: "knowledge_change", about: "markdown" },
  knowledge_patch: { verb: "persona_kb_write", did: "knowledge_change", about: "ref", of: "page" },
  // Persona's settings, computers and schedules
  persona_settings: { verb: "persona_settings", by: ({ action, dry_run }) => SETTINGS_CHANGES.has(action) && dry_run !== true
    ? { verb: "persona_settings_change", did: "settings_change" } : { verb: "persona_settings_read", did: "settings" } },
  machines_list: { verb: "persona_computers", did: "computers" },
  machine_exec: { verb: "tool_run", did: "run" },
  machine_redeploy: { verb: "persona_computer_update", about: "machine" },
  computer_state: { verb: "persona_computer_state", about: "app" },
  computer_run: { verb: "persona_computer_run", about: "app" },
  browser_run: { verb: "persona_browser_run" },
  browser_look: { verb: "persona_browser_look" },
  schedule_followup: { verb: "persona_schedule_followup" },
  list_followups: { verb: "persona_list_followups" },
  schedule_update: { verb: "persona_schedule_update" },
  schedule_cancel: { verb: "persona_schedule_cancel" },
  watch_register: { verb: "persona_watch" },
  watch_list: { verb: "persona_watch_list" },
  watch_cancel: { verb: "persona_watch_cancel" },
  // its own conversations, and what does no work of its own
  conversation_rename: { verb: "persona_conversation_rename" },
  conversation_archive: { verb: "persona_conversation_archive" },
  conversation_unarchive: { verb: "persona_conversation_unarchive" },
  conversation_new: { verb: "persona_conversation_new" },
  session_rollover: { verb: "persona_rollover", aside: true },
  schedule_state_set: { verb: "persona_note", aside: true },
  persona_call: { verb: "tool_load_tools", aside: true, wraps: true },
  tool_info: { verb: "persona_tool_info", aside: true },
  lease_acquire: { verb: "persona_lease", aside: true },
  lease_renew: { verb: "persona_lease", aside: true },
  lease_release: { verb: "persona_lease_release", aside: true },
  lease_list: { verb: "persona_lease_list", aside: true },
};

/** One of Persona's own tools by its name in full, as far as the name alone says. */
export function personaTool(rawName?: string): PersonaTool | undefined {
  const name = canonicalizeMcpToolName(rawName);
  return isPersonaTool(name) ? ownEntry(PERSONA_TOOLS, canonicalTool(name!.slice(name!.lastIndexOf("__") + 2))) : undefined;
}

export interface PersonaCall {
  tool: PersonaTool;
  input: Record<string, unknown>;
}

/** The one of Persona's own tools a call is, with what it was given: named in full, or through a wrapper (persona_call).
 *  Older pi and omp transcripts name one bare and send no kind; a bare name with a kind is another CLI's own tool. */
export function personaCall(use: Item): PersonaCall | undefined {
  const { name, args } = personaToolAddress(use);
  const row = ownEntry(PERSONA_TOOLS, name);
  const facet = use.facets?.tool;
  const bare = name === canonicalTool(toolString(use.tool_name).toLowerCase());
  if (!row || bare && facet && !PERSONA_SERVERS.has(facet.mcp?.server ?? "")) return undefined;
  const input = parseCallArgs(args) ?? {};
  return { tool: { ...row, ...row.by?.(input) }, input };
}

/** The Agent's chat or the task a call is about, by the id it was given. */
export function personaCallTarget({ tool, input }: PersonaCall): { of: "session" | "todo"; id: string } | undefined {
  const id = tool.about ? toolString(input[tool.about]) : "";
  return id && (tool.of === "session" || tool.of === "todo") ? { of: tool.of, id } : undefined;
}

/** What a call of one of Persona's tools was about, in a line. `title`: its target's, where that is known. */
export function personaSubject({ tool, input }: PersonaCall, title?: string): string {
  if (tool.aside) return "";
  if (tool.of === "session" || tool.of === "todo") return title?.trim() ?? "";
  const given = tool.about ? toolString(input[tool.about]) : keySubject(input);
  if (tool.of === "page") return baseFileName(given.split("@")[0]).replace(/\.md$/, "").replace(/[_-]+/g, " ");
  return given.split("\n")[0].replace(/^#+\s*/, "");
}

/** How one of Persona's own tools reads in a step: a verb ("Read agent chat"), or for the phone and knowledge families the
 *  family and what it did ("iPhone" + "contacts search"); null for every other tool and the Persona tools without one
 *  (they keep "Persona · agent read"). Display only:
 *  the server stays `persona` on the wire. */
export function personaToolVerb(rawName?: string): { verb: string; what?: string } | null {
  const tool = personaTool(rawName);
  if (tool) return { verb: t(`lib-turns.${tool.verb}`) };
  const name = canonicalizeMcpToolName(rawName);
  if (!isPersonaTool(name)) return null;
  const family = /^(phone|kb)_(.+)$/.exec(name!.slice(name!.lastIndexOf("__") + 2));
  if (family) return { verb: t(family[1] === "phone" ? "lib-turns.persona_phone" : "lib-turns.persona_kb"), what: family[2].replace(/_/g, " ") };
  return null;
}
