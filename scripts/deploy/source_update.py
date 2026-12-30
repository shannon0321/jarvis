"""One local source transaction. Git identity, installed files and serving processes are independent."""
from concurrent.futures import ThreadPoolExecutor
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
    """Use the publisher's classifier. Older checkouts have only source paths."""
    if Path(__file__).with_name("layer_inputs.py").exists():
        from . import layer_inputs
        return layer_inputs.compute_role_keys(repo_dir, rev, platform)
    inputs = {name: hashlib.sha256((name + platform).encode()) for name in ("web", "hub", "manager", "node", "link")}
    for line in git(repo_dir, "ls-tree", "-r", rev).splitlines():
        path = line.partition("\t")[2]
        if path.endswith("_test.go") or re.search(r"\.(test|spec|bench)\.[jt]sx?$", path):
            continue
        if path.startswith(("web/", "server/cmd/password-wasm/")):
            roles = ["web"]
        elif path.startswith(("server/internal/node/", "server/internal/nodecmd/", "server/cmd/persona-node/")):
            roles = ["node"]
        elif path.startswith(("server/internal/hub/", "server/internal/hubedge/", "server/cmd/persona-hub/")):
            roles = ["hub"]
        elif path.startswith(("server/internal/assistant/", "server/internal/manager/", "server/internal/devices/",
                              "server/cmd/persona-manager/")):
            roles = ["manager"]
        elif path.startswith(("server/", "sdk/go/", "schema/", "spec/")):
            roles = inputs
        else:
            continue
        for role in roles:
            inputs[role].update(line.encode() + b"\0")
    return {name: key.hexdigest() for name, key in inputs.items()}


def source_revision(repo, platform):
    commit = git(repo, "rev-parse", "HEAD")
    tree = git(repo, "rev-parse", commit + "^{tree}")
    if git(repo, "status", "--porcelain"):
        raise RuntimeError("source checkout has uncommitted changes")
    policy = json.loads((repo / POLICY).read_bytes()) if (repo / POLICY).exists() else DEFAULT_POLICY
    if policy["format"] != 1 or policy["classifier"] != 1:
        raise ValueError("unsupported source policy")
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


def require_eligible(tree):
    """A full verdict can arrive after staging. Ordinary clones need no publisher refs."""
    repo = Path(__file__).resolve().parents[2]
    failed = f"refs/release-gate-failed/{tree}"
    if git(repo, "for-each-ref", "--format=%(refname)", failed):
        raise RuntimeError(f"full verification failed for tree {tree}")


def program_keys(keys, names):
    # A combined executable must relink for precisely the roles it still owns.
    if names.get("hub") == "personad":
        shared = [keys[r] for r in ("hub", "manager", "node") if r == "hub" or r not in names]
        keys["hub"] = hashlib.sha256("".join(shared).encode()).hexdigest()
    return keys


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
    with socket.socket(socket.AF_UNIX) as sock:
        sock.settimeout(remaining(deadline))
        sock.connect(str(root / "run/hub-edge.sock"))
        sock.sendall(json.dumps(message).encode() + b"\n")
        with sock.makefile("rb") as stream:
            while True:
                sock.settimeout(remaining(deadline))
                answer = json.loads(stream.readline())
                if answer["t"] != "progress":
                    if message["t"] == "switch" and not answer.get("ok"):
                        raise RuntimeError(answer["reason"])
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


def build_role(repo, folder, role, name, key, commit):
    if role == "web":
        web = repo / "web"
        subprocess.run(["npm", "run", "build:release"], cwd=web, check=True)
        shutil.copytree(web / "dist", folder / "web")
        return
    server = repo / "server"
    tags = (server / "build-tags.txt").read_text().strip()
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%d%H%M")
    flags = f"-s -w -X main.version={key} -X main.commit={commit} -X main.channel=release -X main.build={stamp}"
    env = dict(os.environ, CGO_ENABLED="0", GOPROXY="off", GOTOOLCHAIN="local")
    program = folder / name
    subprocess.run(["go", "build", "-trimpath", "-mod=readonly", "-tags", tags, "-ldflags", flags,
                    "-o", program, "./cmd/" + name], cwd=server, env=env, check=True)
    if version_of(program) != key:
        raise ValueError(f"{role} build identity mismatch")


