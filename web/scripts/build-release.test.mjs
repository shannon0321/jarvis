import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { release, releaseKey, restore } from "./build-release.mjs";

let root, cache;
beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), "release-"));
  cache = join(root, "cache");
});
afterEach(() => {
  vi.unstubAllEnvs();
  rmSync(root, { recursive: true, force: true });
});

function checkout(name) {
  const web = join(root, name, "web");
  mkdirSync(join(web, "src"), { recursive: true });
  mkdirSync(join(web, "../schema"));
  mkdirSync(join(web, "../spec"));
  writeFileSync(join(web, "src/app.ts"), "one");
  return web;
}

function build(web, value) {
  mkdirSync(join(web, "dist"), { recursive: true });
  writeFileSync(join(web, "dist/index.html"), value);
}

it("reuses an exact bundle across worktrees and rebuilds a damaged copy", () => {
  vi.stubEnv("SOURCE_DATE_EPOCH", "");
  const a = checkout("a"), b = checkout("b");
  const key = web => releaseKey(web, "wasm", {});
  release(a, cache, () => key(a), () => build(a, "good"));
  writeFileSync(join(root, "b/backend.go"), "changed");
  build(b, "stale");
  release(b, cache, () => key(b), () => { throw new Error("unexpected rebuild"); });
  expect(readFileSync(join(b, "dist/index.html"), "utf8")).toBe("good");
  expect(JSON.parse(readFileSync(join(b, "dist/.build.json"))).built_at).toBeTruthy();
  writeFileSync(join(cache, "saved/dist/index.html"), "damaged");
  release(b, cache, () => key(b), () => build(b, "repaired"));
  expect(readFileSync(join(b, "dist/index.html"), "utf8")).toBe("repaired");
});

it("invalidates changed and deleted sources, config, lockfiles, WASM inputs and release flags", () => {
  const web = checkout("a");
  let wasm = "one", builds = 0;
  const env = {};
  const run = () => release(web, cache, () => releaseKey(web, wasm, env), () => build(web, String(++builds)));
  run();
  for (const file of ["src/app.ts", "vite.config.ts", "package.json", "package-lock.json", ".env.release", "../schema/ui.json", "../spec/api.d.ts"]) {
    writeFileSync(join(web, file), "two");
    expect(run()).toBe("built web");
  }
  rmSync(join(web, "src/app.ts"));
  expect(run()).toBe("built web");
  wasm = "two";
  expect(run()).toBe("built web");
  env.SOURCE_DATE_EPOCH = "123";
  expect(run()).toBe("built web");
  env.VITE_BASE = "/test";
  expect(run()).toBe("built web");
  expect(run()).toBe("reused web");
  expect(builds).toBe(12);
});

it("never publishes failed or changing inputs", () => {
  const web = checkout("a");
  const key = () => releaseKey(web, "wasm", {});
  expect(() => release(web, cache, key, () => { throw new Error("budget"); })).toThrow("budget");
  expect(() => release(web, cache, key, () => {
    build(web, "partial");
    writeFileSync(join(web, "src/app.ts"), "changed");
  })).toThrow("inputs changed");
  expect(release(web, cache, key, () => build(web, "complete"))).toBe("built web");
});

it("retains an explicit timestamp and seeds a different worktree on a web-only change", () => {
  vi.stubEnv("SOURCE_DATE_EPOCH", "123");
  const web = checkout("original");
  release(web, cache, () => "old", () => {
    build(web, "first");
    writeFileSync(join(web, "dist/.build.json"), "pinned");
    mkdirSync(join(web, "dist/pake"));
    for (const file of ["client.wasm", "wasm_exec.js", "THIRD_PARTY_NOTICES.txt"]) {
      writeFileSync(join(web, "dist/pake", file), file);
    }
    for (const dir of ["pake", "tsc"]) mkdirSync(join(web, "node_modules/.cache", dir), { recursive: true });
    writeFileSync(join(web, "node_modules/.cache/pake/inputs.sha256"), "receipt");
    writeFileSync(join(web, "node_modules/.cache/tsc/app.tsbuildinfo"), "types");
  });
  const next = checkout("next");
  release(next, cache, () => "old", () => { throw new Error("expected a hit"); });
  expect(readFileSync(join(next, "dist/.build.json"), "utf8")).toBe("pinned");
  release(next, cache, () => "new", saved => {
    restore(next, saved);
    expect(readFileSync(join(next, "node_modules/.cache/tsc/app.tsbuildinfo"), "utf8")).toBe("types");
    expect(readFileSync(join(next, "public/pake/client.wasm"), "utf8")).toBe("client.wasm");
    build(next, "second");
  });
});
