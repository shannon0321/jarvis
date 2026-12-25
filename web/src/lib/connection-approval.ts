import { api, ApiError, credentialOwner, enc } from "./api";
import { issueScopedDevice, revokeDeviceToken } from "./devices";
import { MANAGER_HEADER, shownManager } from "./manager-choice";
import { endInteraction } from "./store";
import type { Interaction } from "./types";

export const CONNECTION_FEATURE = "connection_approval_v1";

interface Grant {
  id: string;
  role: string;
  scopes?: string[];
  revoked_at?: string;
}

async function retire(id: string, scope: string, signal: AbortSignal) {
  const read = async () => (await api<{ tokens: Grant[] }>("/auth/tokens", { signal, cache: "no-store" })).tokens.find((v) => v.id === id);
  const grant = await read();
  if (grant?.revoked_at) return true;
  if (signal.aborted || grant?.role !== "scoped" || grant.scopes?.length !== 1 || grant.scopes[0] !== scope) return false;
  await revokeDeviceToken(id);
  return !!(await read())?.revoked_at;
}

// Each mutation is sent once. A lost response leaves the operation for reconciliation.
export async function decideConnection(ix: Interaction, allow: boolean, action: string, signal: AbortSignal) {
  const card = ix.connection!;
  const owner = credentialOwner();
  const current = () => !signal.aborted && owner === credentialOwner() && shownManager() === card.manager;
  const headers = { "X-Persona-Connection-Approval": CONNECTION_FEATURE, [MANAGER_HEADER]: card.manager };
  const options = { method: "POST", cache: "no-store", headers, signal } as const;
  if (!current()) throw new Error();
  const answer = await api<{ ok?: boolean; already?: boolean }>(`/interactions/${enc(ix.id)}/resolve`, {
    ...options, json: { allow, action },
  }).catch((error: unknown) => {
    if (current() && error instanceof ApiError && error.status === 410) endInteraction(ix.id);
    throw error;
  });
  if (!current() || answer.ok !== true) throw new Error();
  endInteraction(ix.id);
  // decided elsewhere: the card is over, and what follows a decision is not this page's to do
  if (answer.already) throw new Error();
  if (!allow) return "declined";
  const scope = `a2a.lease:${card.peer}`;
  if (card.retire) {
    const revoked = await retire(card.retire, scope, signal).catch(() => false);
    if (!revoked || !current()) return "revocation";
  }
  if (card.credential !== "new") {
    if (card.action === "discover") return "review";
    if (card.action === "register" || (card.action === "test" && card.binding === "reverse-pull-lease")) return "waiting";
    return "completed";
  }
  const issued = await issueScopedDevice(card.name, [scope], signal);
  if (!current()) throw new Error();
  try {
    const attached = await api<{ ok?: boolean }>(`/a2a/connection-operations/${enc(card.operation)}/attach`, {
      ...options, json: { credential_id: issued.id },
    });
    if (attached.ok !== true || !current()) throw new Error();
    return issued;
  } catch {
    // This new credential is still unshared. Never use a later device's authority for cleanup.
    if (current()) await revokeDeviceToken(issued.id).catch(() => undefined);
    throw new Error();
  }
}
