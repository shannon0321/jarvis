"""Stage the attached residents through the authenticated source Hub."""
import base64
import json
from pathlib import Path
import re
import subprocess
import time
import urllib.error
import urllib.parse

from . import release_report
from .release_gc import digest

# proto.UploadChunkBytes, nodeupdate.MaxSize and the devices transfer budget.
CHUNK = 1 << 20
MAX_SIZE = 256 << 20
TRANSFER_SECONDS = 15 * 60
IDENTITY = ("manager_id", "machine_uid", "os", "arch", "executable")
DRAIN = "manager_drain_v1"


def client_receipts(previous, proof):
    """Retain the original operation and message IDs. Never resend them."""
    waiting, receipts = proof.get("waiting"), proof.get("receipts")
    if not isinstance(waiting, list) or not isinstance(receipts, list):
        raise ValueError("missing client operation identities")
    current = {}
    for item in [dict(id=key, state="waiting") for key in waiting] + receipts:
        key, state = item.get("id"), item.get("state")
        if not isinstance(key, str) or not key or key in current or state not in ("waiting", "completed", "failed"):
            raise ValueError("unresolved or duplicate client operation")
        current[key] = state
    for key, state in previous.items():
        if key not in current and state == "waiting" and proof.get("in_flight"):
            current[key] = state
            continue
        if key not in current or state != "waiting" and state != current[key]:
            raise ValueError("lost or changed client receipt")
    return current


def request(config, mid, peer, action, params, deadline):
    path = "/api/v1/machines/" + urllib.parse.quote(mid, safe="") + "/node-update/" + action
    body = {k: peer[k] for k in IDENTITY}
    if params is not None:
        body["params"] = params
    left = deadline - time.monotonic()
    if left <= 0:
        raise TimeoutError("node relay deadline expired")
    raw, _ = release_report.request(config, path, True, min(45, left), body)
    return json.loads(raw)


def identities(rows):
    """Only already enrolled machines of the built-in Manager can participate."""
    peers = {}
    for row in rows:
        if row.get("manager") != "assistant" or row["kind"] == "local":
            continue
        if (row["kind"] not in ("link", "service", "ssh", "tailcat") or row.get("trust")
                or row.get("node_incompatible") or row.get("deploying") or not row.get("machine_uid")
                or not row.get("node_version") or not row.get("os") or not row.get("arch")):
            raise ValueError("unverified remote source")
        if row["id"] in peers or any(p["machine_uid"] == row["machine_uid"] for p in peers.values()):
            raise ValueError("ambiguous remote source")
        peers[row["id"]] = dict(manager_id=row["manager"], machine_uid=row["machine_uid"],
                                os=row["os"], arch=row["arch"], version=row["node_version"])
    return peers


def attached(health, local):
    """One authenticated report, including its membership revision."""
    peers = health.get("source_peers")
    revision = health.get("source_peers_revision")
    if (health.get("source_peers_complete") is not True or type(revision) is not int
            or not isinstance(peers, dict) or local not in peers or not health.get("source_admission")
            or health.get("source_inventory") != {mid: p.get("version") for mid, p in peers.items()}):
        raise RuntimeError("waiting for the complete connected peer inventory")
    return revision, {mid: p for mid, p in peers.items() if mid != local and p.get("manager_id") == "assistant"}


def verify_identity(peer, expected):
    if (not peer.get("connected_at") or not Path(peer["executable"]).is_absolute()
            or peer["program"] not in ("personad", "persona-node") or peer.get("node_update") is not True
            or not {"node_update", "node_update_stage"}.issubset(peer.get("capabilities") or ())
            or any(peer.get(k) != v for k, v in expected.items())):
        raise ValueError("remote resident identity or update capability changed")


def package(root, generation, peer):
    platform = peer["os"] + "-" + peer["arch"]
    record = generation.get("packages", {}).get(platform, {}).get(peer["program"])
    if not record or not record.get("version") or record.get("input_key") != record["version"]:
        raise ValueError("missing verified resident package")
    path = root / record["path"]
    if path.name != peer["program"] or digest(path) != record["file_sha256"]:
        raise ValueError("resident package digest mismatch")
    return record


