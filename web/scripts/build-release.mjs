// The publish lock serializes access to one verified release bundle shared by this clone's worktrees.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, cpSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { matchesPake, pakeInputs, productNames } from "./build-pake.mjs";
import { installKey, staleDependencies } from "./installed-deps.mjs";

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

const seeds = ["tsc/app.tsbuildinfo", "pake/inputs.sha256"];

// TypeScript -p checks content versions even with older checkout mtimes. The WASM builder verifies
// the input key and all three restored files before skipping a link.
export function restore(web, saved) {
  for (const file of seeds) {
    const local = join(web, "node_modules/.cache", file);
    if (existsSync(local) || !existsSync(join(saved, file))) continue;
    mkdirSync(dirname(local), { recursive: true });
    copyFileSync(join(saved, file), local);
    if (file === "pake/inputs.sha256") {
      const dir = join(web, "public/pake");
      mkdirSync(dir, { recursive: true });
      for (const name of productNames) copyFileSync(join(saved, "dist/pake", name), join(dir, name));
    }
  }
}

export function release(web, cache, inputs, build) {
  const dist = join(web, "dist");
  const saved = join(cache, "saved");
  const stamp = join(cache, "sha256");
  const key = inputs();
  const [previous, sum] = existsSync(stamp) ? readFileSync(stamp, "utf8").split("\n") : [];
  const verified = sum && existsSync(saved) && digest(saved) === sum;
  if (verified && previous === key) {
    rmSync(dist, { recursive: true, force: true });
    cpSync(join(saved, "dist"), dist, { recursive: true });
    // The Hub compares this deployment with its embedded client. Explicit reproducible timestamps stay pinned.
    if (!(Number(process.env.SOURCE_DATE_EPOCH) > 0)) {
      writeFileSync(join(dist, ".build.json"), JSON.stringify({ built_at: new Date().toISOString() }) + "\n");
    }
    return "reused web";
  }
  build(verified ? saved : undefined);
  if (inputs() !== key) throw new Error("Web build inputs changed during compilation");
  rmSync(cache, { recursive: true, force: true });
  cpSync(dist, join(saved, "dist"), { recursive: true });
  for (const file of seeds) {
    const local = join(web, "node_modules/.cache", file);
    if (existsSync(local)) cpSync(local, join(saved, file));
  }
  writeFileSync(stamp, key + "\n" + digest(saved));
  return "built web";
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const web = process.cwd();
  const cache = resolve(execFileSync("git", ["rev-parse", "--git-common-dir"], { encoding: "utf8" }).trim(), "persona-web");
  const result = release(web, cache, () => releaseKey(web, pakeInputs().key, process.env), saved => {
    const stamp = "node_modules/.persona-lock-sha256";
    if (!existsSync(stamp) || readFileSync(stamp, "utf8").trim() !== installKey(web) || staleDependencies(web).length) {
      execFileSync("npm", ["ci", "--no-audit", "--no-fund", "--prefer-offline"], { stdio: "inherit" });
    }
    if (saved) restore(web, saved);
    execFileSync("npm", ["run", "build"], { stdio: "inherit" });
    if (!matchesPake(pakeInputs().key, "dist/pake")) throw new Error("Release login client does not match its build inputs");
  });
  console.log(result);
}
