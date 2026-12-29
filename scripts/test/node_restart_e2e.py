"""Exercise a real resident and synthetic native CLI stdio streams in an isolated home."""

import argparse
import base64
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import uuid


def until(label, probe, seconds=20):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        result = probe()
        if result:
            return result
        time.sleep(0.05)
    raise AssertionError(label)


def emit(**message):
    print(json.dumps(message), flush=True)


def record(path, **message):
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("a") as output:
        output.write(json.dumps(message) + "\n")


def stream_cli(kind, root):
    if "--version" in sys.argv:
        print(f"{kind} 1.0.0")
        return
    thread = str(uuid.uuid4())
    turn = str(uuid.uuid4())
    now = datetime.now(timezone.utc)
    if kind == "claude":
        flags = sys.argv[3:]
        native = flags[flags.index("--session-id") + 1] if "--session-id" in flags else thread
        project = re.sub(r"[^a-zA-Z0-9]", "-", str(root))
        trajectory = Path(os.environ["CLAUDE_CONFIG_DIR"]) / "projects" / project / f"{native}.jsonl"
    else:
        home = root / "codex"
        trajectory = home / now.strftime("sessions/%Y/%m/%d") / f"rollout-{now:%Y-%m-%dT%H-%M-%S}-{thread}.jsonl"
    for line in sys.stdin:
        request = json.loads(line)
        method = request.get("method")
        if request.get("type") == "control_request":
            emit(type="control_response", response={
                "request_id": request["request_id"], "subtype": "success",
                "response": {"models": [{"value": "default", "displayName": "Default"}]},
            })
        if "id" in request and method:
            result = {}
            if method == "thread/start":
                record(trajectory, timestamp=now.isoformat(), type="session_meta",
                       payload={"id": thread, "cwd": str(root), "source": "cli", "thread_source": "user"})
                result = {"thread": {"id": thread, "path": str(trajectory)}}
            if method == "turn/start":
                result = {"turn": {"id": turn, "status": "inProgress"}}
            if method == "model/list":
                result = {"data": [{"id": "example", "model": "example", "displayName": "Example", "isDefault": True}]}
            if method in ("thread/turns/list", "thread/read"):
                key = request["params"]["threadId"]
                paths = list(trajectory.parents[3].glob(f"*/*/*/rollout-*-{key}.jsonl"))
                items = []
                for path in paths:
                    for entry in map(json.loads, path.read_text().splitlines()):
                        if entry["type"] == "response_item":
                            payload = entry["payload"]
                            items.append({"id": payload["id"], "type": "agentMessage", "text": payload["content"][0]["text"]})
                turns = [{"id": key, "status": "completed", "items": items}]
                result = {"data": turns} if method == "thread/turns/list" else {"thread": {"id": key, "turns": turns}}
            emit(jsonrpc="2.0", id=request["id"], result=result)
        if method == "turn/start" or request.get("type") == "user":
            # A message ending in "#<tag>" runs a turn of its own: its phase files, frame files and replies carry the tag
            # (live_deploy_e2e.py runs turns of several sessions of a kind); without one, as before.
            said = json.dumps(request)
            tag = re.search(r"fixture turn #([a-z0-9]+)", said)
            tag = tag.group(1) if tag else ""
            name = f"{kind}-{tag}" if tag else kind
            phase = f"phase-{tag}-" if tag else "phase-"
            if kind == "claude":
                emit(type="system", subtype="init", model="example")
                record(trajectory, type="user", uuid=str(uuid.uuid4()), sessionId=native, cwd=str(root),
                       timestamp=now.isoformat(), message={"role": "user", "content": "Hold the fixture turn"})
            else:
                emit(jsonrpc="2.0", method="turn/started", params={"threadId": thread, "turn": {"id": turn}})
                emit(jsonrpc="2.0", method="thread/status/changed", params={"threadId": thread, "status": {"type": "active"}})
            for index in range(3):
                if index:
                    until(f"{kind}: release for phase {index}", lambda: (root / f"{phase}{index}").exists(), 120)
                reply = f"{name}-frame-{index}"
                item = str(uuid.uuid4())
                if kind == "claude":
                    message = {"role": "assistant", "content": [{"type": "text", "text": reply}], "model": "example"}
                    record(trajectory, type="assistant", uuid=item, sessionId=native, cwd=str(root),
                           timestamp=now.isoformat(), message=message)
                    emit(type="assistant", uuid=item, message=message)
                else:
                    record(trajectory, timestamp=now.isoformat(), type="response_item",
                           payload={"type": "message", "role": "assistant", "id": item,
                                    "content": [{"type": "output_text", "text": reply}]})
                    emit(jsonrpc="2.0", method="item/completed", params={
                        "threadId": thread, "turnId": turn,
                        "item": {"type": "agentMessage", "id": item, "text": reply, "phase": "final_answer" if index == 2 else "commentary"},
                    })
                (root / f"{name}-{index}").write_text(str(os.getpid()))
            if kind == "claude":
                emit(type="result", subtype="success", result=f"{name}-frame-2")
            else:
                emit(jsonrpc="2.0", method="turn/completed", params={
                    "threadId": thread, "turn": {"id": turn, "status": "completed"},
                })


