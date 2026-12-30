"""Switch a real hub behind its real edge while a long download runs, in a throwaway home on this machine.

Builds personad twice from this checkout (the same code, so the same database schema; two version strings, so an
answer says which slot gave it), starts `personad hub run` (the edge and its first slot) in a temporary
PERSONA_HOME on a free loopback port, and serves a large file from the hub's web directory. While a client reads that
file slowly (about 15 s), the edge switches to the second build over its control socket, the way `personad hub
switch` asks it. Requests keep coming meanwhile.

The overlapped switch must drain the old slot: the switch overlaps, new requests reach the new build at once, the old
slot is still alive finishing the download, and the download ends whole. The same run with PERSONA_HUB_OVERLAP=0 is the
strict order for contrast: the old slot stops first and the download is cut.

Prints one JSON summary line last, e.g.
  {"overlapped": true, "long_request_cut": false, "new_requests_on_new_slot": true, ..., "strict": {...}, "ok": true}
and exits 1 when the overlapped run does not hold up. Nothing outside the temporary directory is touched: no service,
no real ~/.persona, no port but the free loopback one it picks.

  python3 scripts/test/hub_overlap_e2e.py [--seconds 15] [--keep]
"""

import argparse
import hashlib
import json
import os
import platform
from pathlib import Path
import secrets
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[2]
SERVER = ROOT / "server"
LOOPBACK = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def build(out, version, number):
    tags = (SERVER / "build-tags.txt").read_text().strip()
    flags = f"-X main.version={version} -X main.build={number}"
    subprocess.run(["go", "build", "-tags", tags, "-trimpath", "-ldflags", flags, "-o", str(out), "./cmd/personad"],
                   cwd=SERVER, check=True)


def until(label, probe, seconds=60):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        result = probe()
        if result:
            return result
        time.sleep(0.1)
    raise AssertionError(f"timed out: {label}")


def control(path, message, seconds=120):
    """One request on the edge's control socket: its progress phases and its last answer."""
    with socket.socket(socket.AF_UNIX) as s:
        s.settimeout(seconds)
        s.connect(str(path))
        s.sendall((json.dumps(message) + "\n").encode())
        phases, buf = [], b""
        while True:
            chunk = s.recv(65536)
            if not chunk:
                raise AssertionError(f"the edge closed the control connection (phases {phases})")
            buf += chunk
            while b"\n" in buf:
                line, buf = buf.split(b"\n", 1)
                answer = json.loads(line)
                if answer.get("t") == "progress":
                    phases.append(answer.get("phase"))
                    continue
                return answer, phases


def health(port):
    """The hub's health answer, its version (which build answered) and the X-Persona-Build header; None if refused."""
    try:
        with LOOPBACK.open(f"http://127.0.0.1:{port}/api/v1/health", timeout=10) as r:
            body = json.loads(r.read())
            return {"version": body.get("version"), "build_header": r.headers.get("X-Persona-Build")}
    except (urllib.error.URLError, OSError, ValueError):
        return None


def alive(pid):
    try:
        os.kill(pid, 0)
        return True
    except ProcessLookupError:
        return False
    except PermissionError:
        return True


class SlowDownload(threading.Thread):
    """Reads url at about rate bytes a second: a slow client, so the slot's handler stays in flight."""

    def __init__(self, url, rate):
        super().__init__(daemon=True)
        self.url, self.rate = url, rate
        self.got, self.digest, self.error, self.started = 0, hashlib.sha256(), None, threading.Event()

    def run(self):
        try:
            with LOOPBACK.open(self.url, timeout=60) as r:
                began = time.monotonic()
                while True:
                    chunk = r.read(64 << 10)
                    if not chunk:
                        break
                    self.got += len(chunk)
                    self.digest.update(chunk)
                    self.started.set()
                    ahead = self.got / self.rate - (time.monotonic() - began)
                    if ahead > 0:
                        time.sleep(ahead)
        except Exception as e:  # what cut it is the finding
            self.error = repr(e)
        finally:
            self.started.set()


class Requests(threading.Thread):
    """New requests all along: how many, which build answered, how many failed."""

    def __init__(self, port):
        super().__init__(daemon=True)
        self.port, self.stop, self.ok, self.failed, self.versions = port, threading.Event(), 0, 0, []

    def run(self):
        while not self.stop.is_set():
            answer = health(self.port)
            if answer:
                self.ok += 1
                self.versions.append((time.monotonic(), answer["version"]))
            else:
                self.failed += 1
            time.sleep(0.05)


