// Upcast session capabilities from peers that shipped the individual fields. Views read harness behavior through these
// helpers: a declared capability decides, and a CLI's name only where its peer declares nothing. A launcher always says
// what it can do (`harness`): the manager describes the ones that nobody else did (withHealth in launcher_health_check.go).
import { agentId, sessionAgent } from "./agent-kind";
import { startsInDesktopApp } from "./desktop-start";
import type { HarnessCapabilities } from "./harness-caps-wire";
import type { Launcher, Session } from "./types";

export const DEFAULT_AGENT_LAUNCHER = "claude";
export const STANDARD_EFFORTS = ["low", "medium", "high", "xhigh", "max"];
const STANDARD_MODES = ["default", "acceptEdits", "plan", "auto", "bypassPermissions"];

// Behaviors still represented by the legacy sources and catalogs in this wire version.
interface LegacyHarness {
  terminalModel?: boolean;
  nativeSlashCatalog?: boolean;
  acceptsProjectDocument?: boolean;
  savesStartMode?: boolean;
  atomicModelEffort?: boolean;
  modelVariants?: boolean;
  typedModel?: boolean;
  effort?: "any" | "listed";
  standardModes?: boolean;
  runtimeModes?: boolean;
  switchBypassWithoutConfirmation?: boolean;
  resumeWithoutStart?: boolean;
  handoff?: string;
  backgroundOnly?: boolean;
  supportsTakeover?: boolean;
  command?: string;
  headless?: string;
}

const legacyHarnesses: Record<string, LegacyHarness> = {
  claude: {
    terminalModel: true, nativeSlashCatalog: true, acceptsProjectDocument: true, savesStartMode: true, typedModel: true, effort: "any", standardModes: true, resumeWithoutStart: true,
    handoff: "codex", command: "claude -p", headless: "claude -p",
  },
  codex: {
    atomicModelEffort: true, nativeSlashCatalog: true, acceptsProjectDocument: true, typedModel: true, effort: "listed", handoff: "claude", supportsTakeover: true,
    command: "codex exec", headless: "codex app-server",
  },
  agy: { nativeSlashCatalog: true, modelVariants: true, typedModel: true, effort: "any", backgroundOnly: true, switchBypassWithoutConfirmation: true, runtimeModes: true, command: "agy -p" },
};

export function legacyHarness(agent?: string): LegacyHarness {
  const key = agent || DEFAULT_AGENT_LAUNCHER;
  return Object.hasOwn(legacyHarnesses, key) ? legacyHarnesses[key] : {};
}

export function launcherStartBehavior(agent: string, launcher?: Pick<Launcher, "harness" | "source">) {
  const legacy = legacyHarness(agent);
  const harness = launcher?.harness;
  return {
    inline: harness?.inline_first_prompt === true,
    // A first message that is typed into the session can also wait. The Codex App lists a chat once it has a message,
    // whatever an older computer says of its launcher.
    needsFirst: harness?.inline_first_prompt === true && !harness.prompt_optional || startsInDesktopApp(launcher),
    projectDocument: legacy.acceptsProjectDocument === true,
    savesMode: legacy.savesStartMode === true,
    savesEffort: legacy.effort === "listed" || legacy.savesStartMode === true || Boolean(harness?.supported_efforts?.length && !harness.effort_display_only),
    waitsForEfforts: legacy.atomicModelEffort === true && harness?.effort_display_only !== true,
  };
}

export function sessionOffersSlash(session?: Session): boolean {
  if (!session || session.assistant || session.starting || session.awaiting_first_message || session.pending_switch ||
      session.agent_surface === "desktop" || session.state === "offline" || session.status === "offline") return false;
  const caps = session.capabilities;
  if (caps?.harness?.slash_commands !== undefined) return caps.send === true && caps.harness.slash_commands;
  if (caps?.native_slash_commands) return caps.send === true;
  return legacyHarness(session.agent).nativeSlashCatalog === true && (caps?.send ?? Boolean(session.pane_id));
}

export function maySteerSession(session: Session | undefined): boolean {
  return Boolean(session && !session.assistant && !session.pending_switch &&
    session.capabilities?.send && session.capabilities.harness?.send_while_busy === "native_steer" &&
    (session.state === "working" || !session.state && session.status === "working"));
}

/** A message sent while it works reaches it without stopping it; a peer that does not say otherwise takes one. */
export const takesMessagesAtWork = (session: Session | undefined): boolean =>
  session?.capabilities?.harness?.send_while_busy !== "reject";

export function terminalPermissionRestart(session: Session): boolean {
  return Boolean(session.pane_id && !session.source_kind && (session.capabilities?.terminal ?? true) &&
    (session.capabilities?.harness?.live_permission_switch ?? legacyHarness(session.agent).standardModes));
}

/** An unresolved start can use the built-in launcher's own mark. */
export function defaultLaunchMark(name: string): string | undefined {
  return ["claude", "codex", "agy"].find((id) => id === name);
}

type SessionIdentity = Partial<Pick<Session, "agent" | "agent_label" | "agent_surface" | "source_kind" | "space_kind" | "launcher">>;
export function defaultSessionLauncher(s: SessionIdentity): string {
  if (s.launcher) return s.launcher;
  const agent = agentId(sessionAgent(s).agent);
  if (agent === "agy") return "agy";
  if (agent === "codex") return s.space_kind === "codex_app" || s.agent_surface === "desktop" ? "codex-app" : agent;
  return DEFAULT_AGENT_LAUNCHER;
}