class Restarting(Exception):
    pass


class Manager:
    def __init__(self, path, state):
        self.sock = socket.socket(socket.AF_UNIX)
        until("resident attach socket did not answer", lambda: self.connect(path))
        self.pending = bytearray()
        self.state = state
        self.events = []
        self.sequence = 0

    def connect(self, path):
        try:
            self.sock.connect(str(path))
        except (FileNotFoundError, ConnectionRefusedError):
            return False
        return True

    def write(self, **message):
        self.sock.sendall(json.dumps(message).encode() + b"\n")

    def call(self, method, **params):
        self.sequence += 1
        request = f"fixture{self.sequence}"
        self.write(id=request, method=method, params=params)
        self.sock.settimeout(20)
        while True:
            while b"\n" not in self.pending:
                data = self.sock.recv(65536)
                if not data:
                    raise EOFError(method)
                self.pending.extend(data)
            line, _, tail = self.pending.partition(b"\n")
            self.pending = tail
            frame = json.loads(line)
            if "method" in frame:
                result = {"sessions": self.state, "restart_ready": True} if frame["method"] == "state.load" else {}
                self.write(id=frame["id"], result=result)
            elif "event" in frame:
                self.events.append(frame)
                if frame["event"] == "state.put":
                    update = frame["params"]
                    self.state[update["session_id"]] = update["state"]
            elif frame.get("id") == request:
                if "error" in frame:
                    if frame["error"].get("code") == "node_restarting":
                        raise Restarting
                    raise AssertionError(f"{method}: {frame['error']}")
                return frame.get("result", {})

    def close(self):
        self.sock.close()


