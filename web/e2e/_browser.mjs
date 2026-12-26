// Shared headless Chromium launcher for web/e2e scripts.
//
// Injects low-CPU headless flags (disabling SwiftShader/GPU raster fan-out) and serializes concurrent
// headless browser runs across all worktrees on the host to at most MAX_BROWSER_SLOTS (3) via
// /tmp/persona-e2e-browser-<slot>.lock, reaping stale locks left behind by dead processes.
import { closeSync, openSync, readFileSync, statSync, unlinkSync, writeSync } from "node:fs";
import { join } from "node:path";
import { chromium } from "playwright-core";

export const LOW_CPU_CHROMIUM_ARGS = [
  "--no-sandbox",
  "--disable-dev-shm-usage",
  "--disable-gpu",
  "--num-raster-threads=1",
];

export const MAX_BROWSER_SLOTS = 3;
export const DEFAULT_LOCK_DIR = "/tmp";

const DEFAULT_POLL_MS = 200;
const DEFAULT_TIMEOUT_MS = 5 * 60_000;
const DEFAULT_STALE_EMPTY_MS = 2_000;

export function isProcessAlive(pid) {
  if (!Number.isInteger(pid) || pid <= 0) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch (err) {
    return err?.code === "EPERM";
  }
}

export function chromiumLaunchOptions(options = {}, env = process.env) {
  const { args = [], executablePath, channel, headless = true, ...rest } = options;
  const resolvedExecutable = executablePath || env.CHROME_BIN || undefined;
  const mergedArgs = [...LOW_CPU_CHROMIUM_ARGS];
  for (const arg of args) {
    if (!mergedArgs.includes(arg)) mergedArgs.push(arg);
  }
  return {
    ...rest,
    headless,
    ...(resolvedExecutable ? { executablePath: resolvedExecutable } : channel ? { channel } : {}),
    args: mergedArgs,
  };
}

function lockPath(lockDir, slot) {
  return join(lockDir, `persona-e2e-browser-${slot}.lock`);
}

function reapIfStale(path, aliveCheck, staleEmptyMs) {
  let st;
  try {
    st = statSync(path);
  } catch {
    return false;
  }
  let raw = "";
  try {
    raw = readFileSync(path, "utf8");
  } catch {
    return false;
  }
  const pid = Number.parseInt(raw.trim(), 10);
  const stale = Number.isInteger(pid) && pid > 0
    ? !aliveCheck(pid)
    : Date.now() - st.mtimeMs >= staleEmptyMs;
  if (!stale) return false;
  try {
    // Re-check inode before unlinking so a concurrent process's newly acquired lock is not removed.
    if (statSync(path).ino !== st.ino) return false;
    unlinkSync(path);
    return true;
  } catch {
    return false;
  }
}

function tryClaimSlot(path, pid) {
  let fd;
  try {
    fd = openSync(path, "wx", 0o600);
  } catch (err) {
    if (err?.code === "EEXIST") return null;
    throw err;
  }
  try {
    writeSync(fd, `${pid}\n`);
    const { ino } = statSync(path);
    return ino;
  } catch (err) {
    try { unlinkSync(path); } catch {}
    throw err;
  } finally {
    try { closeSync(fd); } catch {}
  }
}

function wait(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

export async function acquireBrowserSlot({
  lockDir = process.env.PERSONA_E2E_LOCK_DIR || DEFAULT_LOCK_DIR,
  slots = MAX_BROWSER_SLOTS,
  pollMs = DEFAULT_POLL_MS,
  timeoutMs = DEFAULT_TIMEOUT_MS,
  staleEmptyMs = DEFAULT_STALE_EMPTY_MS,
  pid = process.pid,
  aliveCheck = isProcessAlive,
} = {}) {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    for (let slot = 1; slot <= slots; slot++) {
      const path = lockPath(lockDir, slot);
      let ino = tryClaimSlot(path, pid);
      if (ino === null && reapIfStale(path, aliveCheck, staleEmptyMs)) {
        ino = tryClaimSlot(path, pid);
      }
      if (ino !== null) {
        let released = false;
        const release = () => {
          if (released) return;
          released = true;
          process.off("exit", release);
          try {
            if (statSync(path).ino === ino) unlinkSync(path);
          } catch {}
        };
        process.once("exit", release);
        return { slot, path, release };
      }
    }
    if (Date.now() >= deadline) {
      throw new Error(`Timed out after ${timeoutMs}ms waiting for a browser slot (${slots} max in ${lockDir})`);
    }
    await wait(pollMs);
  }
}

export async function launchBrowser(options = {}, slotOptions) {
  const slot = await acquireBrowserSlot(slotOptions);
  try {
    const browser = await chromium.launch(chromiumLaunchOptions(options));
    const close = browser.close.bind(browser);
    browser.close = async (...args) => {
      try {
        return await close(...args);
      } finally {
        slot.release();
      }
    };
    return browser;
  } catch (err) {
    slot.release();
    throw err;
  }
}
