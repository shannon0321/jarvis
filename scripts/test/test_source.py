"""The local source workflow, with real files and a stand-in for the toolchain and edge."""
import contextlib
import io
import json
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
        elif program == "go" and args[0] == "run":
            self.assertEqual((args[-1] / "index.html").read_text(), self.commit)
        elif program == "go":
            self.assertEqual((args[0], args[-1]), ("build", "./cmd/personad"))
            version = args[args.index("-ldflags") + 1].split("main.version=")[1].split()[0]
            self.assertIn(self.commit, version)
            args[args.index("-o") + 1].write_text(version)
        elif args == ["hub", "setup"]:
            self.current.parent.mkdir()
            shutil.copyfile(program, self.current)
            self.serving = self.current.read_text()
            (self.root / "hub.json").write_text('{"listen":":8800"}')
            self.calls.append("setup")
        elif args == ["hub", "switch", "--status"]:
            self.calls.append("status")
        elif args[:2] == ["backup", "sqlite"]:
            self.calls.append(args[3])
            self.assertEqual(args[5], self.root / "db" / (args[3] + ".sqlite"))
            if self.failure == "backup":
                raise subprocess.CalledProcessError(1, command)
        else:
            self.assertEqual(args[:4], ["hub", "switch", "--binary", self.current])
            self.calls.append("switch")
            if "--prev" in args:
                self.assertEqual(args[-1].read_text(), self.serving)
                if self.failure == "switch":
                    raise subprocess.CalledProcessError(1, command)
                if self.failure == "health":
                    self.serving = "unexpected"
                    return
            self.serving = self.current.read_text()

    def invoke(self, action):
        with contextlib.redirect_stdout(io.StringIO()):
            source.source(action, self.root)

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
        for stage in ("backup", "switch", "health"):
            with self.subTest(stage=stage):
                self.failure = stage
                with self.assertRaises((RuntimeError, subprocess.CalledProcessError)):
                    self.invoke("upgrade")
                self.assertEqual((self.current.read_text(), self.serving), (installed, installed))

    def test_a_tampered_previous_program_cannot_replace_the_hub(self):
        self.invoke("install")
        self.commit = "b" * 40
        self.invoke("upgrade")
        (self.root / "bin/personad.prev").write_text("corrupt")
        with self.assertRaisesRegex(RuntimeError, "rollback"):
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
