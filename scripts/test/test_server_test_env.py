"""Server-test launcher isolation with synthetic profiles, SSH, resolver and Go."""
import importlib.util
import json
import os
import select
import shlex
import shutil
import signal
import stat
from types import SimpleNamespace
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location("server_test_env", ROOT / "scripts/test/server_test_env.py")
ISOLATION = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(ISOLATION)


class ServerTestEnvironmentTests(unittest.TestCase):
    def mock_commands(self, run):
        def start(command, **kwargs):
            result = run(command, **kwargs)
            return SimpleNamespace(wait=lambda: result.returncode)

        return mock.patch.multiple(ISOLATION.subprocess, run=run, Popen=start)

    def test_parent_proxy_routes_are_removed_without_changing_the_parent_or_build_inputs(self):
        proxies = {key: "http://proxy.example.invalid:8080" for key in (
            "HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy",
            "NO_PROXY", "no_proxy")}
        parent = dict(proxies, PATH="/usr/bin", GOPROXY="https://modules.example.invalid",
                      PERSONA_HOME="/example/live", CODEX_HOME="/example/live/codex")
        original = dict(parent)
        child = ISOLATION.clean_environment(parent)
        self.assertEqual(parent, original)
        self.assertFalse(set(proxies) & set(child))
        self.assertEqual(child["PATH"], "/usr/bin")
        self.assertEqual(child["GOPROXY"], parent["GOPROXY"])
        self.assertNotIn("PERSONA_HOME", child)
        self.assertNotIn("CODEX_HOME", child)
        # A fixture's explicit routing is set after launch and must remain usable.
        child["HTTPS_PROXY"] = "http://fixture.example.invalid:8080"
        self.assertEqual(child["HTTPS_PROXY"], "http://fixture.example.invalid:8080")

    def test_git_agents_and_locale_belong_to_the_fixture(self):
        host = {key: "host" for key in ("SSH_AUTH_SOCK", "SSH_AGENT_PID", "GIT_CONFIG_GLOBAL", "GIT_DIR",
                                        "GIT_SSH_COMMAND", "GEMINI_CLI_HOME", "HERDR_SOCKET_PATH", "CLAUDECODE",
                                        "CODEX_HOME", "ANTIGRAVITY_CLI_CONFIG_DIR", "LANGUAGE", "LC_TIME",
                                        "XDG_RUNTIME_DIR", "NODE_OPTIONS", "PYTHONUSERBASE", "PYTHONSAFEPATH")}
        child = ISOLATION.clean_environment(dict(host, TZ="Pacific/Kiritimati", LANG="fr_FR.UTF-8", LC_ALL="fr_FR.UTF-8"))
        self.assertFalse(host.keys() & child.keys())
        self.assertEqual(child["PYTHONNOUSERSITE"], "1")
        self.assertEqual((child["TZ"], child["LANG"], child["LC_ALL"], child["GIT_CONFIG_NOSYSTEM"]), ("UTC", "C", "C", "1"))

    def test_go_test_environment_has_no_runtime_profile_and_is_cleaned_up(self):
        with tempfile.TemporaryDirectory(dir=ISOLATION.trusted_test_temp_root({})) as directory:
            root = Path(directory)
            profile = root / "live-profile"
            scratch = root / "scratch"
            scratch.mkdir()
            environment = {
                "HOME": str(root / "real-home"), "PATH": str(profile / "bin") + os.pathsep + "/usr/bin",
                "PERSONA_TEST_TMPDIR": str(scratch),
                "PERSONA_HOME": str(profile),
                "PERSONA_CONFIG": str(profile / "config.json"),
                "PERSONA_TOKEN": "synthetic-live-token", "PERSONA_DATABASE_URL": "postgres://example.invalid/production",
                "PERSONA_TEST_DATABASE_URL": "postgres://example.invalid/not_test",
                "PERSONA_OTHER_SETTING": "synthetic",
                "PGDATABASE": "persona", "PGUSER": "live-user", "PGPASSWORD": "synthetic-live-password",
                "PGHOST": "example.invalid", "PGPORT": "5432", "PGOPTIONS": "synthetic",
                "PGSERVICE": "live", "PGSERVICEFILE": str(profile / "service"),
                "PGPASSFILE": str(profile / "passwords"), "PGSSLCERT": str(profile / "certificate"),
                "PG_FUTURE_SETTING": "synthetic",
                "CLAUDE_CONFIG_DIR": str(profile / "claude"), "CODEX_HOME": str(profile / "codex"),
                "XDG_CONFIG_HOME": str(profile / "xdg"), "ZDOTDIR": str(profile / "shell"),
                "BASH_ENV": str(profile / "shellrc"), "ENV": str(profile / "envrc"), "GOTOOLCHAIN": "local",
                "HTTPS_PROXY": "http://proxy.example.invalid:8080", "https_proxy": "http://proxy.example.invalid:8080",
            }
            caches = {key: str(root / key.lower()) for key in ("GOCACHE", "GOMODCACHE", "GOPATH")}
            homes = []
            temp_dirs = []

            def run(command, **kwargs):
                child = kwargs["env"]
                temp = Path(child["TMPDIR"])
                self.assertTrue(temp.is_dir())
                self.assertEqual(temp.parent.parent, scratch.resolve())
                self.assertEqual(child["GOTMPDIR"], str(temp))
                temp_dirs.append(temp)
                if command[:2] == ["go", "env"]:
                    self.assertFalse(any(key.startswith(("PERSONA_", "PG")) for key in child))
                    self.assertEqual(child["HTTPS_PROXY"], environment["HTTPS_PROXY"])
                    self.assertEqual(child["https_proxy"], environment["https_proxy"])
                    return subprocess.CompletedProcess(command, 0, json.dumps(caches))
                homes.append(Path(child["HOME"]))
                self.assertTrue(homes[-1].is_dir())
                self.assertNotEqual(child["HOME"], environment["HOME"])
                self.assertTrue(Path(child["TMPDIR"]).is_dir())
                self.assertEqual(Path(child["HOME"]), Path(child["HOME"]).resolve())
                self.assertFalse(any(key.startswith(("PERSONA_", "JARVIS_")) for key in child))
                self.assertFalse(any(key.startswith("PG") for key in child))
                self.assertNotIn("HTTPS_PROXY", child)
                self.assertNotIn("https_proxy", child)
                self.assertFalse(any(str(profile) in value for value in child.values()))
                self.assertEqual(child["GOTOOLCHAIN"], "local")
                for key, value in caches.items():
                    self.assertEqual(child[key], value)
                return subprocess.CompletedProcess(command, 23)

            with self.mock_commands(run), mock.patch.object(ISOLATION, "workspace_mount", return_value=(None, None)):
                self.assertEqual(ISOLATION.run_tests(["go", "test", "./..."], environment), 23)
            self.assertEqual(len(homes), 1)
            self.assertEqual(temp_dirs, [homes[0] / "tmp"] * 2)
            self.assertFalse(homes[0].exists())

    def test_signals_stop_the_test_command_and_clean_up_its_sandbox(self):
        code = """\
from pathlib import Path
import os
import signal
import sys

def stop(signum, _frame):
    os.write(1, str(signum).encode())
    sys.exit(0)

signal.signal(signal.SIGTERM, stop)
signal.signal(signal.SIGINT, stop)
home = Path.home()
(home / "tmp" / "test-artifact").touch()
print(home, flush=True)
sys.stdin.read(1)
"""
        parent = """\
import signal, subprocess, sys
signal.signal(signal.SIGTERM, signal.SIG_IGN)
signal.signal(signal.SIGINT, signal.SIG_IGN)
sys.exit(subprocess.call(sys.argv[1:]))
"""
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            caches = {key: str(root / key.lower()) for key in ("GOCACHE", "GOMODCACHE", "GOPATH")}
            go = root / "go"
            go.write_text("#!/bin/sh\nprintf '%s\\n' " + shlex.quote(json.dumps(caches)) + "\n")
            go.chmod(0o700)
            python = [sys.executable, "-I"]
            command = [*python, SPEC.origin, "--", *python, "-c", parent, *python, "-c", code]
            for sig in (signal.SIGTERM, signal.SIGINT):
                with self.subTest(signal=sig), subprocess.Popen(
                    command, env={"PATH": directory}, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
                ) as runner:
                    try:
                        self.assertTrue(select.select([runner.stdout], [], [], 5)[0], "test command did not start")
                        sandbox = Path(runner.stdout.readline().strip())
                        self.assertTrue(sandbox.name.startswith("pst-"), sandbox)
                        self.addCleanup(shutil.rmtree, sandbox, ignore_errors=True)
                        self.assertTrue((sandbox / "tmp" / "test-artifact").is_file())
                        runner.send_signal(sig)
                        self.assertEqual(runner.wait(timeout=10), 128 + sig)
                        self.assertFalse(sandbox.exists(), sandbox)
                        self.assertEqual(runner.communicate(timeout=5)[0].strip(), str(sig.value))
                    finally:
                        if runner.poll() is None:
                            runner.kill()

    def test_the_machines_own_coding_clis_are_not_found(self):
        # A test that reached one would run it on the owner's account.
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            tools, plain = root / "tools", root / "plain"
            tools.mkdir()
            plain.mkdir()
            hidden = (*ISOLATION.PROGRAMS, "claude-wrapped", "CODEX.EXE")
            for name in (*hidden, "tool", "claudette"):
                (tools / name).write_text("#!/bin/sh\n")
                (tools / name).chmod(0o700)
            path = os.pathsep.join((str(plain), str(tools), "", ".", str(root / ".persona/bin"), str(root / "missing")))
            caches = {key: str(root / key.lower()) for key in ("GOCACHE", "GOMODCACHE", "GOPATH")}
            seen = []

            def run(command, **kwargs):
                if command[:2] == ["go", "env"]:
                    return subprocess.CompletedProcess(command, 0, json.dumps(caches))
                seen.append(kwargs["env"]["PATH"])
                for name in hidden:
                    self.assertIsNone(shutil.which(name, path=seen[-1]), name)
                for name in ("tool", "claudette"):
                    self.assertIsNotNone(shutil.which(name, path=seen[-1]), name)
                return subprocess.CompletedProcess(command, 0)

            with self.mock_commands(run):
                self.assertEqual(ISOLATION.run_tests(["go", "test"], {"PATH": path, "HOME": str(root)}), 0)
            entries = seen[0].split(os.pathsep)
            self.assertEqual(entries, [str(plain), entries[1], str(root / "missing")])
            self.assertFalse(Path(entries[1]).exists())

    def test_sandbox_owned_sticky_tmp_uses_the_next_trusted_root(self):
        def info(path):
            if path == Path("/tmp"):
                return SimpleNamespace(st_mode=stat.S_IFDIR | stat.S_ISVTX | 0o777, st_uid=1001)
            return SimpleNamespace(st_mode=stat.S_IFDIR | 0o755, st_uid=0)

        with mock.patch.object(ISOLATION, "workspace_mount", return_value=(None, None)), \
             mock.patch.object(Path, "resolve", lambda path, **_: path), \
             mock.patch.object(Path, "stat", info), mock.patch.object(os, "geteuid", return_value=1000):
            self.assertEqual(ISOLATION.trusted_test_temp_root({}), Path("/var/tmp"))

    def test_explicit_scratch_precedence_and_untrusted_paths(self):
        with tempfile.TemporaryDirectory(dir=ISOLATION.trusted_test_temp_root({})) as directory, \
             mock.patch.object(ISOLATION, "workspace_mount", return_value=(None, None)), \
             mock.patch.object(sys, "platform", "linux"):
            root = Path(directory).resolve()
            first, second = root / "first", root / "second"
            first.mkdir()
            second.mkdir()
            environment = {"PERSONA_TEST_TMPDIR": str(first), "TMPDIR": str(second)}
            self.assertEqual(ISOLATION.trusted_test_temp_root(environment), first)
            del environment["PERSONA_TEST_TMPDIR"]
            self.assertEqual(ISOLATION.trusted_test_temp_root(environment), second)
            first.chmod(0o777)
            with self.assertRaisesRegex(ValueError, "PERSONA_TEST_TMPDIR"):
                ISOLATION.trusted_test_temp_root(dict(environment, PERSONA_TEST_TMPDIR=str(first)))

    def test_workspace_mount_finds_the_mount_above_the_checkout(self):
        disk = Path("/mnt/data")
        worktree = disk / "worktree" / "server"
        with mock.patch.object(Path, "cwd", return_value=worktree), \
             mock.patch.object(Path, "resolve", lambda path, **_: path), \
             mock.patch.object(Path, "stat", lambda path: SimpleNamespace(st_dev=1 if path == Path("/") else 2)), \
             mock.patch.object(Path, "is_mount", lambda path: path == disk):
            self.assertEqual(ISOLATION.workspace_mount(), (disk, 1))

    def test_separate_workspace_mount_stays_off_root_and_checks_free_space(self):
        disk, shm = Path("/mnt/data"), Path("/dev/shm")
        filesystem = SimpleNamespace(f_blocks=64, f_bavail=16, f_frsize=1 << 30)
        trusted = {disk / "tmp": disk / "tmp", shm: shm}
        with mock.patch.object(ISOLATION, "workspace_mount", return_value=(disk, 1)), \
             mock.patch.object(sys, "platform", "linux"), \
             mock.patch.object(ISOLATION, "trusted_scratch", lambda candidate, _: trusted.get(candidate)), \
             mock.patch.object(os, "statvfs", return_value=filesystem):
            self.assertEqual(ISOLATION.trusted_test_temp_root({}), disk / "tmp")
            del trusted[disk / "tmp"]
            # Inherited TMPDIR is a preference. Root-disk scratch stays excluded.
            self.assertEqual(ISOLATION.trusted_test_temp_root({"TMPDIR": "/tmp"}), shm)
            with self.assertRaisesRegex(ValueError, "PERSONA_TEST_TMPDIR"):
                ISOLATION.trusted_test_temp_root({"PERSONA_TEST_TMPDIR": "/tmp"})
            filesystem.f_bavail = 8
            with self.assertRaisesRegex(ValueError, "off the root filesystem"):
                ISOLATION.trusted_test_temp_root({})

    def test_mac_uses_short_scratch_root_with_inherited_tmpdir(self):
        with mock.patch.object(ISOLATION, "workspace_mount", return_value=(None, None)), \
             mock.patch.object(sys, "platform", "darwin"), \
             mock.patch.object(ISOLATION, "trusted_scratch", return_value=Path("/private/tmp")) as scratch:
            self.assertEqual(ISOLATION.trusted_test_temp_root({"TMPDIR": "/private/var/folders/example/T"}),
                             Path("/private/tmp"))
            scratch.assert_called_once_with(Path("/tmp"), None)

    def test_user_namespace_root_shown_as_the_overflow_uid_is_trusted_only_where_unmapped(self):
        # A rootless container: / belongs to the host's root, which its user namespace does not map, so it shows as
        # 65534. Where the namespace maps a user to 65534 (or no map is readable) that owner is someone inside: refused.
        def info(path):
            if path == Path("/"):
                return SimpleNamespace(st_mode=stat.S_IFDIR | 0o755, st_uid=65534)
            return SimpleNamespace(st_mode=stat.S_IFDIR | stat.S_ISVTX | 0o777, st_uid=0)

        with tempfile.TemporaryDirectory() as directory:
            uid_map = Path(directory) / "uid_map"
            for listing, trusted in (("         0       1000          1\n", True), ("0 0 4294967295\n", False),
                                     ("0 1000 1\n1 100000 65536\n", False), ("", False)):
                uid_map.write_text(listing)
                with self.subTest(uid_map=listing), mock.patch.object(ISOLATION, "UID_MAP", uid_map), \
                     mock.patch.object(ISOLATION, "workspace_mount", return_value=(None, None)), \
                     mock.patch.object(Path, "resolve", lambda path, **_: path), \
                     mock.patch.object(Path, "stat", info), mock.patch.object(os, "geteuid", return_value=0):
                    if trusted:
                        self.assertEqual(ISOLATION.trusted_test_temp_root({}), Path("/tmp"))
                    else:
                        self.assertRaises(ValueError, ISOLATION.trusted_test_temp_root, {})
            with mock.patch.object(ISOLATION, "UID_MAP", Path(directory) / "missing"):
                self.assertFalse(ISOLATION.root_owner(65534))

    def test_go_test_runs_without_group_write_under_a_permissive_umask(self):
        # A host whose umask is 002 (Ubuntu's default with a user's own group) must not hand it to go test: Go makes
        # t.TempDir()'s directories and the test binary with it, and the external adapter tests refuse them (#10280).
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            caches = {key: str(root / key.lower()) for key in ("GOCACHE", "GOMODCACHE", "GOPATH")}
            seen = {}

            def run(command, **kwargs):
                if command[:2] == ["go", "env"]:
                    return subprocess.CompletedProcess(command, 0, json.dumps(caches))
                current = os.umask(0)
                os.umask(current)
                seen["umask"] = current  # what the test command inherits
                for key in ("HOME", "TMPDIR", "GOTMPDIR"):
                    seen[key] = os.stat(kwargs["env"][key]).st_mode & 0o777
                return subprocess.CompletedProcess(command, 0)

            previous = os.umask(0o002)
            try:
                with self.mock_commands(run):
                    self.assertEqual(ISOLATION.run_tests(["go", "test"], {"PATH": "/usr/bin"}), 0)
                after = os.umask(0o002)
            finally:
                os.umask(previous)
            self.assertEqual(seen["umask"], 0o022)
            for key in ("HOME", "TMPDIR", "GOTMPDIR"):
                self.assertEqual(seen[key] & 0o022, 0, f"{key} is {seen[key]:o}")
            self.assertEqual(after, 0o002, "the runner's own umask is restored")

    def test_go_flags_keep_the_effective_value_and_add_trimpath(self):
        # The temporary HOME hides a `go env -w GOFLAGS`: the launcher resolves it first and passes it on with
        # -trimpath, so checkouts share compiled packages (#10614).
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            caches = {key: str(root / key.lower()) for key in ("GOCACHE", "GOMODCACHE", "GOPATH")}
            for effective, overrides, expected, procs, jobs in (
                (None, {}, "-trimpath", "2", "1"),
                ("", {"GOMAXPROCS": "", "GO_TEST_P": "", "GO_TEST_JOBS": ""}, "-trimpath", "2", "1"),
                ("-mod=mod -p=3", {}, "-mod=mod -p=3 -trimpath", "2", "1"),
                ("-trimpath=false", {"GOMAXPROCS": "8", "GO_TEST_P": "16", "GO_TEST_JOBS": "0"},
                 "-trimpath=false -p=16", "8", "0"),
            ):
                seen = {}

                def run(command, **kwargs):
                    if command[:2] == ["go", "env"]:
                        seen["query"] = command
                        values = dict(caches) if effective is None else dict(caches, GOFLAGS=effective)
                        return subprocess.CompletedProcess(command, 0, json.dumps(values))
                    seen.update(kwargs["env"])
                    return subprocess.CompletedProcess(command, 0)

                with self.subTest(effective=effective, overrides=overrides), self.mock_commands(run):
                    self.assertEqual(ISOLATION.run_tests(["go", "test"], {"PATH": "/usr/bin", **overrides}), 0)
                    self.assertIn("GOFLAGS", seen["query"])
                    self.assertEqual(seen["GOFLAGS"], expected)
                    self.assertEqual(seen["GOMAXPROCS"], procs)
                    self.assertEqual(seen["GO_TEST_JOBS"], jobs)
            result = subprocess.CompletedProcess(["go", "env"], 0, json.dumps(dict(caches, GOFLAGS=["-trimpath"])))
            with mock.patch.object(ISOLATION.subprocess, "run", return_value=result) as run:
                with self.assertRaises(ValueError):
                    ISOLATION.run_tests(["go", "test"], {"PATH": "/usr/bin"})
                self.assertEqual(run.call_count, 1)

    def test_cache_failure_never_starts_the_test_command(self):
        with tempfile.TemporaryDirectory() as directory:
            for result in (subprocess.CompletedProcess(["go", "env"], 1, "synthetic-private-output"),
                           subprocess.CompletedProcess(["go", "env"], 0, "not-json"),
                           subprocess.CompletedProcess(["go", "env"], 0, "{}")):
                with self.subTest(result=result.returncode, output=result.stdout):
                    with mock.patch.object(ISOLATION.subprocess, "run", return_value=result) as run:
                        with self.assertRaises(ValueError):
                            ISOLATION.run_tests(["go", "test"], {"PERSONA_TOKEN": "synthetic-token"})
                        self.assertEqual(run.call_count, 1)
                        self.assertEqual(run.call_args.args[0][:2], ["go", "env"])
                        self.assertNotIn("PERSONA_TOKEN", run.call_args.kwargs["env"])

    def test_isolated_preserves_go_build_caches_and_toolchain_before_replacing_home(self):
        spec = importlib.util.spec_from_file_location("isolated", ROOT / "scripts/test/isolated.py")
        isolated_mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(isolated_mod)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            real_home = root / "real-home"
            temp_home = root / "temp-home"
            temp_home.mkdir()
            parent = {
                "HOME": str(real_home),
                "PATH": "/usr/bin",
                "HTTPS_PROXY": "http://proxy.example.invalid:8080",
                "PERSONA_TOKEN": "synthetic-token",
            }
            caches = {
                "GOCACHE": str(root / "gocache"),
                "GOMODCACHE": str(root / "gomodcache"),
                "GOPATH": str(root / "gopath"),
                "GOFLAGS": "",
                "GOTOOLCHAIN": "auto",
            }
            seen = {}

            def run(command, **kwargs):
                seen["command"] = command
                seen["env"] = dict(kwargs["env"])
                return subprocess.CompletedProcess(command, 0, json.dumps(caches))

            with mock.patch.object(isolated_mod.shutil, "which", return_value="/usr/bin/go"), \
                 mock.patch.object(isolated_mod.set_go_build_environment.__globals__["subprocess"], "run", side_effect=run):
                child = isolated_mod.environment(temp_home, parent)

            self.assertEqual(seen["command"][:2], ["go", "env"])
            self.assertEqual(seen["env"]["HOME"], str(real_home))
            self.assertEqual(seen["env"]["HTTPS_PROXY"], parent["HTTPS_PROXY"])
            self.assertNotIn("PERSONA_TOKEN", seen["env"])
            self.assertEqual(child["HOME"], str(temp_home))
            self.assertEqual(child["USERPROFILE"], str(temp_home))
            self.assertNotIn("HTTPS_PROXY", child)
            self.assertNotIn("PERSONA_TOKEN", child)
            for key in ("GOCACHE", "GOMODCACHE", "GOPATH", "GOTOOLCHAIN"):
                self.assertEqual(child[key], caches[key])
            self.assertEqual(child["GOFLAGS"], "-trimpath")

            with mock.patch.object(isolated_mod.shutil, "which", return_value=None), \
                 mock.patch.object(isolated_mod, "set_go_build_environment") as set_go:
                no_go = isolated_mod.environment(temp_home, parent)
            set_go.assert_not_called()
            self.assertEqual(no_go["HOME"], str(temp_home))
            self.assertNotIn("HTTPS_PROXY", no_go)


if __name__ == "__main__":
    unittest.main()
