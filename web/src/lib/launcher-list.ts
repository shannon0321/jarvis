// The launchers of every computer for Settings › Models: reading them with a deadline, where one comes from, and how each
// computer's list came in this time.
import { t } from "../i18n";
import { api } from "./api";
import { managedProvider } from "./compatibility";
import { ago } from "./format";

/** What an older hub's rc-file launchers came from: it only read ~/.zshrc. */
const DEFAULT_RC_FILE = "~/.zshrc";
/** GET /launchers waits on every machine; past this the page says so and offers 重试 instead of spinning. */
const LAUNCHERS_TIMEOUT_MS = 20_000;

export interface LauncherSync {
  machine: string;
  name?: string;
  state: "ok" | "offline" | "timeout" | "error" | string;
  error?: string;
  shell?: string;
  rc_file?: string;
  /** The last good list (RFC 3339), also for a machine that did not answer now. */
  synced_at?: string;
}

/** What says where a launcher comes from (settings/models/launchers.ts LauncherView has the rest). */
export interface ListedLauncher {
  name: string;
  source: "zshrc" | "path" | "persona" | "agy" | "builtin" | string;
  machines?: string[];
  hidden?: boolean;
  rc_files?: string[];
  stale?: string[];
  versions?: Record<string, string>;
}

export interface LaunchersResponse<L> {
  launchers: L[];
  /** Absent from hubs before the per-machine sync state. */
  sync?: LauncherSync[];
}

export class LaunchersTimeout extends Error {
  constructor() {
    super(t("lib-launcher-list.timeout", { seconds: LAUNCHERS_TIMEOUT_MS / 1000 }));
    this.name = "LaunchersTimeout";
  }
}

/** GET /launchers with a deadline: a machine that hangs must not leave the page loading forever. */
export async function loadLaunchers<L>(timeoutMs = LAUNCHERS_TIMEOUT_MS): Promise<LaunchersResponse<L>> {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const r = await api<LaunchersResponse<L>>("/launchers", { signal: controller.signal });
    return { launchers: r.launchers ?? [], sync: r.sync };
  } catch (e) {
    if (controller.signal.aborted) throw new LaunchersTimeout();
    throw e;
  } finally {
    clearTimeout(timer);
  }
}

/** A launcher a runtime offers: its `source` is the runtime's id, not a computer's rc file, PATH or built-in agent, and
 *  not Persona's own providers. */
export function runtimeLauncher(l: Pick<ListedLauncher, "source">): boolean {
  return !managedProvider(l.source) && !["", "zshrc", "path", "builtin"].includes(l.source);
}

/** The rc files a launcher came from; an older hub's are all ~/.zshrc. */
export function rcFilesOf(l: Pick<ListedLauncher, "rc_files">): string[] {
  return l.rc_files?.length ? l.rc_files : [DEFAULT_RC_FILE];
}

export type SyncTone = "green" | "orange" | "red" | undefined;

/** One machine's sync state: a short label (the pill) and what it means for the list. */
export function syncStateText(s: LauncherSync, now = Date.now()): { label: string; detail: string; tone: SyncTone } {
  const when = ago(s.synced_at, now);
  switch (s.state) {
    case "ok":
      return { label: t("lib-launcher-list.ok"), detail: s.rc_file ?? "", tone: "green" };
    case "offline":
      return { label: t("lib-launcher-list.offline"), detail: when ? t("lib-launcher-list.showing_last", { when }) : t("lib-launcher-list.never_synced"), tone: undefined };
    case "timeout":
      return { label: t("lib-launcher-list.timed_out"), detail: when ? t("lib-launcher-list.showing_last", { when }) : t("lib-launcher-list.never_synced"), tone: "orange" };
    default:
      return { label: t("lib-launcher-list.failed"), detail: s.error ?? "", tone: "red" };
  }
}
