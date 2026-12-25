// Compile the same pinned RFC 9807 implementation used by the hub for the browser.
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { mkdirSync, copyFileSync, chmodSync, existsSync, rmSync, readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join, relative, resolve } from "node:path";
import { goLicensePath } from "./go-license.mjs";

const server = fileURLToPath(new URL("../../server/", import.meta.url));
const output = fileURLToPath(new URL("../public/pake/", import.meta.url));
const wasm = { ...process.env, GOOS: "js", GOARCH: "wasm" };
const [goroot, toolchain] = execFileSync("go", ["env", "GOROOT", "GOVERSION"], { cwd: server, encoding: "utf8" }).trim().split("\n");

// Skip the build when nothing it reads has changed since the last one: the toolchain, go.mod and go.sum, these scripts,
// every file of the compiled packages that live in this checkout (the main module, local replacements) and the version
// of each module-cache package, whose content go.sum pins. The hash is kept outside public/, which the web build ships.
const stamp = fileURLToPath(new URL("../node_modules/.cache/pake/inputs.sha256", import.meta.url));
const products = ["client.wasm", "wasm_exec.js", "THIRD_PARTY_NOTICES.txt"].map((name) => resolve(output, name));
const hash = createHash("sha256").update(`${toolchain}\n`);
const hashFile = (file) => hash.update(`${relative(server, file)}\n`).update(readFileSync(file));
[resolve(server, "go.mod"), resolve(server, "go.sum"), fileURLToPath(import.meta.url), fileURLToPath(new URL("./go-license.mjs", import.meta.url))].forEach(hashFile);
const packages = execFileSync("go", ["list", "-deps", "-f",
  "{{if not .Standard}}{{$m := .Module}}{{with $m.Replace}}{{$m = .}}{{end}}{{.Dir}}\t{{$m.Path}}@{{$m.Version}}{{end}}", "./cmd/password-wasm"], {
  cwd: server, env: wasm, encoding: "utf8",
}).trim().split("\n").filter(Boolean).sort();
for (const line of packages) {
  const [directory, module] = line.split("\t");
  if (!module.endsWith("@")) {
    hash.update(`${module}\n`);
    continue;
  }
  for (const name of readdirSync(directory).sort()) {
    const file = join(directory, name);
    if (!name.endsWith("_test.go") && statSync(file).isFile()) hashFile(file);
  }
}
const inputs = hash.digest("hex");
if (products.every((file) => existsSync(file)) && existsSync(stamp) && readFileSync(stamp, "utf8").trim() === inputs) {
  console.log("pake: sources unchanged, client.wasm kept");
  process.exit(0);
}
rmSync(stamp, { force: true }); // a build that stops half way must not leave a matching hash behind

mkdirSync(output, { recursive: true });
execFileSync("go", ["build", "-trimpath", "-ldflags=-s -w", "-o", resolve(output, "client.wasm"), "./cmd/password-wasm"], {
  cwd: server, env: wasm, stdio: "inherit",
});
const runtime = resolve(output, "wasm_exec.js");
rmSync(runtime, { force: true }); // Go module-cache files may be read-only, including a previous copy.
copyFileSync(resolve(goroot, "lib/wasm/wasm_exec.js"), runtime);
chmodSync(runtime, 0o644);

// Ship the exact licenses of the Go runtime and all modules compiled into the WASM client.
const dependencies = execFileSync("go", ["list", "-deps", "-f",
  "{{if and .Module (not .Module.Main)}}{{.Module.Path}}\t{{.Module.Version}}\t{{.Module.Dir}}{{end}}", "./cmd/password-wasm"], {
  cwd: server, env: wasm, encoding: "utf8",
}).trim().split("\n").filter(Boolean);
const licenses = new Map();
for (const dependency of dependencies) {
  const [name, version, directory] = dependency.split("\t");
  licenses.set(`${name} ${version}`, readFileSync(resolve(directory, "LICENSE"), "utf8"));
}
licenses.set(`Go runtime and standard library (${toolchain})`, readFileSync(goLicensePath(goroot), "utf8"));
writeFileSync(resolve(output, "THIRD_PARTY_NOTICES.txt"), "Persona password login WebAssembly client\n\n" +
  [...licenses].sort(([a], [b]) => a.localeCompare(b)).map(([name, license]) => `${name}\n${"=".repeat(name.length)}\n\n${license.trim()}\n`).join("\n"));
mkdirSync(dirname(stamp), { recursive: true });
writeFileSync(stamp, `${inputs}\n`);
