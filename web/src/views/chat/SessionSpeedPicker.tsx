import { useState } from "react";
import { sessionCan, stateOf } from "../../lib/format";
import { advertisedSpeeds, modelSpeed, serviceTierForSpeed, speedForServiceTier, type ModelSpeed } from "../../lib/model-speed";
import type { Session } from "../../lib/types";
import { SpeedPicker } from "../../ui/SpeedPicker";
import { setServiceTier } from "./SessionDialogs";

/** Only the owning runtime advertises which speeds this session can change. */
export function sessionSpeedOptions(s: Session) {
  if (s.archived || s.is_subagent || stateOf(s) === "offline" || !sessionCan(s, "send")) return [];
  return advertisedSpeeds(s.service_tiers);
}

export function SessionSpeedPicker({ session, speeds, onApplied }: { session: Session; speeds: ModelSpeed[]; onApplied: (speed: ModelSpeed) => void }) {
  const [busy, setBusy] = useState(false);
  const change = async (choice: string) => {
    const speed = modelSpeed(choice);
    if (!speed) return;
    setBusy(true);
    try {
      if (await setServiceTier(session, serviceTierForSpeed(speed))) onApplied(speed);
    } finally {
      setBusy(false);
    }
  };
  return <SpeedPicker speeds={speeds} value={speedForServiceTier(session.service_tier)}
    allowInherit={false} disabled={busy} onChange={(speed) => void change(speed)} onReselect={(speed) => void change(speed)} />;
}
