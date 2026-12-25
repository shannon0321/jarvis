import { sessionHistoryNotFound } from "../../lib/api";
import { sessionLoadError } from "../../lib/session-link";
import type { ItemsPage } from "../../lib/types";
import { readBefore, requireCompletePage } from "./transcript-page";

const EARLIER_RETRY_MS = 3000;
const EARLIER_RETRY_MAX_MS = 30_000;

interface EarlierRead {
  controller: AbortController;
  promise: Promise<symbol | undefined>;
  page?: symbol;
}

function waitForEarlierRetry(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const settle = () => {
      clearTimeout(timer);
      signal.removeEventListener("abort", settle);
      resolve();
    };
    const timer = window.setTimeout(settle, ms);
    signal.addEventListener("abort", settle, { once: true });
  });
}

export interface EarlierStatus {
  loadingEarlier: boolean;
  earlierPage?: symbol;
  earlierError?: string;
}

export interface EarlierOptions {
  waitForRetry?: boolean;
  retry?: boolean;
  continueCollapsed?: boolean;
}

interface EarlierPage {
  path: string;
  before?: number;
  physical?: boolean;
  read?: (signal: AbortSignal) => Promise<ItemsPage>;
  apply: (page: ItemsPage) => boolean;
}

/** A missing physical session exhausts that stretch. A missing live history must remain retryable. */
async function readPage(target: EarlierPage, signal: AbortSignal): Promise<ItemsPage> {
  try {
    return await (target.read?.(signal) ?? readBefore(target.path, target.before, signal));
  } catch (error) {
    if (target.physical && sessionHistoryNotFound(error)) return { items: [] };
    throw error;
  }
}

/** Navigation and scrolling share a read until the corresponding projection has committed. */
export function earlierPages(publish: (change: Partial<EarlierStatus>) => void, available: () => boolean) {
  let inflight: EarlierRead | undefined;
  let failed: EarlierPage | undefined;
  let retryAt = 0;
  let wait = 0;
  const cancel = () => {
    if (!inflight) return;
    inflight.controller.abort();
    inflight = undefined;
    publish({ loadingEarlier: false });
  };
  const reset = () => {
    cancel();
    retryAt = wait = 0;
    failed = undefined;
    publish({ earlierPage: undefined, earlierError: undefined });
  };

  async function run(read: EarlierRead, target: EarlierPage, delay: number) {
    const { signal } = read.controller;
    try {
      if (delay > 0) {
        await waitForEarlierRetry(delay, signal);
        if (signal.aborted || !available()) return;
      }
      const page = await readPage(target, signal);
      if (signal.aborted || !available()) return;
      requireCompletePage(page);
      if (!target.apply(page)) return;
      failed = undefined;
      retryAt = wait = 0;
      const before = target.before ?? Infinity;
      if (page.items.some((item) => item.seq < before)) read.page = Symbol();
      publish({ earlierError: undefined, earlierPage: read.page });
      return read.page;
    } catch (error) {
      if (signal.aborted || !available()) return;
      // Scroll may request a page on every frame. Explicit retry keeps the failed cursor.
      wait = Math.min(wait ? wait * 2 : EARLIER_RETRY_MS, EARLIER_RETRY_MAX_MS);
      retryAt = Date.now() + wait;
      failed = target;
      publish({ earlierError: sessionLoadError(error) });
    } finally {
      if (inflight === read) {
        if (!read.page) inflight = undefined;
        publish({ loadingEarlier: false });
      }
    }
  }

  return {
    cancel, reset,
    committed(page?: symbol) {
      if (page && inflight?.page === page) inflight = undefined;
    },
    load(page: EarlierPage, options?: EarlierOptions) {
      if (inflight) return inflight.promise;
      const target = options?.retry ? failed : page;
      const delay = options?.retry ? 0 : retryAt - Date.now();
      if (!target || !available() || (delay > 0 && !options?.waitForRetry)) return Promise.resolve(undefined);
      const read: EarlierRead = { controller: new AbortController(), promise: Promise.resolve(undefined) };
      inflight = read;
      publish({ loadingEarlier: true, earlierError: undefined });
      read.promise = run(read, target, delay);
      return read.promise;
    },
  };
}
