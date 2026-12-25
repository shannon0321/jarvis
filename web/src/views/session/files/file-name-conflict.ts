import { ApiError } from "../../../lib/api";
import type { Conflict } from "../../../lib/file-ops";

/** A question waiting for the user: replace or keep both, for an upload or a move. */
export interface NameAsk {
  name: string;
  dir: string;
  /** More that are waiting on the same question ("Apply to the remaining items"). */
  more: number;
  answer: (c: Conflict | null, all: boolean) => void;
}

export function conflictName(error: unknown, fallback: string): string {
  const name = error instanceof ApiError ? error.body.name : undefined;
  return typeof name === "string" ? name : fallback;
}
