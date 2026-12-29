#!/usr/bin/env python3
"""Install, upgrade or roll back a local single-binary Persona hub from source."""
import argparse
import datetime
import fcntl
import json
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess
import sys
import tempfile

from deploy import publish_web, release_report
from deploy.release_gc import digest
import persona_identity as identity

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


def services(home, config):
    """Read the installed user services independently of the caller's requested home."""
    units = config / "systemd/user"
    agents = home / "Library/LaunchAgents"
    keys = (*identity.HOME_KEYS, "PERSONA_DATABASE_DIR", identity.LEGACY_PREFIX + "DATABASE_DIR",
            "PERSONA_LISTEN", identity.LEGACY_PREFIX + "LISTEN")
    found = {}
    for part, names, labels in (
        ("hub", identity.SERVICE_NAMES["hub"], identity.LAUNCH_LABELS["hub"]),
        ("manager", ("persona-manager-assistant", identity.FORMER_NAME + "-manager-assistant"),
         ("com.persona.manager.assistant", "com." + identity.FORMER_NAME + ".manager.assistant")),
    ):
        profiles = []
        for name in names:
            unit = units / (name + ".service")
            if unit.exists() or unit.with_name(unit.name + ".d").exists():
                profiles.append(identity._unit_environment(unit, str(home), keys))
        for name in labels:
            plist = agents / (name + ".plist")
            if plist.exists():
                env = plistlib.loads(plist.read_bytes()).get("EnvironmentVariables", {})
                profiles.append({k: env[k] for k in keys if k in env})
        if len(profiles) > 1:
            raise RuntimeError(f"multiple {part} services installed")
        if profiles:
            found[part] = profiles[0]
    return found


def profile(home, env, installed):
    selected = env if any(k in env for k in identity.HOME_KEYS) else installed.get("hub", {})
    root = Path(identity.data_dir(home, selected)).resolve()
    for service in installed.values():
        if Path(identity.data_dir(home, service)).resolve() != root:
            raise RuntimeError("another profile owns this account's services")
    return root


def stage(work, commit, releases):
    program, version = build(work, commit)
    if version_of(program) != version:
        raise RuntimeError("the staged program does not match the source build")
    key = digest(program)
    # Only hashed assets are served from disk. The shell always comes from the running program.
    dist = work / "source/web/dist"
    package = work / "package"
    for name in publish_web.manifest_assets(dist):
        target = package / "web" / name
        target.parent.mkdir(parents=True, exist_ok=True)
        os.link(dist / name, target)
    program.replace(package / "personad")
    if not (releases / key).exists():
        package.rename(releases / key)
    return key


def save(path, state):
    temporary = path.with_suffix(".new")
    temporary.write_text(json.dumps(state))
    temporary.replace(path)


def program(releases, key):
    path = releases / key / "personad"
    if digest(path) != key:
        raise RuntimeError("source program failed digest verification")
    return path


def replace(binary, target, work):
    if binary.samefile(target):
        return
    os.link(binary, work / "link")
    os.replace(work / "link", target)


def switch(current, back):
    subprocess.run([current, "hub", "switch", "--binary", current, "--prev", back], check=True)


def config(root, installed):
    settings = json.loads((root / "hub.json").read_text())
    listen = identity.env_value("LISTEN", installed.get("hub", {}))
    if listen:
        settings["listen"] = listen
    return settings


def snapshot(root, candidate, settings, installed):
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%S%fZ")
    for part, path in release_report.databases(root, settings):
        service = installed.get(part, installed.get("hub", {}))
        directory = identity.env_value("DATABASE_DIR", service)
        if directory:
            if not Path(directory).is_absolute():
                raise RuntimeError("service database directory must be absolute")
            path = Path(directory) / path.name
        output = root / "db-backups" / f"{part}-before-source-{stamp}.sqlite.zst"
        subprocess.run([candidate, "backup", "sqlite", "--part", part, "--source", path,
                        "--output", output], check=True)


def restore(current, before, work, settings, state, receipt):
    # A failed control request may still complete. Queue a switch to the
    # committed build behind it and keep both programs until confirmed.
    replace(before, current, work)
    switch(current, before)
    verify(settings, version_of(before))
    state.pop("pending")
    save(receipt, state)


