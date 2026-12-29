import os
from pathlib import Path
import plistlib
import subprocess
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("node-launchd.sh")


class ResidentInstallTest(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name)
        self.bin = self.root / "personad"
        self.bin.write_text("""#!/bin/sh
case "$*" in
  node-update-check) echo '{"version":"candidate","sign_install":true}' ;;
  "node sign-install") echo sign >> "$FIXTURE_ROOT/calls"; exit "${FIXTURE_SIGN_RESULT:-0}" ;;
  "node --serving-version") cat "$FIXTURE_ROOT/version" ;;
  *) exit 2 ;;
esac
""")
        self.bin.chmod(0o700)
        stubs = self.root / "functions"
        stubs.write_text("""uname() { echo "$FIXTURE_OS"; }
call() {
  printf '%s\\n' "$*" >> "$FIXTURE_ROOT/calls"
  case "$*" in
    *HUP*) if [ "$FIXTURE_ACTIVATES" = yes ]; then echo candidate > "$FIXTURE_ROOT/version"; fi ;;
  esac
}
systemctl() { call systemctl "$@"; }
launchctl() {
  call launchctl "$@"
  [ "$1" != print ] || [ "${FIXTURE_NEW_INSTALL:-}" != yes ]
}
loginctl() { echo Linger=yes; }
sleep() { SECONDS=$((SECONDS + 10)); }
""")
        self.env = {
            **os.environ,
            "HOME": str(self.root),
            "XDG_CONFIG_HOME": str(self.root / ".config"),
            "_PERSONA_NODE_UNIT": "fixture-node",
            "_PERSONA_NODE_LABEL": "example.fixture.node",
            "_PERSONA_LEGACY_HOME_KEY": "EXAMPLE_HOME",
            "_PERSONA_STATE_DIR": str(self.root),
            "_PERSONA_NODE_BIN": str(self.bin),
            "BASH_ENV": str(stubs),
            "FIXTURE_ROOT": str(self.root),
        }
        (self.root / "version").write_text("previous\n")

    def run_script(self, system, action, activate=False):
        result = subprocess.run(
            ["bash", str(SCRIPT), action],
            env=self.env | {"FIXTURE_OS": system, "FIXTURE_ACTIVATES": "yes" if activate else "no"},
            capture_output=True,
            text=True,
            timeout=5,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        return result.stdout

    def test_linux_install_and_restart_leave_active_host_alone(self):
        self.run_script("Linux", "install")
        unit = (self.root / ".config/systemd/user/fixture-node.service").read_text()
        self.assertIn("KillMode=process", unit)
        self.assertIn("node --service", unit)
        self.run_script("Linux", "restart")
        calls = (self.root / "calls").read_text()
        self.assertIn("--kill-who=main", calls)
        self.assertNotIn("systemctl --user restart", calls)

    def test_mac_install_and_restart_leave_loaded_job_alone(self):
        result = self.run_script("Darwin", "install")
        path = self.root / "Library/LaunchAgents/example.fixture.node.plist"
        with path.open("rb") as stream:
            plist = plistlib.load(stream)
        self.assertTrue(plist["AbandonProcessGroup"])
        self.assertEqual(plist["ProgramArguments"][-2:], ["node", "--service"])
        self.assertIn("definition staged", result)
        self.run_script("Darwin", "restart")
        calls = (self.root / "calls").read_text()
        self.assertIn("launchctl kill SIGHUP", calls)
        self.assertNotIn("kickstart", calls)
        self.assertNotIn("bootout", calls)

    def test_mac_first_launch_uses_the_signed_node(self):
        self.env["FIXTURE_NEW_INSTALL"] = "yes"
        self.run_script("Darwin", "install")
        calls = (self.root / "calls").read_text().splitlines()
        self.assertEqual(calls[-2], "sign")
        self.assertTrue(calls[-1].startswith("launchctl bootstrap "))

    def test_signing_failure_leaves_no_launch_agent(self):
        result = subprocess.run(
            ["bash", str(SCRIPT), "install"],
            env=self.env | {"FIXTURE_OS": "Darwin", "FIXTURE_NEW_INSTALL": "yes", "FIXTURE_SIGN_RESULT": "3"},
            capture_output=True, timeout=5,
        )
        self.assertEqual(result.returncode, 3)
        self.assertFalse((self.root / "Library/LaunchAgents/example.fixture.node.plist").exists())

    def test_verifier_reports_pending_on_both_platforms(self):
        for system in ("Linux", "Darwin"):
            with self.subTest(system=system):
                output = self.run_script(system, "restart-verify")
                self.assertIn("pending_reload: candidate staged; serving version previous", output)
                self.assertNotIn("activated", output)

    def test_verifier_reports_activation_from_host(self):
        output = self.run_script("Linux", "restart-verify", activate=True)
        self.assertIn("resident node activated candidate", output)
