import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import {
  LOW_CPU_CHROMIUM_ARGS,
  MAX_BROWSER_SLOTS,
  acquireBrowserSlot,
  chromiumLaunchOptions,
} from "./_browser.mjs";

const dirs = [];
function makeLockDir() {
  const dir = mkdtempSync(join(tmpdir(), "persona-e2e-browser-test-"));
  dirs.push(dir);
  return dir;
}

afterEach(() => {
  while (dirs.length) rmSync(dirs.pop(), { recursive: true, force: true });
});

describe("web/e2e/_browser.mjs", () => {
  it("injects low-CPU Chromium args without duplicating caller args and respects CHROME_BIN", () => {
    const opts = chromiumLaunchOptions({ channel: "chrome", args: ["--no-sandbox", "--lang=en-US"] }, {});
    expect(opts.headless).toBe(true);
    expect(opts.channel).toBe("chrome");
    expect(opts.executablePath).toBeUndefined();
    expect(opts.args).toEqual([...LOW_CPU_CHROMIUM_ARGS, "--lang=en-US"]);

    const withEnv = chromiumLaunchOptions({ channel: "chrome" }, { CHROME_BIN: "/opt/chromium" });
    expect(withEnv.executablePath).toBe("/opt/chromium");
    expect(withEnv.channel).toBeUndefined();
    expect(withEnv.args).toEqual(LOW_CPU_CHROMIUM_ARGS);

    const explicit = chromiumLaunchOptions({ executablePath: "/custom/chrome", headless: false }, { CHROME_BIN: "/opt/chromium" });
    expect(explicit.executablePath).toBe("/custom/chrome");
    expect(explicit.headless).toBe(false);
  });

  it("caps concurrent browser locks at 3 slots and wakes a waiter on release", async () => {
    const lockDir = makeLockDir();
    const held = [];
    for (let i = 0; i < MAX_BROWSER_SLOTS; i++) {
      held.push(await acquireBrowserSlot({ lockDir, pollMs: 10, timeoutMs: 1_000 }));
    }
    expect(held.map((h) => h.slot)).toEqual([1, 2, 3]);
    for (const h of held) {
      expect(existsSync(h.path)).toBe(true);
      expect(readFileSync(h.path, "utf8").trim()).toBe(String(process.pid));
    }

    // Fourth waiter blocks while all 3 slots are live, then acquires once one releases.
    await expect(acquireBrowserSlot({ lockDir, pollMs: 10, timeoutMs: 40 })).rejects.toThrow("Timed out");
    const waiting = acquireBrowserSlot({ lockDir, pollMs: 10, timeoutMs: 1_000 });
    setTimeout(() => held[1].release(), 25);
    const acquired = await waiting;
    expect(acquired.slot).toBe(2);

    acquired.release();
    held[0].release();
    held[2].release();
    for (const h of held) expect(existsSync(h.path)).toBe(false);
  });

  it("reaps stale locks left behind by dead PIDs", async () => {
    const lockDir = makeLockDir();
    const deadPid = 999_999;
    for (let slot = 1; slot <= MAX_BROWSER_SLOTS; slot++) {
      writeFileSync(join(lockDir, `persona-e2e-browser-${slot}.lock`), `${deadPid}\n`);
    }
    const acquired = await acquireBrowserSlot({
      lockDir,
      pollMs: 10,
      timeoutMs: 1_000,
      aliveCheck: (pid) => pid !== deadPid,
    });
    expect(acquired.slot).toBe(1);
    expect(readFileSync(acquired.path, "utf8").trim()).toBe(String(process.pid));
    acquired.release();
  });
});
