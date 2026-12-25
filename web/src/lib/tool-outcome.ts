import type { Item } from "./types";

/** Prefer a recorded outcome, then the canonical result status, then the legacy error bit. */
export function workToolFailed(result?: Item): boolean {
  switch (result?.outcome?.status) {
    case "failed":
    case "denied":
    case "blocked":
    case "interrupted":
    case "timed_out":
      return true;
    case "ok":
    case "no_match":
    case "background":
      return false;
  }
  switch (result?.facets?.tool?.status) {
    case "failed":
    case "denied":
    case "interrupted":
      return true;
    case "completed":
    case "background":
      return false;
  }
  return result?.is_error === true;
}
