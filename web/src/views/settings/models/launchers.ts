// What Settings › Models reads of a launcher: the hub's list of them, and trying one out.
import { useCallback, useEffect, useRef, useState } from "react";
import { api, enc, errorText, pastHub } from "../../../lib/api";
import { managedProvider } from "../../../lib/compatibility";
import { loadLaunchers, type LauncherSync } from "../../../lib/launcher-list";
import { keyMachines, newScope, scopeFromView } from "../../../lib/provider-scope";
import type { ProviderView } from "../../../lib/providers";
import type { LauncherQuotaAnswer } from "../../../lib/quota";
import type { Machine } from "../../../lib/types";

export interface LauncherDetail {
  agent?: string;
  base_url?: string;
  auth?: string;
  models?: { role: string; env: string; model: string }[];
  context_window?: number;
  compact_window?: number;
  effort?: string;
  timeout_ms?: number;
  args?: string[];
  env?: { key: string; value: string }[];
  error?: string;
}

/** GET /api/v1/launchers' entry: a managed provider's fields (lib/providers.ts) plus a computer's own ones'. */
export interface LauncherView extends ProviderView {
  speed?: string;
  /** zshrc: an rc file's (~/.zshrc, ~/.bashrc); path: a wrapper script on the computer's PATH (#5954); builtin: plain claude. */
  source: "zshrc" | "path" | "persona" | "agy" | "builtin" | string;
  agent?: "claude" | "codex" | "agy" | string;
  machines?: string[];
  hidden?: boolean;
  /** zshrc: the rc files it was found in; absent from older hubs (all ~/.zshrc). */
  rc_files?: string[];
  /** Machines of `machines` that did not answer this time: their entry is from their last list. */
  stale?: string[];
  /** builtin: Claude Code's version per machine. */
  versions?: Record<string, string>;
  definitions?: Record<string, string>;
  details?: Record<string, LauncherDetail>;
}

export const launcherPath = (name: string) => `/launchers/${enc(name)}`;

/** The computers a launcher is on, by id: where one was found, or where Persona may run a provider it keeps. None for a
 *  direct connection, which the hub itself calls. */
export function launcherMachines(l: LauncherView, machines: Machine[]): string[] {
  if (l.machines?.length || !managedProvider(l.source) || l.kind === "api") return l.machines ?? [];
  return keyMachines(scopeFromView(l) ?? newScope(), machines);
}

/** What each of the named gateways says may still be spent, as their answers come in; one that says nothing has none. */
export function useGatewayQuotas(names: string): Record<string, LauncherQuotaAnswer> {
  const [answers, setAnswers] = useState<Record<string, LauncherQuotaAnswer>>({});
  useEffect(() => {
    let live = true;
    for (const name of names.split("\n").filter(Boolean)) {
      // the hub asks the gateway for up to 45 s (assistant/models_quota.go) and keeps an answer for a minute
      api<LauncherQuotaAnswer>(`${launcherPath(name)}/quota`, { timeout: pastHub(45_000) }).then((answer) => { if (live) setAnswers((now) => ({ ...now, [name]: answer })); }, () => {});
    }
    return () => { live = false; };
  }, [names]);
  return answers;
}

/** The list, how each computer's part of it came in, and reading it again. */
export function useLaunchers() {
  const [list, setList] = useState<LauncherView[] | null>(null);
  const [sync, setSync] = useState<LauncherSync[]>([]);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  // rejects when the list couldn't be read
  const refresh = useCallback(() => loadLaunchers<LauncherView>().then((r) => (setList(r.launchers), setSync(r.sync ?? []), r.launchers)), []);
  const load = useCallback(() => {
    setLoading(true);
    setError("");
    return refresh()
      .catch((e) => setError(errorText(e)))
      .finally(() => setLoading(false));
  }, [refresh]);
  useEffect(() => void load(), [load]);
  return { list, sync, error, loading, refresh, load };
}

export interface LauncherCheck {
  ok: boolean;
  agent?: string;
  model?: string;
  answer?: string;
  millis: number;
  error?: string;
}

/** A real one-word request through `l` on each of `machines`; a provider kept by the hub is tried by the hub ("").
 *  null: on its way. */
export function useLauncherCheck(l: Pick<LauncherView, "name" | "source"> | null, machines: string[]) {
  const [checks, setChecks] = useState<Record<string, LauncherCheck | null>>({});
  const live = useRef(true);
  useEffect(() => {
    live.current = true;
    return () => { live.current = false; };
  }, []);
  const on = managedProvider(l?.source) ? [""] : machines;
  const run = async () => {
    if (!l) return;
    setChecks(Object.fromEntries(on.map((id) => [id, null])));
    await Promise.all(on.map(async (id) => {
      const check = await api<{ check: LauncherCheck }>(`${launcherPath(l.name)}/check${id ? `?machine=${enc(id)}` : ""}`, { method: "POST" })
        .then((r) => r.check, (e): LauncherCheck => ({ ok: false, millis: 0, error: errorText(e) }));
      if (live.current) setChecks((now) => ({ ...now, [id]: check }));
    }));
  };
  return { checks, run, running: Object.values(checks).some((c) => c === null), possible: on.length > 0 };
}