def scenario(base, old, new, seconds, strict):
    home = base / ("strict" if strict else "overlap")
    state = home / "state"
    web = state / "web"
    (web / "assets").mkdir(parents=True)
    port = free_port()
    (state / "hub.json").write_text(json.dumps({
        "listen": f"127.0.0.1:{port}", "public_url": f"http://127.0.0.1:{port}", "token": secrets.token_hex(24),
        "machines": [], "mesh": {"discovery": False},
    }))
    entry = "/assets/main-overlap.js"
    (web / "index.html").write_text(f'<!doctype html><html><head><script type="module" src=".{entry}"></script></head></html>')
    (web / ".build.json").write_text(json.dumps({"built_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())}))
    rate = 3 << 20
    payload = os.urandom(1 << 20) * (rate * seconds >> 20)
    (web / "assets" / "large-overlap.bin").write_bytes(payload)
    want = hashlib.sha256(payload).hexdigest()
    env = {
        "HOME": str(home), "PERSONA_HOME": str(state), "XDG_CONFIG_HOME": str(home / "config"),
        "XDG_DATA_HOME": str(home / "data"), "XDG_CACHE_HOME": str(home / "cache"), "TMPDIR": str(home / "tmp"),
        "PATH": "/usr/bin:/bin", "PERSONA_LOCAL_NODE": "0", "TZ": "UTC",
    }
    (home / "tmp").mkdir()
    if strict:
        env["PERSONA_HUB_OVERLAP"] = "0"
    bin_dir = state / "bin"
    bin_dir.mkdir()
    first, second = bin_dir / "personad", bin_dir / "personad-next"
    shutil.copy2(old, first)
    shutil.copy2(new, second)
    log = open(home / "hub.log", "wb")
    hub = subprocess.Popen([str(first), "hub", "run"], env=env, stdout=log, stderr=log, start_new_session=True)
    result = {"port": port}
    try:
        until("the hub answers", lambda: (health(port) or {}).get("version") == "overlap-old", 90)
        ctl = state / "run" / "hub-edge.sock"
        before, _ = control(ctl, {"t": "status"}, 10)
        result["build_header"] = (health(port) or {}).get("build_header")
        download = SlowDownload(f"http://127.0.0.1:{port}/assets/large-overlap.bin", rate)
        download.start()
        download.started.wait(30)
        requests = Requests(port)
        requests.start()
        time.sleep(1)
        began = time.monotonic()
        done, phases = control(ctl, {"t": "switch", "binary": str(second), "prev": str(first), "kind": "deploy"})
        switched = time.monotonic()
        after = health(port)
        status, _ = control(ctl, {"t": "status"}, 10)
        old_alive = alive(before["pid"])
        in_flight = download.is_alive()
        download.join(seconds * 4)
        requests.stop.set()
        requests.join(10)
        first_new = next((t for t, v in requests.versions if v == "overlap-new"), None)
        old_after = sum(1 for t, v in requests.versions if t > switched + 0.5 and v != "overlap-new")
        result.update({
            "overlapped": bool(done.get("overlap")),
            "switch_ok": bool(done.get("ok")),
            "switch_phases": phases,
            "switch_seconds": round(switched - began, 2),
            "long_request_cut": download.error is not None or download.digest.hexdigest() != want,
            "long_request_bytes": download.got,
            "long_request_want_bytes": len(payload),
            "long_request_error": download.error,
            "long_request_in_flight_after_switch": in_flight,
            "old_slot_alive_after_switch": old_alive,
            "new_requests_on_new_slot": bool(after and after["version"] == "overlap-new") and old_after == 0,
            "new_slot_first_answer_after_switch_start_s": round(first_new - began, 2) if first_new else None,
            "requests_during_switch_ok": requests.ok,
            "requests_during_switch_failed": requests.failed,
            "slots": [before.get("slot"), status.get("slot")],
        })
    finally:
        try:
            os.killpg(hub.pid, signal.SIGTERM)
            hub.wait(30)
        except (ProcessLookupError, subprocess.TimeoutExpired):
            try:
                os.killpg(hub.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
        log.close()
    return result


def source_rollback(base, old, new, mode):
    """Real split programs, one temporary local node and an injected post-swap failure.

    old and new each contain persona-hub, persona-manager and persona-node. Run
    inside a private PID namespace so CLI discovery cannot see host sessions.
    """
    sys.path.insert(0, str(ROOT / "scripts"))
    from deploy import source_update as update

    base = base / mode
    state = base / "state"
    (state / "bin").mkdir(parents=True)
    (state / "releases/hub").mkdir(parents=True)
    (base / "tmp").mkdir()
    port = free_port()
    address = f"http://127.0.0.1:{port}"
    cfg = {"listen": f"127.0.0.1:{port}", "public_url": address, "token": secrets.token_hex(24),
           "machines": [{"id": "fixture", "name": "fixture", "kind": "local"}],
           "mesh": {"discovery": False}, "assistant": {"mode": mode}}
    (state / "hub.json").write_text(json.dumps(cfg))
    env = {"HOME": str(base), "PERSONA_HOME": str(state), "XDG_CONFIG_HOME": str(base / "config"),
           "XDG_DATA_HOME": str(base / "data"), "XDG_CACHE_HOME": str(base / "cache"), "TMPDIR": str(base / "tmp"),
           "PATH": "/usr/bin:/bin", "TZ": "UTC", "PERSONA_ASSISTANT_DEPLOY": "service"}
    measurements = {}

    def generation(directory, n):
        folder = state / "releases/hub" / f"trial-{n}"
        web = folder / "web"
        (web / "assets").mkdir(parents=True)
        (web / ".vite").mkdir()
        entry = f"assets/main-{n:08d}.js"
        (web / entry).write_text(f"export default {n}")
        (web / "index.html").write_text(f'<script type="module" src="./{entry}"></script>')
        (web / ".vite/manifest.json").write_text(json.dumps({"index.html": {"isEntry": True, "file": entry}}))
        roles = {}
        commit = update.git(ROOT, "rev-parse", "HEAD^" if n == 1 else "HEAD")
        for role in ("hub", "manager", "web"):
            name = "web" if role == "web" else "persona-" + role
            if role != "web":
                shutil.copy2(directory / name, folder / name)
            roles[role] = update.describe(folder, role, name, str(n) * 64, commit)
        if n == 1:
            shutil.copy2(directory / "persona-node", folder / "persona-node")
            roles["node"] = update.describe(folder, "node", "persona-node", "1" * 64, commit)
        else:
            roles["node"] = active["roles"]["node"]
        arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine(), platform.machine())
        return dict(commit=commit, roles=roles, tree=commit, managed=True, platform=platform.system().lower() + "-" + arch,
                    min_schema_version=update.DEFAULT_POLICY["min_schema_version"])

    class RejectCandidate(update.Live):
        def smoke(self, generation, pending, deadline):
            start = time.monotonic()
            super().smoke(generation, pending, deadline)
            now = time.monotonic()
            if pending["phase"] == "verifying":
                measurements.update(forward=now - began, smoke=now - start)
                raise ValueError("injected smoke rejection")
            measurements.update(reverse_smoke=now - start, rollback=now - began - measurements["forward"])

    live = RejectCandidate(state, cfg, dict(update.release_report.databases(state, cfg)))
    executor = update.Executor(state, live)
    active = generation(old, 1)
    candidate = generation(new, 2)
    executor.state["active"] = active
    update.save(executor.receipt, executor.state)
    for role in active["roles"].values():
        if role["path"] == "web":
            shutil.copytree(executor.stored(role), state / "web")
        else:
            os.link(executor.stored(role), state / role["path"])
    hub, manager = (state / "bin" / ("persona-" + name) for name in ("hub", "manager"))
    processes = []
    with (base / "fixture.log").open("wb") as log:
        def start(*argv):
            processes.append(subprocess.Popen(argv, cwd=base, env=env, stdout=log, stderr=log, start_new_session=True))

        try:
            start(hub, "run")
            until("Hub", lambda: health(port), 15)
            if mode == "service":
                code = subprocess.check_output([hub, "manager-code"], env=env, text=True).splitlines()[0]
                subprocess.run([manager, "join", "--builtin", address], env=dict(env, PERSONA_MANAGER_CODE=code),
                               check=True, stdout=log, stderr=log)
                start(manager, "assistant")
            version = active["roles"]["manager"]["version"]
            until("Manager join", lambda: update.release_report.manager(cfg, version) == (version, True), 10)
            initial = dict(epoch=0, phase="active", machines=["fixture"])
            update.Live.smoke(live, active, initial, time.monotonic() + 9)
            began = time.monotonic()
            try:
                executor.activate(candidate)
            except ValueError as error:
                if str(error) != "injected smoke rejection":
                    raise
            else:
                raise AssertionError("failed smoke was accepted")
            executor.verify(active, installed=True)
            prior_tab = candidate["roles"]["web"]["entry"]
            assert live.read(prior_tab, time.monotonic() + 1)[0] == b"export default 2"
            assert "pending" not in json.loads(executor.receipt.read_bytes())
            assert measurements["forward"] < 5 and measurements["rollback"] < 5, measurements

            # No resident socket. Replacing a file cannot update a Manager's
            # existing stdio process. Require the new version on a real join.
            node_dir = executor.releases / "trial-node"
            node_dir.mkdir()
            shutil.copy2(new / "persona-node", node_dir / "persona-node")
            role = update.describe(node_dir, "node", "persona-node", "2" * 64, candidate["commit"])
            only_node = dict(candidate, roles=dict(active["roles"], node=role))
            executor.live = update.Live(state, cfg, live.databases)
            slot = update.edge(state, {"t": "status"}, time.monotonic() + 1)["pid"]
            began = time.monotonic()
            executor.activate(only_node)
            measurements["stdio"] = time.monotonic() - began
            assert update.edge(state, {"t": "status"}, time.monotonic() + 1)["pid"] == slot
            assert measurements["stdio"] < 5, measurements
            return measurements
        finally:
            for process in reversed(processes):
                if process.poll() is None:
                    os.killpg(process.pid, signal.SIGTERM)
                    try:
                        process.wait(10)
                    except subprocess.TimeoutExpired:
                        os.killpg(process.pid, signal.SIGKILL)
                        process.wait()


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    parser.add_argument("--seconds", type=int, default=15, help="how long the slow download takes (default 15)")
    parser.add_argument("--keep", action="store_true", help="keep the temporary directory (logs) and print its path")
    parser.add_argument("--source-rollback", action="store_true", help="exercise split source handover and automatic reversal")
    args = parser.parse_args()
    if args.source_rollback:
        with tempfile.TemporaryDirectory(prefix="source-edge-", dir="/tmp") as tmp:
            base = Path(tmp)
            for n in (1, 2):
                folder = base / str(n)
                folder.mkdir()
                commit = subprocess.check_output(["git", "rev-parse", "HEAD^" if n == 1 else "HEAD"],
                                                 text=True, cwd=ROOT).strip()
                flags = f"-s -w -X main.version={str(n) * 64} -X main.commit={commit}"
                subprocess.run(["go", "build", "-trimpath", "-tags", (SERVER / "build-tags.txt").read_text().strip(),
                                "-ldflags", flags, "-o", str(folder) + "/", "./cmd/persona-hub",
                                "./cmd/persona-manager", "./cmd/persona-node"], cwd=SERVER,
                               env=dict(os.environ, CGO_ENABLED="0"), check=True)
            for mode in ("service", "child"):
                print(json.dumps({mode: source_rollback(base, base / "1", base / "2", mode)}), flush=True)
        return 0
    # Short: the edge's socket paths must stay under the platform's limit for a Unix socket address.
    base = Path(tempfile.mkdtemp(prefix="pov-", dir=Path("/tmp").resolve()))
    try:
        old, new = base / "personad-old", base / "personad-new"
        build(old, "overlap-old", 1)
        build(new, "overlap-new", 2)
        overlapped = scenario(base, old, new, args.seconds, strict=False)
        strict = scenario(base, old, new, args.seconds, strict=True)
    finally:
        if args.keep:
            print(f"kept {base}", file=sys.stderr)
        else:
            shutil.rmtree(base, ignore_errors=True)
    summary = {k: overlapped.get(k) for k in (
        "overlapped", "long_request_cut", "new_requests_on_new_slot", "old_slot_alive_after_switch",
        "long_request_in_flight_after_switch", "switch_ok", "switch_seconds", "switch_phases",
        "new_slot_first_answer_after_switch_start_s", "requests_during_switch_ok", "requests_during_switch_failed",
        "long_request_bytes", "long_request_want_bytes", "build_header", "slots")}
    summary["strict"] = {k: strict.get(k) for k in (
        "overlapped", "long_request_cut", "switch_ok", "switch_phases", "requests_during_switch_failed",
        "long_request_bytes", "long_request_error")}
    summary["ok"] = bool(
        overlapped.get("overlapped") and not overlapped.get("long_request_cut") and overlapped.get("new_requests_on_new_slot")
        and overlapped.get("old_slot_alive_after_switch") and overlapped.get("switch_ok")
        and not overlapped.get("requests_during_switch_failed") and overlapped.get("build_header") == "/assets/main-overlap.js"
        and not strict.get("overlapped") and strict.get("switch_ok"))
    print(json.dumps(summary), flush=True)
    return 0 if summary["ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
