"""deploy.sh runs one release in the plan's order (server/internal/hub/releaseplan): stage every artifact, switch the
hub, swap the controller of every node, report each machine. Before that it builds everything and makes the commit main.

The order is read from the script itself; stage_node, activate_node and controller_line run as they are in deploy.sh,
with the config, ssh and the resident stubbed, on a node that is this computer and on one reached over ssh.
scripts/deploy/release_report.py runs against a stand-in for the hub. test_deploy_release.py runs a whole release.
"""
from contextlib import redirect_stderr, redirect_stdout
import http.server
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import threading
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
DEPLOY = ROOT / "scripts/deploy/deploy.sh"
BASH = shutil.which("bash") or "/bin/bash"
spec = importlib.util.spec_from_file_location("release_report", ROOT / "scripts/deploy/release_report.py")
report = importlib.util.module_from_spec(spec)
spec.loader.exec_module(report)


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
            ("then build_all; fi", "finish remote builds"),
            ('check-failures "$COMMIT"', "recheck gate failures"),
            ("\nland\n", "make it main"),
            ('stage_node "$t"', "stage every node"),
            ("  stage_hub ||", "stage the hub's programs and node packages"),
            ("|| stage_web", "stage the web client"),
            ("  if ! snapshot_databases", "copy the databases"),
            ("  go_live ||", "switch the hub"),
            ("! verify_live", "read back what is live"),
            ('activate_node "$t"', "swap each node's controller"),
            ("|| hub_release_report", "report"),
        ]
        main = source[source.index("# 1. Build everything"):]
        at = [main.find(marker) for marker, _ in steps]
        for (marker, what), index in zip(steps, at):
            self.assertGreaterEqual(index, 0, f"{what} ({marker}) is not in deploy.sh's release")
        self.assertEqual(at, sorted(at), "deploy.sh's release is not build, land, stage, copy, switch, swap, report: " +
                         ", ".join(what for _, what in sorted(zip(at, [w for _, w in steps]))))


