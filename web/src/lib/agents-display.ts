// One acknowledged display choice for the paired hub's default manager.
import { useSyncExternalStore } from "react";
import { api, credentialOwner, onCredentialChange } from "./api";
import { nameByTab } from "./format";
import { boolean, shape } from "./wire-guards";

const PATH = "/agents/display-settings";
interface AgentsDisplay { use_herdr_tab_name: boolean }
const isAgentsDisplay = shape<AgentsDisplay>({ use_herdr_tab_name: boolean });
let value: AgentsDisplay | null = null;
let revision = 0;
let nextBackgroundRead = 0;
let reading: Promise<void> | undefined;
const listeners = new Set<() => void>();
const subscribe = (f: () => void) => { listeners.add(f); return () => { listeners.delete(f); }; };
const set = (next: AgentsDisplay | null) => { value = next; nameByTab(next?.use_herdr_tab_name === true); listeners.forEach((f) => f()); };
function checked(raw: unknown): AgentsDisplay {
  if (!isAgentsDisplay(raw)) throw new Error("Invalid Agents display settings");
  return raw;
}

/** Called on hello and each Agents list refresh. Stale reads cannot overwrite the value for a new credential. */
export function refreshAgentsDisplay(background = false): Promise<void> {
  credentialOwner();
  if (reading) return reading;
  if (background && Date.now() < nextBackgroundRead) return Promise.resolve();
  nextBackgroundRead = Date.now() + 30_000;
  const mine = revision;
  const work = (async () => {
    try {
      const next = checked(await api<unknown>(PATH));
      if (mine !== revision) return;
      set(next);
    } catch {
      // Keep the last acknowledged value when a refresh fails.
    }
  })();
  reading = work;
  void work.finally(() => { if (reading === work) reading = undefined; });
  return work;
}

export function resetAgentsDisplay() {
  revision++;
  nextBackgroundRead = 0;
  reading = undefined;
  set(null);
}
onCredentialChange(resetAgentsDisplay);

// A session-list refresh also refreshes display settings. Rows subscribe to
// the choice they use so a fresh answer or error with the same choice does not
// redraw them.
const herdrTabName = () => value?.use_herdr_tab_name === true;

export function useHerdrTabName(): boolean {
  return useSyncExternalStore(subscribe, herdrTabName, herdrTabName);
}
