"""deploy.sh runs one release in the plan's order (server/internal/hub/releaseplan): stage every artifact, switch the
hub, swap the controller of every node, report each machine.

The order is read from the script itself; stage_node, activate_node and controller_line run as they are in deploy.sh,
with the config, ssh and the resident stubbed, on a node that is this computer and on one reached over ssh.
scripts/deploy/release_report.py runs against a stand-in for the hub's update view.
"""
import http.server
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import unittest

ROOT = Path(__file__).resolve().parents[2]
DEPLOY = ROOT / "scripts/deploy/deploy.sh"
REPORT = ROOT / "scripts/deploy/release_report.py"
BASH = shutil.which("bash") or "/bin/bash"


def function(source, name):
    match = re.search(r"^" + name + r"\(\) \{\n.*?^\}\n", source, re.S | re.M)
    assert match, f"{name} not found in deploy.sh"
    return match.group(0)


def executable(path, body):
    path.write_text(body)
    path.chmod(0o755)


class PlanOrder(unittest.TestCase):
    def test_one_release_runs_in_the_plans_order(self):
        source = DEPLOY.read_text()
        steps = [
            ('stage_node "$t"', "stage every node"),
            ("nodes/$name-$plat", "stage the hub's node packages"),
            ('install_bin "$HUB"', "the hub's build in place"),
            ("hub-systemd.sh | ssh", "switch the hub"),
            ("verify_hub_resident ||", "swap the hub machine's controller"),
            ('activate_node "$t"', "swap each node's controller"),
            ("hub_release_report |", "report"),
        ]
        main = source[source.index("# 1. Stage every artifact"):]
        at = [main.find(marker) for marker, _ in steps]
        for (marker, what), index in zip(steps, at):
            self.assertGreaterEqual(index, 0, f"{what} ({marker}) is not in deploy.sh's release")
        self.assertEqual(at, sorted(at), "deploy.sh's release is not stage, switch, swap, report: " +
                         ", ".join(what for _, what in sorted(zip(at, [w for _, w in steps]))))


class StageThenActivate(unittest.TestCase):
    def run_plan(self, mode, new_build_runs=True, resident="resident node activated v2", ssh=""):
        source = DEPLOY.read_text()
        functions = "".join(function(source, n) for n in (
            "sha256_of", "take_command", "run_command", "on_node", "stage_node", "activate_node", "controller_line"))
        with tempfile.TemporaryDirectory() as temporary:
            home = Path(temporary)
            work, scripts, stubs = home / "server", home / "scripts", home / "stubs"
            for d in (work / "bin", scripts / "deploy", stubs):
                d.mkdir(parents=True)
            executable(scripts / "persona_identity.py", "import sys\n")  # the prefix and aliases: nothing to add here
            executable(stubs / "ssh", f"#!{BASH}\ncat >/dev/null\nprintf '%s\\n' \"$RESIDENT\"\n")
            state = home / "state"
            (state / "bin").mkdir(parents=True)
            executable(state / "bin/personad", "#!/bin/sh\necho old\n")
            executable(work / "bin/personad-linux-amd64",
                       "#!/bin/sh\n[ \"$1\" = version ] && exit %d\necho new\n" % (0 if new_build_runs else 1))
            script = r'''set -eu
field() { :; }
is_here() { [ "$MODE" = local ]; }
state_root() { printf '%s' "$PERSONA_HOME"; }
state_prefix() { :; }
restart_resident() { printf '%s\n' "$RESIDENT"; }
on_machine() { bash -c 'persona_alias_binaries() { :; }; '"$1"; }
remote_state() {
  case $SSH in
    drops) head -c 12 | on_machine "$2" ;;
    down) return 255 ;;
    *) on_machine "$2" ;;
  esac
}
''' + functions + r'''REPORT=()
if stage_node m bin/personad-linux-amd64; then echo "staged"; else echo "not staged $?"; exit 0; fi
[ "$(cat "$PERSONA_HOME/bin/personad")" = "$(printf '#!/bin/sh\necho old')" ] && echo "running build untouched"
activate_node m
printf 'report: %s\n' "${REPORT[@]}"
'''
            env = {"PATH": f"{stubs}:/usr/bin:/bin", "HOME": str(home), "PERSONA_HOME": str(state), "MODE": mode,
                   "RESIDENT": resident, "SSH": ssh}
            result = subprocess.run([BASH, "--noprofile", "--norc"], input=script, cwd=work, env=env, text=True,
                                    capture_output=True, timeout=30)
            files = {p.name: p.read_text() for p in (state / "bin").iterdir()}
            return result, files

    def test_a_node_is_staged_before_anything_goes_in_place_then_swapped(self):
        for mode in ("local", "remote"):
            with self.subTest(mode=mode):
                result, files = self.run_plan(mode)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn("staged\nrunning build untouched\n", result.stdout)
                self.assertIn("echo new", files["personad"])
                self.assertIn("echo old", files["personad.node-prev"])
                self.assertNotIn("personad.staged", files)
                self.assertIn("m: resident node activated v2", result.stdout)
                self.assertIn("report: m: controller current", result.stdout)

    def test_a_build_that_does_not_run_there_is_not_staged(self):
        for mode in ("local", "remote"):
            with self.subTest(mode=mode):
                result, files = self.run_plan(mode, new_build_runs=False)
                self.assertIn("not staged", result.stdout, result.stderr)
                self.assertIn("does not run there", result.stderr)
                self.assertEqual(sorted(files), ["personad"])
                self.assertIn("echo old", files["personad"])

    def test_a_connection_that_drops_half_way_leaves_nothing_behind(self):
        # The machine reads what did arrive and an ordinary end of input.
        result, files = self.run_plan("remote", ssh="drops")
        self.assertIn("not staged 1", result.stdout, result.stderr)
        self.assertIn("staged executable checksum mismatch", result.stderr)
        self.assertEqual(sorted(files), ["personad"])
        self.assertIn("echo old", files["personad"])

    def test_a_machine_ssh_does_not_reach_is_unreachable_not_a_failed_build(self):
        result, files = self.run_plan("remote", ssh="down")
        self.assertIn("not staged 3", result.stdout, result.stderr)
        self.assertEqual(sorted(files), ["personad"])

    def test_a_controller_still_busy_is_reported_pending(self):
        result, _ = self.run_plan("local", resident="pending_reload: v2 staged; serving version v1")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("report: m: controller pending: it activates once the work its host runs itself ends", result.stdout)