export function sessionHarnessBehavior(s: Pick<Session, "agent" | "source_kind" | "agent_label" | "agent_surface">): LegacyHarness {
  return legacyHarness(agentId(sessionAgent(s).agent));
}

export function standardSessionModeControls(s: Session): boolean {
  if (s.capabilities?.harness?.live_permission_switch === false) return false;
  return s.capabilities?.modes ?? legacyHarness(s.agent)[s.source_kind ? "runtimeModes" : "standardModes"] === true;
}

/** The active interactive pane can belong to a headless session with no terminal of its own. */
export function interactiveTerminalPane(s: Session | undefined): string | undefined {
  return s?.facets?.interactive_terminal?.pane_id ||
    (s?.source_kind === "runtime" && s.capabilities?.terminal ? s.pane_id : undefined);
}

/** The normalized descriptor describes the session's own capabilities. */
export function harnessCapabilities(s: Session): HarnessCapabilities {
  const c = s.capabilities;
  const interactive = Boolean(interactiveTerminalPane(s));
  if (c?.harness) return interactive && !c.harness.supports_terminal_view
    ? { ...c.harness, supports_terminal_view: true }
    : c.harness;
  const legacy = sessionHarnessBehavior(s);
  const runtime = s.source_kind === "runtime";
  const send = c ? c.send === true : !s.source_kind;
  const model = c?.model ?? (!s.source_kind && legacyHarness(s.agent).terminalModel === true);
  const modes = standardSessionModeControls(s);
  return {
    send_while_busy: !send ? "reject" : (runtime || c?.queue_next_turn || s.codex_route === "app_server" || s.source_kind === "codex_app_server") ? "native_queue"
      : s.pane_id ? "persona_fifo" : "reject",
    model_switch_policy: !model ? "unsupported" : legacy.atomicModelEffort && !runtime ? "next_turn" : "live",
    supported_permission_modes: c?.permission_modes?.length ? c.permission_modes : modes
      ? STANDARD_MODES.filter((mode) => mode !== "bypassPermissions" || s.assistant || s.bypass_available || s.permission_mode === mode || legacy.switchBypassWithoutConfirmation)
      : undefined,
    supported_efforts: s.efforts?.length ? s.efforts : modes ? STANDARD_EFFORTS : undefined,
    effort_display_only: legacy.modelVariants,
    supports_terminal_view: interactive || (c?.terminal ?? (!s.source_kind && !c)),
    supports_fork: s.can_fork,
    supports_rewind_code: c?.rewind_code ?? !c?.rewind,
    supports_native_archive: !runtime && legacy.supportsTakeover && !s.is_subagent,
    inline_first_prompt: runtime || legacy.atomicModelEffort || legacy.modelVariants,
    prompt_optional: legacy.terminalModel || legacy.atomicModelEffort,
    resumable_when_started: (!s.source_kind || s.source_kind === "codex_history") && Boolean(legacy.resumeWithoutStart || legacy.atomicModelEffort),
    assistant_backend: s.assistant || legacy.handoff !== undefined,
  };
}

export function stagesModelChange(s: Session): boolean {
  return s.capabilities?.harness
    ? harnessCapabilities(s).model_switch_policy === "next_turn"
    : sessionHarnessBehavior(s).atomicModelEffort === true;
}

export function closeWithArchive(s: Session): boolean {
  if (s.agent === "agy") return !s.source_kind || s.source_kind === "runtime" && s.capabilities?.close === true;
  return !s.source_kind && harnessCapabilities(s).resumable_when_started === true &&
    (s.started_by_persona || sessionHarnessBehavior(s).resumeWithoutStart || false);
}

export function closesOnArchive(s: Session): boolean {
  return s.agent === "agy";
}

export function legacyExternalTranscriptPresentation(host: "agy" | "codex", released: boolean) {
  if (host === "agy") return { text: "chat-chatview.agy_external_terminal", canResume: false, openDesktop: false } as const;
  return { text: released ? "chat-chatview.codex_desktop_released" : "chat-chatview.codex_desktop_transcript",
    canResume: released, openDesktop: true } as const;
}

export function transcriptHost(s: Session): "agy" | "codex" | undefined {
  if (s.agent === "agy" && s.source_instance_id === "agy" && s.agent_surface === "cli") return "agy";
  if (s.agent === "codex" && s.space_kind === "codex_app" && s.agent_surface === "desktop") return "codex";
}

/** Older companion rows can expose the same conversation through a terminal alias. */
export function terminalAliasCandidates(rows: readonly Session[], sid: string): Session[] {
  if (!sid.startsWith("agy-") || rows.some((s) => s.session_id === sid)) return [];
  return rows.filter((s) => s.agent === "agy" && s.pane_id && s.aliases?.includes(sid));
}

export function companionModelHost(s: Session): "agy" | undefined {
  return s.source_kind === "runtime" && s.source_instance_id === "agy" ? "agy" : undefined;
}

export function inlineLaunchBehavior(agent: string | undefined, launcher: string) {
  return {
    asyncStart: agent === "codex" && launcher !== "codex-app",
  };
}
