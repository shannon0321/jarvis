// What needs the owner, as the cockpit counts it, around a part of the page: for tests whose stand-in for the store is too small for the
// real provider (views/cockpit/mission-context.tsx).
import type { ReactNode } from "react";
import { missionOf } from "../lib/mission";
import { MissionContext, missionStore } from "../lib/mission-store";
import { useNeedsYou } from "../lib/needs-you";

export function NeedsMission({ children }: { children: ReactNode }) {
  const mission = missionOf({ loaded: true, todos: [], needsYou: useNeedsYou(), lookup: () => undefined, interactions: [], offline: new Map(), now: Date.now() });
  const view = { ...mission, fresh: [], online: true, known: true, reading: false, hold: () => {} };
  return <MissionContext.Provider value={missionStore(view)}>{children}</MissionContext.Provider>;
}
