import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { release, releaseKey } from "./build-release.mjs";
import { pakeKey, productKey, productNames } from "./build-pake.mjs";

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
  writeFileSync(join(cache, key(a), "dist/index.html"), "damaged");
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

it("keeps complete builds by input key across revisions and preserves pinned stamps", () => {
  vi.stubEnv("SOURCE_DATE_EPOCH", "123");
  const web = checkout("original");
  release(web, cache, () => "old", () => {
    build(web, "first");
    writeFileSync(join(web, "dist/.build.json"), "pinned");
  });
  const next = checkout("next");
  release(next, cache, () => "new", () => build(next, "second"));
  release(next, cache, () => "old", () => { throw new Error("expected a hit"); });
  expect(readFileSync(join(next, "dist/index.html"), "utf8")).toBe("first");
  expect(readFileSync(join(next, "dist/.build.json"), "utf8")).toBe("pinned");
});

it("tracks only login packages, their selected sources, toolchain, runtime and notices", () => {
  mkdirSync(join(root, "login"));
  const inputs = { directories: ["login"], files: ["login/main.go", "VERSION", "wasm_exec.js", "LICENSE"] };
  const key = (env = {}) => pakeKey(root, inputs, env);
  for (const file of inputs.files) writeFileSync(join(root, file), "original");
  const conditional = join(root, "login/conditional.go");
  writeFileSync(conditional, "//go:build linux");
  const old = key();
  writeFileSync(conditional, "//go:build js");
  expect(key()).not.toBe(old);
  writeFileSync(conditional, "//go:build linux");
  for (const bin of ["one", "two"]) {
    mkdirSync(join(root, bin));
    writeFileSync(join(root, bin, "go"), bin, { mode: 0o755 });
  }
  const first = key({ PATH: "one" });
  expect(key({ PATH: "two" })).not.toBe(first);
  writeFileSync(join(root, "one/go"), "upgrade");
  expect(key({ PATH: "one" })).not.toBe(first);
  writeFileSync(join(root, "server.go"), "unrelated");
  writeFileSync(join(root, "login/main_test.go"), "test");
  expect(key()).toBe(old);
  expect(key({ GOFLAGS: "-tags=change" })).not.toBe(old);
  for (const file of inputs.files) {
    writeFileSync(join(root, file), "changed");
    expect(key()).not.toBe(old);
    writeFileSync(join(root, file), "original");
  }
  writeFileSync(join(root, "login/add.go"), "new");
  expect(key()).not.toBe(old);
  rmSync(join(root, "login/main.go"));
  expect(key()).toBeUndefined();

  for (const name of productNames) writeFileSync(join(root, name), name);
  const saved = productKey(root);
  for (const name of productNames) {
    writeFileSync(join(root, name), "corrupt");
    expect(productKey(root)).not.toBe(saved);
    writeFileSync(join(root, name), name);
  }
});
