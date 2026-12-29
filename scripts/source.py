#!/usr/bin/env python3
"""Install, upgrade or roll back a local single-binary Persona hub from source."""
import argparse
import datetime
import fcntl
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

from deploy import release_report
from deploy.release_gc import digest
from persona_identity import data_dir, service_environment

ROOT = Path(__file__).resolve().parents[1]


def build(work, commit):
    """Build only the local platform, from the captured commit without checkout leftovers."""
    source = work / "source"
    subprocess.run(["git", "clone", "--quiet", "--local", "--no-checkout", ROOT, source], check=True)
    subprocess.run(["git", "checkout", "--quiet", "--detach", commit], cwd=source, check=True)
    web, server = source / "web", source / "server"
    subprocess.run(["npm", "ci", "--no-audit", "--no-fund"], cwd=web, check=True)
    subprocess.run(["npm", "run", "build"], cwd=web, check=True)
    dist = server / "internal/hub/webdist"
    shutil.copytree(web / "dist", dist, dirs_exist_ok=True)
    subprocess.run(["go", "run", "./internal/webasset/precompress", dist], cwd=server, check=True)
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%d%H%M")
    version = f"source-{commit}-{stamp}"
    flags = f"-s -w -X main.version={version} -X main.commit={commit} -X main.build={stamp}"
    program = work / "personad"
    subprocess.run(["go", "build", "-trimpath", "-tags", (server / "build-tags.txt").read_text().strip(),
                    "-ldflags", flags, "-o", program, "./cmd/personad"], cwd=server, check=True)
    return program, version


def verify(config, version):
    answer = json.loads(release_report.ask(config, "/api/v1/health"))
    if not answer.get("ok") or answer.get("version") != version:
        raise RuntimeError(f"the hub did not confirm {version}")


def version_of(program):
    return subprocess.check_output([program, "version"], text=True).strip()


def activate(root, candidate, version, work):
    """The edge owns handover. Keep the exact predecessor for a failed switch or a later rollback."""
    current = root / "bin/personad"
    config = json.loads((root / "hub.json").read_text())
    before = version_of(current)
    verify(config, before)
    subprocess.run([current, "hub", "switch", "--status"], check=True)
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%S%fZ")
    for part, path in release_report.databases(root, config):
        snapshot = root / "db-backups" / f"{part}-before-source-{stamp}.sqlite.zst"
        subprocess.run([candidate, "backup", "sqlite", "--part", part, "--source", path,
                        "--output", snapshot], check=True)

    # Keep the previous executable at a stable path even if the caller exits mid-switch.
    previous = root / "bin/personad.prev"
    os.link(current, work / "before")
    os.replace(work / "before", previous)
    record = {"sha256": digest(previous), "successor": digest(candidate)}
    (work / "receipt").write_text(json.dumps(record))
    os.replace(work / "receipt", root / "releases/hub/source-previous.json")
    os.replace(candidate, current)
    switched = False
    try:
        subprocess.run([current, "hub", "switch", "--binary", current, "--prev", previous], check=True)
        switched = True
        verify(config, version)
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError):
        os.replace(previous, current)
        if switched:
            subprocess.run([current, "hub", "switch", "--binary", current], check=True)
        verify(config, before)
        raise


def source(action, root):
    current = root / "bin/personad"
    previous = root / "bin/personad.prev"
    if current.is_symlink() or any((root / name).exists() for name in ("bin/persona-hub", "bin/persona-manager", "web/index.html")):
        raise RuntimeError("use the publisher of this split or externally managed installation")
    if action == "install" and (current.exists() or (root / "hub.json").exists()):
        raise RuntimeError("hub already installed, use upgrade")
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    release = root / "releases/hub"
    release.mkdir(parents=True, exist_ok=True)
    with (release / ".publish.lock").open("a") as lock, tempfile.TemporaryDirectory(dir=release) as folder:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        work = Path(folder)
        receipt = release / "source-previous.json"
        if action == "rollback":
            saved = json.loads(receipt.read_text())
            if digest(previous) != saved["sha256"] or digest(current) != saved["successor"]:
                raise RuntimeError("rollback does not match the installed programs")
            candidate = work / "personad"
            os.link(previous, candidate)
            version = version_of(candidate)
        else:
            commit = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
            candidate, version = build(work, commit)
            if version_of(candidate) != version:
                raise RuntimeError("the staged program does not match the source build")
        if action == "install":
            subprocess.run([candidate, "hub", "setup"], check=True)
            verify(json.loads((root / "hub.json").read_text()), version)
            if digest(current) != digest(candidate):
                raise RuntimeError("the installed program differs from the build")
        else:
            activate(root, candidate, version, work)
        print(f"Hub running {version}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("install", "upgrade", "rollback"))
    args = parser.parse_args()
    root = Path(data_dir(environment=service_environment(role="hub")))
    os.environ["PERSONA_HOME"] = str(root)
    source(args.action, root)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        sys.exit(f"source: {error}")
