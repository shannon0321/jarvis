// An extension as the hub lists it, and the line for one whose work happens on computers. Lifecycle management is
// host-owned; market installation and consent flows live in extension-market.ts.
import { refreshExtensionPlaces } from "./extension-slots";
import { EXTENSIONS_CHANGED } from "./extension-prompts";
import type { AuthState } from "./extension-wire";
import { t } from "../i18n";

/** One of GET /api/v1/extensions. */
export interface HubExtension {
  /** The manager whose extension it is, in the hub's merged list (AGENTS/protocol/protocol.md "Per-manager routing"); none: the default. */
  manager?: string;
  id: string;
  name: string;
  kind: string;
  /** disabled | needs_setup | incompatible | stopped | starting | running | error */
  status: string;
  error?: string;
  version?: string;
  /** builtin | hub.json | installed */
  source?: string;
  enabled?: boolean;
  description?: string;
  /** Public catalog artwork: absolute HTTPS without URL credentials; absent on older hubs. */
  icon_url?: string;
  /** Cumulative package downloads across all versions, not users or Persona installations. Explicit zero is meaningful. */
  downloads?: number;
  /** When the package-download statistics were last updated. */
  downloads_updated_at?: string;
  /** The extension points it contributes to, with the ids. */
  contributes?: Record<string, string[]>;
  /** What it still needs before it runs, in words. */
  needs_setup?: string[];
  warnings?: string[];
  /** An extension from a market (a hub with plugin_auto_upgrade): its own auto-upgrade switch, its newer version and what
   *  happened last with an upgrade. */
  auto_upgrade?: boolean;
  /** Why its own switch does not apply now (the switch is kept either way): "market_removed" once its market is no longer
   *  registered, "disabled" while the extension is off. */
  auto_upgrade_paused?: string;
  /** The market it upgrades from, kept after that market is removed (a hub from before it: none, though `auto_upgrade` is set). */
  market?: string;
  upgrade?: ExtensionUpgrade;
  upgrade_note?: ExtensionUpgradeNote;
  /** An extension with a program on computers: how that program is on each machine it is switched on for. */
  nodes?: ExtensionNodeState[];
  /** How that program is across all its machines, aggregated by the hub; the status follows it while the hub's own
   *  process is idle, so a node-only extension does not say "stopped" while it runs on every machine. */
  node_status?: NodeStatusSummary;
  /** An installed extension's sandbox and its connections through the hub's egress proxy (hub extension_sandbox.go). */
  sandbox?: ExtensionSandbox;
  /** An extension one signs in to (hub extension_auth, #4507): its state as the hub last knew it. */
  auth?: ExtensionAuth;
  /** The command-line programs this version uses. */
  tools?: ExtensionTool[];
  /** An extension running on its own that the hub reaches on its sockets (a `remote:` install): how it is connected. */
  attached?: ExtensionAttached;
}

/** The hub's sign-in state of an extension (ExtensionAuth); `unknown` while its program does not run. */
export interface ExtensionAuth {
  title: string;
  description?: string;
  /** A page of the extension for older apps' sign-in: this page does not list it. */
  page?: string;
  state: AuthState | "unknown";
  account?: string;
  message?: string;
  expires_at?: string;
  checked_at?: string;
}

/** A command-line program the extension's version uses; reused is the machine's own copy. */
export interface ExtensionTool {
  name: string;
  title?: string;
  version: string;
  reused?: boolean;
}

/** How an attached extension is connected. */
export interface ExtensionAttached {
  online: boolean;
  /** When it came online or went offline; none while it is switched off or nothing needs it. */
  since?: string;
  /** Why it is offline, also while its status is still `starting` (the hub waits 30 seconds before it says `error`). */
  error?: string;
  /** The version the program says it is, when that is not the approved `version`: it is not used until approved. */
  version?: string;
}

