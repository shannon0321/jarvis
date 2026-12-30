// Compile the same pinned RFC 9807 implementation used by the hub for the browser.
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { accessSync, constants, realpathSync, mkdirSync, copyFileSync, chmodSync, existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath, pathToFileURL } from "node:url";
import { delimiter, relative, resolve } from "node:path";
import { goLicensePath } from "./go-license.mjs";

const server = fileURLToPath(new URL("../../server/", import.meta.url));
const output = fileURLToPath(new URL("../public/pake/", import.meta.url));
const wasm = { ...process.env, GOOS: "js", GOARCH: "wasm", CGO_ENABLED: "0", GOWORK: "off" };
const go = (...args) => execFileSync("go", args, { cwd: server, env: wasm, encoding: "utf8" }).trimEnd();
const flags = ["-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags=-s -w"];
const target = "./cmd/password-wasm";
export const productNames = ["client.wasm", "wasm_exec.js", "THIRD_PARTY_NOTICES.txt"];

const sha = data => createHash("sha256").update(data).digest("hex");

// Go owns target selection. Persist the selected files, not export IDs that require
// running the compiler again to discover whether a UI-only edit changed the link.
function discover() {
  const [goroot, version, goenv] = go("env", "GOROOT", "GOVERSION", "GOENV").split("\n");
  const runtime = resolve(goroot, "lib/wasm/wasm_exec.js");
  const licenses = new Map();
  const files = ["go.mod", "go.sum", "../web/scripts/build-pake.mjs", "../web/scripts/go-license.mjs",
    resolve(goroot, "VERSION"), resolve(goroot, "bin/go"), runtime];
  const directories = [];
  const packages = go("list", "-deps", ...flags, "-f",
    "{{if .Module}}{{.Dir}}\t{{.Module.Dir}}\t{{.Module.Path}}\t{{.Module.Version}}\t{{join .GoFiles \"\\t\"}}{{range .SFiles}}\t{{.}}{{end}}{{range .EmbedFiles}}\t{{.}}{{end}}{{end}}", target);
  for (const line of packages.split("\n")) {
    const [dir, root, name, v, ...selected] = line.split("\t");
    const path = v ? dir : relative(server, dir);
    if (!v) directories.push(path);
    files.push(...selected.map(file => path + "/" + file));
    if (v) licenses.set(name + " " + v, resolve(root, "LICENSE"));
  }
  licenses.set(`Go runtime and standard library (${version})`, goLicensePath(goroot));
  files.push(...licenses.values());
  const notices = "Persona password login WebAssembly client\n\n" +
    [...licenses].sort(([a], [b]) => a.localeCompare(b)).map(([name, file]) =>
      `${name}\n${"=".repeat(name.length)}\n\n${readFileSync(file, "utf8").trim()}\n`).join("\n");
  return { inputs: { files, directories, goenv }, runtime, notices };
}

// Resolve Go as the build will, without starting it. PATH may select a different
// launcher while the cached, automatically selected GOROOT is still installed.
function goLauncher(root, path) {
  for (const dir of path.split(delimiter)) {
    const file = resolve(root, dir, "go");
    try {
      accessSync(file, constants.X_OK);
      return realpathSync(file);
    } catch { /* continue the executable search */ }
  }
  throw new Error("Go executable not found on PATH");
}

// An edit to a previously excluded file can change its build constraint.
export function pakeKey(root, { files, directories, goenv }, env = process.env) {
  const settings = ["GOROOT", "GOTOOLCHAIN", "GOENV", "GOFLAGS", "GOWASM", "GOEXPERIMENT", "GOMODCACHE"];
  const hash = createHash("sha256").update(JSON.stringify(settings.map(name => env[name])));
  if (goenv && existsSync(goenv)) hash.update(readFileSync(goenv));
  const sources = new Set([...files, goLauncher(root, env.PATH ?? process.env.PATH)]);
  for (const dir of directories) {
    const path = resolve(root, dir);
    if (!existsSync(path)) return;
    for (const file of readdirSync(path).sort()) {
      if (/\.(go|s|syso)$/.test(file) && !file.endsWith("_test.go")) sources.add(dir + "/" + file);
    }
  }
  for (const file of sources) {
    const path = resolve(root, file);
    if (!existsSync(path)) return;
    hash.update(JSON.stringify(file)).update(sha(readFileSync(path)));
  }
  return hash.digest("hex");
}

export function productKey(dir) {
  const files = productNames.map(name => resolve(dir, name));
  if (files.every(file => existsSync(file))) return sha(files.map(file => sha(readFileSync(file))).join(""));
}

function cachedPake(cache, stamp) {
  if (!existsSync(stamp)) return;
  try {
    const saved = JSON.parse(readFileSync(stamp, "utf8"));
    if (saved.key && saved.products && saved.key === pakeKey(server, saved.inputs) && saved.products === productKey(cache)) return saved;
  } catch (error) {
    if (!(error instanceof SyntaxError || error instanceof TypeError)) throw error;
  }
}

export function buildPake(cache) {
  const stamp = resolve(cache, "inputs.json");
  const hit = cachedPake(cache, stamp);
  if (hit) {
    if (productKey(output) !== hit.products) copyProducts(cache);
    console.log("pake: sources unchanged, client.wasm kept");
    return hit;
  }
  const { inputs, runtime, notices } = discover();
  const key = pakeKey(server, inputs);
  mkdirSync(cache, { recursive: true });
  go("build", ...flags, "-o", resolve(cache, productNames[0]), target);
  copyFileSync(runtime, resolve(cache, productNames[1]));
  chmodSync(resolve(cache, productNames[1]), 0o644);
  writeFileSync(resolve(cache, productNames[2]), notices);
  if (!key || key !== pakeKey(server, inputs)) throw new Error("Login client inputs changed during compilation");
  const saved = { key, inputs, products: productKey(cache) };
  writeFileSync(stamp, JSON.stringify(saved));
  copyProducts(cache);
  return saved;
}

function copyProducts(cache) {
  mkdirSync(output, { recursive: true });
  for (const name of productNames) copyFileSync(resolve(cache, name), resolve(output, name));
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  buildPake(resolve(server, "../web/node_modules/.cache/pake"));
}
