import { api, credentialOwner } from "./api";

// Every request for a list the page keeps whole (/todos, /assistant), numbered: an answer to a request sent before the
// one already applied is older than what the page shows (refresh() waits for /sessions too, seconds on a busy hub) and
// must not put the old list back.
export function numbered<T>(path: string, read: () => Promise<T> = () => api<T>(path)) {
  let asked = 0;
  let applied = 0;
  return {
    ask() {
      const n = ++asked;
      const owner = credentialOwner();
      const answer = read();
      /** Whether this answer may be applied (no later request's answer is in place); if so it is the one in place now. */
      const fresh = () => {
        if (n < applied || owner !== credentialOwner()) return false;
        applied = n;
        return true;
      };
      return { answer, fresh };
    },
    /** Every answer still on its way is old now (another login). */
    forget() {
      applied = ++asked;
    },
  };
}
