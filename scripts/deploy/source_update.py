"""One local source transaction. Git identity, installed files and serving processes are independent."""
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
import signal
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.error

from . import publish_web, release_report
from .release_gc import digest

POLICY = Path("scripts/deploy/source-policy.json")
DEFAULT_POLICY = {"format": 1, "classifier": 1,
                  "min_schema_version": {"hub": 20261228130248, "manager": 20261229150924}}


def git(repo, *args):
    return subprocess.check_output(["git", *args], cwd=repo, text=True).strip()


def compute_role_keys(repo_dir, rev, platform):
    from .layer_inputs import compute_role_keys as classify
    return classify(repo_dir, rev, platform)


def source_revision(repo, platform):
    commit = git(repo, "rev-parse", "HEAD")
    tree = git(repo, "rev-parse", commit + "^{tree}")
    if git(repo, "status", "--porcelain"):
        raise RuntimeError("source checkout has uncommitted changes")
    policy = json.loads((repo / POLICY).read_bytes()) if (repo / POLICY).exists() else DEFAULT_POLICY
    if policy["format"] != 1 or policy["classifier"] != 1:
        raise ValueError("unsupported source policy")
    require_eligible(commit)
    if policy.get("require_signed_tag", False) or git(
            repo, "config", "--type=bool", "--default=false", "--get", "persona.requireSignedTag") == "true":
        signers = git(repo, "config", "--path", "--get", "gpg.ssh.allowedSignersFile")
        signed = subprocess.check_output(["sh", "scripts/test/gate_record.sh", "verify", commit, "fast", signers],
                                         cwd=repo)
        receipt = json.loads(signed)
        if receipt["tree"] != tree or receipt["gate_receipt"]["result"] != "pass":
            raise ValueError("no passing signed receipt for the selected tree")
        keys = receipt["targets"][platform]
    else:
        keys = compute_role_keys(repo, tree, platform)
    return dict(commit=commit, tree=tree, platform=platform, keys=keys,
                min_schema_version=policy["min_schema_version"])


def require_eligible(commit):
    """Use the same ancestry and repair policy as publication, without requiring a local pass."""
    repo = Path(__file__).resolve().parents[2]
    subprocess.run(["sh", "scripts/test/gate_record.sh", "check-failures", commit], cwd=repo, check=True)


@contextmanager
def budget(deadline):
    """Enforce one CLI wall-clock bound across I/O, hashing and worker joins."""
    def expired(*_):
        raise TimeoutError("source transaction deadline expired")

    old = signal.signal(signal.SIGALRM, expired)
    try:
        signal.setitimer(signal.ITIMER_REAL, remaining(deadline))
        yield
    finally:
        signal.setitimer(signal.ITIMER_REAL, 0)
        signal.signal(signal.SIGALRM, old)


