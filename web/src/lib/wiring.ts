// Settings › Wiring's requests (server/internal/assistant/wiring). `/assistant/…` goes to the current assistant by
// itself; a channel's switch and the Inbox's retry name it.
import { api } from "./api";
import { chosenManager, itemHeaders, otherManager } from "./manager-choice";
import type { Wiring, WiringAndroidStatus, WiringBrick, WiringDryRun, WiringDryRunRequest, WiringPauseRequest, WiringPauseResult, WiringPreflightRequest, WiringSourceReloadResult, WiringToggle, WiringTrace } from "./types";

/** Matches server/internal/assistant/wiring/http.go bodyMax (8 << 10). */
export const WIRING_DRY_RUN_MAX_BYTES = 8 * 1024;
/** Hello feature gating per-computer source switches (POST /assistant/wiring/pause target="source_machine"). */
export const WIRING_SOURCE_MACHINES_FEATURE = "wiring_source_machines_v1";
/** Hello feature gating read-only Android phone status checks (GET /assistant/wiring/android). */
export const WIRING_ANDROID_STATUS_FEATURE = "wiring_android_status_v1";
/** Stable wiring row ID for the built-in Android phone source ("s_" + base64url("android")). */
export const ANDROID_SOURCE_ID = "s_YW5kcm9pZA";

const enc = encodeURIComponent;
const query = (params: Record<string, string | number | undefined>) => {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== "") q.set(k, String(v));
  const s = q.toString();
  return s ? `?${s}` : "";
};

export const readWiring = (params: Record<string, string | number | undefined>, signal?: AbortSignal) =>
  api<Wiring>(`/assistant/wiring${query(params)}`, { signal });

export const readWiringBrick = (id: string, params: { kind?: string; include_lazy?: "1"; page?: number }, signal?: AbortSignal) =>
  api<WiringBrick>(`/assistant/wiring/bricks/${enc(id)}${query(params)}`, { signal });

export const readWiringTrace = (params: Record<string, string | undefined>, signal?: AbortSignal) =>
  api<WiringTrace>(`/assistant/wiring/trace${query(params)}`, { signal });

export const pauseWiring = (req: WiringPauseRequest) => api<WiringPauseResult>("/assistant/wiring/pause", { method: "POST", json: req });

export const setWiringSourceMachine = (id: string, machine_id: string, enabled: boolean) =>
  pauseWiring({ target: "source_machine", id, machine_id, enabled });

export const readWiringAndroidStatus = (machine_id?: string, signal?: AbortSignal) =>
  api<WiringAndroidStatus>(`/assistant/wiring/android${query({ machine_id })}`, { signal });

export const reloadWiringSource = (id: string) =>
  api<WiringSourceReloadResult>("/assistant/wiring/pause", { method: "POST", json: { target: "reload", id } });

export const dryRunWiring = (req: WiringDryRunRequest) => api<WiringDryRun>("/assistant/wiring/dry-run", { method: "POST", json: req });

export const preflightWiringImport = (req: WiringPreflightRequest, signal?: AbortSignal) =>
  api<WiringDryRun>("/assistant/wiring/dry-run", { method: "POST", json: req, signal });

const assistant = () => itemHeaders(otherManager(chosenManager() ?? undefined));

/** A channel's or connector's switch, where its extension contributes it. */
export const setContribution = ({ extension, point, id }: WiringToggle, enabled: boolean) =>
  api<unknown>(`/extensions/${enc(extension)}/-/contributions/${enc(point)}/${enc(id)}`, { method: "PUT", json: { enabled }, headers: assistant() });

/** Sends a failed or uncertain Inbox run again, under the same run id. */
export const retryInboxRun = (runId: string) => api<unknown>(`/inbox/runs/${enc(runId)}/retry`, { method: "POST", headers: assistant() });
