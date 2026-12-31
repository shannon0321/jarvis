"""Deploy a node live in an isolated home while its Agents stream, and prove nothing was cut.

A real resident (`personad node --service`) runs every built-in driver in a runner, as it does by default (codex,
claude, agy), and a fake manager drives synthetic codex and claude CLIs (node_restart_e2e.py's fixtures)
through turns gated by phase files, while four builds are installed over the program one after another:

  1. v1 -> v2 mid-turn with a long tool call out: the host waits for the call, never cutting it, then serves v2 within
     10 s; v2's runners start beside v1's, whose turns run on (shown draining); a repeated tool call runs once;
  2. the host is killed (SIGKILL) with a tool call in flight: its service starts it again, the call is asked again and
     reaches the manager marked prior; new sessions start on v2 while v1 drains; v1's turns end and move to v2;
  3. v2 -> v3 while v2 runs turns: idle sessions move to v3 at once, the working ones at their turns' end;
  4. v3 -> v4 while v2 still drains: new turns run on v4 immediately and v2 finishes the original turns.

The node keeps 200 idle Claude sessions, which every swap moves on to the next runner: the host takes a new build in the
middle of that and leaves the rest to the next one. With --one-process the service definition is one from before `node
--service` (`node --attach`, started by systemd): the build runs as the service all the same.

Each swap's controller serves the new build within 10 s, and its first list has every turn that runs on at work; every
frame of every turn is served after its sessions' moves (epochs 3 and 1), each turn from one CLI process; no attempt runs
twice; nothing is left draining; no older runner or CLI of a finished turn is left (running or a zombie); the service and
its host end on retire.
Usage: live_deploy_e2e.py [--one-process] <personad built as fixture-v1> ... <fixture-v4>
"""

import argparse
import json
import os
from pathlib import Path
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import uuid

sys.path.insert(0, str(Path(__file__).resolve().parent))
from node_restart_e2e import until  # noqa: E402

FIXTURE = Path(__file__).resolve().parent / "node_restart_e2e.py"
KINDS = ("codex", "claude")  # the drivers whose synthetic CLIs stream turns
RUNNERS = KINDS + ("agy",)  # every kind a runner runs: the service runs them all by default
GENS = ("fixture-v1", "fixture-v2", "fixture-v3", "fixture-v4")
IDLE = 200  # sessions nobody uses, as a computer keeps them


class Calls:
    """The manager's record of tool calls, across its connections (assistant/mcpdedupe): an attempt runs once; one
    asked again marked prior is answered from the record."""

    def __init__(self):
        self.forwarded, self.runs, self.answers = [], {}, {}
        self.hold, self.delay, self.waiting = set(), set(), {}

    def take(self, manager, request, params):
        """The answer to send now, or None: held (never answered) or delayed (answered on release)."""
        self.forwarded.append(params)
        attempt = params.get("attempt")
        if params.get("prior"):
            text = self.answers.get(attempt, "uncertain " + str(attempt))
            return {"content": [{"type": "text", "text": text}], "is_error": False}
        self.runs[attempt] = self.runs.get(attempt, 0) + 1
        self.answers[attempt] = "ran " + str(attempt)
        if attempt in self.hold:
            return None  # left unanswered: the host is killed with it in flight
        if attempt in self.delay:
            self.waiting[attempt] = (manager, request)
            return None
        return {"content": [{"type": "text", "text": self.answers[attempt]}], "is_error": False}

    def release(self, attempt):
        manager, request = self.waiting.pop(attempt)
        manager.write(id=request, result={"content": [{"type": "text", "text": self.answers[attempt]}], "is_error": False})


