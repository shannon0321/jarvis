// Active model-switcher providers without subscription usage windows yet, loaded after mount by SidebarUsage so the
// cold first screen stays within FIRST_SCREEN_BUDGET (#10082, #10349).
import { useEffect, useRef, useState } from "react";
import { api } from "../lib/api";
import { assistantLaunchers, readAssistantLaunchers, useModelLists } from "../lib/session-models";
import { useStore } from "../lib/store";
import { liveAccounts, usageProvider, useHiddenUsageProviders, useUsageWindowsReady, type UnconnectedProvider, type UsageAccount } from "../lib/usage-windows";

export interface UsageProviderCandidate {
  name: string;
  display_name?: string;
  agent?: string;
  agent_type?: string;
  base_url?: string;
  hidden?: boolean;
}

const BUILTIN_TITLES: Readonly<Record<string, string>> = {
  claude: "Claude Code",
  codex: "Codex",
  agy: "Antigravity",
};

/** Whether the owner hid this launcher's provider from the usage bars (`usage.hidden_providers`, #13179): by its own name or
 *  title, or, for one that is the agent's own subscription (no relay address), by the agent's provider name. */
function hiddenLauncher(l: UsageProviderCandidate, title: string, hidden: readonly string[]): boolean {
  if (!hidden.length) return false;
  if (hidden.includes(l.name.toLowerCase()) || hidden.includes(title.toLowerCase())) return true;
  if (l.base_url) return false;
  const agent = (l.agent_type || l.agent || "claude").toLowerCase();
  return hidden.includes(usageProvider(agent));
}

/** Providers offered in the model switcher that do not yet have a live subscription account in `live`, leaving out the
 *  ones the owner hid from the bars (`hidden`, lowercase) or hid in Model providers (`l.hidden`). */
export function unconnectedUsageProviders(launchers: readonly UsageProviderCandidate[], live: readonly UsageAccount[], hidden: readonly string[] = []): UnconnectedProvider[] {
  const out: UnconnectedProvider[] = [];
  const hiddenByCatalog = new Set<string>();
  for (const l of launchers) {
    if (l.name && l.hidden) hiddenByCatalog.add(l.name.toLowerCase());
  }
  const seen = new Set<string>();
  for (const l of launchers) {
    if (!l.name || l.hidden || hiddenByCatalog.has(l.name.toLowerCase()) || seen.has(l.name)) continue;
    seen.add(l.name);
    const title = l.display_name?.trim() || BUILTIN_TITLES[l.name] || l.name;
    if (hiddenLauncher(l, title, hidden)) continue;
    const agent = (l.agent_type || l.agent || "claude").toLowerCase();
    const idLower = l.name.toLowerCase();
    const titleLower = title.toLowerCase();
    // A provider-wide reading without a launcher can cover the built-in entry.
    // A wrapper needs a match of its own, including when it shares a display name.
    const matched = live.some((a) => {
      if (a.launchers?.length) return a.launchers.some((name) => name.toLowerCase() === idLower);
      return (
        (!l.base_url && usageProvider(idLower) === usageProvider(agent) && usageProvider(a.provider) === usageProvider(agent)) ||
        a.name.toLowerCase() === titleLower ||
        a.name.toLowerCase() === idLower ||
        a.sources?.some((s) => s.toLowerCase() === titleLower || s.toLowerCase() === idLower)
      );
    });
    if (matched) continue;
    out.push({ id: l.name, title, agent });
  }
  return out;
}

export function UsageUnconnected({ accounts, onChange }: { accounts: UsageAccount[]; onChange: (next: readonly UnconnectedProvider[]) => void }) {
  const version = useModelLists();
  const usageReady = useUsageWindowsReady();
  const hidden = useHiddenUsageProviders();
  const mid = useStore((s) => s.assistant?.machine_id || s.machines.find((m) => m.online)?.id || s.machines[0]?.id || "");
  const onlineCount = useStore((s) => s.machines.filter((m) => m.online).length);
  const [allLaunchers, setAllLaunchers] = useState<readonly UsageProviderCandidate[]>();
  const assistantEntry = mid ? assistantLaunchers(mid) : undefined;
  const assistantList = assistantEntry?.info?.launchers;
  const assistantKey = assistantList ? assistantList.map((l) => l.name).join("\0") : undefined;
  const mounted = useRef(true);
  const catalogSeq = useRef(0);
  const lastCatalogFetch = useRef<{ ready: boolean; onlineCount: number; assistantKey?: string }>({ ready: false, onlineCount: -1 });

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      catalogSeq.current += 1;
      lastCatalogFetch.current = { ready: false, onlineCount: -1 };
    };
  }, []);

  // Bounded launcher reads: retry an earlier failure only when the target machine, online count, or usage readiness
  // actually transitions — never re-triggering on error state itself.
  useEffect(() => {
    if (!mid) return;
    const current = assistantLaunchers(mid);
    void readAssistantLaunchers(mid, current.error && !current.info ? { again: true } : undefined);
  }, [mid, onlineCount, usageReady]);

  // Read the full launcher catalog across all computers so agent-only launchers appear as unconnected placeholders
  // until live quota data arrives. Never re-fetch on periodic usage polls (`accounts`); only re-read when usage
  // readiness, online machine count, or the loaded assistant launcher list actually changes.
  useEffect(() => {
    if (!usageReady) {
      catalogSeq.current += 1;
      lastCatalogFetch.current = { ready: false, onlineCount: -1 };
      return;
    }
    const prev = lastCatalogFetch.current;
    if (prev.ready && prev.onlineCount === onlineCount && (prev.assistantKey === undefined || prev.assistantKey === assistantKey)) {
      if (prev.assistantKey === undefined && assistantKey !== undefined) prev.assistantKey = assistantKey;
      return;
    }
    lastCatalogFetch.current = { ready: true, onlineCount, assistantKey };
    const seq = ++catalogSeq.current;
    api<{ launchers?: UsageProviderCandidate[] }>("/launchers")
      .then((r) => {
        if (mounted.current && seq === catalogSeq.current && Array.isArray(r.launchers)) setAllLaunchers(r.launchers);
      })
      .catch(() => {});
  }, [usageReady, onlineCount, assistantKey]);
  useEffect(() => {
    if (!usageReady) {
      onChange([]);
      return;
    }
    const merged: UsageProviderCandidate[] = [];
    if (allLaunchers) {
      // Authoritative catalog is loaded: include its entries (with hidden flags) and drop any stale assistant-only
      // launcher that was removed or hidden in /launchers.
      const catalogNames = new Set(allLaunchers.map((l) => l.name.toLowerCase()));
      merged.push(...allLaunchers);
      if (assistantList?.length) {
        for (const l of assistantList) {
          if (catalogNames.has(l.name.toLowerCase())) merged.push(l);
        }
      }
    } else if (assistantList?.length) {
      merged.push(...assistantList);
    }
    onChange(merged.length ? unconnectedUsageProviders(merged, liveAccounts(accounts), hidden) : []);
  }, [usageReady, assistantList, allLaunchers, accounts, hidden, version, onChange]);
  return null;
}