/** Whether an installed extension runs isolated, and what it reached through the egress proxy (Android ExtensionSandbox). */
export interface ExtensionSandbox {
  /** It runs in a sandbox, or would: `active` says whether the sandbox is in effect on the hub's machine, `why` why not. */
  enabled: boolean;
  default?: boolean;
  chosen?: boolean;
  active: boolean;
  why?: string;
  trusted?: boolean;
  /** recent_denied: the last different hosts the proxy refused, the latest first (#5697). */
  egress?: { allowed: number; denied: number; last_denied?: string; denied_at?: string; recent_denied?: { target: string; count: number; at: string }[] };
  /** The hosts the owner allowed it in /admin (#5697): no port is any port. */
  owner_allowed?: { host: string; port?: string; at?: string }[];
}

/** An extension's program on one machine. */
export interface ExtensionNodeState {
  machine_id: string;
  version?: string;
  /** running | starting | stopped | error | missing | lease_expired | offline | outdated */
  state: string;
  error?: string;
}

/** The hub's aggregate of an extension's node program across its machines (Go ExtensionNodeStatusView). */
export interface NodeStatusSummary {
  total: number;
  running: number;
  starting: number;
  stopped: number;
  offline: number;
  abnormal: number;
}

/**
 * One line for an extension whose work happens on computers, from the hub's aggregate: "Running on 2 machines",
 * with the abnormal or offline count when there is one. Null without a node summary, so the hub-process wording stands.
 */
export function nodeStatusNote(p: Pick<HubExtension, "node_status" | "status">): string | null {
  const s = p.node_status;
  if (!s || s.total === 0) return null;
  const offlinePart = () => (s.offline > 0 ? ` · ${t("lib-extensions.node_offline_count", { count: s.offline })}` : "");
  switch (p.status) {
    case "running": {
      const main = t("lib-extensions.node_running", { count: s.running });
      const abnormal = s.abnormal > 0 ? ` · ${t("lib-extensions.node_abnormal_count", { count: s.abnormal })}` : "";
      return main + abnormal + offlinePart();
    }
    case "error": {
      const main = t("lib-extensions.node_abnormal_count", { count: s.abnormal });
      return s.offline > 0 ? `${main} · ${t("lib-extensions.node_offline_count", { count: s.offline })}` : main;
    }
    case "starting":
      return t("lib-extensions.node_starting", { count: s.starting }) + offlinePart();
    case "stopped":
      // All offline: no machine is merely stopped, so the offline count is the headline rather than "Stopped on 0".
      if (s.stopped === 0 && s.offline > 0) return t("lib-extensions.node_offline_count", { count: s.offline });
      return t("lib-extensions.node_stopped", { count: s.stopped }) + offlinePart();
    default:
      return null;
  }
}

/** A market extension's newer version and where it stands. */
export interface ExtensionUpgrade {
  id: string;
  name?: string;
  market: string;
  from: string;
  to: string;
  /** available | waiting_idle | needs_permission | off | skipped | failed | incompatible */
  state: string;
  added_permissions?: ExtensionPermission[];
  detail?: string;
  /** "user" when a skipped version is one the user rolled back from (absent: it didn't start). */
  skipped_by?: string;
  /** The new version's ID when it changes the extension's ID (`id` stays the installed one): its market lists it under this. */
  rename_to?: string;
}

/** What happened last with an extension's upgrade. */
export interface ExtensionUpgradeNote {
  /** upgraded | rolled_back | needs_permission | failed */
  kind: string;
  from: string;
  to: string;
  detail?: string;
  at: string;
}

/** A line of what an extension may do. */
export interface ExtensionPermission {
  key: string;
  title: string;
  detail?: string;
}

/** After a change that can start, stop or reconfigure an extension: its entries, cards and sections are asked for again. */
export const changed = <T>(r: T): T => {
  refreshExtensionPlaces();
  if (typeof window !== "undefined") window.dispatchEvent(new Event(EXTENSIONS_CHANGED));
  return r;
};
