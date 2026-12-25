import { ApiError } from "./api";

const FIRST_MS = 2_000;
const MOST_MS = 60_000;
/** Reads again after a failure by itself this many times (about four minutes), then waits for a reason to. */
export const READ_RETRIES = 8;

/** Whether the same read may succeed a moment later: nobody answered, or the server failed. A refusal stays one. */
export function retryableRead(error: unknown): boolean {
  return !(error instanceof ApiError) || error.status === 0 || error.status === 408 || error.status === 429 || error.status >= 500;
}

/** Paces the silent retries of one read: each wait twice the last, up to a minute, READ_RETRIES in all. */
export class ReadRetry {
  private tries = 0;
  private timer?: ReturnType<typeof setTimeout>;

  /** A retry is on its way: another failure of the same read needs none of its own. */
  get waiting() {
    return this.timer !== undefined;
  }

  /** Runs `again` after the next wait; false when it has been tried enough. */
  later(again: () => void): boolean {
    clearTimeout(this.timer);
    if (this.tries >= READ_RETRIES) return false;
    this.timer = setTimeout(() => {
      this.timer = undefined;
      again();
    }, Math.min(MOST_MS, FIRST_MS * 2 ** this.tries++));
    return true;
  }

  /** A read went out, or there is nothing left to retry: the waiting one is not needed. */
  stop() {
    clearTimeout(this.timer);
    this.timer = undefined;
  }

  /** The read succeeded, or there is a new reason for it: the waits start over. */
  reset() {
    this.stop();
    this.tries = 0;
  }
}