class Manager:
    """The manager's end of a node connection: answers the node's calls on a thread of its own."""

    def __init__(self, path, state, calls):
        self.sock = socket.socket(socket.AF_UNIX)
        until("resident attach socket did not answer", lambda: self.connect(path))
        self.state, self.events, self.calls = state, [], calls
        self.lock, self.sequence = threading.Lock(), 0
        self.replies, self.closed = {}, threading.Event()
        threading.Thread(target=self.read, daemon=True).start()

    def connect(self, path):
        try:
            self.sock.connect(str(path))
        except (FileNotFoundError, ConnectionRefusedError):
            return False
        return True

    def write(self, **message):
        with self.lock:
            self.sock.sendall(json.dumps(message).encode() + b"\n")

    def read(self):
        pending = bytearray()
        try:
            while True:
                data = self.sock.recv(65536)
                if not data:
                    break
                pending.extend(data)
                while b"\n" in pending:
                    line, _, rest = pending.partition(b"\n")
                    pending = bytearray(rest)
                    self.frame(json.loads(line))
        except OSError:
            pass
        self.closed.set()

    def frame(self, frame):
        if "method" in frame:
            method, params = frame["method"], frame.get("params") or {}
            if method == "mcp.call":
                result = self.calls.take(self, frame["id"], params)
                if result is None:
                    return
            elif method == "state.load":
                result = {"sessions": self.state, "restart_ready": True}
            else:
                result = {}
            self.write(id=frame["id"], result=result)
        elif "event" in frame:
            self.events.append(frame)
            if frame["event"] == "state.put":
                self.state[frame["params"]["session_id"]] = frame["params"]["state"]
        elif "id" in frame:
            self.replies[frame["id"]] = frame

    def call(self, method, **params):
        self.sequence += 1
        request = f"live{self.sequence}"
        self.write(id=request, method=method, params=params)
        until(f"{method} was not answered", lambda: request in self.replies or self.closed.is_set(), 20)
        frame = self.replies.pop(request, None)
        if frame is None:
            raise EOFError(method)
        if "error" in frame:
            raise AssertionError(f"{method}: {frame['error']}")
        return frame.get("result", {})

    def close(self):
        self.sock.close()


def node_sock(path, request, timeout=20):
    """One node.sock request, as `personad mcp` sends it; None when the connection ends before the answer."""
    with socket.socket(socket.AF_UNIX) as s:
        s.settimeout(timeout)
        s.connect(str(path))
        s.sendall(json.dumps(request).encode() + b"\n")
        data = b""
        try:
            while not data.endswith(b"\n"):
                chunk = s.recv(65536)
                if not chunk:
                    return None
                data += chunk
        except (ConnectionResetError, socket.timeout):
            return None
        return json.loads(data)


def child_with(parent, pattern):
    """The pid of parent's child whose command line has pattern (pgrep: no ps, which a sandbox may refuse)."""
    out = subprocess.run(["pgrep", "-P", str(parent), "-f", "--", pattern], capture_output=True, text=True).stdout.split()
    return int(out[0]) if out else None


def alive(pid):
    """Whether pid still exists: running, or a zombie nobody reaped (both are left over at the end)."""
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    return True