def retained(root, peer, proof, predecessor):
    """Recover an unindexed image only from an exact authenticated byte match."""
    if (any(proof.get(k) != peer[k] for k in ("machine_uid", "program", "executable", "version", "connected_at"))
            or not proof.get("revision") or not re.fullmatch("[0-9a-f]{64}", proof.get("sha256", ""))):
        raise ValueError("unverified remote executable")
    from .layer_inputs import compute_role_keys
    platform = peer["os"] + "-" + peer["arch"]
    program = peer["program"]
    role = {"personad": "personad", "persona-node": "node"}[program]
    repo = Path(__file__).resolve().parents[2]
    for folder in (root / "releases/hub").glob("source-*-*"):
        match = re.fullmatch("source-([0-9a-f]{40})-[a-z0-9_]+", folder.name)
        if not match:
            continue
        path = folder / "nodes" / platform / program
        if (not path.is_file() or path.resolve() != path or path.stat().st_size != proof["size"]
                or digest(path) != proof["sha256"]):
            continue
        commit = match[1]
        meta = subprocess.check_output(["go", "version", "-m", path], text=True).splitlines()
        fields = {line.strip().split("\t", 1)[1] for line in meta if line.startswith("\tbuild\t")}
        if not {"vcs.revision=" + commit, "GOOS=" + peer["os"], "GOARCH=" + peer["arch"]} <= fields:
            continue
        def git(*args):
            return subprocess.check_output(["git", *args], cwd=repo, text=True).strip()
        git("merge-base", "--is-ancestor", commit, predecessor)
        tree = git("rev-parse", commit + "^{tree}")
        if git("rev-parse", "--verify", "refs/release-gate/" + tree) != tree:
            raise ValueError("return image lacks a matching full gate record")
        key = compute_role_keys(repo, commit, platform)[role]
        if key != peer["version"]:
            raise ValueError("return image does not match the serving role")
        return dict(input_key=key, version=key, path=str(path.relative_to(root)),
                    folder=folder.name, file_sha256=proof["sha256"])
    raise ValueError("no verified return image for serving resident")


