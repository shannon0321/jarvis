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
import urllib.parse

from . import handover_work, peer_update, publish_web, release_report
from .release_gc import digest

POLICY = Path("scripts/deploy/source-policy.json")
DEFAULT_POLICY = {"format": 1, "classifier": 1,
                  "min_schema_version": {"hub": 20261228130248, "manager": 20261229150924}}
LOCAL_PROMOTION_SECONDS = 60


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
    signed = policy.get("require_signed_tag", False) or git(
        repo, "config", "--type=bool", "--default=false", "--get", "persona.requireSignedTag") == "true"
    if signed:
        keys = verified_targets(repo, commit, tree)[platform]
    else:
        keys = compute_role_keys(repo, tree, platform)
    return dict(commit=commit, tree=tree, platform=platform, keys=keys, signed=signed,
                min_schema_version=policy["min_schema_version"])


def verified_targets(repo, commit, tree):
    signers = git(repo, "config", "--path", "--get", "gpg.ssh.allowedSignersFile")
    raw = subprocess.check_output(["sh", "scripts/test/gate_record.sh", "verify", commit, "fast", signers], cwd=repo)
    receipt = json.loads(raw)
    if receipt["tree"] != tree or receipt["gate_receipt"]["result"] != "pass":
        raise ValueError("no passing signed receipt for the selected tree")
    return receipt["targets"]


def check_target(target, refresh=False):
    commit = target["commit"]
    require_eligible(commit)
    if target.get("signed"):
        repo = Path(__file__).resolve().parents[2]
        if refresh:
            namespace = f"refs/tags/gate/v1/{commit}/*"
            git(repo, "fetch", "--no-tags", "origin", f"{namespace}:{namespace}")
        # The gate verifier gives an arriving full verdict priority over fast.
        verified_targets(repo, commit, target["tree"])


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


def hub_program(status):
    name = Path(status.get("binary", "")).name
    if name not in ("personad", "persona-hub"):
        raise ValueError("unmanaged Hub binary")
    return name


def control(path, message, deadline):
    with socket.socket(socket.AF_UNIX) as sock:
        sock.settimeout(remaining(deadline))
        sock.connect(str(path))
        sock.sendall(json.dumps(message).encode() + b"\n")
        with sock.makefile("rb") as stream:
            while True:
                sock.settimeout(remaining(deadline))
                line = stream.readline()
                if not line:
                    raise ConnectionError("control socket closed before its reply")
                answer = json.loads(line)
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
    sidecars = publish_web.sidecars(path) if hasattr(publish_web, "sidecars") else {}
    sha = hashlib.sha256()
    for item in sorted(path.rglob("*")):
        name = item.relative_to(path).as_posix()
        if item.is_symlink():
            raise ValueError("unmanaged web link")
        if item.is_dir() or name in (publish_web.HISTORY, ".web-generation.json"):
            continue
        plain = name.removesuffix(".br")
        # prepare() discards compressed copies without authenticated sidecar metadata.
        if plain != name and plain not in sidecars and publish_web.HASHED.fullmatch(plain):
            continue
        if plain not in retained:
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


def observe(probe, deadline):
    while True:
        try:
            return probe()
        except urllib.error.HTTPError as error:
            if error.code not in (502, 503, 504):
                raise
        except (RuntimeError, OSError):
            pass
        time.sleep(min(0.1, remaining(deadline)))


def tool_receipts(previous, rows, complete):
    """Merge observations by original attempt, retaining earlier IDs across partial reads."""
    if not isinstance(rows, list):
        raise ValueError("missing tool inventory")
    by_id = {}
    for row in rows:
        if not isinstance(row, dict) or not all(isinstance(row.get(k), str) and row[k]
                                               for k in ("attempt", "trace_id", "session_id")):
            raise ValueError("incomplete tool identity")
        if row["attempt"] in by_id or row.get("state") not in ("held", "completed", "failed", "uncertain"):
            raise ValueError("invalid tool receipt")
        by_id[row["attempt"]] = {key: row[key] for key in ("attempt", "trace_id", "session_id", "state")}
    for original in previous:
        current = by_id.get(original["attempt"])
        if not current and not complete:
            by_id[original["attempt"]] = original
            continue
        if not current or any(current[k] != original[k] for k in ("trace_id", "session_id")):
            raise ValueError("original tool request missing or replaced")
        if original["state"] in ("completed", "failed") and current["state"] != original["state"]:
            raise ValueError("terminal tool result changed")
        if original["state"] == "uncertain" and current["state"] == "held":
            raise ValueError("uncertain tool returned to the queue")
    return [by_id[key] for key in sorted(by_id)]