class StageThenActivate(unittest.TestCase):
    def run_plan(self, mode, new_build_runs=True, resident="resident node activated v2", ssh="", platform="linux-amd64", nested=False):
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
            package = Path(f"bin/{platform}/personad" if nested else f"bin/personad-{platform}")
            (work / package.parent).mkdir(exist_ok=True)
            executable(work / package,
                       "#!/bin/sh\n[ \"$1\" = version ] && exit %d\n" % (0 if new_build_runs else 1) +
                       'if [ "$*" = "node sign-install $PERSONA_HOME/bin/personad" ]; then exit 7; fi\necho new\n')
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
if stage_node m "$PACKAGE"; then echo "staged"; else echo "not staged $?"; exit 0; fi
[ "$(cat "$PERSONA_HOME/bin/personad")" = "$(printf '#!/bin/sh\necho old')" ] && echo "running build untouched"
activate_node m
printf 'report: %s\n' "${REPORT[@]}"
'''
            env = {"PATH": f"{stubs}:/usr/bin:/bin", "HOME": str(home), "PERSONA_HOME": str(state), "MODE": mode,
                   "RESIDENT": resident, "SSH": ssh, "PACKAGE": str(package)}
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

    def test_failed_mac_signing_preserves_the_installed_program(self):
        for mode in ("local", "remote"):
            with self.subTest(mode=mode):
                result, files = self.run_plan(mode, platform="darwin-arm64")
                self.assertIn("not staged", result.stdout, result.stderr)
                self.assertEqual(sorted(files), ["personad"])
                self.assertIn("echo old", files["personad"])

    def test_nested_mac_package_requires_signing_too(self):
        for mode in ("local", "remote"):
            with self.subTest(mode=mode):
                result, files = self.run_plan(mode, platform="darwin-arm64", nested=True)
                self.assertIn("not staged", result.stdout, result.stderr)
                self.assertEqual(sorted(files), ["personad"])
                self.assertIn("echo old", files["personad"])

    def test_failed_remote_switch_restores_receipt_with_binaries(self):
        src = DEPLOY.read_text()
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp)
            releases = home / "releases/hub"
            (releases / "next/bin").mkdir(parents=True)
            receipt = releases / "source-state.json"
            receipt.write_text('{"active":{"commit":"fixture"}}')
            script = """
set -eu
on_hub() { bash -c "$1"; }
exchange() { echo exchanged; }
switch_hub() { return 1; }
""" + function(src, "exchange_source") + function(src, "go_live") + "go_live"
            r = subprocess.run([BASH], input=script, text=True, capture_output=True,
                               env={"PERSONA_HOME": str(home), "HOME": str(home), "PATH": os.environ["PATH"]})
            self.assertEqual(r.returncode, 1)
            self.assertEqual(r.stdout.count("exchanged"), 2)
            self.assertEqual(receipt.read_text(), '{"active":{"commit":"fixture"}}')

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
        main = source[source.index("# 2. Stage every artifact"):source.index("# Only a successful full Hub switch")]
        script = f"""set -euo pipefail
NODES=(box); HUB_TOO=; WEB=; HUB=hub; LOCAL_SOURCE=; SOURCE_PUBLISH=
eligible() {{ :; }}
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


class HubSays(unittest.TestCase):
    """release_report.py against a stand-in for the hub: each path has its answers, the last one for good."""

    def ask(self, answers, *question):
        seen = []

        class Hub(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                seen.append((self.path, self.headers.get("Authorization")))
                left = answers[self.path]
                body = left.pop(0) if len(left) > 1 else left[0]
                self.send_response(200)
                self.end_headers()
                self.wfile.write(body if isinstance(body, bytes) else json.dumps(body).encode())

            def log_message(self, *args):
                pass

        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Hub)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            return self.run_report(f":{server.server_address[1]}", *question), seen
        finally:
            server.shutdown()
            server.server_close()

    def run_report(self, listen, *question, **settings):
        """Its exit status, stdout and stderr; it asks again at once instead of a moment later."""
        out, err = io.StringIO(), io.StringIO()
        with tempfile.TemporaryDirectory() as temporary:
            config = Path(temporary) / "hub.json"
            config.write_text(json.dumps({"listen": listen, "token": "t0ken", **settings}))
            # A proxy of the environment is not the way to this machine's own hub.
            with patch.dict("os.environ", {"http_proxy": "http://127.0.0.1:9", "no_proxy": ""}), \
                    patch.object(report.sys, "argv", ["-", str(config), *question]), \
                    patch.object(report.time, "sleep"), redirect_stdout(out), redirect_stderr(err):
                try:
                    code = report.main()
                except SystemExit as stopped:
                    code = 1 if isinstance(stopped.code, str) else stopped.code
        return code, out.getvalue().replace(temporary, '<home>'), err.getvalue()

    def test_the_report_waits_for_the_manager_and_the_controllers_then_prints_each(self):
        old, new = ({"managers": [{"name": "other", "version": "v0"}, {"builtin": True, "online": True, "version": v}]} for v in ("v1", "v2"))
        mac = {"id": "mac", "name": "Mac", "reachable": True}
        box = {"id": "box", "name": "box", "reachable": False, "summary": "not reachable"}
        result, seen = self.ask({
            "/api/v1/health": [{"version": "v2"}], "/api/v1/managers": [old, new],
            "/api/v1/hub/update": [{"release": [{**mac, "controller_current": False, "summary": "controller outdated / 1 draining session"}, box]},
                                   {"release": [{**mac, "controller_current": True, "summary": "controller current / 1 draining session"}, box]}],
        }, "report", "10", "10")
        self.assertEqual(result, (0, "manager: on v2\nMac: controller current / 1 draining session\nbox: not reachable\n", ""))
        self.assertIn(("/api/v1/hub/update", "Bearer t0ken"), seen)
        self.assertIn(("/api/v1/health", None), seen)

    def test_a_manager_at_work_and_an_older_hub_hold_nothing_up(self):
        busy = {"managers": [{"builtin": True, "online": True, "version": "v1"}]}
        result, _ = self.ask({"/api/v1/health": [{"version": "v2"}], "/api/v1/managers": [busy], "/api/v1/hub/update": [{}]},
                             "report", "0", "0")
        self.assertEqual(result, (0, "manager: still on v1; it starts again on the new build once nothing is going on\n", ""))

    def test_the_databases_are_where_the_configuration_has_them(self):
        for config, files in (({}, ["hub <home>/db/hub.sqlite", "manager <home>/db/manager.sqlite"]),
                              ({"database_dir": "/srv/my data"}, ["hub /srv/my data/hub.sqlite", "manager /srv/my data/manager.sqlite"]),
                              ({"assistant": {"external": True}}, ["hub <home>/db/hub.sqlite"])):
            with self.subTest(config=config):
                code, out, _ = self.run_report("127.0.0.1:9", "databases", **config)
                self.assertEqual((code, out.splitlines()), (0, files))

    def test_the_commit_and_the_page_come_from_the_hub_that_answers(self):
        answers = {"/api/v1/health": [{"commit": "c0ffee"}], "/": [b"<page>"]}
        with tempfile.TemporaryDirectory() as temporary:
            page = Path(temporary) / "index.html"
            page.write_bytes(b"<page>")
            self.assertEqual(self.ask(answers, "commit")[0], (0, "c0ffee\n", ""))
            self.assertEqual(self.ask(answers, "web", str(page))[0], (0, "", ""))
            page.write_bytes(b"<another page>")
            self.assertEqual(self.ask(answers, "web", str(page))[0], (1, "", ""))
            for question, code in ((("commit",), 1), (("web", str(page)), 1), (("report", "0", "0"), 0)):
                with self.subTest(question=question[0]), patch.object(report, "ask", side_effect=ConnectionRefusedError):
                    self.assertEqual(self.run_report("127.0.0.1:9", *question), (code, "", ""))


if __name__ == "__main__":
    unittest.main()
