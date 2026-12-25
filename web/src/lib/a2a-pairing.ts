// Pending A2A pull-lease pairing requests shown in Needs you trays.
// Kept free of i18n keys and store imports so first-screen code stays within its budget and acyclic.
import { api, enc } from "./api";
import { itemHeaders } from "./manager-choice";
import { listManager, ManagerList } from "./manager-list";
import { compareListIds, newerFirst, rowTime } from "./session-identity";
import { id, shape, string } from "./wire-guards";
import type { A2APairingRequest, A2APeer } from "./types";

/** Dispatched on window when a {"type":"todos"} push, reconnect, or owner action updates pairing requests. */
export const A2A_PAIRING_CHANGED = "persona:a2a-pairing";

export function notifyPairingChanged(): void {
  if (typeof window !== "undefined") window.dispatchEvent?.(new Event(A2A_PAIRING_CHANGED));
}

export async function approvePairingRequest(peer: string, manager?: string): Promise<A2APeer> {
  const res = await api<A2APeer>(`/a2a/pairing-requests/${enc(peer)}/approve`, {
    method: "POST",
    json: {},
    headers: itemHeaders(manager),
  });
  notifyPairingChanged();
  return res;
}

export async function rejectPairingRequest(peer: string, manager?: string): Promise<void> {
  await api<void>(`/a2a/pairing-requests/${enc(peer)}/reject`, {
    method: "POST",
    json: {},
    headers: itemHeaders(manager),
  });
  notifyPairingChanged();
}

const isPairing = shape<A2APairingRequest>({ peer_id: id, name: string, state: string, requested_at: string, expires_at: string }, { description: string, credential_hint: string });

const pairings = new ManagerList<A2APairingRequest>({
  kind: "pairing", path: "/a2a/pairing-requests", field: "requests", event: A2A_PAIRING_CHANGED,
  decode: (row) => isPairing(row) ? row : undefined,
  compare: (a, b) => newerFirst(rowTime(b.requested_at), rowTime(a.requested_at)) || compareListIds(a.peer_id, b.peer_id),
  at(row, now) {
    const over = Date.parse(row.expires_at);
    return over <= now ? { row: null } : { row, next: Number.isFinite(over) ? over : undefined };
  },
});

/** Pending pairing requests of `manager` (or the shown manager), shared by every screen that shows them. */
export const usePairingRequests = (manager?: string): A2APairingRequest[] => pairings.use(listManager(manager)).list;
export const usePairingsRead = (manager: string): boolean => Boolean(pairings.use(listManager(manager)).read);