class Live:
    """Observe one Hub through loopback with one deadline for all participating services."""

    def __init__(self, root, config, databases):
        self.root, self.config, self.databases = root, config, databases

    def read(self, path, deadline, *, timeout=None):
        cap = (4 if path.startswith("/api/v1/assistant/tasks") else 1) if timeout is None else timeout
        body, headers = release_report.request(self.config, path, path.startswith("/api/"), min(cap, remaining(deadline)))
        return (json.loads(body) if path.startswith("/api/") else body), headers

    def fleet_platforms(self):
        # Sleeping registered machines keep their target without being in the live cohort.
        machines, _ = self.read("/api/v1/machines", time.monotonic() + 3)
        return {m["os"] + "-" + m["arch"] for m in machines["machines"]
                if m.get("kind") != "local" and m.get("os") and m.get("arch")}

    def manager(self, deadline):
        managers, _ = self.read("/api/v1/managers", deadline)
        manager = next((m for m in managers["managers"] if m.get("builtin")), None)
        if not manager or not manager["online"] or not manager.get("since"):
            raise RuntimeError("manager is not joined")
        return manager

    def roster(self, deadline):
        return self.online(deadline), self.manager(deadline)

    def online(self, deadline):
        machines, _ = self.read("/api/v1/machines", deadline)
        online = [m for m in machines["machines"] if m["online"]]
        health, _ = self.read("/api/v1/health?source_probe=1", deadline)
        inventory = health.get("source_inventory")
        if inventory is not None:
            return [m for m in online if m["id"] in inventory]
        # Old Hubs include warm rows in both rosters. An empty fs.stat
        # reaches the actual node without reading a file or starting an agent.
        return [m for m in online if self.connected(m["id"], deadline)]

    def connected(self, machine, deadline):
        try:
            data, _ = self.read("/api/v1/machines/" + urllib.parse.quote(machine, safe="") + "/stat", deadline)
            return isinstance(data, dict) and "stats" in data
        except urllib.error.HTTPError as error:
            if error.code not in (502, 503, 504):
                raise
        except (TimeoutError, urllib.error.URLError):
            pass
        return False

    def resident_target(self, machine, generation):
        if not machine.get("manager") or not machine.get("machine_uid") or not machine.get("node_version"):
            return None
        program = self.root / generation["roles"]["node"]["path"]
        system, arch = generation["platform"].split("-")
        return dict(manager_id=machine["manager"], machine_uid=machine["machine_uid"],
                    executable=str(program), os=system, arch=arch), program.name

    def resident_info(self, machine, generation, deadline):
        """Ask the connected Node. An attach socket can belong to a separate standby."""
        target = self.resident_target(machine, generation)
        if not target:
            return None
        identity, name = target
        try:
            info = peer_update.request(self.config, machine["id"], identity, "info", None, deadline)
        except urllib.error.HTTPError as error:
            if error.code in (404, 409):  # Older Hub, or no resident updater for this identity.
                return None
            raise
        if (info.get("version") == machine["node_version"] and info.get("program") == name
                and "node_update_stage" in info.get("capabilities", ())):
            return info
        return None

    def resident_identity(self, machine, generation, deadline):
        info = self.resident_info(machine, generation, deadline)
        if info is not None:
            return dict(manager=machine["manager"], uid=machine["machine_uid"], version=info["version"])

    def resident_ready(self, machine, generation, deadline):
        """Require positive current readiness on the installed Node before staging a promotion."""
        target = self.resident_target(machine, generation)
        if not target:
            raise ValueError("missing local resident identity")
        identity, _ = target
        reply = peer_update.request(self.config, machine["id"], identity, "sessions", {}, deadline)
        if (not isinstance(reply, dict) or "sessions" not in reply
                or not isinstance(reply["sessions"], (list, type(None)))
                or type(reply.get("update_busy")) is not bool):
            raise ValueError("incomplete local resident readiness report")
        if reply["update_busy"]:
            raise RuntimeError("local resident has active host work; deferring promotion")

    def verify_staged_node(self, generation, deadline, program=None):
        record = generation["roles"]["node"]
        program = program or (self.root / record["path"])
        if digest(program) != record["file_sha256"]:
            raise ValueError("installed node digest mismatch")
        check = json.loads(subprocess.check_output([program, "node-update-check"], timeout=remaining(deadline)))
        if (check.get("resident_handover") is not True or check.get("version") != record["version"]
                or check.get("program") != Path(record["path"]).name
                or [check.get("os"), check.get("arch")] != generation["platform"].split("-")):
            raise ValueError("resident replacement identity or handover mismatch")

    def admitted(self, generation, pending, manager, since, deadline):
        hub = generation["roles"]["hub"]
        health, headers = self.read("/api/v1/health?source_probe=1", deadline)
        if not health["ok"] or health.get("commit") != hub["built_from"] or health["version"] != hub["version"]:
            raise ValueError("serving Hub identity mismatch")
        if generation.get("managed"):
            status = health.get("source_update")
            expected = dict(epoch=pending["epoch"], phase=pending["phase"], commit=generation["commit"])
            if status != expected:
                raise ValueError("source epoch mismatch")
            require_schema({"hub": health["hub_schema"]}, {"hub": generation["min_schema_version"]["hub"]})
        if generation.get("admission") or "source_admission" in health:
            receipt = health.get("source_admission")
            if not receipt:
                raise RuntimeError("waiting for Manager admission")
            if receipt["epoch"] != pending["epoch"]:
                raise ValueError("Manager admission epoch mismatch")
            if receipt["version"] != manager or receipt["since"] != since:
                raise RuntimeError("waiting for the admitted Manager connection")
        return health, headers

    def assistant(self, deadline):
        body, _ = self.read("/api/v1/assistant?manager=assistant", deadline)
        if not isinstance(body, dict) or "error" in body:
            raise ValueError("invalid assistant response")

    def resident_probe(self, pending, deadline):
        node = pending["candidate"]["roles"]["node"]
        reply = control(self.root / "node.sock", {"kind": "ping"}, deadline)
        if (reply.get("standby") or reply.get("machine_id") != pending["local_node"]
                or reply.get("machine_uid") != pending["resident"]["uid"]
                or reply.get("program") != Path(node["path"]).name
                or reply.get("version") not in (pending["resident"]["version"], node["version"])
                or not all(isinstance(reply.get(k), str) and reply[k]
                           for k in ("resident_generation", "manager_connection"))):
            raise RuntimeError("waiting for serving resident identity")
        if "manager_drain" in pending:
            pin = pending["manager_drain"]
            if any(reply[k] != pin[k] for k in ("resident_generation", "version")):
                raise ValueError("resident changed during Manager handover")
        return reply

    def serving_resident(self, pending, deadline):
        # The socket can already belong to a successor the Manager has not
        # joined. Match it to the live inventory and the authenticated relay.
        reply = self.resident_probe(pending, deadline)
        online, joined = self.roster(deadline)
        local = next((m for m in online if m["id"] == pending["local_node"]), None)
        expected = dict(pending["resident"], version=reply["version"])
        if (joined["version"] not in pending["admit_managers"] or child_manager(joined)
                or not local or local.get("node_incompatible")
                or self.resident_identity(local, pending["candidate"], deadline) != expected):
            raise RuntimeError("waiting for connected resident before enrollment")
        return reply

    def before_service_reload(self, generation, pending, deadline):
        # The service still owns admission. Prove its current connection before
        # replacing its watched executable, including on the reverse path.
        def rejoined():
            joined = self.manager(deadline)
            if joined["version"] not in pending["admit_managers"] or child_manager(joined):
                raise RuntimeError("waiting for the serving Manager")
            if "hub" in pending["changed"] and joined["since"] == pending.get("rejoin_after"):
                raise RuntimeError("waiting for a fresh Manager connection")
            health, _ = self.admitted(generation, pending, joined["version"], joined["since"], deadline)
            if "manager_drain" in pending:
                self.check_inventory(health, pending)
            if "source_admission" not in health:
                # A rollback to an older Hub can only witness admission via
                # the routed API, bracketed by the same authenticated join.
                self.assistant(deadline)
                if self.manager(deadline)["since"] != joined["since"]:
                    raise RuntimeError("Manager changed during admission")
            return joined

        return observe(rejoined, deadline)

    @staticmethod
    def check_inventory(health, pending):
        # The Hub reports a fresh connection inventory, not tool admission.
        # Only the local resident speaks for its own retained calls.
        inventory = health.get("source_inventory")
        if not inventory or inventory.get(pending["local_node"]) != pending["manager_drain"]["version"]:
            raise RuntimeError("waiting for the pinned resident in the serving inventory")
        if not health.get("source_admission"):
            raise ValueError("missing serving Manager admission")
        if set(inventory).difference(pending["machines"]) and pending["phase"] != "reverting":
            raise ValueError("new producer outside the handover inventory")

    def smoke(self, generation, pending, deadline):
        roles = generation["roles"]
        hub = roles["hub"]
        manager = roles.get("manager", hub)
        web = roles["web"]
        local = pending.get("local_node")
        target = roles["node"]["version"] if local else None
        resident = pending.get("resident") if generation.get("managed") else None
        drain = None if pending.get("resident_settled") else pending.get("manager_drain")
        allowed = {target}
        if drain:
            allowed = {drain["version"]}
        elif resident:
            allowed.add(resident["version"])

        required = set(pending.get("local_machines", pending["machines"]))
        if local:
            required.add(local)

        def serving(joined, joined_node):
            health, headers = self.admitted(generation, pending, manager["version"], joined["since"], deadline)
            if "entry" in web and headers.get("X-Persona-Build") != web["entry"]:
                raise ValueError("web build header mismatch")
            inventory = health.get("source_inventory")
            if inventory is None:
                if generation.get("managed"):
                    raise ValueError("missing live inventory")
                return  # membership checked the legacy nodes directly
            if not required.issubset(inventory):
                raise RuntimeError("waiting for fresh local machine reports")
            if drain:
                self.check_inventory(health, pending)
                expected = dict(pending["resident"], version=drain["version"])
                if self.resident_identity(joined_node, generation, deadline) != expected:
                    raise RuntimeError("waiting for authenticated resident identity")
                if pending["phase"] == "verifying" and expected["version"] != target:
                    return expected["version"]
                return
            if local and generation.get("managed") and inventory.get(local) != target:
                if not resident or inventory.get(local) != resident["version"]:
                    raise RuntimeError("waiting for serving node generation")
                if self.resident_identity(joined_node, generation, deadline) != resident:
                    raise RuntimeError("waiting for resident identity")
                return resident["version"]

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
            # Only the Hub roster is passive. A source inventory probe asks
            # the Manager to serve a request, including on its first upgrade.
            joined = self.manager(deadline)
            if joined["version"] != manager["version"]:
                raise RuntimeError("waiting for Manager generation")
            if joined["since"] == pending.get("rejoin_after"):
                raise RuntimeError("waiting for a fresh manager join")
            connected = {m["id"]: m for m in self.online(deadline)}
            if not required.issubset(connected):
                raise RuntimeError("waiting for local machine")
            node = connected.get(local)
            if node:
                version = node.get("node_version")
                if node.get("node_incompatible") or version not in allowed:
                    raise RuntimeError("waiting for local node")
            return serving(joined, node), connected.keys(), joined

        def schema():
            require_schema(database_versions(self.databases), generation["min_schema_version"])

        pool = ThreadPoolExecutor(max_workers=3)
        try:
            checks = [pool.submit(schema), pool.submit(observe, client, deadline)]
            # A predecessor can still answer while the watcher drains.
            # Only the successor's join authorizes its inventory and API proof.
            previous, connected, joined = observe(membership, deadline)
            checks.append(pool.submit(observe, lambda: self.assistant(deadline), deadline))
            for check in checks:
                check.result(timeout=remaining(deadline))
            if previous and not (pending.get("phase") == "verifying" and pending.get("defer_node")):
                self.verify_staged_node(generation, deadline)
                print(f"pending_reload: {target} staged, serving version {previous}")
        finally:
            pool.shutdown(wait=False, cancel_futures=True)
        remaining(deadline)
        if missing := sorted(set(pending["machines"]) - connected):
            print("fleet pending: " + ", ".join(missing))
        return joined


