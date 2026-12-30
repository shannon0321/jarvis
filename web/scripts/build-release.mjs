// The publish lock serializes access to verified release bundles shared by this clone's worktrees.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { cpSync, existsSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { buildPake, pakeKey, productKey, productNames } from "./build-pake.mjs";
import { installed } from "./installed-deps.mjs";

function digest(dir, skip = []) {
  const hash = createHash("sha256");
  function visit(path) {
    for (const entry of readdirSync(join(dir, path), { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
      const file = join(path, entry.name);
      if (skip.includes(resolve(dir, file))) continue;
      if (entry.isDirectory()) visit(file);
      else hash.update(JSON.stringify(file)).update(createHash("sha256").update(readFileSync(join(dir, file))).digest());
    }
  }
  visit("");
  return hash.digest("hex");
}

export function releaseKey(web, wasm, env) {
  const flags = Object.keys(env).filter(key => key.startsWith("VITE_") ||
    ["NODE_ENV", "NODE_OPTIONS", "SOURCE_DATE_EPOCH", "VITEST", "BROWSERSLIST", "BROWSERSLIST_ENV", "npm_config_user_agent", "npm_config_ignore_scripts"].includes(key)).sort();
  // The client imports extension schemas and shared types from outside web/.
  const products = productNames.map(name => join(web, "public/pake", name));
  const tree = [digest(web, [join(web, "node_modules"), join(web, "dist"), ...products]),
    digest(join(web, "../schema")), digest(join(web, "../spec"))];
  return createHash("sha256").update(JSON.stringify([tree, wasm, process.version, process.platform, process.arch,
    flags.map(key => [key, env[key]])])).digest("hex");
}

export function release(web, cache, inputs, build) {
  const dist = join(web, "dist");
  const key = inputs();
  const saved = join(cache, key);
  const stamp = join(saved, "sha256");
  const bundle = join(saved, "dist");
  if (existsSync(stamp) && existsSync(bundle) && readFileSync(stamp, "utf8") === digest(bundle)) {
    rmSync(dist, { recursive: true, force: true });
    cpSync(bundle, dist, { recursive: true });
    // Unmanaged binaries still compare deployment times. Keep reproducible builds pinned.
    if (!(Number(process.env.SOURCE_DATE_EPOCH) > 0)) {
      writeFileSync(join(dist, ".build.json"), JSON.stringify({ built_at: new Date().toISOString() }) + "\n");
    }
    return "reused web";
  }
  build();
  if (inputs() !== key) throw new Error("Web build inputs changed during compilation");
  rmSync(saved, { recursive: true, force: true });
  cpSync(dist, bundle, { recursive: true });
  writeFileSync(stamp, digest(bundle));
  return "built web";
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const web = process.cwd();
  const cache = resolve(execFileSync("git", ["rev-parse", "--git-common-dir"], { encoding: "utf8" }).trim(), "persona-web");
  if (!installed(web)) {
    execFileSync("npm", ["ci", "--no-audit", "--no-fund", "--prefer-offline"], { stdio: "inherit" });
  }
  const pake = buildPake(join(cache, "pake"));
  const key = () => releaseKey(web, [pakeKey(resolve(web, "../server"), pake.inputs), pake.products], process.env);
  const result = release(web, join(cache, "bundles"), key, () => {
    // The publisher owns architecture and type checks. Every local build still runs
    // the release plugins for catalogs, budgets, licenses and entry boundaries.
    execFileSync("node_modules/.bin/vite", ["build", "--mode", "release"], { stdio: "inherit" });
    if (productKey("dist/pake") !== pake.products) throw new Error("Release login client does not match its build inputs");
  });
  console.log(result);
}
