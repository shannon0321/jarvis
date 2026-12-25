interface SessionListHint {
  revision: string;
  since?: string;
  changed?: [machine: string, session: string][];
}

function isSessionPair(value: unknown): value is [machine: string, session: string] {
  return Array.isArray(value) && value.length === 2 &&
    typeof value[0] === "string" && !!value[0] && typeof value[1] === "string" && !!value[1];
}

/** A malformed hint cannot be used to skip a read or advance the revision. */
export function readSessionListHint(value: { revision?: unknown; since?: unknown; changed?: unknown } | undefined): SessionListHint | undefined {
  if (!value) return undefined;
  const { revision, since, changed } = value;
  if (typeof revision !== "string" || !revision) return undefined;
  if (since === undefined && changed === undefined) return { revision };
  if (typeof since === "string" && Array.isArray(changed) && changed.every(isSessionPair)) return { revision, since, changed };
}