def child_manager(joined):
    # An unrecognized deployment cannot prove that terminating the Hub
    # leaves the Manager alive.
    if joined.get("deploy") not in ("child", "service"):
        raise RuntimeError("unknown Manager deployment")
    return joined["deploy"] == "child"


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
        if self.receipt.exists() or not (legacy / "state.json").is_file():
            return
        prior = json.loads((legacy / "state.json").read_bytes())
        if prior.get("active"):
            if self.live is None:
                raise RuntimeError("hub already installed, use upgrade")
            if digest(self.root / "bin/personad") not in (prior["active"], prior.get("pending")):
                return  # another publisher has since taken ownership
            if hub_program(edge(self.root, {"t": "status"}, time.monotonic() + 9)) != "personad":
                raise RuntimeError("split program ownership changed")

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
                online, joined = self.live.roster(time.monotonic() + 4)
                pending.update(phase="reverting", epoch=0, child=child_manager(joined), machines=[m["id"] for m in online],
                               changed=["hub", "web"], web_stage=work.name)
            self.state["pending"] = pending
        save(self.receipt, self.state)

    def adopt_programs(self, configured, target):
        """An older publisher installed split siblings even when personad kept serving."""
        deadline = time.monotonic() + 9
        hub = hub_program(edge(self.root, {"t": "status"}, deadline))
        active = self.state.get("active")
        if configured.get("hub") in ("persona-hub", "personad") and configured["hub"] != hub:
            raise RuntimeError("split program ownership changed")
        if active and Path(active["roles"]["hub"]["path"]).name != hub:
            raise RuntimeError("split program ownership changed")
        separate = (self.root / "bin/persona-manager").is_file()
        if hub == "personad" and separate:
            _, joined = self.live.roster(deadline)
            if child_manager(joined) or configured.get("manager") == "personad":
                separate = False
                # Repair only the former updater's unkeyed capture. Publish reloads this predecessor.
                if active and active.get("partial") and not active["tree"] and "manager" in active["roles"]:
                    del active["roles"]["manager"]
                    save(self.receipt, self.state)
        if active:
            if separate != ("manager" in active["roles"]):
                raise RuntimeError("split program ownership changed")
            return

        health, _ = self.live.read("/api/v1/health?source_probe=1", deadline)
        commit = health["commit"]
        names = {"hub": hub, "web": "web"}
        if separate:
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
                    managed=active.get("managed", False) or "hub" in changed,
                    admission=active.get("admission", False) or "hub" in changed)

    def stage_packages(self, repo, target, platforms=None):
        """Refresh the installation's fleet, or every supported target on publication."""
        from .layer_inputs import PLATFORMS, role_keys
        selected = tuple(p for p in PLATFORMS if platforms is None or p in platforms)
        inputs = role_keys(repo, target["tree"], selected)
        previous = target["packages"]
        packages = {platform: {} for platform in selected}
        jobs = []
        for platform in selected:
            for name, role in (("personad", "personad"), ("persona-node", "node"), ("persona-link", "link")):
                key = inputs[platform][role]
                old = previous.get(platform, {}).get(name)
                if (old and old["input_key"] == key and self.state["active"].get("build_url") == target["build_url"]
                        and (self.root / old["path"]).is_file()
                        and digest(self.root / old["path"]) == old["file_sha256"]):
                    packages[platform][name] = old
                else:
                    jobs.append((platform, name, role, key))

        def build(job):
            platform, name, role, key = job
            directory = folder / "nodes" / platform
            directory.mkdir(parents=True, exist_ok=True)
            file = directory / name
            local = next((r for r in target["roles"].values() if r["path"] == "bin/" + name), None)
            if local and target["platform"] == platform and local["input_key"] == key:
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

    def persist(self):
        save(self.receipt, self.state)

    def fleet(self):
        return peer_update.Fleet(self.live, self.state["migration"], self.persist, observe, self.state.get("pending"))

    def preflight_publish(self, target, rollback=False):
        """Validate a split service Manager cut and local resident readiness before mutating state."""
        active = self.state["active"]
        if ("manager" not in active["roles"] or "node" not in target["roles"]
                or active["roles"]["manager"] == target["roles"].get("manager")):
            return None
        deadline = time.monotonic() + 9
        online, joined = self.live.roster(deadline)
        if child_manager(joined):
            return None
        local = [m for m in online if m["kind"] == "local" and m.get("manager") == "assistant"]
        if len(local) != 1 or not local[0].get("machine_uid"):
            raise ValueError("missing unique local source identity")
        if self.state.get("migration") or self.state.get("pending"):
            raise ValueError("unresolved source migration")
        promote_local = False
        if not rollback:
            self.verify(active, installed=True)
            self.verify(target)
            require_schema(database_versions(self.live.databases), target["min_schema_version"])
            info = self.live.resident_info(local[0], target, deadline)
            if info is None:
                raise ValueError("missing local resident for Manager handover")
            capabilities = info.get("capabilities") or ()
            if peer_update.DRAIN not in capabilities:
                if target["roles"]["node"]["version"] == info["version"]:
                    raise ValueError("candidate local resident cannot enable tool handover")
                if "node_update_idle" not in capabilities:
                    raise ValueError("local resident lacks readiness probe")
                self.live.resident_ready(local[0], target, deadline)
                promote_local = True
        return online, local[0], promote_local

    def promote_local_resident(self, target, local_id, local_uid):
        """Promote a legacy local resident separately before the bounded Manager cut begins."""
        node_role = target["roles"]["node"]
        node_program = Path(node_role["path"]).name
        node_path = str(self.root / node_role["path"])
        migration = self.state["migration"]
        fleet = self.fleet()

        def peer_state(deadline):
            health, _ = self.live.read("/api/v1/health?source_probe=1", deadline)
            bridge = migration["hub"]
            if health.get("version") != bridge["version"] or health.get("commit") != bridge["built_from"]:
                raise ValueError("transport Hub changed")
            fleet.inventory(health)
            row = health["source_peers"][local_id]
            if (row.get("machine_uid") != local_uid or row.get("program") != node_program
                    or row.get("executable") != node_path or row.get("node_update") is not True):
                raise ValueError("local resident identity changed during preparation")
            return row

        check_deadline = time.monotonic() + 9
        row = observe(lambda: peer_state(check_deadline), check_deadline)
        local_machine = dict(id=local_id, manager="assistant", machine_uid=local_uid, node_version=row["version"])
        already_capable = (row.get("version") == node_role["version"]
                           and peer_update.DRAIN in (row.get("capabilities") or ()))
        if not already_capable:
            # Re-verify current readiness after remote peer staging before replacing bin/personad.
            self.live.resident_ready(local_machine, target, check_deadline)
        if self.state["active"]["roles"]["node"] != node_role:
            staged = dict(self.state["active"],
                          roles=dict(self.state["active"]["roles"], node=node_role),
                          partial=True, commit=target["commit"], tree=target["tree"])
            self.activate(staged)
        else:
            self.live.verify_staged_node(target, check_deadline)

        deadline = time.monotonic() + LOCAL_PROMOTION_SECONDS

        def promoted():
            # Observe only the passive Hub inventory while the local resident drains
            # and execs; polling the Node directly can disturb its pause boundary.
            row = peer_state(deadline)
            if row.get("version") != node_role["version"]:
                raise RuntimeError("waiting for local resident promotion")
            if not {"node_update", "node_update_stage", peer_update.DRAIN}.issubset(row.get("capabilities") or ()):
                raise ValueError("promoted local resident lacks tool handover")
            machine = dict(id=local_id, manager="assistant", machine_uid=local_uid, node_version=row["version"])
            info = self.live.resident_info(machine, target, deadline)
            if info is None:
                raise RuntimeError("waiting for authenticated promoted local resident")
            if (info.get("machine_uid") != local_uid or info.get("node_update") is not True
                    or not {"node_update", "node_update_stage", peer_update.DRAIN}.issubset(info.get("capabilities") or ())):
                raise ValueError("promoted local resident lacks tool handover")
            reply = control(self.root / "node.sock", {"kind": "ping"}, deadline)
            if (reply.get("standby") or reply.get("machine_id") != local_id
                    or reply.get("machine_uid") != local_uid or reply.get("program") != node_program
                    or reply.get("version") != node_role["version"]
                    or not all(isinstance(reply.get(k), str) and reply[k]
                               for k in ("resident_generation", "manager_connection"))):
                raise RuntimeError("waiting for promoted local resident socket")
            check_target(target)

        with budget(deadline):
            observe(promoted, deadline)

    def publish(self, target, rollback=False):
        """Keep the transport Hub in service until every participant has settled."""
        active = self.state["active"]
        checked = self.preflight_publish(target, rollback)
        if checked is None:
            return self.activate(target, rollback)
        online, local_row, promote_local = checked
        peers = peer_update.identities(online)
        cohort = {mid: dict(version=row["version"], identity={k: v for k, v in row.items() if k != "version"})
                  for mid, row in peers.items()}
        # Both directions use the capable Hub. Only that role moves in the
        # transport step. In particular it must not advertise new Node packages.
        hub = (active if rollback else target)["roles"]["hub"]
        base = target if rollback else active
        bridge = dict(base, roles=dict(base["roles"], hub=hub), partial=True, admission=True)
        if not rollback:
            bridge.update(commit=target["commit"], tree=target["tree"])
        migration = dict(origin=active, target=target, original_previous=self.state.get("previous"),
                         local=local_row["id"], peers=cohort, hub=hub, rollback=rollback)
        self.state["migration"] = migration
        self.persist()
        try:
            if not rollback and hub != active["roles"]["hub"]:
                self.activate(bridge)
            fleet = self.fleet()
            if rollback:
                saved = target.get("return_peers", {})
                if saved.keys() != cohort.keys():
                    raise ValueError("rollback peer cohort changed")
                for mid, member in cohort.items():
                    previous = saved[mid]
                    if any(member["identity"][k] != previous["identity"][k] for k in member["identity"]):
                        raise ValueError("rollback peer identity changed")
                    if previous["after"]["version"] != member["version"]:
                        raise ValueError("rollback controller changed")
                    member.update(previous)
                self.persist()
                # Keep the current resident and relay while the prior service rejoins.
                restored = dict(bridge, roles=dict(active["roles"], manager=target["roles"]["manager"]),
                                packages=active["packages"])
                self.activate(restored, rollback=True)
                migration["returning"] = True
                self.persist()
            else:
                predecessors = [active]
                if migration["original_previous"]:
                    predecessors.append(migration["original_previous"])
                fleet.plan(target, predecessors, time.monotonic() + peer_update.TRANSFER_SECONDS)
                fleet.deploy()
                if promote_local:
                    self.promote_local_resident(target, local_row["id"], local_row["machine_uid"])
                self.activate(target)
        except Exception:
            self.state = json.loads(self.receipt.read_bytes())
            if "migration" in self.state and not self.state.get("pending"):
                self.finish_migration()
            raise
        self.finish_migration()

    def finish_migration(self):
        migration = self.state["migration"]
        original, target = migration["origin"], migration["target"]
        returning = migration.get("returning")
        if self.state["active"] != target:
            if not migration["rollback"] or returning:
                self.fleet().deploy(reverse=True)
            restore = target if returning else original
            if self.state["active"] != restore:
                self.activate(restore, rollback=True)
        if self.state["active"] == target:
            previous = dict(original)
            if not returning:
                previous["return_peers"] = migration["peers"]
            self.state["previous"] = previous
        elif migration["original_previous"]:
            self.state["previous"] = migration["original_previous"]
        else:
            self.state.pop("previous", None)
        if "work_drift" in migration:
            self.state["work_drift"] = migration["work_drift"]
        if "peer_violations" in migration:
            self.state["peer_violations"] = migration["peer_violations"]
        del self.state["migration"]
        self.persist()
        if "work_drift" in migration:
            raise RuntimeError("Manager work changed; reconcile the recorded original identities")
        if "peer_violations" in migration:
            raise RuntimeError("unapproved peer observed; original cohort restored, late work unverified")

    def arm_drain(self, pending, deadline):
        # An old Node cannot hold calls. Enrol only the serving host that can
        # report a stable incarnation and a Manager connection across probes.
        reply = observe(lambda: self.live.serving_resident(pending, deadline), deadline)
        pending["manager_drain"] = dict(resident_generation=reply["resident_generation"],
                                        manager_connection=reply["manager_connection"],
                                        version=reply["version"], receipts=[])
        if "migration" in self.state:
            fleet = self.fleet()
            revision, rows = observe(lambda: fleet.snapshot(deadline), deadline)
            peers = {}
            for mid, row in rows.items():
                if row["version"] != fleet.state["peers"][mid]["version"] or peer_update.DRAIN not in row["capabilities"]:
                    raise ValueError("unverified remote controller before enrollment")
                remote = fleet.probe(mid, deadline)
                pin = dict(resident_generation=remote["resident_generation"],
                           manager_connection=remote["manager_connection"], version=row["version"], receipts=[])
                peers[mid] = dict(machine_uid=row["machine_uid"], manager_drain=pin)
            pending.update(manager_peers=peers, peers_revision=revision)
        self.persist()
        for mid, member in self.members(pending):
            if self.drain_snapshot(pending, deadline, mid) != member["manager_drain"]["manager_connection"]:
                raise ValueError("Manager connection changed during enrollment")

    @staticmethod
    def members(pending):
        yield None, pending
        yield from pending.get("manager_peers", {}).items()

    def probe(self, pending, deadline, mid):
        if mid is None:
            return self.live.resident_probe(pending, deadline)
        reply = self.fleet().probe(mid, deadline)
        if reply["resident_generation"] != pending["manager_peers"][mid]["manager_drain"]["resident_generation"]:
            raise ValueError("remote resident changed during the drain")
        return reply

    def drain_snapshot(self, pending, deadline, mid=None, *, after=None, settled=False, allow_held=False):
        member = pending if mid is None else pending["manager_peers"][mid]
        pin = member["manager_drain"]
        release = member.get("manager_release")

        def read():
            reply = self.probe(pending, deadline, mid)
            proof = reply.get("manager_drain")
            if not proof or proof.get("epoch") != pending["epoch"] or proof.get("phase") != pending["phase"]:
                raise RuntimeError("waiting for current resident proof")
            complete = proof.get("inventory_complete") is True
            if not complete and proof.get("receipts") is None:
                # The resident is still persisting a call admitted at the
                # release boundary. No inventory has been observed yet.
                raise RuntimeError("waiting for the pending receipt write")
            receipts = tool_receipts(pin["receipts"], proof.get("receipts"), complete)
            if receipts != pin["receipts"]:
                pin["receipts"] = receipts
                try:
                    save(self.receipt, self.state)
                except OSError as error:
                    raise ValueError("failed to record original tool identities") from error
            if not complete or reply.get("manager_drain_epoch") != pending["epoch"] or proof.get("released") is not bool(release):
                raise RuntimeError("waiting for resident drain acknowledgement")
            connection = reply["manager_connection"]
            if connection == after:
                raise RuntimeError("waiting for a fresh resident connection")
            if release and connection != release["manager_connection"]:
                raise ValueError("Manager connection changed after release")
            if any(r["state"] == "uncertain" or (release and not allow_held and r["state"] == "held") for r in receipts):
                raise RuntimeError("waiting for original tool outcomes")
            if settled and reply.get("settled") is not True:
                if (allow_held and mid is None and pending["phase"] == "reverting"
                        and any(r["state"] == "held" for r in receipts)):
                    return None
                raise RuntimeError("waiting for final resident settlement")
            return connection

        return observe(read, deadline)

    def observe_clients(self, generation, pending, joined, deadline, revision, *, released=False):
        def probe():
            health, _ = self.live.admitted(generation, pending, joined["version"], joined["since"], deadline)
            self.live.check_inventory(health, pending)
            current, _ = self.fleet().participants(health)
            if current != revision:
                raise ValueError("peer membership changed during handover")
            if "manager_watch" not in pending:
                return
            proof = health.get("source_clients")
            if (not proof or proof.get("epoch") != pending["epoch"] or proof.get("held") is not (not released)
                    or proof.get("inventory_complete") is not True):
                raise RuntimeError("waiting for the client operation inventory")
            clients = pending.setdefault("client_receipts", {})
            changes = peer_update.client_receipts(clients, proof)
            if changes != clients:
                pending["client_receipts"] = changes
                self.persist()
            if proof.get("in_flight") != 0 or released and (proof.get("anonymous_waiting") != 0 or "waiting" in changes.values()):
                raise RuntimeError("waiting for original client outcomes")

        observe(probe, deadline)

    def observe_work(self, pending, point, deadline):
        if point != "pre_watch" and "manager_work" not in pending:
            return
        migration = self.state["migration"]
        current = observe(lambda: handover_work.capture(self.live, deadline), deadline)
        if point == "pre_watch":
            handover_work.ready(current, pending["handover_by"] / 1000 + 4.95)
            pending["manager_work"] = current
            self.persist()
            return
        original = pending["manager_work"]
        changed = handover_work.changes(original, current)
        if changed:
            drift = migration.setdefault("work_drift", dict(epoch=pending["epoch"], original=original, observations=[]))
            delta = {name: current[name] for name in changed}
            drift["observations"].append(dict(phase=pending["phase"], point=point, changed=delta))
            self.persist()
            if pending["phase"] == "verifying" and point == "rejoined":
                raise ValueError("Manager work changed before release")

    def reconcile(self, generation, pending, joined, deadline, *, allow_abandoned_held=False):
        if "manager_drain" not in pending:
            return
        remote = "manager_peers" in pending
        if remote:
            revision, _ = observe(lambda: self.fleet().snapshot(deadline), deadline)
        grants = {}
        for mid, member in self.members(pending):
            after = member.get("manager_watch") if not remote or pending.get("watch_armed") else None
            connection = self.drain_snapshot(pending, deadline, mid, after=after)
            grants[mid] = dict(resident_generation=member["manager_drain"]["resident_generation"],
                               manager_connection=connection)
        if remote:
            self.observe_clients(generation, pending, joined, deadline, revision)
            self.observe_work(pending, "rejoined", deadline)
        else:
            health, _ = self.live.admitted(generation, pending, joined["version"], joined["since"], deadline)
            self.live.check_inventory(health, pending)
        for mid, member in self.members(pending):
            member["manager_release"] = grants[mid]
        self.persist()
        if remote:
            # Deliver all grants before waiting on any one of their replies.
            # An original input can depend on a completion from another host.
            for mid, _ in self.members(pending):
                self.probe(pending, deadline, mid)
            self.observe_clients(generation, pending, joined, deadline, revision, released=True)
        grace_until = (min(time.monotonic() + 0.25, deadline - 1.5)
                       if allow_abandoned_held and pending["phase"] == "reverting" else None)
        for mid, member in self.members(pending):
            if grace_until is not None:
                if any(r["state"] == "held" for r in member["manager_drain"]["receipts"]) and grace_until > time.monotonic():
                    try:
                        self.drain_snapshot(pending, grace_until, mid)
                        continue
                    except TimeoutError:
                        remaining(deadline)
                self.drain_snapshot(pending, deadline, mid, allow_held=True)
                if any(r["state"] == "held" for r in member["manager_drain"]["receipts"]):
                    pending["abandoned_held_settled"] = True
            else:
                self.drain_snapshot(pending, deadline, mid)
        if remote or pending.get("defer_node"):
            if remote:
                self.observe_clients(generation, pending, joined, deadline, revision, released=True)
            # Manager work immutability is verified at rejoined before manager_release opens admission;
            # post-release mutations are live execution reconciled via tool and client receipts.
            # No participant can be rearmed once one of them has accepted
            # settlement. Persist the common decision before the first ack.
            settlement = dict(since=joined["since"], version=joined["version"])
            if remote:
                settlement["revision"] = revision
            pending["settlement"] = settlement
            pending["resident_settled"] = True
            for member in pending.get("manager_peers", {}).values():
                member["settled"] = True
            self.persist()
            self.settle(generation, pending, deadline, allow_abandoned_held=allow_abandoned_held)
        else:
            health, _ = self.live.admitted(generation, pending, joined["version"], joined["since"], deadline)
            self.live.check_inventory(health, pending)
            if self.live.manager(deadline)["since"] != joined["since"]:
                raise ValueError("Manager changed during reconciliation")
        counts = {s: sum(r["state"] == s for _, m in self.members(pending)
                         for r in m["manager_drain"]["receipts"]) for s in ("completed", "failed")}
        print(f"resident tools: {pending['phase']} epoch={pending['epoch']} "
              f"completed={counts['completed']} failed={counts['failed']}")

    def settle(self, generation, pending, deadline, *, allow_abandoned_held=False):
        joined = pending["settlement"]
        revision = joined.get("revision")
        needs_legacy_reset = False
        for mid, _ in self.members(pending):
            settled_conn = self.drain_snapshot(
                pending, deadline, mid, settled=True,
                allow_held=allow_abandoned_held and pending["phase"] == "reverting")
            if settled_conn is None:
                needs_legacy_reset = True
        if revision is not None:
            self.observe_clients(generation, pending, joined, deadline, revision, released=True)
        health, _ = self.live.admitted(generation, pending, joined["version"], joined["since"], deadline)
        self.live.check_inventory(health, pending)
        if revision is not None and self.fleet().participants(health)[0] != revision:
            raise ValueError("peer membership changed at settlement")
        if self.live.manager(deadline)["since"] != joined["since"]:
            raise ValueError("Manager changed during reconciliation")
        if needs_legacy_reset:
            pending["legacy_held_reset"] = True
            self.persist()

    def withdraw_manager(self, generation, pending, deadline):
        # The old watcher can still be draining after the old file is back.
        # Pin both connections *after* restoration. Never replay rejoin on a
        # lost reply: the watcher itself may have won the race.
        if "manager_watch" not in pending or pending.get("withdrawal_started"):
            return
        if "manager_peers" in pending and not pending.get("watch_armed"):
            return
        def pair():
            joined = self.live.manager(deadline)
            connections = {mid: self.probe(pending, deadline, mid)["manager_connection"]
                           for mid, _ in self.members(pending)}
            health, _ = self.live.admitted(generation, pending, joined["version"], joined["since"], deadline)
            self.live.check_inventory(health, pending)
            current = self.live.manager(deadline)
            if (current["since"], current["version"]) != (joined["since"], joined["version"]):
                raise RuntimeError("Manager changed while observing the restored resident")
            return joined, connections

        joined, connections = observe(pair, deadline)
        for mid, member in self.members(pending):
            member["manager_watch"] = connections[mid]
        pending["rejoin_after"] = joined["since"]
        pending["withdrawal_started"] = True
        save(self.receipt, self.state)
        if joined["version"] == generation["roles"]["manager"]["version"]:
            try:
                control(self.root / "run/manager-handover.sock", {"op": "rejoin"}, deadline)
            except (RuntimeError, OSError):
                remaining(deadline)

    def stage_settled_resident(self, target, pending, deadline):
        """Stage a deferred local resident only after Manager handover settlement is durable."""
        if not pending.get("defer_node") or "node" not in pending.get("changed", ()):
            return
        record = target["roles"]["node"]
        prior = self.state["active"]["roles"]["node"]
        live = self.root / record["path"]
        actual = digest(live)
        if actual != record["file_sha256"]:
            if actual != prior["file_sha256"]:
                raise ValueError("unexpected node replacement")
            pending["observer_retiring"] = True
            self.persist()
            with tempfile.TemporaryDirectory(dir=self.releases) as work:
                staged = Path(work) / "node"
                os.link(self.stored(record), staged)
                os.replace(staged, live)
        self.live.verify_staged_node(target, deadline)
        serving = pending.get("manager_drain", {}).get("version")
        if serving and serving != record["version"]:
            print(f"pending_reload: {record['version']} staged, serving version {serving}")

    def rebind_promoted_resident(self, active, pending, deadline, *, had_release):
        """Re-pin a pre-watch withdrawal whose local resident already promoted to the candidate."""
        # Only valid when Manager cut never started and the exited resident recorded zero tool calls.
        if (had_release or pending.get("child") or "manager_drain" not in pending
                or "node" not in pending.get("changed", ())
                or pending.get("watch_armed") or "manager_watch" in pending
                or pending.get("withdrawal_started") or "settlement" in pending
                or pending.get("resident_settled")):
            return
        pin = pending["manager_drain"]
        if pin.get("receipts"):
            return
        candidate_node = pending["candidate"]["roles"].get("node")
        active_manager = active["roles"].get("manager")
        if not candidate_node or not active_manager or candidate_node["version"] == pin["version"]:
            return
        if (digest(self.root / active_manager["path"]) != active_manager["file_sha256"]
                or digest(self.root / candidate_node["path"]) != candidate_node["file_sha256"]):
            return
        joined = self.live.manager(deadline)
        if joined["version"] != active_manager["version"] or child_manager(joined):
            return
        reply = control(self.root / "node.sock", {"kind": "ping"}, deadline)
        node_program = Path(candidate_node["path"]).name
        if (reply.get("standby") or reply.get("machine_id") != pending["local_node"]
                or reply.get("machine_uid") != pending["resident"]["uid"]
                or reply.get("program") != node_program
                or reply.get("version") != candidate_node["version"]
                or not all(isinstance(reply.get(k), str) and reply[k]
                           for k in ("resident_generation", "manager_connection"))
                or reply["resident_generation"] == pin["resident_generation"]):
            return
        online, _ = self.live.roster(deadline)
        local = next((m for m in online if m["id"] == pending["local_node"]), None)
        if not local or local.get("node_incompatible") or local.get("node_version") != candidate_node["version"]:
            return
        info = self.live.resident_info(local, pending["candidate"], deadline)
        if (info is None or info.get("machine_uid") != pending["resident"]["uid"]
                or peer_update.DRAIN not in (info.get("capabilities") or ())):
            return
        # Re-pin to the promoted resident and immediately prove OpenHandover enrollment; restore
        # the original pin if enrollment fails (e.g., unresolved sealed ledger or connection drift).
        old_resident, old_drain = pending["resident"], pending["manager_drain"]
        pending["resident"] = dict(old_resident, version=candidate_node["version"])
        pending["manager_drain"] = dict(resident_generation=reply["resident_generation"],
                                        manager_connection=reply["manager_connection"],
                                        version=candidate_node["version"], receipts=[])
        save(self.receipt, self.state)
        try:
            if self.drain_snapshot(pending, deadline) != reply["manager_connection"]:
                raise ValueError("Manager connection changed during recovery enrollment")
        except Exception:
            pending["resident"], pending["manager_drain"] = old_resident, old_drain
            save(self.receipt, self.state)
            raise

    def reset_legacy_held_resident(self, active, pending):
        """Cycle a legacy local resident wedged on abandoned held receipts via normal self-exec."""
        old_node = active["roles"]["node"]
        candidate_node = pending["candidate"]["roles"].get("node")
        if not candidate_node or candidate_node["file_sha256"] == old_node["file_sha256"]:
            raise RuntimeError("legacy local resident cannot settle abandoned held receipts without alternate node binary")
        old_stored, cand_stored = self.stored(old_node), self.stored(candidate_node)
        if digest(old_stored) != old_node["file_sha256"] or digest(cand_stored) != candidate_node["file_sha256"]:
            raise ValueError("stored node executable digest mismatch during legacy resident reset")
        old_gen = pending["manager_drain"]["resident_generation"]
        local_id = pending["local_node"]
        local_uid = pending["resident"]["uid"]
        node_program = Path(old_node["path"]).name
        live_path = self.root / old_node["path"]
        deadline = time.monotonic() + LOCAL_PROMOTION_SECONDS

        def wait_ready(gen_obj, version):
            machine = dict(id=local_id, manager="assistant", machine_uid=local_uid, node_version=version)
            observe(lambda: self.live.resident_ready(machine, gen_obj, deadline), deadline)

        def swap_binary(stored_path, expected_sha):
            actual = digest(live_path)
            if actual == expected_sha:
                return
            if actual not in (old_node["file_sha256"], candidate_node["file_sha256"]):
                raise ValueError("unexpected local node executable during legacy resident reset")
            with tempfile.TemporaryDirectory(dir=self.releases) as work:
                staged = Path(work) / "node"
                os.link(stored_path, staged)
                os.replace(staged, live_path)

        def wait_generation(want_version):
            def ready():
                health, _ = self.live.read("/api/v1/health?source_probe=1", deadline)
                inv = health.get("source_inventory") or {}
                if inv.get(local_id) != want_version:
                    raise RuntimeError("waiting for local resident self-exec")
                reply = control(self.root / "node.sock", {"kind": "ping"}, deadline)
                if (reply.get("standby") or reply.get("machine_id") != local_id
                        or reply.get("machine_uid") != local_uid or reply.get("program") != node_program
                        or reply.get("version") != want_version
                        or not reply.get("resident_generation")
                        or reply["resident_generation"] == old_gen):
                    raise RuntimeError("waiting for fresh local resident generation")
                return reply["resident_generation"]

            return observe(ready, deadline)

        with budget(deadline):
            cur = observe(lambda: control(self.root / "node.sock", {"kind": "ping"}, deadline), deadline)
            if cur.get("resident_generation") == old_gen:
                wait_ready(active, old_node["version"])
                swap_binary(cand_stored, candidate_node["file_sha256"])
                wait_generation(candidate_node["version"])
            # old_gen has exited and zero uncertain receipts exist; clear the orphaned sealed
            # ledger so subsequent Manager upgrades do not fail OpenHandover on abandoned held rows.
            if any(r["state"] == "uncertain" for r in pending["manager_drain"].get("receipts", ())):
                raise ValueError("refusing to clear sealed ledger with uncertain receipts")
            (self.root / "manager-tools.sealed").unlink(missing_ok=True)
            cur = observe(lambda: control(self.root / "node.sock", {"kind": "ping"}, deadline), deadline)
            if cur.get("version") != old_node["version"] or digest(live_path) != old_node["file_sha256"]:
                wait_ready(pending["candidate"], cur.get("version") or candidate_node["version"])
                swap_binary(old_stored, old_node["file_sha256"])
                wait_generation(old_node["version"])
            self.live.smoke(active, pending, deadline)
            self.outcome("rolled_back")
            self.finish()

    def restore_resident(self, active, pending, deadline, *, allow_held=False):
        # Persist settlement before retiring the only host that can account
        # for these attempts. Recovery after this point checks the restored
        # installation without asking a different host for the old ledger.
        old = active["roles"]["node"]
        live = self.root / old["path"]
        if not pending.get("resident_settled"):
            pending["resident_settled"] = True
            save(self.receipt, self.state)
        actual = digest(live)
        if actual != old["file_sha256"]:
            if actual != pending["candidate"]["roles"]["node"]["file_sha256"]:
                raise ValueError("resident image changed during withdrawal")
            self.drain_snapshot(pending, deadline, settled=True, allow_held=allow_held)
            if "settlement" in pending:
                pending["observer_retiring"] = True
                self.persist()
            with tempfile.TemporaryDirectory(dir=self.releases) as work:
                restore = Path(work) / "node"
                os.link(self.stored(old), restore)
                os.replace(restore, live)
        self.live.smoke(active, pending, deadline)

    def switch(self, before, after, pending, deadline):
        """Only the serialized edge queue can settle a switch with a lost reply."""
        recovery = pending["phase"] == "reverting"
        reverse = recovery or pending["rollback"]
        changes = pending["changed"]
        if "hub" in changes and "child" not in pending:
            _, joined = self.live.roster(deadline)
            pending["child"] = child_manager(joined)
            save(self.receipt, self.state)
        # The slot starts its child from disk. A service watches that path, so
        # keep its current executable until the edge has moved the route.
        child = pending.get("child")
        order = ("manager", "hub") if child else ("hub", "manager")
        if "hub" in changes or "manager" in changes:
            target = after["roles"].get("manager", after["roles"]["hub"])["version"]
            pending["admit_managers"] = [target]
            if not child and "manager" in changes:
                # The watched file does not prove what the service runs. A
                # rejected executable leaves the verified predecessor serving.
                pending["admit_managers"] = [before["roles"]["manager"]["version"]]
                if recovery:
                    pending["admit_managers"].append(target)
            pending["handover_by"] = int((time.time() + remaining(deadline)) * 1000)
            save(self.receipt, self.state)
        with tempfile.TemporaryDirectory(dir=self.releases) as work:
            temp = Path(work)
            for role in ("node", *order, "web"):
                if role == "hub" and not recovery and not child and "manager" in changes and pending.get("resident"):
                    self.arm_drain(pending, deadline)
                if role == "node" and (pending.get("defer_node") or recovery and "manager_drain" in pending):
                    continue  # keep the observer through handover and receipt reconciliation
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
                    check_target(after)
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
                        if role == "manager" and not child:
                            joined = self.live.before_service_reload(after, pending, deadline)
                            if not recovery and "manager_drain" in pending:
                                for mid, member in self.members(pending):
                                    connection = self.drain_snapshot(pending, deadline, mid)
                                    if connection != member["manager_drain"]["manager_connection"]:
                                        raise ValueError("unexpected Manager reconnect before replacement")
                                    member["manager_watch"] = connection
                                pending["rejoin_after"] = joined["since"]
                                if "manager_peers" in pending:
                                    self.persist()
                                    self.observe_clients(after, pending, joined, deadline, pending["peers_revision"])
                                    self.observe_work(pending, "pre_watch", deadline)
                                    self.observe_clients(after, pending, joined, deadline, pending["peers_revision"])
                                    pending["watch_armed"] = True
                            elif recovery and "manager_peers" in pending:
                                revision, _ = observe(lambda: self.fleet().snapshot(deadline), deadline)
                                for mid, _ in self.members(pending):
                                    self.drain_snapshot(pending, deadline, mid)
                                self.observe_clients(after, pending, joined, deadline, revision)
                                self.observe_work(pending, "pre_withdrawal", deadline)
                            pending["admit_managers"] = [record["version"]]
                            save(self.receipt, self.state)
                        os.link(stored, temp / role)
                        os.replace(temp / role, live)
                if role == "hub" and (not recovery or pending.get("edge_requested", True)):
                    self.switch_hub(record, prior, pending, recovery, deadline)
                remaining(deadline)
            if recovery:
                self.withdraw_manager(after, pending, deadline)
        if pending.get("rejoin"):
            control(self.root / "run/manager-handover.sock", {"op": "rejoin"}, deadline)

    def switch_hub(self, record, prior, pending, recovery, deadline):
        child = pending["child"]
        request = dict(t="switch", kind="rollback" if recovery or pending["rollback"] else "deploy",
                       binary=str(self.root / record["path"]), prev=str(self.stored(prior)),
                       version=record["version"], source_from=prior["version"], child=child)
        status = edge(self.root, {"t": "status"}, deadline) if child or not recovery else {}
        # A switch can outlive the caller's deadline. Only the Edge can hold
        # the child Manager's admission fence until that switch finishes.
        if child and not status.get("source_barrier"):
            raise RuntimeError("child Manager handover requires a Hub Edge with source_barrier")
        if not recovery:
            if hub_program(status) != Path(prior["path"]).name or status.get("version") != prior["version"]:
                raise ValueError("serving slot changed during transaction")
            request["pid"] = status["pid"]
            pending["edge_requested"] = True
            save(self.receipt, self.state)
        edge(self.root, request, deadline)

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
        if "settlement" in pending and pending["phase"] == "verifying":
            with budget(deadline):
                target = pending["candidate"]
                if not pending.get("observer_retiring"):
                    self.settle(target, pending, deadline)
                self.stage_settled_resident(target, pending, deadline)
                self.verify(target, installed=True)
                self.accept(target)
            return
        if "migration" in self.state:
            self.state["migration"]["withdrawing"] = True
        was_blocked = pending["phase"] == "rollback_blocked"
        had_release = any("manager_release" in member for _, member in self.members(pending))
        pending["phase"] = "reverting"
        if not pending.get("resident_settled"):
            for _, member in self.members(pending):
                member.pop("manager_release", None)
                member.pop("settled", None)
        if not pending.get("withdrawal_started"):
            pending.pop("rejoin_after", None)
        try:
            with budget(deadline):
                pending["handover_by"] = int((time.time() + remaining(deadline)) * 1000)
                save(self.receipt, self.state)
                self.verify(active)
                if not pending.get("resident_settled"):
                    self.rebind_promoted_resident(active, pending, deadline, had_release=had_release)
                    self.switch(pending["candidate"], active, pending, deadline)
                    joined = self.live.smoke(active, pending, deadline)
                    self.reconcile(active, pending, joined, deadline, allow_abandoned_held=was_blocked)
                elif ("settlement" in pending and not pending.get("observer_retiring")
                      and not pending.get("legacy_held_reset")):
                    self.settle(active, pending, deadline, allow_abandoned_held=was_blocked)
                if not pending.get("legacy_held_reset"):
                    if "manager_drain" in pending and "node" in pending["changed"]:
                        self.restore_resident(active, pending, deadline,
                                              allow_held=bool(pending.get("abandoned_held_settled")))
                    self.outcome("rolled_back")
                    self.finish()
            if self.state.get("pending") and self.state["pending"].get("legacy_held_reset"):
                self.reset_legacy_held_resident(active, pending)
        except Exception as error:
            self.state = json.loads(self.receipt.read_bytes())
            if not self.state.get("pending"):
                raise
            self.state["pending"]["phase"] = "rollback_blocked"
            if not self.state["pending"].get("resident_settled"):
                for _, member in self.members(self.state["pending"]):
                    member.pop("manager_release", None)
            self.outcome("failed")
            save(self.receipt, self.state)
            raise RuntimeError(f"rollback_blocked: {error}") from error

    def finish(self):
        pending = self.state["pending"]
        completed = self.state.copy()
        del completed["pending"]
        save(self.receipt, completed)
        del self.state["pending"]
        if "web_stage" in pending:
            name = pending["web_stage"]
            if not re.fullmatch(r"\.web-[a-z0-9_]+", name):
                raise ValueError("invalid transaction stage")
            shutil.rmtree(self.releases / name)

    def accept(self, target):
        if self.state["pending"]["changed"] or target.get("packages") != self.state["active"].get("packages"):
            self.state["previous"] = self.state["active"]
        self.state["active"] = target
        self.outcome("updated")
        self.finish()

    def activate(self, target, rollback=False):
        deadline = time.monotonic() + (4.95 if rollback else 18)
        try:
            with budget(deadline):
                self.handover(target, rollback, deadline)
                self.accept(target)
        except Exception:
            # A deadline during fsync or cleanup may follow a committed
            # rename. Use the durable owner before deciding to reverse.
            self.state = json.loads(self.receipt.read_bytes())
            if self.state.get("pending") and "settlement" not in self.state["pending"]:
                self.recover(deadline if rollback else None)
            raise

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
            check_target(target, refresh=True)
        self.state["epoch"] += 1
        child = child_manager(joined)
        local = [m for m in online if m["kind"] == "local" and m.get("manager", "assistant") == "assistant"]
        pending = dict(epoch=self.state["epoch"], phase="verifying", candidate=target, changed=changes,
                       machines=sorted(m["id"] for m in online), child=child, rollback=rollback, edge_requested=False,
                       local_machines=sorted(m["id"] for m in local))
        if attempt := os.environ.get("PERSONA_SOURCE_ATTEMPT"):
            pending["attempt"] = json.loads(attempt)
        service_cut = not child and "manager" in changes and "node" in target["roles"]
        if "node" in changes or service_cut:
            if len(local) > 1:
                raise ValueError("cannot identify local node")
            if local:
                pending["local_node"] = local[0]["id"]
                # A prior release can still be staged. Pin the serving host, not the file it is watching.
                if info := self.live.resident_info(local[0], target, deadline):
                    pending["resident"] = dict(manager=local[0]["manager"], uid=local[0]["machine_uid"], version=info["version"])
                    if (service_cut and "node" in changes
                            and info["version"] != target["roles"]["node"]["version"]
                            and peer_update.DRAIN in (info.get("capabilities") or ())):
                        # Keep the live observer's executable unchanged until Manager handover settles.
                        self.live.verify_staged_node(target, deadline, self.stored(target["roles"]["node"]))
                        pending["defer_node"] = True
            if service_cut and "resident" not in pending:
                raise ValueError("missing local resident for Manager handover")
        temporary = pending.get("local_node") and "resident" not in pending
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
        joined = self.live.smoke(target, pending, min(deadline, time.monotonic() + 9))
        if not rollback:
            check_target(target)
        self.reconcile(target, pending, joined, deadline)
        self.stage_settled_resident(target, pending, deadline)
