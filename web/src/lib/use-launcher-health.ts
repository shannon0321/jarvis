// The launcher health records of every computer, live: the Machines page's alerts and Settings › Models read them.
import { useCallback, useEffect, useState } from "react";
import { api } from "./api";
import type { LauncherHealthRecord } from "./machine-alerts";
import { onHubEvent } from "./store";
import { documentPage, visiblePoll } from "./visible-poll";

function isLauncherHealthRecord(value: unknown): value is LauncherHealthRecord {
  if (typeof value !== "object" || value === null || Array.isArray(value)) return false;
  const record = value as Record<string, unknown>;
  return typeof record.machine === "string" && !!record.machine && typeof record.launcher === "string" && !!record.launcher &&
    typeof record.state === "string" && !!record.state &&
    ["agent", "kind", "error", "checked_at", "resets_at", "blocked_reason", "source"].every((key) =>
      record[key] === undefined || typeof record[key] === "string") &&
    (record.fails === undefined || (typeof record.fails === "number" && Number.isFinite(record.fails)));
}

/** The launcher health records (GET /api/v1/launchers/health), kept current by the hub's `launcher_health` events and
 *  read again every minute while the page is shown; none from a hub without them. `merge` takes records a check returned. */
export function useLauncherHealth(): { list: LauncherHealthRecord[]; merge: (records: LauncherHealthRecord[]) => void } {
  const [list, setList] = useState<LauncherHealthRecord[]>([]);
  const merge = useCallback((records: LauncherHealthRecord[]) => {
    if (!records.length) return;
    setList((now) => {
      const key = (r: LauncherHealthRecord) => `${r.machine}\u0000${r.launcher}`;
      const next = new Map(now.map((r) => [key(r), r]));
      for (const r of records) next.set(key(r), r);
      return [...next.values()];
    });
  }, []);
  useEffect(() => {
    let dead = false;
    const load = () => {
      api<{ records?: LauncherHealthRecord[] }>("/launchers/health").then(
        (r) => !dead && setList(r.records ?? []),
        () => {}, // an older hub has none: no launcher alerts
      );
    };
    const stop = visiblePoll(load, 60_000, documentPage);
    const off = onHubEvent("launcher_health", (msg) => {
      if (isLauncherHealthRecord(msg.record)) merge([msg.record]);
    });
    return () => {
      dead = true;
      stop();
      off();
    };
  }, [merge]);
  return { list, merge };
}