def exercise(builds, one_process):
    with tempfile.TemporaryDirectory(prefix="persona-live-", dir=Path("/tmp").resolve()) as directory:
        root = Path(directory)
        state, bin_dir = root / "state", root / "bin"
        state.mkdir(mode=0o700)
        bin_dir.mkdir()
        executable = bin_dir / "personad"
        shutil.copy2(builds[0], executable)
        for kind in KINDS:
            cli = bin_dir / kind
            cli.write_text(f"#!/bin/sh\nexec {shutil.which('python3')} {FIXTURE} --fixture {kind} \"$@\"\n")
            cli.chmod(0o700)
        (root / ".bashrc").write_text(f'export PATH="{bin_dir}:/usr/bin:/bin"\n')
        env = {  # no PERSONA_NODE_RUNNERS: the service runs every driver in a runner by default
            "HOME": str(root), "PERSONA_HOME": str(state), "XDG_CONFIG_HOME": str(root / "config"),
            "SHELL": "/bin/bash", "PATH": f"{bin_dir}:/usr/bin:/bin", "PERSONA_RESTART_FIXTURE": str(root),
            "CODEX_HOME": str(root / "codex"), "CLAUDE_CONFIG_DIR": str(root / "claude"),
            "XDG_DATA_HOME": str(root / "data"), "XDG_CACHE_HOME": str(root / "cache"), "TZ": "UTC",
        }
        now = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
        idle = [str(uuid.uuid4()) for _ in range(IDLE)]
        (state / "companions").mkdir(mode=0o700)
        (state / "companions" / "claude.json").write_text(json.dumps([
            {"session_id": s, "launcher": "claude", "cwd": str(root), "title": "Example", "last_status": "idle",
             "started_at": now, "updated_at": now} for s in idle]))
        registry = state / "run" / "runners"
        managers, runner_pids, calls, swaps, most = [], set(), Calls(), [], {"alive": 0}
        peer = {}
        service = None
        log = (root / "service.log").open("wb")
        done = threading.Event()

        def connect():
            peer["m"] = Manager(state / "node-attach.sock", {}, calls)
            managers.append(peer["m"])
            assert peer["m"].call("node.info")["version"] == version()
            return peer["m"]

        def call(method, **params):
            return peer["m"].call(method, **params)

        def version():
            return subprocess.run([executable, "node", "--serving-version"], env=env, capture_output=True, text=True).stdout.strip()

        def records():
            """The runner records whose runner is alive: (kind, gen, pid)."""
            out = []
            for record in registry.glob("*.json") if registry.is_dir() else []:
                try:
                    data = json.loads(record.read_text())
                except (OSError, ValueError):
                    continue  # a runner that ended removed it, or is writing it
                if isinstance(data.get("pid"), int) and alive(data["pid"]):
                    out.append((data["kind"], data["gen"], data["pid"]))
            return out

        def runners(gen, kinds=RUNNERS):
            found = {k: p for k, g, p in records() if g == gen and k in kinds}
            return found if len(found) == len(kinds) else None

        def watch_generations():
            while not done.wait(0.2):
                try:
                    alive_now = records()
                except (OSError, ValueError):
                    continue
                runner_pids.update(p for _, _, p in alive_now)
                for kind in RUNNERS:
                    most["alive"] = max(most["alive"], len({g for k, g, _ in alive_now if k == kind}))

        def host():
            return child_with(service.pid, "--attach")

        def frames(tag, index):
            return all((root / f"{kind}-{tag}-{index}").exists() for kind in KINDS)

        def rows():
            return {row["session_id"]: row for row in call("sessions.list").get("sessions") or []}

        def on(sessions, stale):
            """Whether a runner drives each of sessions (stale: of an older build than the installed one)."""
            got = rows()
            return all(got.get(s, {}).get("runner_driven") is True and bool(got[s].get("runner_stale")) == stale and
                       not got[s].get("controller_driven") for s in sessions)

        def at_work(sessions):
            """The first list of a new host: it has heard the runners, so no turn that runs on is told as over."""
            got = rows()
            told = {s: got.get(s, {}).get("status") for s in sessions}
            assert set(told.values()) == {"working"}, ("a new host's first list", told)

        def epochs(sessions, n):
            path = registry / "session-ownership.json"
            kept = json.loads(path.read_text()) if path.is_file() else {}
            return all(kept.get(s, {}).get("n") == n for s in sessions)

        def start(tag):
            ids = {}
            for kind in KINDS:
                def begin(kind=kind):
                    try:
                        return call("session.start", cwd=str(root), launcher=kind, host=kind, session_id=str(uuid.uuid4()))
                    except AssertionError:
                        return None  # the runner is still saying hello to the host
                ids[kind] = until(f"{kind} session {tag} did not start", begin, 30)["session"]["session_id"]
                call("session.watch", session_id=ids[kind])
                call("session.send", session_id=ids[kind], text=f"Hold the fixture turn #{tag}")
            until(f"turns {tag} did not emit their first frames", lambda: frames(tag, 0), 30)
            return ids

        def install(index, turns, hold=None):
            """Installs GENS[index] over the program while turns run; the controller must serve it within 10 s (a held
            tool call too)."""
            staged = bin_dir / "personad.new"
            shutil.copy2(builds[index], staged)
            os.replace(staged, executable)
            began = time.monotonic()
            if hold:
                time.sleep(4)
                assert version() == GENS[index - 1], "the host swapped with a tool call out"
                hold()
            until(f"the controller did not serve {GENS[index]}", lambda: version() == GENS[index], 30)
            seconds = time.monotonic() - began
            swaps.append(round(seconds, 2))
            assert seconds <= 10, (GENS[index], seconds)
            connect()
            at_work(turns.values())

        def adopted():
            text = (state / "node-attach.log").read_text(errors="replace") if (state / "node-attach.log").is_file() else ""
            assert "runtime_conflict" not in text, "a host refused a runner"
            return sum(1 for line in text.splitlines() if "runtime agy " in line and " connected" in line)

        def served(tag, ids):
            for kind, session in ids.items():
                def read(kind=kind, session=session):
                    try:
                        text = json.dumps(call("session.items", session_id=session))
                    except AssertionError:
                        return None
                    return text if all(f"{kind}-{tag}-frame-{i}" in text for i in range(3)) else None
                until(f"{kind} {tag}: a frame was not served after its moves", read, 30)

        def turn_pids(tag):
            pids = set()
            for kind in KINDS:
                own = {(root / f"{kind}-{tag}-{i}").read_text() for i in range(3)}
                assert len(own) == 1, ("the CLI process of a turn changed", kind, tag, own)
                pids.update(int(p) for p in own)
            return pids

        try:
            command = [executable, "node", "--service"]
            if one_process:  # systemd names the process it starts; the shell becomes it
                command = ["/bin/sh", "-c", 'SYSTEMD_EXEC_PID=$$ exec "$0" node --attach', executable]
            service = subprocess.Popen(command, env=env, stdout=log, stderr=log)
            until("resident did not answer", lambda: (state / "node-attach.sock").exists(), 30)
            connect()
            assert version() == GENS[0]
            until("the service did not run every kind in a runner by default", lambda: runners(GENS[0]), 30)
            threading.Thread(target=watch_generations, daemon=True).start()
            a = start("a")
            until("turns a' rows did not say a runner drives them", lambda: on(a.values(), False), 20)

            # Swap 1, v1 -> v2, mid-turn with a long tool call out: the host waits for the call, never cutting it.
            sock = state / "node.sock"
            long_call = {"kind": "mcp.call", "name": "machines_list", "args": {}, "attempt": str(uuid.uuid4()), "away_ok": True}
            calls.delay.add(long_call["attempt"])
            answered = {}
            asking = threading.Thread(target=lambda: answered.update(answer=node_sock(sock, long_call, 60)))
            asking.start()
            until("the long call did not reach the manager", lambda: long_call["attempt"] in calls.waiting, 20)
            install(1, a, hold=lambda: calls.release(long_call["attempt"]))
            asking.join(30)
            assert (answered.get("answer") or {}).get("content") == [{"type": "text", "text": "ran " + long_call["attempt"]}], answered
            until("the installed build's runners did not start beside the old ones", lambda: runners(GENS[1]), 30)
            assert runners(GENS[0], KINDS), "an old runner left while its turn ran"
            until("turns a were not shown draining on the old runners", lambda: on(a.values(), True), 20)
            (root / "phase-a-1").touch()
            until("a turn was cut by swap 1", lambda: frames("a", 1), 30)

            # One host takes a repeated attempt once.
            once_call = {"kind": "mcp.call", "name": "machines_list", "args": {}, "attempt": str(uuid.uuid4()), "away_ok": True}
            once = until("the tool call was not answered", lambda: node_sock(sock, once_call), 20)
            again = node_sock(sock, dict(once_call, resume=True))
            assert once and again and once.get("call_ledger") and again["content"] == once["content"], (once, again)

            # The host killed with a tool call in flight; its service starts it again; the call is taken back, prior.
            held = {"kind": "mcp.call", "name": "machines_list", "args": {}, "attempt": str(uuid.uuid4()), "away_ok": True}
            calls.hold.add(held["attempt"])
            cut = {}
            asking = threading.Thread(target=lambda: cut.update(answer=node_sock(sock, held, 30)))
            asking.start()
            until("the held call did not reach the manager", lambda: any(p.get("attempt") == held["attempt"] for p in calls.forwarded), 20)
            killed = host()
            os.kill(killed, signal.SIGKILL)
            asking.join(30)
            assert cut.get("answer") is None, cut
            until("the service did not start the host again", lambda: host() not in (None, killed), 30)
            until("the restarted host did not answer", lambda: connect() and True, 30)
            at_work(a.values())
            resumed = until("the cut call was not taken back", lambda: node_sock(sock, dict(held, resume=True)), 30)
            prior = [p for p in calls.forwarded if p.get("attempt") == held["attempt"]]
            assert resumed.get("call_ledger") and prior[-1].get("prior") is True, (resumed, prior)

            # New sessions start on the installed build while the old one drains.
            b = start("b")
            until("new sessions did not start on the installed build", lambda: on(b.values(), False), 20)
            (root / "phase-a-2").touch()
            until("a turn was cut by the kill", lambda: frames("a", 2), 30)
            until("turns a did not move to v2 at their end (epoch 1)", lambda: epochs(a.values(), 1), 30)
            first_pids = {p for _, g, p in records() if g == GENS[0]} | turn_pids("a")
            until("a v1 runner or a CLI it ran was left (running or a zombie)", lambda: not runners(GENS[0], ["codex"]) and
                  not any(alive(p) for p in first_pids | {killed}), 30)

            # Swap 2, v2 -> v3, while turns b run on v2: idle sessions a move on at once, b stay until their end.
            install(2, b)
            until("v3's runners did not start beside v2's", lambda: runners(GENS[2]), 30)
            until("idle sessions a did not move to v3 (epoch 2)", lambda: epochs(a.values(), 2), 30)
            until("turns b were not shown draining on v2", lambda: on(b.values(), True), 20)
            assert runners(GENS[1], KINDS), "turns b left v2 mid-turn"

            # Only the overlapping upgrade needs a third generation. Hold b on v2 until a new
            # conversation has actually produced output on v4, then move it directly to v4.
            assert most["alive"] <= 2, ("unexpected generation before overlap", most["alive"])
            moving = sum(epochs([s], 2) for s in idle)
            install(3, b)
            until("v4 waited for v2 to drain", lambda: runners(GENS[3]), 10)
            c = start("c")
            until("new sessions started on a stale runner", lambda: on(c.values(), False), 10)
            assert runners(GENS[1], KINDS), "turns b left v2 mid-turn"
            at_work(b.values())
            (root / "phase-c-1").touch()
            (root / "phase-c-2").touch()
            until("turns c did not finish", lambda: frames("c", 2), 30)
            (root / "phase-b-1").touch()
            (root / "phase-b-2").touch()
            until("turns b did not finish", lambda: frames("b", 2), 30)
            until("every session did not end up on v4", lambda: epochs(a.values(), 3) and epochs(b.values(), 1), 60)
            until("v4's runners did not take over", lambda: runners(GENS[3]), 30)
            until("an older runner was left", lambda: not any(g != GENS[3] for _, g, _ in records()), 90)
            sessions = list(a.values()) + list(b.values()) + list(c.values())
            until("a session was still shown draining", lambda: on(sessions, False), 20)
            got = rows()
            lost = [s for s in idle if s not in got or got[s].get("runner_stale")]
            assert not lost, ("idle sessions lost on the way", len(lost), lost[:3])
            draining = sum(1 for s in sessions if got[s].get("runner_stale") and got[s].get("state") == "working")
            served("a", a)
            served("b", b)
            served("c", c)
            turn_pids("c")
            gone = turn_pids("a") | turn_pids("b") | {p for p in runner_pids if p not in set(runners(GENS[3]).values())}
            until("an old runner or a CLI of a finished turn was left (running or a zombie)",
                  lambda: not any(alive(p) for p in gone), 30)
            twice = {attempt: runs for attempt, runs in calls.runs.items() if runs > 1}
            assert not twice, ("an attempt ran twice", twice)
            assert most["alive"] <= 3, ("unexpected generation during overlap", most["alive"])

            serving = host()
            service.terminate()
            service.wait(timeout=10)
            subprocess.run([executable, "node", "--retire", "true"], env=env, check=False, timeout=10)
            until("the host outlived its retired service", lambda: serving is None or not alive(serving), 20)
            print(json.dumps({"swaps": len(swaps), "controller_seconds": swaps, "controller_within_10s": max(swaps) <= 10,
                              "default_runners": True, "max_generations_alive": most["alive"],
                              "definition": "one process" if one_process else "service",
                              "idle_sessions": IDLE, "idle_moved_before_last_swap": moving,
                              "epochs": {"a": 3, "b": 1}, "turns": 3 * len(KINDS), "frames_per_turn": 3, "lost_frames": 0,
                              "tool_attempts": len(calls.runs), "attempts_run_twice": 0, "held_call_prior": True,
                              "long_call_through_swap": True, "draining_sessions": draining, "agy_adoptions": adopted(),
                              "left_over": 0}))
            print("Turns streamed through three generation swaps, a long tool call and a host SIGKILL; nothing was cut.")
        except Exception:
            for name in (root / "service.log", state / "node-attach.log"):
                if name.is_file():
                    print(name.read_text(errors="replace")[-12000:], file=sys.stderr)
            raise
        finally:
            done.set()
            for m in managers:
                m.close()
            for name in ("phase-a-1", "phase-a-2", "phase-b-1", "phase-b-2", "phase-c-1", "phase-c-2"):
                (root / name).touch()
            if service is not None and service.poll() is None:
                service.terminate()
                service.wait(timeout=10)
            subprocess.run([executable, "node", "--retire", "true"], env=env, check=False, timeout=10)
            for _, _, pid in records():
                runner_pids.add(pid)
            for pid in runner_pids:
                for sig in (signal.SIGTERM, signal.SIGKILL):
                    for kill in (os.killpg, os.kill):
                        try:
                            kill(pid, sig)
                        except (ProcessLookupError, PermissionError):
                            pass
                    time.sleep(0.2)
            log.close()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--one-process", action="store_true", help="start from a service definition before `node --service`")
    parser.add_argument("builds", type=Path, nargs=len(GENS), help="personad built as " + ", ".join(GENS))
    options = parser.parse_args()
    exercise(options.builds, options.one_process)