class ReleaseOutcome(unittest.TestCase):
    """The run's exit status with a stub for each step: a machine that is away is a normal release, one that was
    reached and did not take the build is not."""

    def release(self, stage=0, activate=0):
        source = DEPLOY.read_text()
        main = source[source.index("# 1. Stage every artifact"):source.index("# Only a successful full Hub switch")]
        script = f"""set -euo pipefail
PERSONA_MACHINES=box; NODES=(box); HUB_TOO=; HUB=hub
machine_platform() {{ echo linux-amd64; }}
stage_node() {{ return {stage}; }}
activate_node() {{ return {activate}; }}
ensure_herdr() {{ :; }}
""" + main
        return subprocess.run([BASH, "--noprofile", "--norc"], input=script, text=True, capture_output=True, timeout=30)

    def test_only_a_machine_that_is_away_is_skipped_quietly(self):
        for stage, activate, code, said in ((0, 0, 0, "box: installed"), (3, 0, 0, "box: unreachable, skipped"),
                                            (1, 0, 1, "box: not staged"), (0, 1, 1, "box: not installed")):
            with self.subTest(stage=stage, activate=activate):
                result = self.release(stage, activate)
                self.assertEqual(result.returncode, code, result.stdout + result.stderr)
                self.assertIn(said, result.stdout + result.stderr)


class HubReport(unittest.TestCase):
    def test_it_waits_for_the_controllers_then_prints_each_machine(self):
        answers = [
            [{"id": "mac", "name": "Mac", "reachable": True, "controller_current": False,
              "summary": "controller outdated / 1 draining session"}],
            [{"id": "mac", "name": "Mac", "reachable": True, "controller_current": True,
              "summary": "controller current / 1 draining session"},
             {"id": "box", "name": "box", "reachable": False, "summary": "not reachable"}],
        ]
        seen = []

        class Hub(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                seen.append((self.path, self.headers.get("Authorization")))
                body = json.dumps({"release": answers[min(len(seen), len(answers)) - 1]}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *args):
                pass

        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Hub)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            with tempfile.TemporaryDirectory() as temporary:
                config = Path(temporary) / "hub.json"
                config.write_text(json.dumps({"listen": f":{server.server_address[1]}", "token": "t0ken"}))
                result = subprocess.run([sys.executable, str(REPORT), str(config), "10"], capture_output=True,
                                        text=True, timeout=30)
        finally:
            server.shutdown()
            server.server_close()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout.splitlines(), ["Mac: controller current / 1 draining session", "box: not reachable"])
        self.assertEqual(seen[0], ("/api/v1/hub/update", "Bearer t0ken"))
        self.assertGreaterEqual(len(seen), 2, "it did not wait for the outdated controller")

    def test_a_hub_that_does_not_answer_prints_nothing(self):
        with tempfile.TemporaryDirectory() as temporary:
            config = Path(temporary) / "hub.json"
            config.write_text(json.dumps({"listen": "127.0.0.1:9", "token": "t"}))
            result = subprocess.run([sys.executable, str(REPORT), str(config)], capture_output=True, text=True,
                                    timeout=30)
        self.assertEqual((result.returncode, result.stdout), (0, ""))


if __name__ == "__main__":
    unittest.main()
