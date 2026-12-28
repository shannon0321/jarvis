"""Deployment compatibility; every process uses synthetic homes and stub services."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

from test_persona_script_identity import identity, executable, environment

ROOT = Path(__file__).resolve().parents[2]
FORMER = "jar" + "vis"
PREFIX = FORMER.upper() + "_"


class DeploymentRollingCompatibilityTests(unittest.TestCase):
    def test_environment_aliases_preserve_precedence_empty_values_and_do_not_print_secrets(self):
        values = {PREFIX + "HOME": "old", "PERSONA_HOME": "", PREFIX + "DB_PASSWORD": "private-fixture-value"}
        output = identity.environment_aliases(environment=values)
        self.assertNotIn("private-fixture-value", output)
        env = dict(values, PATH=os.environ["PATH"])
        result = subprocess.run(["sh", "-c", output + '\nprintf "%s|%s|%s" "$PERSONA_HOME" "$' + PREFIX + 'HOME" "$PERSONA_DB_PASSWORD"'],
                                env=env, capture_output=True, text=True, timeout=5)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, "||private-fixture-value")


    def test_former_hub_socket_and_envfile_are_reused_not_recreated(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            state = home / "hub profile"
            (state / "bin").mkdir(parents=True)
            executable(state / "bin" / (FORMER + "d"), "#!/bin/sh\nexit 3\n")
            (state / "hub.json").write_text('{"listen":":18660"}')
            unit = home / ".config/systemd/user" / (FORMER + "d.service")
            unit.parent.mkdir(parents=True)
            file = home / "root.env"
            file.write_text(PREFIX + 'HOME="' + str(state) + '"\nSECRET=private-fixture-value\n')
            original = '[Service]\nEnvironmentFile=' + str(file) + '\nEnvironment="' + PREFIX + 'HUB_EDGE=0"\n'
            unit.write_text(original)
            unit.with_suffix('.socket').write_text('[Socket]\nListenStream=18660\nService=' + FORMER + 'd.service\n')
            commands = home / "commands"
            commands.mkdir()
            executable(commands / "systemctl", '#!/bin/sh\nprintf "%s\\n" "$*" >> "$HOME/calls"\nexit 0\n')
            result = subprocess.run(["bash", str(ROOT / "scripts/deploy/hub-systemd.sh")],
                                    env=environment(home, PATH=str(commands) + ":" + os.environ["PATH"]),
                                    capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(unit.read_text(), original)
            self.assertFalse(unit.with_name('personad.service').exists())
            self.assertFalse(unit.with_name('personad.socket').exists())
            self.assertIn('Service=' + FORMER + 'd.service', unit.with_suffix('.socket').read_text())
            self.assertNotIn('private-fixture-value', result.stdout + result.stderr)
            self.assertNotIn('personad.socket', (home / 'calls').read_text())

    def test_command_aliases_do_not_loop(self):
        with tempfile.TemporaryDirectory() as directory:
            directory = Path(directory)
            executable(directory / "personad", "#!/bin/sh\nexit 0\n")
            identity.command_aliases(directory)
            identity.command_aliases(directory)
            self.assertEqual(os.readlink(directory / (FORMER + "d")), "personad")
            self.assertTrue(os.path.samefile(directory / "personad", directory / (FORMER + "d")))
    def test_legacy_command_layout_upgrades_without_alias_loops(self):
        for name in ("personad", "persona-link", "personad-examplechat"):
            with self.subTest(name=name), tempfile.TemporaryDirectory() as temporary:
                directory = Path(temporary)
                legacy = name.replace("personad", FORMER + "d").replace("persona-link", FORMER + "-link")
                old, current = directory / legacy, directory / name
                executable(old, "#!/bin/sh\nexit 0\n")
                current.symlink_to(legacy)
                identity.command_aliases(directory)
                self.assertFalse(old.is_symlink())
                self.assertTrue(current.samefile(old))
                new = directory / (name + ".new")
                executable(new, "#!/bin/sh\nprintf new\n")
                current.unlink()
                new.replace(current)
                identity.command_aliases(directory)
                self.assertFalse(current.is_symlink())
                self.assertEqual(os.readlink(old), name)
                self.assertTrue(old.samefile(current))
                inode = old.lstat().st_ino
                identity.command_aliases(directory)
                self.assertEqual(old.lstat().st_ino, inode)

    def test_the_exchange_replaces_old_dangling_and_looped_symlinks_and_takes_itself_back(self):
        source = (ROOT / "scripts/deploy/deploy.sh").read_text()
        exchange = "exchange() {" + source.split("\nexchange() {", 1)[1].split("\n}\n", 1)[0] + "\n}\n"
        for layout in ("file", "old", "dangling", "loop"):
            with self.subTest(layout=layout), tempfile.TemporaryDirectory() as temporary:
                home = Path(temporary)
                state = home / "state with spaces"
                binaries, staged = state / "bin", state / "releases/hub/next/bin"
                for folder in (binaries, staged):
                    folder.mkdir(parents=True)
                current, old = binaries / "personad-examplechat", binaries / (FORMER + "d-examplechat")
                if layout == "file":
                    executable(current, "#!/bin/sh\nprintf old\n")
                else:
                    if layout == "old":
                        executable(old, "#!/bin/sh\nprintf old\n")
                    elif layout == "loop":
                        old.symlink_to(current.name)
                    current.symlink_to(old.name)
                executable(staged / current.name, "#!/bin/sh\nprintf new\n")

                def run():
                    result = subprocess.run(["bash", "--noprofile", "--norc"], text=True, capture_output=True,
                                            input='set -eu\non_hub() { bash -c "$1"; }\n' + exchange + "exchange\n",
                                            env=environment(home, PERSONA_HOME=str(state)), timeout=10)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertFalse(current.is_symlink())
                    identity.command_aliases(binaries)
                    self.assertEqual(os.readlink(old), current.name)
                    return current.read_text(), [(p.name, p.read_text()) for p in staged.iterdir()]
                new, before = "#!/bin/sh\nprintf new\n", "#!/bin/sh\nprintf old\n"
                kept = [(current.name, before)] if layout in ("file", "old") else []  # a link to nothing leaves nothing
                self.assertEqual(run(), (new, kept))
                if kept:
                    self.assertEqual(run(), (before, [(current.name, new)]))


if __name__ == "__main__":
    unittest.main()
