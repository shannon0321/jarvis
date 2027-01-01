#!/usr/bin/env python3
"""Install, upgrade or roll back a local Persona installation from source."""
import argparse
import datetime
import fcntl
import json
import os
from pathlib import Path
import plistlib
import platform
import re
import subprocess
import sys
import tempfile
import time
from typing import NamedTuple

sys.path.insert(0, str(Path(__file__).resolve().parent))
from deploy import publish_web, release_report, source_update as update  # noqa: E402
from deploy.release_gc import digest, finish_backup  # noqa: E402
import persona_identity as identity  # noqa: E402

ROOT = Path(__file__).resolve().parents[1]


class Service(NamedTuple):
    environment: dict
    program: str


def service_program(part, argv):
    if not argv:
        return ""
    program = Path(argv[0]).name
    # Match hub-systemd.sh's refusal of a wrapped split Hub without executing the wrapper.
    if part == "hub" and program != "persona-hub" and any(
            re.search(r"""(^|[\s/"'=])persona-hub($|[\s"';])""", arg) for arg in argv[1:]):
        raise RuntimeError("split program ownership changed")
    return program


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
                env, start = identity.unit_profile(unit, str(home), keys)
                words = identity._unit_words(start.lstrip("-@:+!"))
                profiles.append(Service(env, service_program(part, words)))
        for name in labels:
            plist = agents / (name + ".plist")
            if plist.exists():
                job = plistlib.loads(plist.read_bytes())
                env = job.get("EnvironmentVariables", {})
                argv = job.get("ProgramArguments", [])
                if job.get("Program"):
                    argv = [job["Program"], *argv[1:]]
                profiles.append(Service({k: env[k] for k in keys if k in env}, service_program(part, argv)))
        if len(profiles) > 1:
            raise RuntimeError(f"multiple {part} services installed")
        if profiles:
            found[part] = profiles[0]
    return found


def profile(home, env, installed):
    selected = env if any(k in env for k in identity.HOME_KEYS) else service_environment(installed, "hub")
    root = Path(identity.data_dir(home, selected)).resolve()
    for service in installed.values():
        if Path(identity.data_dir(home, service.environment)).resolve() != root:
            raise RuntimeError("another profile owns this account's services")
    return root


def service_environment(installed, part):
    service = installed.get(part, installed.get("hub"))
    return service.environment if service else {}


def config(root, installed):
    settings = json.loads((root / "hub.json").read_text())
    listen = identity.env_value("LISTEN", service_environment(installed, "hub"))
    if listen:
        settings["listen"] = listen
    return settings


def live(root, installed):
    settings = config(root, installed)
    paths = {}
    for part, path in release_report.databases(root, settings):
        directory = identity.env_value("DATABASE_DIR", service_environment(installed, part))
        if directory:
            if not Path(directory).is_absolute():
                raise RuntimeError("service database directory must be absolute")
            path = Path(directory) / path.name
        paths[part] = path
    return update.Live(root, settings, paths)


def snapshot(executor, target):
    """Snapshot both owners before opening a build that adds a migration."""
    current = update.database_versions(executor.live.databases)
    update.require_schema(current, target["min_schema_version"])
    migrations = ROOT / "server/internal/db/migrations"
    if not any(int(file.name.partition("_")[0]) > current[part]
               for part in current for file in (migrations / part).glob("*.sql")):
        return
    candidate = executor.stored(target["roles"]["hub"])
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%S%fZ")
    for part, path in executor.live.databases.items():
        output = executor.root / "db-backups" / f"{part}-before-source-{stamp}.sqlite.zst"
        subprocess.run([candidate, "backup", "sqlite", "--part", part, "--source", path,
                        "--output", output], check=True)