def source(action, root, installed):
    releases = root / "releases/source"
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    releases.mkdir(parents=True, exist_ok=True)
    lock_path = root / "releases/hub/.publish.lock"
    lock_path.parent.mkdir(exist_ok=True)
    with lock_path.open("a") as lock, tempfile.TemporaryDirectory(dir=releases) as folder:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        apply(action, root, installed, releases, Path(folder))


def check_assets(web, managed):
    """Only the installer's inventory may be exchanged and retired."""
    if web.is_symlink() or (web.exists() and not web.is_dir()):
        raise RuntimeError("unmanaged web path")
    owned = set()
    if managed and (web / publish_web.HISTORY).is_file():
        owned.add(publish_web.HISTORY)
        owned.update(*publish_web.history(web))
    for path in web.rglob("*"):
        names = ("assets", "admin", "admin/assets") if path.is_dir() and owned else owned
        if path.is_symlink() or path.relative_to(web).as_posix() not in names:
            raise RuntimeError(f"unmanaged web content at {path}")


def apply(action, root, installed, releases, work):
    current = root / "bin/personad"
    if current.is_symlink() or any((root / name).exists() for name in ("bin/persona-hub", "bin/persona-manager")):
        raise RuntimeError("use the publisher of this split or externally managed installation")
    receipt = releases / "state.json"
    state = json.loads(receipt.read_text()) if receipt.exists() else {}
    if any(key is not None and not re.fullmatch("[0-9a-f]{64}", key) for key in state.values()):
        raise ValueError("invalid source generation")
    active, pending = state.get("active"), state.get("pending")
    web = root / "web"
    if action == "install":
        if active or (not pending and (installed or current.exists() or (root / "hub.json").exists())):
            raise RuntimeError("hub already installed, use upgrade")
    elif not active:
        raise RuntimeError("complete the source installation first")

    check_assets(web, active or pending)
    if active:
        settings = config(root, installed)
        before = program(releases, active)
        if digest(current) not in (active, pending):
            raise RuntimeError("a different program owns the installed path")
        if pending:
            restore(current, before, work, settings, state, receipt)
        verify(settings, version_of(before))
        subprocess.run([current, "hub", "switch", "--status"], check=True)

    if action == "rollback":
        key = state.get("previous")
        if not key:
            raise RuntimeError("no previous source build")
    elif not active and pending:
        key = pending  # resume setup with the original verified program
    else:
        commit = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
        key = stage(work, commit, releases)
    candidate = program(releases, key)
    version = version_of(candidate)
    if key == active:
        print(f"Hub already running {version}")
        return
    publish_web.prepare(web, candidate.parent / "web", work / "web", former=True)

    if active:
        snapshot(root, candidate, settings, installed)

    state["pending"] = key
    save(receipt, state)
    if not active:
        if current.exists() and digest(current) != key:
            raise RuntimeError("another installation owns this program")
        subprocess.run([candidate, "hub", "setup"], check=True)
        verify(config(root, installed), version)
        if digest(current) != key:
            raise RuntimeError("the installed program differs from the build")
    else:
        replace(candidate, current, work)
        try:
            switch(current, before)
            verify(settings, version)
        except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError):
            restore(current, before, work, settings, state, receipt)
            raise
    publish_web.switch(web, work / "web")
    # A file could have arrived during setup or handover. Never discard it
    # with the temporary directory.
    try:
        check_assets(work / "web", active or pending)
    except (OSError, ValueError, RuntimeError):
        publish_web.switch(web, work / "web")
        raise
    save(receipt, {"active": key, "previous": active})
    # Only retire a predecessor recorded by this installer.
    for old in {state.get("previous"), pending} - {None, key, active}:
        shutil.rmtree(releases / old)
    print(f"Hub running {version}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("install", "upgrade", "rollback"))
    args = parser.parse_args()
    home = Path.home()
    config = Path(os.environ.get("XDG_CONFIG_HOME") or home / ".config")
    installed = services(home, config)
    root = profile(home, os.environ, installed)
    os.environ["PERSONA_HOME"] = str(root)
    source(args.action, root, installed)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        sys.exit(f"source: {error}")
