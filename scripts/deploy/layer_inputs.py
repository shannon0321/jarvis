#!/usr/bin/env python3
"""Fingerprint production inputs at a Git revision, independent of its commit and checkout.

    python3 scripts/deploy/layer_inputs.py --rev HEAD --platform linux-amd64 [--base REV]
"""
import argparse
import hashlib
import json
import os
from contextlib import contextmanager
from functools import lru_cache
from pathlib import Path
import re
import subprocess
import tempfile

POLICY = "scripts/deploy/source-policy.json"
PLATFORMS = ("linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64")
LAYERS = {"web": "web", "hub": "server", "manager": "server", "personad": "server", "node": "node", "link": "node"}
GO_FILES = ("GoFiles", "CgoFiles", "CFiles", "CXXFiles", "MFiles", "HFiles", "FFiles",
            "SFiles", "SwigFiles", "SwigCXXFiles", "SysoFiles", "EmbedFiles")
TEST_FILE = re.compile(r"\.(?:test|spec|bench)\.[cm]?[jt]sx?$")


def git(repo, *args):
    return subprocess.check_output(["git", *args], cwd=repo, text=True)


def tree_id(repo, rev):
    return git(repo, "rev-parse", "--verify", "--end-of-options", f"{rev}^{{tree}}").strip()


def blobs(repo, tree):
    entries = {}
    for item in git(repo, "ls-tree", "-rz", tree).split("\0"):
        if item:
            header, path = item.split("\t", 1)
            mode, kind, oid = header.split()
            if kind == "blob":
                entries[path] = (mode, oid)
    return entries


@contextmanager
def go_snapshot(repo, tree):
    """Materialize only tracked module files, without moving HEAD or using the caller's index."""
    with tempfile.TemporaryDirectory() as tmp:
        paths = git(repo, "ls-tree", "--name-only", tree, "--", "server", "sdk/go").splitlines()
        subprocess.run(["git", "--work-tree=" + tmp, "restore", "--source=" + tree, "--worktree", "--", *paths],
                       cwd=repo, env=dict(os.environ, GIT_INDEX_FILE=tmp + "/index"), check=True)
        yield Path(tmp) / "server"


def go_list(server, *flags, **env):
    """Decode the stream of complete package records. A broken graph must fail selection."""
    raw = subprocess.check_output(["go", "list", "-mod=readonly", "-deps", *flags], cwd=server,
                                  env=dict(os.environ, GOWORK="off", **env), text=True)
    decoder = json.JSONDecoder()
    start = 0
    while start < len(raw):
        package, start = decoder.raw_decode(raw, start)
        yield package
        start += 1  # go list terminates each object with LF


def web_input(name):
    if name.startswith("schema/") or name in ("spec/desktop-bridge.d.ts", "scripts/gen/extension_schema.py"):
        return True
    if not name.startswith("web/") or TEST_FILE.search(name):
        return False
    return not (name.startswith(("web/e2e/", "web/testdata/", "web/src/test-support/")) or
                name in ("web/tsconfig.test.json", "web/test-scheduling.ts", "web/src/i18n/test-setup.ts",
                         "web/src/screen/tiers/fixtures.ts", "web/src/screen/video-test-helpers.ts",
                         "web/scripts/pake-client-test.mjs", "web/eslint.config.mjs", "web/knip.json"))


def production_files(server, platform, tags):
    wasm = platform == "js-wasm"
    targets = {"password-wasm": "web"} if wasm else {
        (role if role == "personad" else "persona-" + role): role for role in LAYERS if role != "web"
    }
    goos, arch = platform.split("-")
    packages = go_list(server, *([] if wasm else ["-tags", tags]), "-json",
                       *("./cmd/" + cmd for cmd in targets), CGO_ENABLED="0", GOOS=goos, GOARCH=arch, GOFLAGS="")
    local = {}
    commands = {}
    for pkg in packages:
        directory = Path(pkg["Dir"])
        if not directory.is_relative_to(server.parent):
            continue
        rel = directory.relative_to(server.parent).as_posix()
        local[pkg["ImportPath"]] = {rel + "/" + file for key in GO_FILES for file in pkg.get(key, [])}
        if rel.startswith("server/cmd/") and directory.name in targets:
            commands[targets[directory.name]] = pkg
    for role in targets.values():
        cmd = commands[role]
        yield role, set().union(*(local[p] for p in [cmd["ImportPath"], *cmd["Deps"]] if p in local))