class Fleet:
    """The source transaction owns the peer cohort and each issued upload ID."""

    def __init__(self, live, state, save, observe, pending=None):
        self.live, self.state, self.save, self.observe = live, state, save, observe
        self.pending = pending

    def inventory(self, health):
        revision, rows = attached(health, self.state["local"])
        expected = self.state["peers"]
        withdrawing = self.state.get("returning") or self.state.get("withdrawing")
        if self.pending is not None and "manager_peers" in self.pending:
            if (health.get("source_peer_epoch") != self.pending["epoch"]
                    or not isinstance(health.get("source_peer_violations"), dict)):
                raise RuntimeError("waiting for peer violation inventory")
            violations = health["source_peer_violations"]
            if violations:
                self.state.setdefault("peer_violations", {}).update(violations)
                self.save()
                if not withdrawing:
                    raise ValueError("unapproved peer during handover")
        if set(rows) - set(expected) and not withdrawing:
            raise ValueError("late remote source outside the migration")
        if set(expected) - set(rows):
            raise RuntimeError("waiting for original peer identities")
        # Only the original cohort may receive a pin, release or executable.
        for mid, member in expected.items():
            verify_identity(rows[mid], member["identity"])
        return revision, {mid: rows[mid] for mid in expected}

    def snapshot(self, deadline):
        health, _ = self.live.read("/api/v1/health?source_probe=1", deadline)
        bridge = self.state["hub"]
        if health.get("version") != bridge["version"] or health.get("commit") != bridge["built_from"]:
            raise ValueError("transport Hub changed")
        return self.inventory(health)

    def plan(self, target, predecessors, deadline):
        # Validate every reverse image before the first upload.
        _, rows = self.snapshot(deadline)
        for mid, row in rows.items():
            p = self.state["peers"][mid]
            if p["version"] != row["version"]:
                raise ValueError("controller changed before staging")
            p["identity"].update(program=row["program"], executable=row["executable"])
            p["before"] = None
            for generation in predecessors:
                key = row["os"] + "-" + row["arch"]
                prior = generation.get("packages", {}).get(key, {}).get(row["program"])
                if prior and prior["version"] == row["version"]:
                    p["before"] = package(self.live.root, generation, row)
                    break
            if not p["before"]:
                proof = request(self.live.config, mid, row, "digest", {}, deadline)
                if proof.get("machine_id") != mid:
                    raise ValueError("executable belongs to another machine")
                p["before"] = retained(self.live.root, row, proof, predecessors[0]["commit"])
            p["after"] = package(self.live.root, target, row)
            self.info(mid, row, deadline)
        self.save()

    def info(self, mid, row, deadline):
        info = request(self.live.config, mid, row, "info", None, deadline)
        if (any(info.get(k) != row[k] for k in ("machine_uid", "program", "version", "os", "arch", "executable"))
                or info.get("node_update") is not True
                or not {"node_update", "node_update_stage"}.issubset(info.get("capabilities") or ())):
            raise ValueError("connected resident no longer matches the peer inventory")
        return info

    def transfer(self, mid, direction, deadline):
        entry = self.state["peers"][mid]
        image = entry[direction]
        path = self.live.root / image["path"]
        _, rows = self.observe(lambda: self.snapshot(deadline), deadline)
        peer = rows[mid]
        info = self.info(mid, peer, deadline)
        needs_drain = direction == "after"
        if peer["version"] == image["version"]:
            if needs_drain and DRAIN not in info["capabilities"]:
                raise ValueError("installed controller lacks tool handover")
            return
        if peer["version"] != entry["before" if needs_drain else "after"]["version"]:
            raise ValueError("unrelated controller before upload")
        size = path.stat().st_size
        if not 0 < size <= MAX_SIZE or digest(path) != image["file_sha256"]:
            raise ValueError("invalid resident package")

        def send(action, **params):
            return request(self.live.config, mid, peer, action, params, deadline)

        begun = send("begin", size=size, sha256=image["file_sha256"], version=image["version"])
        uid = begun.get("id")
        if not isinstance(uid, str) or not uid:
            raise ValueError("invalid resident upload ID")
        upload = entry["upload"] = dict(id=uid, direction=direction, connected_at=peer["connected_at"], phase="uploading")
        self.save()
        try:
            offset = begun["offset"]
            if type(offset) is not int or not 0 <= offset <= size:
                raise ValueError("invalid resident resume offset")
            with path.open("rb") as f:
                f.seek(offset)
                while offset < size:
                    data = f.read(min(CHUNK, size - offset))
                    if not data:
                        raise ValueError("short resident package")
                    reply = send("chunk", id=uid, offset=offset, data=base64.b64encode(data).decode("ascii"))
                    offset += len(data)
                    if reply.get("offset") != offset:
                        raise ValueError("resident chunk was not acknowledged")
            _, current = self.snapshot(deadline)
            if current[mid]["connected_at"] != peer["connected_at"] or current[mid]["version"] != peer["version"]:
                raise ValueError("resident reconnected during upload")
        except Exception:
            self.abort(mid, deadline)
            raise
        upload["phase"] = "committing"
        self.save()
        try:
            reply = send("commit", id=uid, stage_while_busy=True)
        except urllib.error.HTTPError:
            raise
        except OSError:
            # Read back the running generation. Never repeat an ambiguous commit.
            pass
        else:
            if reply.get("id") != uid or reply.get("accepted") is not True:
                raise ValueError("resident did not accept the original upload")
        self.confirm(mid, deadline)

    def abort(self, mid, deadline):
        entry = self.state["peers"][mid]
        upload = entry["upload"]
        if upload["phase"] != "uploading":
            raise ValueError("cannot abort a possibly committed upload")
        reply = request(self.live.config, mid, entry["identity"], "abort", {"id": upload["id"]}, deadline)
        if reply.get("ok") is not True:
            raise ValueError("resident abort not acknowledged")
        del entry["upload"]
        self.save()

    def confirm(self, mid, deadline):
        entry = self.state["peers"][mid]
        upload = entry["upload"]
        version = entry[upload["direction"]]["version"]

        def rejoined():
            _, peers = self.snapshot(deadline)
            row = peers[mid]
            if row["connected_at"] == upload["connected_at"] or row["version"] != version:
                raise RuntimeError("waiting for staged controller and fresh connection")
            return row

        row = self.observe(rejoined, deadline)
        info = self.info(mid, row, deadline)
        if upload["direction"] == "after" and DRAIN not in info["capabilities"]:
            raise ValueError("replacement cannot acknowledge a tool drain")
        reply = request(self.live.config, mid, row, "confirm", {"version": version}, deadline)
        if reply.get("ok") is not True:
            raise ValueError("resident update confirmation failed")
        self.info(mid, row, deadline)
        entry["version"] = version
        del entry["upload"]
        self.save()

    def deploy(self, reverse=False):
        if reverse:
            self.state["withdrawing"] = True
            self.save()
        for mid in sorted(self.state["peers"], reverse=reverse):
            entry = self.state["peers"][mid]
            deadline = time.monotonic() + TRANSFER_SECONDS
            upload = entry.get("upload")
            if upload:
                if upload["phase"] == "uploading":
                    self.abort(mid, deadline)
                else:
                    self.confirm(mid, deadline)
            if reverse and (not entry.get("before") or entry["version"] == entry["before"]["version"]):
                continue
            self.transfer(mid, "before" if reverse else "after", deadline)

    def participants(self, health):
        revision, rows = self.inventory(health)
        for mid, row in rows.items():
            plan = self.state["peers"][mid]
            verify_identity(row, dict(plan["identity"], version=plan["version"]))
            if DRAIN not in row["capabilities"]:
                raise ValueError("tool drain capability missing")
        return revision, rows

    def probe(self, mid, deadline):
        entry = self.state["peers"][mid]
        identity = entry["identity"]
        reply = request(self.live.config, mid, identity, "drain", {}, deadline)
        if (reply.get("standby") or reply.get("machine_id") != mid or reply.get("version") != entry["version"]
                or reply.get("machine_uid") != identity["machine_uid"] or reply.get("program") != identity["program"]
                or not reply.get("resident_generation") or not reply.get("manager_connection")):
            raise ValueError("unexpected remote drain identity")
        return reply