def save(path, state):
    """Publish the complete journal before its corresponding side effect."""
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
        f.write(json.dumps(state, sort_keys=True).encode())
        f.flush()
        os.fsync(f.fileno())
    os.replace(f.name, path)
    fd = os.open(path.parent, os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def remaining(deadline):
    seconds = deadline - time.monotonic()
    if seconds <= 0:
        raise TimeoutError("source transaction deadline expired")
    return seconds


def edge(root, message, deadline):
    """Use the same ordered control socket for forward and strict reverse switches."""
    return control(root / "run/hub-edge.sock", message, deadline)


def control(path, message, deadline):
    with socket.socket(socket.AF_UNIX) as sock:
        sock.settimeout(remaining(deadline))
        sock.connect(str(path))
        sock.sendall(json.dumps(message).encode() + b"\n")
        with sock.makefile("rb") as stream:
            while True:
                sock.settimeout(remaining(deadline))
                answer = json.loads(stream.readline())
                if answer.get("t") != "progress":
                    if message.get("t") != "status" and not answer.get("ok"):
                        raise RuntimeError(answer.get("reason") or "manager busy")
                    return answer


def database_versions(paths):
    versions = {}
    for part, path in paths.items():
        con = sqlite3.connect(path.as_uri() + "?mode=ro", uri=True, timeout=0.25)
        try:
            version, = con.execute("SELECT max(version) FROM schema_migrations WHERE part=?", (part,)).fetchone()
            if version is None:
                raise ValueError(f"missing {part} migrations")
            versions[part] = version
        finally:
            con.close()
    return versions


def require_schema(actual, minimum):
    for part, floor in minimum.items():
        if actual.get(part, 0) < floor:
            raise ValueError(f"{part} schema is below {floor}")


def web_files(path):
    """Fingerprint one complete shell and its own assets, excluding retained tab generations."""
    if path.is_symlink() or not path.is_dir():
        raise ValueError("unmanaged web directory")
    history = publish_web.history(path)
    retained = set().union(*history[1:]) - history[0] if history else set()
    sha = hashlib.sha256()
    for item in sorted(path.rglob("*")):
        name = item.relative_to(path).as_posix()
        if item.is_symlink():
            raise ValueError("unmanaged web link")
        if item.is_dir() or name in (publish_web.HISTORY, ".web-generation.json"):
            continue
        if name not in retained and name.removesuffix(".br") not in retained:
            sha.update(name.encode() + b"\0" + digest(item).encode())
    return sha.hexdigest()


def version_of(path):
    return subprocess.check_output([path, "version"], text=True, timeout=5).strip()


def build_role(repo, folder, role, name, key, commit, update_url="", platform=None):
    if role == "web":
        web = repo / "web"
        subprocess.run(["npm", "run", "build:release"], cwd=web, check=True)
        shutil.copytree(web / "dist", folder / "web")
        return
    server = repo / "server"
    tags = (server / "build-tags.txt").read_text().strip()
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%d%H%M")
    flags = f"-s -w -X main.version={key} -X main.commit={commit} -X main.channel=release -X main.build={stamp}"
    if update_url:
        if any(c.isspace() for c in update_url):
            raise ValueError("invalid build update URL")
        flags += " -X main.updateURL=" + update_url
    env = dict(os.environ, CGO_ENABLED="0")
    if platform:
        env["GOOS"], env["GOARCH"] = platform.split("-")
    program = folder / name
    subprocess.run(["go", "build", "-trimpath", "-mod=readonly", "-tags", tags, "-ldflags", flags,
                    "-o", program, "./cmd/" + name], cwd=server, env=env, check=True)
    if not platform and version_of(program) != key:
        raise ValueError(f"{role} build identity mismatch")


def describe(folder, role, name, key, commit):
    path = folder / name
    record = dict(folder=folder.name, input_key=key, built_from=commit,
                  path="web" if role == "web" else "bin/" + name)
    if role == "web":
        record["file_sha256"] = web_files(path)
        if (path / "index.html").exists():
            if (path / publish_web.MANIFEST).is_file():
                publish_web.manifest_assets(path)
                entry = json.loads((path / publish_web.MANIFEST).read_bytes())["index.html"]["file"]
            else:
                match = re.search(rb"""<script\b[^>]*\bsrc=["']\.?/(assets/[\w.-]+\.js)["']""",
                                  (path / "index.html").read_bytes())
                if not match:
                    raise ValueError("missing predecessor web entry")
                entry = match[1].decode()
            if hasattr(publish_web, "generation_digests"):
                assets = publish_web.generation_digests(path)
                record["generation"] = assets
                asset = assets["entry"]
            else:
                asset = digest(path / entry)
            record.update(entry="/" + entry, asset_sha256=asset)
    else:
        record.update(file_sha256=digest(path), version=version_of(path))
    return record


class Live:
    """Observe one Hub through loopback with one deadline for all participating services."""

    def __init__(self, config, databases):
        self.config, self.databases = config, databases

    def read(self, path, deadline):
        body, headers = release_report.request(self.config, path, path.startswith("/api/"), min(1, remaining(deadline)))
        return (json.loads(body) if path.startswith("/api/") else body), headers

    def roster(self, deadline):
        machines, _ = self.read("/api/v1/machines", deadline)
        managers, _ = self.read("/api/v1/managers", deadline)
        manager = next((m for m in managers["managers"] if m.get("builtin")), None)
        if not manager or not manager["online"] or not manager.get("since"):
            raise RuntimeError("manager is not joined")
        online = [m for m in machines["machines"] if m["online"]]
        return online, manager

    def smoke(self, generation, pending, deadline):
        roles = generation["roles"]
        hub = roles["hub"]
        manager = roles.get("manager", hub)
        web = roles["web"]

        def serving():
            health, headers = self.read("/api/v1/health?source_probe=1", deadline)
            if not health["ok"] or health.get("commit") != hub["built_from"] or health["version"] != hub["version"]:
                raise ValueError("serving Hub identity mismatch")
            if generation.get("managed"):
                status = health.get("source_update")
                expected = dict(epoch=pending["epoch"], phase=pending["phase"], commit=generation["commit"])
                if status != expected:
                    raise ValueError("source epoch mismatch")
                require_schema({"hub": health["hub_schema"]}, {"hub": generation["min_schema_version"]["hub"]})
            if "entry" in web and headers.get("X-Persona-Build") != web["entry"]:
                raise ValueError("web build header mismatch")
            inventory = health.get("source_inventory")
            if inventory is None:
                if generation.get("managed"):
                    raise ValueError("missing live inventory")
                # A predecessor predating source probes still supplies the
                # authenticated deployment report, with actual reachability.
                report, _ = self.read("/api/v1/hub/update", deadline)
                inventory = {m["id"]: None for m in report.get("release") or [] if m["reachable"]}
            if not set(pending["machines"]).issubset(inventory):
                raise RuntimeError("waiting for fresh machine reports")
            if pending.get("local_node") and generation.get("managed"):
                if inventory.get(pending["local_node"]) != roles["node"]["version"]:
                    raise RuntimeError("waiting for serving node generation")

        def client():
            shell, _ = self.read("/", deadline)
            if "entry" in web:
                if web["entry"].encode() not in shell:
                    raise ValueError("web entry mismatch")
                data, _ = self.read(web["entry"], deadline)
                if hashlib.sha256(data).hexdigest() != web["asset_sha256"]:
                    raise ValueError("web asset mismatch")
            elif not shell:
                raise ValueError("empty embedded shell")

        def membership():
            online, joined = self.roster(deadline)
            if not set(pending["machines"]).issubset(m["id"] for m in online) or joined["version"] != manager["version"]:
                raise RuntimeError("waiting for manager and frozen fleet")
            if pending.get("local_node"):
                if not any(m["id"] == pending["local_node"] and m.get("node_version") == roles["node"]["version"]
                           for m in online):
                    raise RuntimeError("waiting for local node")
            if joined["since"] == pending.get("rejoin_after"):
                raise RuntimeError("waiting for a fresh manager join")

        def core():
            body, _ = self.read("/api/v1/assistant", deadline)
            if not isinstance(body, dict) or "error" in body:
                raise ValueError("invalid assistant response")

        def observe(probe):
            while True:
                try:
                    return probe()
                except urllib.error.HTTPError as error:
                    if error.code not in (502, 503, 504):
                        raise
                except (RuntimeError, OSError):
                    pass
                time.sleep(min(0.1, remaining(deadline)))

        def schema():
            require_schema(database_versions(self.databases), generation["min_schema_version"])

        pool = ThreadPoolExecutor(max_workers=4)
        try:
            checks = [pool.submit(schema), pool.submit(observe, client)]
            # A predecessor can still answer while the watcher drains.
            # Only the successor's join authorizes its inventory and API proof.
            pool.submit(observe, membership).result(timeout=remaining(deadline))
            checks.extend(pool.submit(observe, check) for check in (serving, core))
            for check in checks:
                check.result(timeout=remaining(deadline))
        finally:
            pool.shutdown(wait=False, cancel_futures=True)
        remaining(deadline)


class Executor:
    def __init__(self, root, live):
        self.root, self.live = root, live
        self.releases = root / "releases/hub"
        self.receipt = self.releases / "source-state.json"
        self.state = json.loads(self.receipt.read_bytes()) if self.receipt.exists() else {"epoch": 0}

    def stored(self, record):
        return self.releases / record["folder"] / Path(record["path"]).name

    def verify(self, generation, installed=False):
        for role, record in generation["roles"].items():
            path = self.root / record["path"] if installed else self.stored(record)
            if role == "web" and not path.exists() and "entry" not in record:
                continue
            actual = web_files(path) if role == "web" else digest(path)
            if actual != record["file_sha256"]:
                raise ValueError(f"unmanaged {role} content or corrupt generation")

    def adopt_single(self, host):
        """Import the pre-layer single-binary installer's verified generation pair."""
        legacy = self.root / "releases/source"
        if self.receipt.exists() or not (legacy / "state.json").is_file() or (self.root / "bin/persona-hub").exists():
            return
        prior = json.loads((legacy / "state.json").read_bytes())
        if prior.get("active"):
            if self.live is None:
                raise RuntimeError("hub already installed, use upgrade")
            if digest(self.root / "bin/personad") not in (prior["active"], prior.get("pending")):
                return  # another publisher has since taken ownership

        def generation(key):
            if not re.fullmatch("[a-f0-9]{64}", key) or digest(legacy / key / "personad") != key:
                raise ValueError("legacy program digest mismatch")
            match = re.fullmatch("source-([0-9a-f]{40})-[0-9]+", version_of(legacy / key / "personad"))
            if not match:
                raise ValueError("legacy source identity mismatch")
            commit = match[1]
            folder = Path(tempfile.mkdtemp(prefix=f"source-{commit}-", dir=self.releases))
            os.link(legacy / key / "personad", folder / "personad")
            shutil.copytree(legacy / key / "web", folder / "web")
            roles = {r: describe(folder, r, name, None, commit) for r, name in (("hub", "personad"), ("web", "web"))}
            return dict(commit=commit, tree="", roles=roles, platform=host, managed=False,
                        min_schema_version=DEFAULT_POLICY["min_schema_version"])

        for name in ("active", "previous"):
            if prior.get(name):
                self.state[name] = generation(prior[name])
        if prior.get("pending"):
            candidate = generation(prior["pending"])
            pending = {"phase": "installing", "candidate": candidate}
            if "active" in self.state:
                work = Path(tempfile.mkdtemp(prefix=".web-", dir=self.releases))
                publish_web.prepare(self.root / "web", self.stored(self.state["active"]["roles"]["web"]),
                                    work / "reverse", former=True)
                online, _ = self.live.roster(time.monotonic() + 4)
                pending.update(phase="reverting", epoch=0, machines=[m["id"] for m in online],
                               changed=["hub", "web"], web_stage=work.name)
            self.state["pending"] = pending
        save(self.receipt, self.state)

    def capture(self, repo, target):
        """Adopt a running installation once, retaining its actual executable inodes."""
        deadline = time.monotonic() + 9
        status = edge(self.root, {"t": "status"}, deadline)
        health, _ = self.live.read("/api/v1/health?source_probe=1", deadline)
        commit = health["commit"]
        names = {"hub": Path(status["binary"]).name, "web": "web"}
        if names["hub"] not in ("personad", "persona-hub"):
            raise ValueError("unmanaged Hub binary")
        if (self.root / "bin/persona-manager").is_file():
            names["manager"] = "persona-manager"
        if (self.root / "bin/persona-node").is_file():
            names["node"] = "persona-node"
        elif names["hub"] == "persona-hub" and (self.root / "bin/personad").is_file():
            names["node"] = "personad"
        if not re.fullmatch("[0-9a-f]{40}", commit):
            raise ValueError("missing installed Hub commit")
        # A single binary commit proves neither the web nor any sibling's inputs.
        # Record the actual files. Only builds selected by this executor supply keys.
        build_url = health.get("source_build_url", "")
        if "source_build_url" not in health:
            view, _ = self.live.read("/api/v1/hub/update", deadline)
            if view.get("update_url_from") == "build":
                build_url = view.get("update_url", "")
        folder = Path(tempfile.mkdtemp(prefix=f"source-{commit}-", dir=self.releases))
        roles = {}
        for role, name in names.items():
            if role == "web":
                src = self.root / "web"
                if src.exists():
                    web_files(src)
                    shutil.copytree(src, folder / name)
                else:
                    (folder / name).mkdir()
            else:
                os.link(self.root / "bin" / name, folder / name, follow_symlinks=False)
            roles[role] = describe(folder, role, name, None, commit if role == "hub" else "")
        if roles["hub"]["version"] != health["version"]:
            raise ValueError("installed Hub differs from serving process")
        self.state["active"] = dict(commit=commit, tree="", partial=True, roles=roles, platform=target["platform"],
                                    build_url=build_url,
                                    min_schema_version=target["min_schema_version"], managed="source_inventory" in health)
        save(self.receipt, self.state)

    def stage(self, repo, target, names):
        active = self.state.get("active", {})
        roles = dict(active.get("roles", {}))
        inputs = target.pop("keys")
        keys = {role: inputs["personad" if name == "personad" else role] for role, name in names.items()}
        url = os.environ.get("PERSONA_UPDATE_URL") or active.get("build_url", "")
        changed = [role for role in names if roles.get(role, {}).get("input_key") != keys[role]
                   or (role == "hub" and url != active.get("build_url", ""))]
        if active and set(names) != set(roles):
            target["partial"] = True
            url = active.get("build_url", "")
        target["build_url"] = url
        if changed:
            with tempfile.TemporaryDirectory(dir=self.releases, prefix=".build-") as work:
                folder = Path(work)
                with ThreadPoolExecutor(max_workers=len(changed)) as pool:
                    builds = [pool.submit(build_role, repo, folder, role, names[role], keys[role], target["commit"], url)
                              for role in changed]
                    for build in builds:
                        build.result()
                if sys.platform == "darwin" and "node" in changed:
                    node = folder / names["node"]
                    subprocess.run([node, "node", "sign-install", self.root / "bin" / node.name], check=True)
                if git(repo, "rev-parse", "HEAD") != target["commit"] or git(repo, "status", "--porcelain"):
                    raise RuntimeError("checkout changed during build")
                final = self.releases / f"source-{target['commit']}-{folder.name[7:]}"
                folder.rename(final)
                for role in changed:
                    roles[role] = describe(final, role, names[role], keys[role], target["commit"])
        return dict(target, roles=roles, packages=active.get("packages", {}),
                    managed=active.get("managed", False) or "hub" in changed)

    def stage_packages(self, repo, target):
        """Build the publisher's missing platform/program pairs once, before land."""
        from .layer_inputs import PLATFORMS, role_keys
        inputs = role_keys(repo, target["tree"], PLATFORMS)
        previous = target["packages"]
        packages = {platform: {} for platform in PLATFORMS}
        jobs = []
        for platform in PLATFORMS:
            for name, role in (("personad", "personad"), ("persona-node", "node"), ("persona-link", "link")):
                key = inputs[platform][role]
                old = previous.get(platform, {}).get(name)
                if (old and old["input_key"] == key and self.state["active"].get("build_url") == target["build_url"]
                        and digest(self.root / old["path"]) == old["file_sha256"]):
                    packages[platform][name] = old
                else:
                    jobs.append((platform, name, role, key))

        def build(job):
            platform, name, role, key = job
            directory = folder / "nodes" / platform
            directory.mkdir(parents=True, exist_ok=True)
            file = directory / name
            local = target["roles"].get("node")
            if local and target["platform"] == platform and Path(local["path"]).name == name:
                os.link(self.stored(local), file)
            else:
                build_role(repo, directory, role, name, key, target["commit"], target["build_url"], platform)
            return dict(input_key=key, version=key, path=str(file.relative_to(self.root)),
                        folder=folder.name, file_sha256=digest(file))

        if jobs:
            folder = Path(tempfile.mkdtemp(prefix=f"source-{target['commit']}-", dir=self.releases))
            try:
                with ThreadPoolExecutor(max_workers=2) as pool:
                    for (platform, name, _, _), record in zip(jobs, pool.map(build, jobs)):
                        packages[platform][name] = record
            except BaseException:
                shutil.rmtree(folder)
                raise
        target["packages"] = packages

    def prepare_web(self, target, work):
        live = self.root / "web"
        stored = self.stored(target["roles"]["web"])
        staged, reverse = work / "forward", work / "reverse"
        live.mkdir(exist_ok=True)
        if hasattr(publish_web, "generation_digests"):
            publish_web.prepare(live, stored, staged, former=True, reverse=reverse)
        else:
            # The earlier directory publisher prepares one direction per call.
            publish_web.prepare(live, stored, staged, former=True)
            publish_web.prepare(staged, live, reverse, former=True)

    def switch(self, before, after, pending, deadline):
        """Only the serialized edge queue can settle a switch with a lost reply."""
        recovery = pending["phase"] == "reverting"
        reverse = recovery or pending["rollback"]
        changes = pending["changed"]
        with tempfile.TemporaryDirectory(dir=self.releases) as work:
            temp = Path(work)
            for role in ("node", "manager", "hub", "web"):
                if role not in changes:
                    continue
                record = after["roles"][role]
                prior = before["roles"][role]
                live = self.root / record["path"]
                stored = self.stored(record)
                actual = web_files(live) if role == "web" else digest(live)
                if actual not in (record["file_sha256"], prior["file_sha256"]):
                    raise ValueError(f"unexpected {role} replacement")
                if not reverse:
                    require_eligible(after["commit"])
                if actual != record["file_sha256"]:
                    if role == "web":
                        staged = self.releases / pending["web_stage"] / ("reverse" if recovery else "forward")
                        if web_files(staged) != record["file_sha256"]:
                            raise ValueError("web stage digest mismatch")
                        publish_web.switch(live, staged)
                        if web_files(staged) != actual:
                            publish_web.switch(live, staged)
                            raise ValueError("web contents changed during exchange")
                    else:
                        os.link(stored, temp / role)
                        os.replace(temp / role, live)
                if role == "hub" and (not recovery or pending.get("edge_requested", True)):
                    request = dict(t="switch", kind="rollback" if reverse else "deploy",
                                   binary=str(live), prev=str(self.stored(prior)), version=record["version"],
                                   source_from=prior["version"], child=pending.get("child", False))
                    if not recovery:
                        status = edge(self.root, {"t": "status"}, deadline)
                        if status.get("version") != prior["version"]:
                            raise ValueError("serving slot changed during transaction")
                        if request["child"] and not status.get("source_barrier"):
                            raise RuntimeError("edge cannot drain a child manager")
                        request["pid"] = status["pid"]
                        pending["edge_requested"] = True
                        save(self.receipt, self.state)
                    edge(self.root, request, deadline)
                remaining(deadline)
        if pending.get("rejoin"):
            control(self.root / "run/manager-handover.sock", {"op": "rejoin"}, deadline)

    def outcome(self, result):
        pending = self.state["pending"]
        if attempt := pending.get("attempt"):
            self.state["outcome"] = dict(attempt, result=result, epoch=pending["epoch"],
                                         ended=datetime.datetime.now(datetime.timezone.utc).isoformat())

    def recover(self, deadline=None):
        pending = self.state["pending"]
        active = self.state["active"]
        if deadline is None:
            deadline = time.monotonic() + 4.95
        pending["phase"] = "reverting"
        pending.pop("rejoin_after", None)
        save(self.receipt, self.state)
        try:
            with budget(deadline):
                self.verify(active)
                self.switch(pending["candidate"], active, pending, deadline)
                self.live.smoke(active, pending, deadline)
        except Exception as error:
            pending["phase"] = "rollback_blocked"
            self.outcome("failed")
            save(self.receipt, self.state)
            raise RuntimeError(f"rollback_blocked: {error}") from error
        self.outcome("rolled_back")
        self.finish()

    def finish(self):
        pending = self.state.pop("pending")
        save(self.receipt, self.state)
        if "web_stage" in pending:
            name = pending["web_stage"]
            if not re.fullmatch(r"\.web-[a-z0-9_]+", name):
                raise ValueError("invalid transaction stage")
            shutil.rmtree(self.releases / name)

    def activate(self, target, rollback=False):
        deadline = time.monotonic() + (4.95 if rollback else 18)
        try:
            with budget(deadline):
                self.handover(target, rollback, deadline)
        except Exception:
            if self.state.get("pending"):
                self.recover(deadline if rollback else None)
            raise
        if self.state["pending"]["changed"] or target.get("packages") != self.state["active"].get("packages"):
            self.state["previous"] = self.state["active"]
        self.state["active"] = target
        self.outcome("updated")
        self.finish()

    def handover(self, target, rollback, deadline):
        active = self.state["active"]
        self.verify(active, installed=True)
        self.verify(target)
        require_schema(database_versions(self.live.databases), target["min_schema_version"])
        online, joined = self.live.roster(deadline)
        if joined["version"] != active["roles"].get("manager", active["roles"]["hub"])["version"]:
            raise RuntimeError("serving manager differs from predecessor")
        changes = [r for r, record in target["roles"].items() if active["roles"][r] != record]
        if not rollback:
            require_eligible(target["commit"])
        self.state["epoch"] += 1
        child = joined.get("deploy") == "child"
        pending = dict(epoch=self.state["epoch"], phase="verifying", candidate=target, changed=changes,
                       machines=sorted(m["id"] for m in online), child=child, rollback=rollback, edge_requested=False)
        if attempt := os.environ.get("PERSONA_SOURCE_ATTEMPT"):
            pending["attempt"] = json.loads(attempt)
        if "node" in changes:
            local = [m["id"] for m in online if m["kind"] == "local"]
            if len(local) > 1:
                raise ValueError("cannot identify local node")
            if local:
                pending["local_node"] = local[0]
        temporary = pending.get("local_node") and not (self.root / "node-attach.sock").is_socket()
        # A child goes with the slot. A service watches its executable. A
        # temporary node alone needs its owning Manager to reopen the transport.
        manager_replaced = "hub" in changes if child else "manager" in changes
        if not manager_replaced and (temporary or child and "manager" in changes):
            pending["rejoin"] = True
        if "manager" in changes or "hub" in changes or pending.get("rejoin"):
            pending["rejoin_after"] = joined["since"]
        if "web" in changes:
            work = Path(tempfile.mkdtemp(prefix=".web-", dir=self.releases))
            try:
                self.prepare_web(target, work)
            except BaseException:
                shutil.rmtree(work)
                raise
            pending["web_stage"] = work.name
        self.state["pending"] = pending
        save(self.receipt, self.state)
        self.switch(active, target, pending, deadline)
        self.live.smoke(target, pending, min(deadline, time.monotonic() + 9))
        if not rollback:
            require_eligible(target["commit"])