def describe(folder, role, name, key, commit):
    path = folder / name
    record = dict(folder=folder.name, input_key=key, built_from=commit,
                  path="web" if role == "web" else "bin/" + name)
    if role == "web":
        record["file_sha256"] = web_files(path)
        if (path / "index.html").exists():
            publish_web.manifest_assets(path)
            entry = json.loads((path / publish_web.MANIFEST).read_bytes())["index.html"]["file"]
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
        ids = {m["id"] for m in machines["machines"]}
        if not all(m["online"] for m in machines["machines"]):
            raise RuntimeError("incomplete live fleet")
        return sorted(ids), manager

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
                if generation.get("managed") or pending["machines"]:
                    raise ValueError("missing live inventory")
                return
            if sorted(inventory) != pending["machines"]:
                raise RuntimeError("waiting for fresh machine reports")
            if pending.get("resident") and inventory.get(pending["resident"]) != roles["node"]["version"]:
                raise RuntimeError("resident controller still pending")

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
            ids, joined = self.roster(deadline)
            if ids != pending["machines"] or joined["version"] != manager["version"]:
                raise RuntimeError("waiting for manager and frozen fleet")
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

        with ThreadPoolExecutor(max_workers=4) as pool:
            checks = [pool.submit(schema), pool.submit(observe, client)]
            # A predecessor can still answer while the watcher drains.
            # Only the successor's join authorizes its inventory and API proof.
            observe(membership)
            checks.extend(pool.submit(observe, check) for check in (serving, core))
            for check in checks:
                check.result(timeout=remaining(deadline))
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
        # A mirror need not contain the first install's original commit.
        # Missing input evidence requires a one-time adoption build.
        resolved = subprocess.run(["git", "rev-parse", "--verify", "--quiet", commit + "^{tree}"],
                                  cwd=repo, text=True, stdout=subprocess.PIPE)
        tree = resolved.stdout.strip()
        keys = compute_role_keys(repo, tree, target["platform"]) if tree else {}
        if keys:
            program_keys(keys, names)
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
            roles[role] = describe(folder, role, name, keys.get(role), commit)
            if role == "web" and "entry" not in roles[role]:
                roles[role]["input_key"] = None
            if role == "node" and roles[role]["version"] != keys.get(role):
                roles[role]["input_key"] = None
        if roles["hub"]["version"] != health["version"]:
            raise ValueError("installed Hub differs from serving process")
        self.state["active"] = dict(commit=commit, tree=tree, roles=roles, platform=target["platform"],
                                    min_schema_version=target["min_schema_version"], managed="source_inventory" in health)
        save(self.receipt, self.state)

    def stage(self, repo, target, names):
        active = self.state.get("active", {})
        roles = dict(active.get("roles", {}))
        keys = program_keys(target.pop("keys"), names)
        changed = [role for role in names if roles.get(role, {}).get("input_key") != keys[role]]
        if changed:
            with tempfile.TemporaryDirectory(dir=self.releases, prefix=".build-") as work:
                folder = Path(work)
                with ThreadPoolExecutor(max_workers=len(changed)) as pool:
                    builds = [pool.submit(build_role, repo, folder, role, names[role], keys[role], target["commit"])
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
        return dict(target, roles=roles, managed=active.get("managed", False) or "hub" in changed)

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
        """Replace each changed role once, preserving the verified predecessor on disk."""
        reverse = pending["phase"] == "reverting"
        with tempfile.TemporaryDirectory(dir=self.releases) as work:
            temp = Path(work)
            for role in ("node", "hub", "manager", "web"):
                if role not in pending["changed"]:
                    continue
                record = after["roles"][role]
                prior = before["roles"][role]
                live = self.root / record["path"]
                stored = self.stored(record)
                actual = web_files(live) if role == "web" else digest(live)
                if actual not in (record["file_sha256"], prior["file_sha256"]):
                    raise ValueError(f"unexpected {role} replacement")
                if not reverse and role != "hub":
                    require_eligible(after["tree"])
                if actual != record["file_sha256"]:
                    if role == "web":
                        staged = self.releases / pending["web_stage"] / ("reverse" if reverse else "forward")
                        if web_files(staged) != record["file_sha256"]:
                            raise ValueError("web stage digest mismatch")
                        publish_web.switch(live, staged)
                        if web_files(staged) != actual:
                            publish_web.switch(live, staged)
                            raise ValueError("web contents changed during exchange")
                    else:
                        os.link(stored, temp / role)
                        os.replace(temp / role, live)
                if role == "hub":
                    status = edge(self.root, {"t": "status"}, deadline)
                    if status.get("version") == record["version"]:
                        continue
                    if status.get("version") != prior["version"]:
                        raise ValueError("serving slot changed during transaction")
                    if not reverse:
                        require_eligible(after["tree"])
                    edge(self.root, dict(t="switch", kind="rollback" if reverse else "deploy", pid=status["pid"],
                                        binary=str(live), prev=str(self.stored(prior))), deadline)
                remaining(deadline)

    def recover(self):
        pending = self.state["pending"]
        active = self.state["active"]
        deadline = time.monotonic() + 4.95
        pending["phase"] = "reverting"
        pending.pop("rejoin_after", None)
        save(self.receipt, self.state)
        try:
            self.verify(active)
            self.switch(pending["candidate"], active, pending, deadline)
            self.live.smoke(active, pending, deadline)
        except Exception as error:
            pending["phase"] = "rollback_blocked"
            save(self.receipt, self.state)
            raise RuntimeError(f"rollback_blocked: {error}") from error
        self.finish()

    def finish(self):
        pending = self.state.pop("pending")
        save(self.receipt, self.state)
        if "web_stage" in pending:
            name = pending["web_stage"]
            if not re.fullmatch(r"\.web-[a-z0-9_]+", name):
                raise ValueError("invalid transaction stage")
            shutil.rmtree(self.releases / name)

    def activate(self, target):
        active = self.state["active"]
        self.verify(active, installed=True)
        self.verify(target)
        require_schema(database_versions(self.live.databases), target["min_schema_version"])
        ids, joined = self.live.roster(time.monotonic() + 9)
        if joined["version"] != active["roles"].get("manager", active["roles"]["hub"])["version"]:
            raise RuntimeError("serving manager differs from predecessor")
        changes = [r for r, record in target["roles"].items() if active["roles"][r] != record]
        require_eligible(target["tree"])
        self.state["epoch"] += 1
        pending = dict(epoch=self.state["epoch"], phase="verifying", candidate=target, changed=changes, machines=ids)
        if "manager" in changes or "hub" in changes:
            pending["rejoin_after"] = joined["since"]
        if "node" in changes and (self.root / "node-attach.sock").is_socket():
            roster, _ = self.live.read("/api/v1/machines", time.monotonic() + 1)
            local = [m["id"] for m in roster["machines"] if m["kind"] == "local"]
            if len(local) != 1:
                raise ValueError("cannot identify resident")
            pending["resident"] = local[0]
        if "web" in changes:
            work = Path(tempfile.mkdtemp(prefix=".web-", dir=self.releases))
            try:
                self.prepare_web(target, work)
            except Exception:
                shutil.rmtree(work)
                raise
            pending["web_stage"] = work.name
        self.state["pending"] = pending
        save(self.receipt, self.state)
        try:
            self.switch(active, target, pending, time.monotonic() + 9)
            self.live.smoke(target, pending, time.monotonic() + 9)
            require_eligible(target["tree"])
        except Exception:
            self.recover()
            raise
        if changes:
            self.state["previous"] = active
        self.state["active"] = target
        self.finish()
