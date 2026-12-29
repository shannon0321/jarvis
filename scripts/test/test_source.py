"""The local source workflow, with real files and a stand-in for the toolchain and edge."""
import contextlib
import io
import json
import plistlib
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import source  # noqa: E402


class SourceInstall(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name) / "home with spaces"
        self.current = self.root / "bin/personad"
        self.calls = []
        self.commit = "a" * 40
        self.serving = None
        self.failure = None
        self.services = {}
        self.backups = []
        for target, method, result in ((subprocess, "run", self.run_command),
                                       (subprocess, "check_output", self.output),
                                       (source.release_report, "ask", self.ask)):
            stub = patch.object(target, method, side_effect=result)
            stub.start()
            self.addCleanup(stub.stop)

    def output(self, command, **kwargs):
        if command == ["git", "rev-parse", "HEAD"]:
            return self.commit
        self.assertEqual(command[1:], ["version"])
        return command[0].read_text()

    def ask(self, config, path):
        self.assertEqual(path, "/api/v1/health")
        self.assertEqual(config, {"listen": ":8800"})
        return json.dumps({"ok": True, "version": self.serving})

    def run_command(self, command, *, check, cwd=None):
        self.assertTrue(check)
        program, *args = command
        if program == "git" and args[0] == "clone":
            (args[-1] / "web").mkdir(parents=True)
            (args[-1] / "server").mkdir()
            (args[-1] / "server/build-tags.txt").write_text("public")
        elif program == "git":
            self.assertEqual(args, ["checkout", "--quiet", "--detach", self.commit])
        elif program == "npm":
            if args[0] == "ci":
                return
            self.assertEqual(args, ["run", "build"])
            (cwd / "dist").mkdir()
            (cwd / "dist/index.html").write_text(self.commit)
            asset = f"assets/main-{self.commit}.js"
            (cwd / "dist/assets").mkdir()
            (cwd / "dist" / asset).write_text(self.commit)
            (cwd / "dist/.vite").mkdir()
            (cwd / "dist/.vite/manifest.json").write_text(json.dumps({"index.html": {"isEntry": True, "file": asset}}))
        elif program == "go" and args[0] == "run":
            self.assertEqual((args[-1] / "index.html").read_text(), self.commit)
        elif program == "go":
            self.assertEqual((args[0], args[-1]), ("build", "./cmd/personad"))
            version = args[args.index("-ldflags") + 1].split("main.version=")[1].split()[0]
            self.assertIn(self.commit, version)
            args[args.index("-o") + 1].write_text(version)
        elif args == ["hub", "setup"]:
            (self.root / "hub.json").write_text('{"listen":":8800"}')
            if self.failure == "setup":
                raise subprocess.CalledProcessError(1, command)
            self.current.parent.mkdir(exist_ok=True)
            shutil.copyfile(program, self.current)
            self.serving = self.current.read_text()
            self.calls.append("setup")
        elif args == ["hub", "switch", "--status"]:
            self.calls.append("status")
        elif args[:2] == ["backup", "sqlite"]:
            self.calls.append(args[3])
            self.backups.append(args[5])
            if self.failure == "backup":
                raise subprocess.CalledProcessError(1, command)
        else:
            self.assertEqual(args[:4], ["hub", "switch", "--binary", self.current])
            self.calls.append("switch")
            if self.failure:
                self.assertEqual(args[-1].read_text(), self.serving)
                stage, self.failure = self.failure, None
                if stage == "interrupt":
                    raise KeyboardInterrupt()
                if stage == "switch":
                    raise subprocess.CalledProcessError(1, command)
                if stage == "health":
                    self.serving = "unexpected"
                    return
                if stage == "lost":
                    self.serving = self.current.read_text()
                    raise subprocess.CalledProcessError(1, command)
            self.serving = self.current.read_text()

    def invoke(self, action):
        with contextlib.redirect_stdout(io.StringIO()):
            source.source(action, self.root, self.services)

    def test_install_upgrade_and_verified_rollback_are_local(self):
        self.invoke("install")
        installed = self.serving
        self.commit = "b" * 40
        self.invoke("upgrade")
        self.assertIn(self.commit, self.serving)
        self.invoke("rollback")
        self.assertEqual(self.serving, installed)
        self.assertEqual(self.calls, ["setup"] + ["status", "hub", "manager", "switch"] * 2)

    def test_failed_backup_switch_or_confirmation_keeps_the_installed_build(self):
        self.invoke("install")
        installed = self.serving
        self.commit = "b" * 40
        for stage in ("backup", "switch", "health", "lost"):
            with self.subTest(stage=stage):
                self.failure = stage
                with self.assertRaises((RuntimeError, subprocess.CalledProcessError)):
                    self.invoke("upgrade")
                self.assertEqual((self.current.read_text(), self.serving), (installed, installed))

    def test_a_tampered_previous_program_cannot_replace_the_hub(self):
        self.invoke("install")
        self.commit = "b" * 40
        self.invoke("upgrade")
        store = self.root / "releases/source"
        previous = json.loads((store / "state.json").read_text())["previous"]
        (store / previous / "personad").write_text("corrupt")
        with self.assertRaisesRegex(RuntimeError, "digest"):
            self.invoke("rollback")
        self.assertIn(self.commit, self.serving)

    def test_setup_never_overwrites_a_service_or_upgrades_a_split_install(self):
        self.invoke("install")
        with self.assertRaisesRegex(RuntimeError, "already installed"):
            self.invoke("install")
        (self.root / "bin/persona-hub").touch()
        with self.assertRaisesRegex(RuntimeError, "split"):
            self.invoke("upgrade")
        self.assertEqual(self.calls, ["setup"])

    def test_service_ownership_is_independent_of_the_requested_home(self):
        home = self.root.parent
        config = home / "config"
        unit = config / "systemd/user/personad.service"
        agent = home / "Library/LaunchAgents/com.persona.hub.plist"
        for service in (unit, agent):
            service.parent.mkdir(parents=True)
            if service == unit:
                unit.write_text("[Service]\nEnvironment=PERSONA_HOME=/other\n")
            else:
                agent.write_bytes(plistlib.dumps({"EnvironmentVariables": {"PERSONA_HOME": "/other"}}))
            installed = source.services(home, config)
            with self.assertRaisesRegex(RuntimeError, "another profile"):
                source.profile(home, {"PERSONA_HOME": str(self.root)}, installed)
            service.unlink()

    def test_setup_reuses_the_verified_build_when_only_the_configuration_was_written(self):
        self.failure = "setup"
        with self.assertRaises(subprocess.CalledProcessError):
            self.invoke("install")
        self.assertTrue((self.root / "hub.json").exists())
        self.assertFalse(self.current.exists())
        self.failure = None
        self.commit = "b" * 40
        self.invoke("install")
        self.assertIn("a" * 40, self.serving)

    def test_uses_the_database_folder_of_each_service(self):
        self.invoke("install")
        config = self.root.parent / "config"
        units = config / "systemd/user"
        units.mkdir(parents=True)
        for name, folder in (("personad", "one"), ("persona-manager-assistant", "two")):
            (units / (name + ".service")).write_text(f"[Service]\nEnvironment=PERSONA_DATABASE_DIR=/{folder}\n")
        self.services = source.services(self.root.parent, config)
        self.commit = "b" * 40
        self.invoke("upgrade")
        self.assertEqual(self.backups, [Path("/one/hub.sqlite"), Path("/two/manager.sqlite")])

    def test_failed_rollback_can_be_retried_and_interrupted_switches_are_reconciled(self):
        self.invoke("install")
        first = self.serving
        self.commit = "b" * 40
        self.invoke("upgrade")
        second = self.serving
        self.failure = "switch"
        with self.assertRaises(subprocess.CalledProcessError):
            self.invoke("rollback")
        self.assertEqual(self.serving, second)
        self.failure = "interrupt"
        with self.assertRaises(KeyboardInterrupt):
            self.invoke("rollback")
        self.assertEqual((self.serving, self.current.read_text()), (second, first))
        self.invoke("rollback")
        self.assertEqual((self.serving, self.current.read_text()), (first, first))

    def test_only_hashed_assets_of_three_generations_survive_switches(self):
        self.invoke("install")
        for letter in "bcd":
            self.commit = letter * 40
            self.invoke("upgrade")
        self.invoke("rollback")
        self.assertIn("c" * 40, self.serving)
        web = self.root / "web"
        self.assertFalse((web / "index.html").exists())
        self.assertEqual({p.read_text() for p in (web / "assets").iterdir()}, {x * 40 for x in "bcd"})

    def test_unowned_web_content_survives_install_and_upgrade_without_a_switch(self):
        web = self.root / "web"
        web.mkdir(parents=True)
        note = web / "notes.txt"
        note.write_text("keep me")
        with self.assertRaisesRegex(RuntimeError, "unmanaged web"):
            self.invoke("install")
        self.assertEqual((note.read_text(), self.calls), ("keep me", []))
        note.unlink()
        self.invoke("install")
        note = web / "assets/extra-12345678.js"
        note.write_text("keep me too")
        with self.assertRaisesRegex(RuntimeError, "unmanaged web"):
            self.invoke("upgrade")
        self.assertEqual((note.read_text(), self.calls), ("keep me too", ["setup"]))
