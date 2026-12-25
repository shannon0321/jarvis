// Session compaction state and compact model display helpers.
import type { Session } from "./types";

export function sessionContextCompacting(session: Pick<Session, "facets" | "compaction">): boolean {
  return session.facets?.context?.compacting ?? session.compaction?.state === "running";
}

/** How full a context is, against where the Manager says that it is full (ContextTelemetry.limit_tokens): 100 only then. */
export const contextShare = (used: number, limit: number) => Math.min(100, Math.floor(100 * used / limit));

/** The model as a row has room for it: "claude-opus-5-5" → "opus 5.5", "claude-sonnet-4-5-20250929" → "sonnet 4.5",
 *  "claude-opus-5-5[1m]" → "opus 5.5 1M"; ids that are not Claude's (gpt-5.5, a gateway's own) are kept as they are. */
export function modelShort(model: string | undefined): string {
  let id = (model ?? "").trim();
  if (!id) return "";
  const m = /^claude-([a-z]+)((?:-\d{1,2})*)(?:-\d{8})?(\[1m\])?$/i.exec(id);
  if (!m) return id;
  const version = m[2].split("-").filter(Boolean).join(".");
  id = [m[1].toLowerCase(), version, m[3] ? "1M" : ""].filter(Boolean).join(" ");
  return id;
}