def digest(value):
    return hashlib.sha256(json.dumps(value, ensure_ascii=False, separators=(",", ":")).encode()).hexdigest()


@lru_cache(maxsize=8)
def role_keys(repo, tree, platforms):
    entries = blobs(repo, tree)
    # The initial publisher base can predate the policy file.
    policy = json.loads(git(repo, "show", f"{tree}:{POLICY}")) if POLICY in entries else {"format": 1, "classifier": 1}
    if policy["format"] != 1 or policy["classifier"] != 1:
        raise ValueError("unsupported source policy")
    schema = {}
    for name in entries:
        if name.startswith("schema/wire/") and name.endswith(".schema.json"):
            out = json.loads(git(repo, "show", f"{tree}:{name}"))["x-out"]
            if "go" in out:
                schema[out["go"]] = name

    with go_snapshot(repo, tree) as server:
        tags = (server / "build-tags.txt").read_text().strip()

        def key(role, files, platform, flags):
            files.update(("server/go.mod", "server/go.sum"))
            if any(p.startswith("sdk/go/") for p in files):
                files.update(p for p in ("sdk/go/go.mod", "sdk/go/go.sum") if p in entries)
            if "sdk/go/wire/wire_gen.go" in files:
                files.update(p for p in entries if p.startswith("schema/extension/") and p.endswith(".schema.json"))
            files.update(schema[p] for p in schema.keys() & files)
            if any(p.startswith("schema/") for p in files):
                files.add("scripts/gen/extension_schema.py")
            inputs = [(path, *entries[path]) for path in sorted(files)]
            return digest([policy["classifier"], role, platform, flags, inputs])

        _, wasm = next(production_files(server, "js-wasm", ""))
        wasm.update(p for p in entries if web_input(p))
        web = key("web", wasm, "js-wasm", ["-trimpath", "-buildvcs=false", "-s -w", "build:release"])
        result = {}
        for platform in platforms:
            keys = {"web": web}
            for role, files in production_files(server, platform, tags):
                files.add("server/build-tags.txt")
                keys[role] = key(role, files, platform, [tags, "CGO_ENABLED=0", "-trimpath", "-mod=readonly", "-s -w"])
            result[platform] = keys
        return result


def compute_role_keys(repo_dir, rev, platform):
    """Return production input keys for a platform such as linux-amd64."""
    repo = Path(repo_dir).resolve()
    return role_keys(repo, tree_id(repo, rev), (platform,))[platform].copy()


def input_report(repo_dir, rev, base=None, platforms=PLATFORMS):
    """Pin each requested revision once for both the role map and the endpoint comparison."""
    repo = Path(repo_dir).resolve()
    after = role_keys(repo, tree_id(repo, rev), platforms)
    report = {"targets": after}
    if base is not None:
        before = after if base == rev else role_keys(repo, tree_id(repo, base), platforms)
        report["changed_layers"] = sorted({
            layer for target in platforms for role, layer in LAYERS.items()
            if before[target][role] != after[target][role]
        })
    return report


def changed_layers(repo_dir, base, rev, platform=None):
    """Compare both endpoints, including files no longer selected or present at rev."""
    return input_report(repo_dir, rev, base, (platform,) if platform else PLATFORMS)["changed_layers"]


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", default=".")
    parser.add_argument("--rev", default="HEAD")
    parser.add_argument("--platform", required=True, choices=PLATFORMS)
    parser.add_argument("--base")
    args = parser.parse_args()
    report = input_report(args.repo, args.rev, args.base, (args.platform,))
    keys = report["targets"][args.platform]
    if args.base:
        keys = {"keys": keys, "changed_layers": report["changed_layers"]}
    print(json.dumps(keys, sort_keys=True))