def install(executor, installed, host):
    root, state = executor.root, executor.state
    current, web = root / "bin/personad", root / "web"
    pending = state.get("pending")
    if state.get("active") or not pending and (installed or current.exists() or (root / "hub.json").exists()):
        raise RuntimeError("hub already installed, use upgrade")
    if not pending:
        if web.is_symlink() or web.exists() and any(web.iterdir()):
            raise RuntimeError("unmanaged web content")
        target = executor.stage(ROOT, update.source_revision(ROOT, host),
                                {"hub": "personad", "node": "persona-node", "web": "web"})
        state["pending"] = {"phase": "installing", "candidate": target}
        update.save(executor.receipt, state)
    target = state["pending"]["candidate"]
    executor.verify(target)
    program = target["roles"]["hub"]
    update.check_target(target, refresh=True)
    if current.exists() and digest(current) != program["file_sha256"]:
        raise RuntimeError("another installation owns this program")
    if "node" in target["roles"]:
        node = target["roles"]["node"]
        sibling = root / node["path"]
        sibling.parent.mkdir(exist_ok=True)
        if sibling.exists():
            if digest(sibling) != node["file_sha256"]:
                raise RuntimeError("another installation owns this node")
        else:
            os.link(executor.stored(node), sibling)
    with tempfile.TemporaryDirectory(dir=executor.releases) as work:
        staged = Path(work) / "web"
        publish_web.prepare(web, executor.stored(target["roles"]["web"]), staged, former=not target["managed"])
        if not web.exists() or not any(web.iterdir()):
            publish_web.switch(web, staged)
        executor.verify(dict(roles={"web": target["roles"]["web"]}), installed=True)
    update.check_target(target)
    subprocess.run([executor.stored(program), "hub", "setup"], check=True)
    executor.verify(target, installed=True)
    executor.live = live(root, installed)
    online, _ = executor.live.roster(time.monotonic() + 9)
    executor.live.smoke(target, dict(epoch=state["epoch"], phase="installing", machines=[m["id"] for m in online]),
                        time.monotonic() + 9)
    update.save(executor.receipt, dict(epoch=state["epoch"], active=target))


def apply(action, executor, installed):
    host = platform.system().lower() + "-" + {"x86_64": "amd64", "aarch64": "arm64"}.get(
        platform.machine(), platform.machine())
    state, root = executor.state, executor.root
    if action != "install":
        executor.live = live(root, installed)
    executor.adopt_single(host)
    if action == "install":
        install(executor, installed, host)
        return
    if state.get("pending"):
        if not state.get("active"):
            raise RuntimeError("complete the source installation first")
        executor.recover()
    if state.get("migration"):
        executor.finish_migration()
        raise RuntimeError("interrupted source migration reconciled; inspect the serving generation")
    if action == "rollback":
        if not state.get("previous"):
            raise RuntimeError("no verified predecessor")
        if "return_peers" in state["previous"]:
            executor.publish(state["previous"], rollback=True)
        else:
            executor.activate(state["previous"], rollback=True)
        return
    revision = update.source_revision(ROOT, host)
    executor.adopt_programs({part: service.program for part, service in installed.items()}, revision)
    active = state["active"]
    if active["platform"] != host:
        raise RuntimeError("source platform differs from installed programs")
    names = {role: Path(record["path"]).name for role, record in active["roles"].items()}
    executor.verify(active, installed=True)
    if action == "prepare-web":
        names = {"web": "web"}
    target = executor.stage(ROOT, revision, names)
    if action == "prepare":
        executor.preflight_publish(target)
        executor.stage_packages(ROOT, target)
    elif action == "upgrade":
        platforms = target["packages"].keys() | executor.live.fleet_platforms()
        if platforms:
            executor.stage_packages(ROOT, target, platforms)
    if target["roles"]["hub"] != active["roles"]["hub"] or target["roles"].get("manager") != active["roles"].get("manager"):
        snapshot(executor, target)
    if action in ("prepare", "prepare-web"):
        update.check_target(target, refresh=True)
        update.save(Path(os.environ["PERSONA_DEPLOY_RECEIPT"]).with_suffix(".source"), target)
        return
    executor.activate(target)


def source(action, root, installed):
    releases = root / "releases/hub"
    releases.mkdir(mode=0o700, parents=True, exist_ok=True)
    if action in ("prepare", "prepare-web", "publish", "revert"):
        if os.environ.get("PERSONA_OPERATION_DEPLOY_LOCKED") != "1":
            raise RuntimeError("publisher lock required")
        executor = update.Executor(root, live(root, installed))
        if action == "publish":
            target = json.loads(Path(os.environ["PERSONA_DEPLOY_RECEIPT"]).with_suffix(".source").read_bytes())
            if update.git(ROOT, "rev-parse", "HEAD^{tree}") != target["tree"]:
                raise RuntimeError("source changed after publication")
            executor.publish(target)
        else:
            apply("rollback" if action == "revert" else action, executor, installed)
        return
    with (releases / ".publish.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        executor = update.Executor(root, None)
        apply(action, executor, installed)
        if action == "upgrade":
            active = executor.state["active"]
            finish_backup(root, lock, f"source {active['commit']} {active['tree']}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("install", "upgrade", "rollback", "prepare", "prepare-web", "publish", "revert"))
    args = parser.parse_args()
    home = Path.home()
    config = Path(os.environ.get("XDG_CONFIG_HOME") or home / ".config")
    installed = services(home, config)
    root = profile(home, os.environ, installed)
    os.environ["PERSONA_HOME"] = str(root)
    source(args.action, root, installed)
    print(f"source: {args.action} complete")


if __name__ == "__main__":
    try:
        main()
    except BlockingIOError:
        sys.exit(75)
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as error:
        sys.exit(f"source: {error}")