def exercise(old, candidate):
    with tempfile.TemporaryDirectory(prefix="persona-restart-", dir=Path("/tmp").resolve()) as directory:
        root = Path(directory)
        state = root / "state"
        bin_dir = root / "bin"
        state.mkdir(mode=0o700)
        bin_dir.mkdir()
        executable = bin_dir / "personad"
        shutil.copy2(old, executable)
        tools = ("claude", "codex")
        for kind in tools:
            cli = bin_dir / kind
            cli.write_text(f"#!/bin/sh\nexec {shutil.which('python3')} {Path(__file__).resolve()} --fixture {kind} \"$@\"\n")
            cli.chmod(0o700)
        # The login shell uses these paths through the same launcher resolution
        # as an installed CLI. No provider credentials or production state.
        (root / ".bashrc").write_text(f'export PATH="{bin_dir}:/usr/bin:/bin"\n')
        env = {
            "HOME": str(root), "PERSONA_HOME": str(state), "XDG_CONFIG_HOME": str(root / "config"),
            "SHELL": "/bin/bash", "PATH": f"{bin_dir}:/usr/bin:/bin", "PERSONA_RESTART_FIXTURE": str(root),
            "CODEX_HOME": str(root / "codex"), "CLAUDE_CONFIG_DIR": str(root / "claude"),
            "XDG_DATA_HOME": str(root / "data"), "XDG_CACHE_HOME": str(root / "cache"),
            "TZ": "UTC",
        }
        supervisors = []
        sockets = []
        current_state = {}
        with (root / "service.log").open("wb") as log:
            def start():
                process = subprocess.Popen([executable, "node", "--service"], env=env, stdout=log, stderr=log)
                supervisors.append(process)
                return process

            def connect():
                manager = Manager(state / "node-attach.sock", current_state)
                sockets.append(manager)
                return manager

            def version():
                command = subprocess.run([executable, "node", "--serving-version"], env=env, capture_output=True, text=True)
                return command.stdout.strip()

            def frames(index):
                return all((root / f"{kind}-{index}").exists() for kind in tools)

            try:
                controller = start()
                manager = connect()
                assert manager.call("node.info")["version"] == "fixture-v1"
                ids = {}
                for kind in tools:
                    result = manager.call("session.start", cwd=str(root), launcher=kind, host=kind, session_id=str(uuid.uuid4()))
                    ids[kind] = result["session"]["session_id"]
                    manager.call("session.watch", session_id=ids[kind])
                    manager.call("session.send", session_id=ids[kind], text="Hold the fixture turn")
                until("native turns did not emit their first frames", lambda: frames(0))
                def live_status():
                    rows = manager.call("sessions.list")["sessions"]
                    return {row["session_id"]: row["status"] for row in rows if row["session_id"] in ids.values()}

                try:
                    until("fixture turns did not report working", lambda: live_status() == dict.fromkeys(ids.values(), "working"), 5)
                except AssertionError as error:
                    raise AssertionError({kind: live_status().get(key) for kind, key in ids.items()}) from error

                # Real SIGKILL of only the service supervisor. The serving
                # process, child PIDs and open Manager transport must survive.
                controller.kill()
                controller.wait(timeout=5)
                (root / "phase-1").touch()
                until("native output was lost while the service was down", lambda: frames(1))
                controller = start()
                assert manager.call("node.info")["version"] == "fixture-v1"
                assert live_status() == dict.fromkeys(ids.values(), "working")

                package = candidate.read_bytes()
                upload = manager.call("node.update.begin", size=len(package), sha256=hashlib.sha256(package).hexdigest(), version="fixture-v2")
                offset = upload["offset"]
                while offset < len(package):
                    chunk = package[offset:offset + (1 << 20)]
                    receipt = manager.call("node.update.chunk", id=upload["id"], offset=offset, data=base64.b64encode(chunk).decode())
                    assert receipt["offset"] == offset + len(chunk)
                    offset = receipt["offset"]
                assert manager.call("node.update.commit", id=upload["id"], stage_while_busy=True)["accepted"]
                assert manager.call("node.update.status")["staged_version"] == "fixture-v2"
                until("resident did not observe the staged image",
                      lambda: "candidate staged" in (state / "node-attach.log").read_text())
                if sys.platform == "linux":
                    until("service process did not adopt the candidate",
                          lambda: os.path.samefile(f"/proc/{controller.pid}/exe", executable))
                assert version() == "fixture-v1"
                assert live_status() == dict.fromkeys(ids.values(), "working")
                (root / "phase-2").touch()
                until("native output was lost after staging", lambda: frames(2))
                for kind in tools:
                    pids = {(root / f"{kind}-{index}").read_text() for index in range(3)}
                    assert len(pids) == 1, (kind, pids)
                until_close = time.monotonic() + 20
                while version() != "fixture-v2" and time.monotonic() < until_close:
                    try:
                        manager.call("ping")
                    except Restarting:
                        pass
                    except (EOFError, BrokenPipeError, ConnectionResetError):
                        break
                    time.sleep(0.05)
                until("the staged host did not activate after idle", lambda: version() == "fixture-v2")
                manager = connect()
                assert manager.call("node.info")["version"] == "fixture-v2"
                restored = {row["session_id"] for row in manager.call("sessions.list")["sessions"]}
                assert set(ids.values()) <= restored
                assert manager.call("node.update.confirm", version="fixture-v2")["ok"]
                for kind, session in ids.items():
                    page = manager.call("session.items", session_id=session)
                    text = json.dumps(page)
                    assert all(f"{kind}-frame-{index}" in text for index in range(3)), (kind, page)
                print("Native streams survived supervisor SIGKILL, stayed active while staged, and replayed on the new host.")
            except Exception:
                for name in (root / "service.log", state / "node-attach.log"):
                    if name.is_file():
                        print(name.read_text()[-6000:], file=sys.stderr)
                raise
            finally:
                for peer in sockets:
                    peer.close()
                (root / "phase-1").touch()
                (root / "phase-2").touch()
                for process in supervisors:
                    if process.poll() is None:
                        process.terminate()
                        process.wait(timeout=5)
                subprocess.run([executable, "node", "--retire", "true"], env=env, check=False, timeout=5)


if __name__ == "__main__":
    if len(sys.argv) > 2 and sys.argv[1] == "--fixture":
        stream_cli(sys.argv[2], Path(os.environ["PERSONA_RESTART_FIXTURE"]))
    else:
        parser = argparse.ArgumentParser(description=__doc__)
        parser.add_argument("old", type=Path)
        parser.add_argument("candidate", type=Path)
        args = parser.parse_args()
        exercise(args.old, args.candidate)
