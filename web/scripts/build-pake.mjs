// Compile the same pinned RFC 9807 implementation used by the hub for the browser.
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { mkdirSync, copyFileSync, chmodSync, existsSync, rmSync, readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath, pathToFileURL } from "node:url";
import { dirname, resolve } from "node:path";
import { goLicensePath } from "./go-license.mjs";

const server = fileURLToPath(new URL("../../server/", import.meta.url));
const output = fileURLToPath(new URL("../public/pake/", import.meta.url));
const wasm = { ...process.env, GOOS: "js", GOARCH: "wasm" };
const go = (...args) => execFileSync("go", args, { cwd: server, env: wasm, encoding: "utf8" }).trim();
const flags = ["-trimpath", "-buildvcs=false", "-ldflags=-s -w"];
const target = "./cmd/password-wasm";
const stamp = fileURLToPath(new URL("../node_modules/.cache/pake/inputs.sha256", import.meta.url));
export const productNames = ["client.wasm", "wasm_exec.js", "THIRD_PARTY_NOTICES.txt"];
const products = productNames.map(name => resolve(output, name));

// Go's package IDs cover the selected sources, embedded files and compiler inputs across worktrees.
// The login client is independent of the server commit. Keep its link flags identical for list and build.
export function pakeInputs() {
  const [goroot, ...toolchain] = go("env", "GOROOT", "GOVERSION", "GOFLAGS", "GOWASM", "GOEXPERIMENT").split("\n");
  const runtime = resolve(goroot, "lib/wasm/wasm_exec.js");
  const packages = go("list", "-deps", "-export", ...flags, "-f",
    "{{.ImportPath}}\t{{.BuildID}}{{if and .Module (not .Module.Main)}}\t{{.Module.Path}} {{.Module.Version}}\t{{.Module.Dir}}{{end}}", target);
  const licenses = new Map();
  const hash = createHash("sha256").update(JSON.stringify([flags, toolchain]));
  for (const line of packages.split("\n")) {
    const [name, id, module, directory] = line.split("\t");
    hash.update(JSON.stringify([name, id]));
    if (module && !licenses.has(module)) licenses.set(module, readFileSync(resolve(directory, "LICENSE"), "utf8"));
  }
  licenses.set(`Go runtime and standard library (${toolchain[0]})`, readFileSync(goLicensePath(goroot), "utf8"));
  const notices = "Persona password login WebAssembly client\n\n" +
    [...licenses].sort(([a], [b]) => a.localeCompare(b)).map(([name, license]) => `${name}\n${"=".repeat(name.length)}\n\n${license.trim()}\n`).join("\n");
  for (const file of ["go.mod", "go.sum", fileURLToPath(import.meta.url), runtime]) {
    hash.update(createHash("sha256").update(readFileSync(resolve(server, file))).digest());
  }
  return { key: hash.update(notices).digest("hex"), runtime, notices };
}

function receipt(key, dir) {
  return [key, ...productNames.map(name => createHash("sha256").update(readFileSync(resolve(dir, name))).digest("hex"))].join("\n");
}

export function matchesPake(key, dir) {
  return existsSync(stamp) && productNames.every(name => existsSync(resolve(dir, name))) &&
    readFileSync(stamp, "utf8") === receipt(key, dir);
}

function build() {
  const { key, runtime, notices } = pakeInputs();
  if (matchesPake(key, output)) {
    console.log("pake: sources unchanged, client.wasm kept");
    return;
  }
  mkdirSync(output, { recursive: true });
  execFileSync("go", ["build", ...flags, "-o", products[0], target], { cwd: server, env: wasm, stdio: "inherit" });
  rmSync(products[1], { force: true });
  copyFileSync(runtime, products[1]);
  chmodSync(products[1], 0o644);
  writeFileSync(products[2], notices);
  mkdirSync(dirname(stamp), { recursive: true });
  writeFileSync(stamp, receipt(key, output));
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) build();
