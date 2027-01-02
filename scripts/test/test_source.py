"""The local source workflow, with real files and a stand-in for the toolchain and edge."""
import contextlib
import fcntl
import io
import json
import plistlib
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
import urllib.error
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import source  # noqa: E402


class SourceInstall(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name) / "home with spaces"
        self.current = self.root / "bin/personad"
        self.hub_binary = self.current
        self.calls = []
        self.commit = "a" * 40
        self.serving = None
        self.failure = None
        self.services = {}
        self.backups = []
        self.failed_tree = None
        self.builds = []
        self.tree = None
        self.web_key = self.node_key = None
        self.floor = {"hub": 1, "manager": 1}
        self.receipt = self.root / "releases/hub/source-state.json"
        for target, method, result in (
                (subprocess, "run", self.run_command),
                (source.update, "version_of", lambda path: path.read_text()),
                (source.update, "source_revision", self.revision),
                (source.update, "git", self.git),
                (source.update, "build_role", self.build),
                (source.update, "require_eligible", self.eligible),
                (source.update, "edge", self.edge),
                (source.update.Live, "roster", lambda _: ([], {"since": "before", "deploy": "service", "version": self.serving})),
                (source.update.Live, "fleet_platforms", lambda: set()),
                (source.update.Live, "before_service_reload", lambda *_: None),
                (source.update.Live, "smoke", self.smoke),
                (source.update, "database_versions", lambda _: {"hub": 1, "manager": 1})):
            stub = patch.object(target, method, side_effect=result)
            stub.start()
            self.addCleanup(stub.stop)

    def revision(self, repo, platform):
        tree = self.tree or self.commit
        keys = {role: tree for role in ("hub", "manager", "node", "personad")}
        keys["web"] = self.web_key or tree
        keys["node"] = self.node_key or tree[0] * 64
        return dict(tree=tree, commit=self.commit, platform=platform, keys=keys, min_schema_version=self.floor)

    def eligible(self, commit):
        if commit == self.failed_tree:
            raise RuntimeError("full verification failed")

    def git(self, repo, *args):
        if args[0] == "status":
            return ""
        if args == ("rev-parse", "HEAD^{tree}"):
            return self.tree or self.commit
        self.assertEqual(args, ("rev-parse", "HEAD"))
        return self.commit

    def build(self, repo, folder, role, name, key, commit, update_url=""):
        self.builds.append(role)
        if role != "web":
            (folder / name).write_text(key if role == "node" else commit)
            return
        web = folder / "web"
        (web / "assets").mkdir(parents=True)
        asset = f"assets/main-{commit}.js"
        (web / asset).write_text(commit)
        (web / "index.html").write_text(f'<script type="module" src="./{asset}"></script>')
        (web / ".vite").mkdir()
        (web / ".vite/manifest.json").write_text(json.dumps({"index.html": {"isEntry": True, "file": asset}}))

    def edge(self, root, request, deadline):
        if request["t"] == "status":
            return {"binary": str(self.hub_binary), "version": self.serving, "pid": 42}
        if request["kind"] == "deploy":
            self.assertEqual(request["pid"], 42)
        self.calls.append("switch")
        if self.failure == "interrupt":
            self.failure = None
            raise KeyboardInterrupt()
        if self.failure in ("switch", "lost"):
            if self.failure == "lost":
                self.serving = self.current.read_text()
            self.failure = None
            raise subprocess.CalledProcessError(1, "switch")
        self.serving = self.current.read_text()

    def smoke(self, generation, pending, deadline):
        self.assertEqual(self.serving, generation["roles"]["hub"]["version"])
        if self.failure == "health":
            self.failure = None
            raise RuntimeError("smoke failed")
        if self.failure == "blocked":
            raise RuntimeError("manager not joined")

    def run_command(self, command, *, check):
        self.assertTrue(check)
        program, *args = command
        if args == ["hub", "setup"]:
            (self.root / "hub.json").write_text('{"listen":":8800"}')
            if self.failure == "setup":
                raise subprocess.CalledProcessError(1, command)
            self.current.parent.mkdir(exist_ok=True)
            shutil.copyfile(program, self.current)
            self.serving = self.current.read_text()
            self.calls.append("setup")
        else:
            self.assertEqual(args[:2], ["backup", "sqlite"])
            self.calls.append(args[3])
            self.backups.append(args[5])
            if self.failure == "backup":
                raise subprocess.CalledProcessError(1, command)

    def invoke(self, action):
        with contextlib.redirect_stdout(io.StringIO()):
            source.source(action, self.root, self.services)

    def apply(self, action):
        self.receipt.parent.mkdir(parents=True, exist_ok=True)
        source.apply(action, source.update.Executor(self.root, None), self.services)

    def test_legacy_edge_refuses_child_switch_even_during_recovery(self):
        self.invoke("install")
        self.web_key = self.commit
        self.commit = "b" * 40
        joined = {"since": "old", "deploy": "child", "version": self.serving}
        journal = {}

        def legacy(root, request, deadline):
            self.assertEqual(request["t"], "status")
            journal.update(json.loads(self.receipt.read_text()))
            return self.edge(root, request, deadline)

        with patch.object(source.update.Live, "roster", return_value=([], joined)), \
                patch.object(source.update, "edge", legacy), patch.object(source.update, "control") as control:
            with self.assertRaisesRegex(RuntimeError, "source_barrier"):
                self.invoke("upgrade")
            self.assertFalse(journal["pending"]["edge_requested"])
            self.assertNotIn("pending", json.loads(self.receipt.read_text()))
            self.assertEqual(self.current.read_text(), self.serving)

            # An older updater may already have timed out with a switch in flight.
            journal["pending"]["edge_requested"] = True
            source.update.save(self.receipt, journal)
            with self.assertRaisesRegex(RuntimeError, "rollback_blocked: .*source_barrier"):
                self.invoke("upgrade")
            self.assertEqual(json.loads(self.receipt.read_text())["pending"]["phase"], "rollback_blocked")
            control.assert_not_called()

    def test_ordinary_upgrade_refreshes_known_and_registered_platforms_then_retires(self):
        self.invoke("install")
        from types import SimpleNamespace
        self.commit = "b" * 40
        state = json.loads(self.receipt.read_text())
        state["active"]["packages"] = {"darwin-arm64": {}}
        source.update.save(self.receipt, state)
        platforms = ("linux-amd64", "darwin-arm64")
        inputs = {plat: {"node": "b" * 64, "personad": "b" * 64, "link": "c" * 64} for plat in platforms}
        graph = SimpleNamespace(PLATFORMS=platforms, role_keys=lambda *_: inputs)

        def build(repo, directory, role, name, key, commit, url, platform=None):
            if platform:
                (directory / name).write_text(key)
            else:
                self.build(repo, directory, role, name, key, commit)

        with patch.dict(sys.modules, {"deploy.layer_inputs": graph}), \
                patch.object(source.update, "build_role", build), \
                patch.object(source.update.Live, "fleet_platforms", return_value={"linux-amd64"}), \
                patch.object(source, "finish_backup") as retain:
            self.invoke("upgrade")
        active = json.loads(self.receipt.read_text())["active"]
        self.assertEqual(set(active["packages"]), set(platforms))
        for files in active["packages"].values():
            self.assertEqual(set(files), {"personad", "persona-node", "persona-link"})
        self.assertEqual(retain.call_args.args[2], "source " + self.commit + " " + active["tree"])

    def test_receipt_finish_is_inside_recovery_deadline(self):
        import signal
        self.invoke("install")
        self.commit = "b" * 40
        self.failure = "health"
        states = []
        original = source.update.Executor.finish

        def finish(executor):
            states.append((executor.state["pending"]["phase"], signal.getitimer(signal.ITIMER_REAL)[0]))
            original(executor)

        with patch.object(source.update.Executor, "finish", finish):
            with self.assertRaisesRegex(RuntimeError, "smoke failed"):
                self.invoke("upgrade")
        self.assertEqual(states[0][0], "reverting")
        self.assertTrue(0 < states[0][1] < 5)

    def test_timed_out_switch_is_ordered_before_restore(self):
        self.apply("install")
        first = self.serving
        self.commit = "b" * 40
        in_flight = []
        seen = []

        def delayed(root, request, deadline):
            if request["t"] == "status":
                return dict(self.edge(root, request, deadline), source_barrier=True)
            seen.append(request["kind"])
            if request["kind"] != "rollback":
                in_flight.append(self.current.read_text())
                raise TimeoutError("reply lost during standby")
            self.assertTrue(json.loads(self.receipt.read_text())["pending"])
            self.serving = in_flight.pop()
            self.serving = self.current.read_text()

        with patch.object(source.update, "edge", delayed):
            with self.assertRaisesRegex(TimeoutError, "standby"):
                self.apply("upgrade")
        self.assertEqual(seen, ["deploy", "rollback"])
        self.assertFalse(in_flight)
        self.assertEqual(self.serving, first)
        self.assertNotIn("pending", json.loads(self.receipt.read_text()))

    def test_explicit_reverse_uses_the_strict_shared_budget(self):
        import time
        self.invoke("install")
        self.commit = "c" * 40
        self.invoke("upgrade")
        start = time.monotonic()
        calls = []

        def observe(root, request, deadline):
            if request["t"] == "switch":
                calls.append((request["kind"], deadline - start))
            return self.edge(root, request, deadline)

        with patch.object(source.update, "edge", observe):
            self.invoke("rollback")
        self.assertEqual(calls[0][0], "rollback")
        self.assertLess(calls[0][1], 5)

    def test_install_upgrade_and_verified_rollback_are_local(self):
        self.invoke("install")
        installed = self.serving
        self.commit = "b" * 40
        self.invoke("upgrade")
        self.assertIn(self.commit, self.serving)
        self.invoke("rollback")
        self.assertEqual(self.serving, installed)
        self.assertEqual(self.calls, ["setup", "hub", "manager", "switch", "switch"])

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
        previous = json.loads(self.receipt.read_text())["previous"]["roles"]["hub"]
        (self.receipt.parent / previous["folder"] / "personad").write_text("corrupt")
        with self.assertRaisesRegex(ValueError, "corrupt"):
            self.invoke("rollback")
        self.assertIn(self.commit, self.serving)

    def test_setup_never_overwrites_a_service_or_upgrades_a_split_install(self):
        self.apply("install")
        with self.assertRaisesRegex(RuntimeError, "already installed"):
            self.apply("install")
        self.hub_binary = self.root / "bin/persona-hub"
        self.hub_binary.write_text(self.serving)
        before = self.receipt.read_bytes()
        self.commit = "b" * 40
        self.builds.clear()
        with self.assertRaisesRegex(RuntimeError, "split program ownership changed"):
            self.apply("upgrade")
        self.assertEqual(self.receipt.read_bytes(), before)
        self.assertEqual(self.builds, [])
        self.assertEqual(self.calls, ["setup"])

    def test_configured_switch_to_split_hub_is_rejected_before_the_service_restarts(self):
        self.apply("install")
        agent = self.root.parent / "Library/LaunchAgents/com.persona.hub.plist"
        agent.parent.mkdir(parents=True)
        split = self.current.with_name("persona-hub")
        split.write_text(self.serving)
        agent.write_bytes(plistlib.dumps({"ProgramArguments": [str(split), "run"]}))
        self.services = source.services(self.root.parent, self.root)
        with self.assertRaisesRegex(RuntimeError, "split program ownership changed"):
            self.apply("upgrade")
        self.assertEqual(self.calls, ["setup"])

    def test_wrapped_split_hub_in_a_service_override_is_not_an_unused_sibling(self):
        self.apply("install")
        split = self.current.with_name("persona-hub")
        split.write_text(self.serving)
        unit = self.root / "systemd/user/personad.service"
        override = unit.with_name(unit.name + ".d") / "override.conf"
        override.parent.mkdir(parents=True)
        unit.write_text(f'[Service]\nExecStart="{self.current}" hub\n')
        override.write_text(f"""[Service]\nExecStart=\nExecStart=/bin/sh -c '"{split}" run'\n""")
        with self.assertRaisesRegex(RuntimeError, "split program ownership changed"):
            self.services = source.services(self.root.parent, self.root)
            self.apply("upgrade")
        self.assertEqual(self.calls, ["setup"])

    def test_unified_hub_takes_over_legacy_deploy_with_unused_split_programs(self):
        self.current.parent.mkdir(parents=True)
        (self.root / "hub.json").write_text("{}")
        self.serving = self.commit
        self.current.write_text(self.serving)
        hub, manager = (self.current.with_name(name) for name in ("persona-hub", "persona-manager"))
        for binary in (hub, manager):
            binary.write_text(self.serving)
        health = dict(version=self.serving, commit=self.commit, source_build_url="")
        unit = self.root / "systemd/user/persona-manager-assistant.service"
        unit.parent.mkdir(parents=True)
        unit.write_text(f'[Service]\nExecStart="{self.current}" assistant\n')
        self.services = source.services(self.root.parent, self.root)
        self.commit = "b" * 40
        with patch.object(source.update.Live, "read", return_value=(health, {})):
            self.apply("upgrade")
        state = json.loads(self.receipt.read_bytes())
        for generation in ("active", "previous"):
            roles = state[generation]["roles"]
            self.assertEqual(roles["hub"]["path"], "bin/personad")
            self.assertNotIn("manager", roles)
        self.assertEqual(self.serving, self.commit)
        self.assertEqual([hub.read_text(), manager.read_text()], [health["version"]] * 2)
        self.assertNotIn("pending", state)

    def test_unified_receipt_ignores_an_unused_hub(self):
        self.apply("install")
        unused = self.current.with_name("persona-hub")
        unused.write_text("unused")
        self.commit = "b" * 40
        self.apply("upgrade")
        self.assertEqual(self.serving, self.commit)
        self.assertEqual(unused.read_text(), "unused")

    def test_child_manager_uses_personad_after_an_interrupted_first_capture(self):
        self.apply("install")
        self.current.with_name("persona-hub").write_text("unused")
        manager = self.current.with_name("persona-manager")
        manager.write_text(self.serving)
        # The previous updater saved this unkeyed capture before refusing to stage.
        state = json.loads(self.receipt.read_bytes())
        active = state["active"]
        active.update(partial=True, tree="")
        folder = self.receipt.parent / active["roles"]["hub"]["folder"]
        (folder / manager.name).hardlink_to(manager)
        active["roles"]["manager"] = source.update.describe(folder, "manager", manager.name, None, "")
        source.update.save(self.receipt, state)
        self.commit = "b" * 40
        predecessor = self.serving

        def roster(deadline):
            return [], dict(since=self.serving, deploy="child", version=self.serving)

        def admitted(root, request, deadline):
            answer = self.edge(root, request, deadline)
            if request["t"] == "status":
                return dict(answer, source_barrier=True)

        publisher = dict(PERSONA_OPERATION_DEPLOY_LOCKED="1", PERSONA_DEPLOY_RECEIPT=str(self.root / "verified"))
        with patch.dict("os.environ", publisher), patch.object(source.update.Live, "roster", side_effect=roster), \
                patch.object(source.update, "edge", side_effect=admitted), patch.object(source.update.Executor, "stage_packages"):
            self.invoke("prepare")
            self.invoke("publish")
            state = json.loads(self.receipt.read_bytes())
            self.assertEqual(self.serving, self.commit)
            self.assertNotIn("manager", state["active"]["roles"])
            self.assertNotIn("manager", state["previous"]["roles"])
            self.invoke("revert")
        self.assertEqual(self.serving, predecessor)
        self.assertEqual(manager.read_text(), predecessor)
        self.assertNotIn("pending", json.loads(self.receipt.read_bytes()))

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
        self.assertIn("c" * 40, (web / "index.html").read_text())
        self.assertEqual({p.read_text() for p in (web / "assets").iterdir()}, {x * 40 for x in "bcd"})

    def test_unowned_web_content_survives_install_and_upgrade_without_a_switch(self):
        web = self.root / "web"
        web.mkdir(parents=True)
        note = web / "notes.txt"
        note.write_text("keep me")
        with self.assertRaisesRegex((RuntimeError, ValueError), "unmanaged web"):
            self.invoke("install")
        self.assertEqual((note.read_text(), self.calls), ("keep me", []))
        note.unlink()
        self.invoke("install")
        note = web / "assets/extra-12345678.js"
        note.write_text("keep me too")
        with self.assertRaisesRegex((RuntimeError, ValueError), "unmanaged web"):
            self.invoke("upgrade")
        self.assertEqual((note.read_text(), self.calls), ("keep me too", ["setup"]))

    def test_mirrored_tree_and_web_only_update_skip_unchanged_builds(self):
        self.invoke("install")
        self.builds.clear()
        self.tree, self.commit = self.commit, "b" * 40
        self.invoke("upgrade")
        self.assertEqual(self.builds, [])
        self.assertEqual(json.loads(self.receipt.read_text())["active"]["commit"], self.commit)
        self.web_key = self.commit
        self.invoke("upgrade")
        self.assertEqual(self.builds, ["web"])
        self.assertEqual(self.calls, ["setup"])
        self.assertEqual(self.serving, "a" * 40)

    def test_blocked_rollback_is_reconciled_before_next_update(self):
        self.invoke("install")
        self.commit, self.failure = "b" * 40, "blocked"
        with self.assertRaisesRegex(RuntimeError, "rollback_blocked"):
            self.invoke("upgrade")
        failed = json.loads(self.receipt.read_text())
        self.assertEqual(failed["pending"]["phase"], "rollback_blocked")
        self.assertEqual(failed["active"]["commit"], "a" * 40)
        self.failure = None
        self.invoke("upgrade")
        self.assertNotIn("pending", json.loads(self.receipt.read_text()))

    def test_schema_floor_precedes_activation(self):
        self.invoke("install")
        self.floor["manager"] = 2
        self.commit = "b" * 40
        with self.assertRaisesRegex(ValueError, "manager schema"):
            self.invoke("upgrade")
        self.assertEqual(self.calls, ["setup"])

    def test_node_only_receipt_is_the_installed_program_and_host_platform(self):
        self.invoke("install")
        self.builds.clear()
        self.tree, self.commit, self.node_key = self.commit, "b" * 40, "2" * 64
        self.invoke("upgrade")
        self.assertEqual(self.builds, ["node"])
        self.assertEqual(self.calls, ["setup"])
        active = json.loads(self.receipt.read_text())["active"]
        self.assertRegex(active["platform"], r"^(linux|darwin)-(arm64|amd64)$")
        role = active["roles"]["node"]
        self.assertEqual(role["path"], "bin/persona-node")
        self.assertEqual(role["input_key"], self.node_key)
        self.assertEqual(role["version"], self.node_key)
        self.assertEqual(role["file_sha256"], source.digest(self.root / role["path"]))

    def test_server_change_never_builds_web(self):
        self.invoke("install")
        self.builds.clear()
        self.web_key = self.commit
        self.node_key = self.commit[0] * 64
        self.commit = "b" * 40
        self.invoke("upgrade")
        self.assertEqual(self.builds, ["hub"])
        self.assertEqual(self.calls.count("switch"), 1)

    def test_retention_keeps_reused_roles_and_an_unfinished_switch(self):
        from deploy.release_gc import pinned

        self.invoke("install")
        self.web_key = "f" * 64
        self.invoke("upgrade")
        state = json.loads(self.receipt.read_text())
        expected = {record["folder"] for gen in ("active", "previous") for record in state[gen]["roles"].values()}
        self.assertEqual(pinned(self.receipt.parent, set()), expected)
        state["pending"] = {"phase": "reverting"}
        source.update.save(self.receipt, state)
        self.assertIsNone(pinned(self.receipt.parent, set()))

    def test_failure_during_staging_prevents_node_replacement(self):
        self.invoke("install")
        self.commit = "b" * 40
        node = self.root / "bin/persona-node"
        before = node.stat().st_ino
        prepare = source.update.Executor.prepare_web

        def fail_after_prepare(executor, target, work):
            prepare(executor, target, work)
            self.failed_tree = target["tree"]

        with patch.object(source.update.Executor, "prepare_web", fail_after_prepare):
            with self.assertRaisesRegex(RuntimeError, "full verification failed"):
                self.invoke("upgrade")
        self.assertEqual(node.stat().st_ino, before)
        self.assertNotIn("switch", self.calls)

    def test_late_failure_stops_the_candidate_and_never_fences_recovery(self):
        self.invoke("install")
        self.commit = "b" * 40
        self.failed_tree = self.commit
        with self.assertRaisesRegex(RuntimeError, "full verification failed"):
            self.invoke("upgrade")
        self.assertNotIn("switch", self.calls)
        self.assertEqual(self.serving, "a" * 40)
        self.failed_tree = None

        def fail_during_smoke(generation, pending, deadline):
            if pending["phase"] == "verifying":
                self.failed_tree = generation["tree"]

        with patch.object(source.update.Live, "smoke", side_effect=fail_during_smoke):
            with self.assertRaisesRegex(RuntimeError, "full verification failed"):
                self.invoke("upgrade")
        self.assertEqual(self.serving, "a" * 40)
        self.assertNotIn("pending", json.loads(self.receipt.read_text()))


    def test_web_publication_does_not_certify_backend_changes(self):
        self.invoke("install")
        executor = source.update.Executor(self.root, None)
        old = executor.state["active"]
        self.commit = "b" * 40
        target = executor.stage(source.ROOT, self.revision(source.ROOT, old["platform"]), {"web": "web"})
        self.assertTrue(target["partial"])
        self.assertEqual(target["roles"]["hub"], old["roles"]["hub"])
        self.assertNotEqual(target["roles"]["web"], old["roles"]["web"])

    def test_personad_only_change_relinks_the_combined_program(self):
        self.invoke("install")
        executor = source.update.Executor(self.root, None)
        active = executor.state["active"]
        revision = self.revision(source.ROOT, active["platform"])
        revision["keys"]["personad"] = "e" * 64
        self.builds.clear()
        executor.stage(source.ROOT, revision, {"hub": "personad", "node": "persona-node", "web": "web"})
        self.assertEqual(self.builds, ["hub"])

    def test_adoption_records_only_observed_identities(self):
        self.apply("install")
        self.receipt.unlink()
        executor = source.update.Executor(self.root, source.live(self.root, {}))
        status = {"binary": str(self.current)}
        health = {"commit": self.commit, "version": self.serving, "source_build_url": "https://example.org/updates"}
        with patch.object(source.update, "edge", return_value=status), \
                patch.object(executor.live, "read", return_value=(health, {})):
            executor.adopt_programs({}, {"platform": "linux-amd64", "min_schema_version": self.floor})
        active = executor.state["active"]
        self.assertTrue(active["partial"])
        self.assertEqual(active["build_url"], health["source_build_url"])
        self.assertTrue(all(r["input_key"] is None for r in active["roles"].values()))

    def test_failure_on_initial_install_prevents_setup(self):
        self.failed_tree = self.commit
        with self.assertRaisesRegex(RuntimeError, "full verification failed"):
            self.invoke("install")
        self.assertNotIn("setup", self.calls)

    def test_failed_automatic_attempt_is_saved_with_restored_generation(self):
        self.invoke("install")
        self.commit, self.failure = "b" * 40, "health"
        attempt = json.dumps({"auto": True, "commit": self.commit, "source": "web-dev"})
        with patch.dict("os.environ", {"PERSONA_SOURCE_ATTEMPT": attempt}):
            with self.assertRaisesRegex(RuntimeError, "smoke failed"):
                self.invoke("upgrade")
        state = json.loads(self.receipt.read_text())
        self.assertEqual(state["outcome"]["result"], "rolled_back")
        self.assertEqual(state["outcome"]["commit"], self.commit)
        self.assertEqual(state["active"]["commit"], "a" * 40)


    def test_previous_single_binary_pending_is_recovered_before_build(self):
        self.root.mkdir(parents=True)
        self.current.parent.mkdir()
        self.current.with_name("persona-hub").write_text("unused")
        (self.root / "hub.json").write_text('{"listen":":8800"}')
        legacy = self.root / "releases/source"
        self.receipt.parent.mkdir(parents=True)
        legacy.mkdir(parents=True)
        keys = {}
        for role, char in (("active", "a"), ("pending", "b")):
            self.current.write_text("source-" + char * 40 + "-202601010000")
            keys[role] = source.digest(self.current)
            folder = legacy / keys[role]
            (folder / "web/assets").mkdir(parents=True)
            shutil.copyfile(self.current, folder / "personad")
            (folder / "web/assets/main-12345678.js").write_text("old tab")
        (legacy / "state.json").write_text(json.dumps(keys))
        self.serving = self.current.read_text()
        shutil.copytree(legacy / keys["active"] / "web", self.root / "web")
        executor = source.update.Executor(self.root, source.live(self.root, {}))
        joined = {"since":"before", "deploy":"child", "version":self.serving}
        with patch.object(executor.live, "roster", return_value=([], joined)):
            executor.adopt_single("linux-amd64")
        self.assertTrue(executor.state["pending"]["child"])
        switches = []
        def admitted(root, request, deadline):
            if request["t"] == "status":
                return {"source_barrier": True, "version": self.serving, "pid": 42}
            switches.append(request)
            return self.edge(root, request, deadline)
        with patch.object(source.update, "edge", side_effect=admitted):
            executor.recover()
        self.assertTrue(switches[0]["child"])
        self.assertEqual(source.digest(self.current), keys["active"])
        self.assertNotIn("pending", json.loads(self.receipt.read_text()))

    def test_source_publisher_proof_reaches_retention(self):
        from deploy.release_gc import publish_backup
        self.invoke("install")
        active = json.loads(self.receipt.read_text())["active"]
        with (self.receipt.parent / ".publish.lock").open("a") as lock:
            proof = "source " + active["commit"] + " " + active["tree"]
            self.assertEqual(publish_backup(self.root, lock, proof), [])
            self.assertIsNone(publish_backup(self.root, lock, proof + "stale"))

    def test_publisher_packages_are_pinned_by_platform_and_command(self):
        from types import SimpleNamespace
        from deploy.release_gc import pinned
        self.invoke("install")
        executor = source.update.Executor(self.root, None)
        target = executor.state["active"]
        platforms = (target["platform"], "darwin-arm64" if target["platform"] != "darwin-arm64" else "linux-amd64")
        keys = {name: {"personad": "d"*64, "node": "a"*64, "link": "b"*64} for name in platforms}
        graph = SimpleNamespace(PLATFORMS=platforms, role_keys=lambda *_: keys)
        def build(_, folder, role, name, key, commit, url, platform):
            (folder / name).write_text(platform + key)

        with patch.dict(sys.modules, {"deploy.layer_inputs": graph}), patch.object(source.update, "build_role", build):
            executor.stage_packages(source.ROOT, target)
        source.update.save(self.receipt, executor.state)
        kept = pinned(self.receipt.parent, set())
        for platform in platforms:
            records = target["packages"][platform]
            self.assertEqual(set(records), {"personad", "persona-node", "persona-link"})
            for record in records.values():
                self.assertEqual(record["version"], record["input_key"])
                self.assertEqual(record["file_sha256"], source.digest(self.root / record["path"]))
                self.assertIn(record["folder"], kept)


class ResidentSourceUpdate(unittest.TestCase):
    """A Manager rejoins while the resident still owns a headless turn."""

    def setUp(self):
        home = tempfile.TemporaryDirectory()
        self.addCleanup(home.cleanup)
        self.root = Path(home.name)
        (self.root / "hub.json").write_text("{}")
        (self.root / "bin").mkdir()
        self.executor = source.update.Executor(self.root, source.live(self.root, {}))
        self.executor.releases.mkdir(parents=True)
        self.before = self.generation("old")
        self.after = self.generation("new")
        self.executor.state["active"] = self.before
        for role in ("hub", "manager", "node"):
            record = self.before["roles"][role]
            (self.root / record["path"]).hardlink_to(self.executor.stored(record))
        self.serving = "old"
        self.inventory = "old"
        self.rejoins = 0
        self.receipts = []
        self.info = dict(program="personad", version="old", capabilities=["node_update_stage"])
        self.check = dict(version="new", program="personad", os="linux", arch="amd64", resident_handover=True)
        patches = contextlib.ExitStack()
        self.addCleanup(patches.close)
        patches.enter_context(patch.object(self.executor.live, "read", side_effect=self.read))
        patches.enter_context(patch.object(source.update, "check_target"))
        patches.enter_context(patch.object(source.update, "database_versions", return_value={"hub": 1}))
        self.control = patches.enter_context(patch.object(source.update, "control"))
        self.control.side_effect = self.node_drain
        patches.enter_context(patch.object(source.release_report, "request", side_effect=self.relay))
        patches.enter_context(patch.object(subprocess, "check_output", side_effect=self.preflight))
        patches.enter_context(patch.object(source.update.time, "sleep", side_effect=TimeoutError("probe would wait")))

    def node_drain(self, path, request, deadline):
        if request == {"op": "rejoin"}:
            self.assertEqual(path, self.root / "run/manager-handover.sock")
            self.assertEqual((self.root / "bin/persona-manager").read_text(), "old")
            self.rejoins += 1
            return dict(ok=True)
        self.assertEqual(path, self.root / "node.sock")
        self.assertEqual(request, {"kind": "ping"})
        pending = json.loads(self.executor.receipt.read_bytes())["pending"]
        manager = (self.root / "bin/persona-manager").read_text()
        reply = dict(ok=True, program="personad", version=self.serving, machine_id="local", machine_uid="uid",
                     resident_generation="host-a", manager_connection=manager + str(self.rejoins))
        if "manager_drain" in pending:
            released = pending.get("manager_release") == dict(resident_generation=reply["resident_generation"],
                                                               manager_connection=reply["manager_connection"])
            reply.update(manager_drain_epoch=pending["epoch"],
                         settled=pending.get("resident_settled", False) and released,
                         manager_drain=dict(epoch=pending["epoch"], phase=pending["phase"], released=released,
                                            inventory_complete=True, receipts=self.receipts))
        return reply

    def generation(self, name):
        directory = self.executor.releases / name
        directory.mkdir()
        roles = {"web": dict(path="web", folder="old")}
        for role, program in (("hub", "persona-hub"), ("manager", "persona-manager"), ("node", "personad")):
            if role == "hub" and name == "new":
                roles[role] = self.before["roles"][role]
                continue
            (directory / program).write_text(name)
            roles[role] = dict(path="bin/" + program, folder=name, version=name, built_from=name,
                               file_sha256=source.digest(directory / program))
        return dict(roles=roles, commit=name, managed=True, platform="linux-amd64", min_schema_version={"hub": 1})

    def preflight(self, args, **kwargs):
        self.assertEqual(args, [self.root / "bin/personad", "node-update-check"])
        return json.dumps(self.check).encode()

    def relay(self, config, path, token, timeout, payload):
        self.assertEqual(path, "/api/v1/machines/local/node-update/info")
        self.assertTrue(token)
        self.assertEqual(payload, dict(manager_id="assistant", machine_uid="uid", os="linux", arch="amd64",
                                       executable=str(self.root / "bin/personad")))
        if self.info is None:
            raise urllib.error.HTTPError(path, 409, "temporary node", {}, None)
        return json.dumps(self.info).encode(), {}

    def read(self, path, deadline):
        pending = self.executor.state.get("pending", {})
        phase = pending.get("phase", "active")
        manager = (self.root / "bin/persona-manager").read_text()
        since = manager + phase + str(self.rejoins)
        observing = "manager_drain" in pending and not pending.get("resident_settled")
        version = self.serving if observing or phase == "verifying" else "old"
        inventory = self.inventory if phase == "verifying" else version
        local = dict(id="local", kind="local", online=True, node_version=version, manager="assistant", machine_uid="uid")
        commit = pending["candidate"]["commit"] if phase == "verifying" else "old"
        bodies = {
            "/api/v1/machines": {"machines": [local]},
            "/api/v1/managers": {"managers": [dict(builtin=True, online=True, version=manager, since=since,
                                                    deploy="service")]},
            "/api/v1/health?source_probe=1": dict(ok=True, commit="old", version="old", hub_schema=1,
                                                 source_inventory={"local": inventory},
                                                 source_admission=dict(epoch=pending.get("epoch"), version=manager,
                                                                       since=since),
                                                 source_update=dict(phase=phase, epoch=pending.get("epoch"), commit=commit)),
            "/": b"shell", "/api/v1/assistant?manager=assistant": {},
        }
        return bodies[path], {}

    def test_remote_convergence_is_reported_without_reversing_core(self):
        def read(path, deadline):
            data, headers = self.read(path, deadline)
            if "pending" not in self.executor.state:
                if path == "/api/v1/machines":
                    data["machines"].extend([dict(id="remote", online=True, kind="ssh"),
                                             dict(id="remote-local", online=True, kind="local", manager="other")])
                if path.endswith("source_probe=1"):
                    data["source_inventory"].update({"remote": "old", "remote-local": "old"})
            return data, headers

        with patch.object(self.executor.live, "read", side_effect=read), contextlib.redirect_stdout(io.StringIO()) as output:
            self.executor.activate(self.after)
        self.assertEqual(self.executor.state["active"], self.after)
        self.assertIn("fleet pending: remote, remote-local", output.getvalue())

    def test_stale_admission_reverses_a_healthy_looking_switch(self):
        def read(path, deadline):
            data, headers = self.read(path, deadline)
            if path.endswith("source_probe=1") and data["source_update"]["phase"] == "verifying":
                data["source_admission"]["epoch"] -= 1
            return data, headers

        with patch.object(self.executor.live, "read", side_effect=read), self.assertRaisesRegex(ValueError, "admission"):
            self.executor.activate(self.after)
        self.assert_restored()

    def test_switched_hub_must_admit_the_service_before_its_binary_changes(self):
        target = self.generation("next")
        target.update(admission=True)
        target["roles"]["node"] = self.before["roles"]["node"]
        service = self.root / "bin/persona-manager"
        original = service.stat().st_ino
        observations = []

        def edge(root, request, deadline):
            if request["t"] == "status":
                return dict(binary="persona-hub", version="old", pid=42)
            observations.append((request["kind"], service.stat().st_ino))

        def read(path, deadline):
            data, headers = self.read(path, deadline)
            if path.endswith("source_probe=1") and data["source_update"]["phase"] == "verifying":
                data.update(commit="next", version="next", source_admission=None)
            return data, headers

        with patch.object(source.update, "edge", edge), patch.object(self.executor.live, "read", side_effect=read), \
                self.assertRaisesRegex(TimeoutError, "probe would wait"):
            self.executor.activate(target)
        self.assertEqual(observations, [("deploy", original), ("rollback", original)])
        self.assert_restored()

    def test_manager_executable_at_the_edge_switch(self):
        import time
        target = self.generation("next")
        manager = self.root / "bin/persona-manager"
        observed = []

        def edge(root, request, deadline):
            if request["t"] == "status":
                return dict(binary="persona-hub", version="old", pid=42, source_barrier=True)
            observed.append((request["child"], request["kind"], manager.read_text()))

        admissions = []
        def admit(generation, pending, deadline):
            admissions.append(pending["admit_managers"])

        with patch.object(source.update, "edge", edge), patch.object(self.executor.live, "before_service_reload", admit):
            for child in (False, True):
                pending = dict(phase="verifying", changed=["hub", "manager"], child=child, rollback=False)
                self.executor.switch(self.before, target, pending, time.monotonic() + 5)
                self.assertEqual(manager.read_text(), "next")
                pending["phase"] = "reverting"
                self.executor.switch(target, self.before, pending, time.monotonic() + 5)
                self.assertEqual(manager.read_text(), "old")
        self.assertEqual(admissions, [["old"], ["next", "old"]])
        self.assertEqual(observed, [(False, "deploy", "old"), (False, "rollback", "next"),
                                    (True, "deploy", "next"), (True, "rollback", "old")])

    def test_rejected_switch_never_wakes_the_manager_service(self):
        target = self.generation("next")
        target["roles"]["node"] = self.before["roles"]["node"]
        manager = self.root / "bin/persona-manager"
        original = manager.stat().st_ino
        switches = []

        def refuse(root, request, deadline):
            if request["t"] == "status":
                return dict(binary="persona-hub", version="old", pid=42)
            switches.append((request["kind"], manager.stat().st_ino))
            if request["kind"] == "deploy":
                raise RuntimeError("standby refused")

        with patch.object(source.update, "edge", refuse), self.assertRaisesRegex(RuntimeError, "standby refused"):
            self.executor.activate(target)
        self.assertEqual(switches, [("deploy", original), ("rollback", original)])
        self.assert_restored()

    def test_verified_resident_stages_without_waiting_and_can_roll_back(self):
        with contextlib.redirect_stdout(io.StringIO()) as output:
            self.executor.activate(self.after)
        self.assertIn("pending_reload", output.getvalue())
        self.assertEqual((self.root / "bin/personad").read_text(), "new")
        self.assertEqual(json.loads(self.executor.receipt.read_bytes())["active"], self.after)
        self.executor.activate(self.before, rollback=True)
        self.assert_restored()

    def assert_restored(self):
        state = json.loads(self.executor.receipt.read_bytes())
        self.assertNotIn("pending", state)
        self.assertEqual(state["active"], self.before)
        self.executor.verify(self.before, installed=True)

    def test_bootstrap_needs_a_serving_resident_drain_before_waking_the_old_manager(self):
        manager = self.root / "bin/persona-manager"
        seen = []

        def ping(path, request, deadline):
            reply = self.node_drain(path, request, deadline)
            if "manager_drain" not in reply or manager.read_text() != "old":
                return reply
            seen.append(manager.read_text())
            if len(seen) == 1:
                del reply["manager_drain_epoch"]  # old host is still serving
            elif len(seen) == 2:
                reply["manager_drain_epoch"] -= 1  # delayed acknowledgement
            elif len(seen) == 3:
                reply["standby"] = True
            return reply

        self.control.side_effect = ping
        with patch.object(source.update.time, "sleep", lambda _: self.assertLess(len(seen), 4)):
            self.executor.activate(self.after)
        self.assertEqual(seen, ["old"] * 5)
        self.assertEqual(manager.read_text(), "new")

    def test_bootstrap_withdraws_without_waking_the_service_if_the_resident_cannot_drain(self):
        original = (self.root / "bin/persona-manager").stat().st_ino
        self.control.side_effect = None
        self.control.return_value = dict(ok=True, program="personad", version="old", machine_id="local")
        with self.assertRaisesRegex(TimeoutError, "probe would wait"):
            self.executor.activate(self.after)
        self.assertEqual((self.root / "bin/persona-manager").stat().st_ino, original)
        self.assert_restored()

    def test_bootstrap_observes_the_hub_until_the_service_rejoins(self):
        # The old watcher's first idle check loses to a task start. A tool
        # enters before the next two checks. A source probe itself calls the
        # Manager, so collecting full inventories here can spoil the next gap.
        stale = ["starting", "busy", "busy"]
        seen = []
        service = self.root / "bin/persona-manager"

        def read(path, deadline):
            data, headers = self.read(path, deadline)
            if service.read_text() == "new":
                if stale and path in ("/api/v1/machines", "/api/v1/health?source_probe=1"):
                    seen.append(path)
                if stale and path == "/api/v1/managers":
                    data["managers"][0].update(version="old", since="oldverifying")
                elif not stale:
                    seen.append(path)
            return data, headers

        def advance(_):
            stale.pop()

        with patch.object(self.executor.live, "read", side_effect=read), patch.object(source.update.time, "sleep", advance):
            self.executor.activate(self.after)
        self.assertEqual(self.executor.state["active"], self.after)
        self.assertEqual(seen.count("/api/v1/machines"), 1)
        self.assertEqual(seen.count("/api/v1/health?source_probe=1"), 4)
        self.assertIn("/api/v1/assistant?manager=assistant", seen)

    def test_refused_executable_restores_the_still_serving_manager(self):
        def read(path, deadline):
            data, headers = self.read(path, deadline)
            if path == "/api/v1/managers" and not self.rejoins:
                data["managers"][0].update(version="old", since="original")
            if path.endswith("source_probe=1") and not self.rejoins:
                data["source_admission"].update(version="old", since="original")
            return data, headers

        with patch.object(self.executor.live, "read", side_effect=read), self.assertRaisesRegex(TimeoutError, "probe would wait"):
            self.executor.activate(self.after)
        self.assertEqual(self.rejoins, 1)
        self.assert_restored()

    def test_service_cut_requires_identity_before_changing_the_watched_program(self):
        source.update.save(self.executor.receipt, self.executor.state)
        self.info = None
        with self.assertRaisesRegex(ValueError, "missing local resident"):
            self.executor.activate(self.after)
        self.control.assert_not_called()
        self.executor.verify(self.before, installed=True)

    def test_first_cut_waits_for_promotion_then_rejoins_the_original_on_abort(self):
        # Model the ordering on a split installation. The serving resident,
        # slot and two Manager connections move independently of the files.
        target = self.generation("next")
        slot, join, connection = "old", "original", "first"
        events = []
        self.receipts = [dict(attempt="answer", trace_id="trace", session_id="session", state="held")]

        def edge(root, request, deadline):
            nonlocal slot, join
            if request["t"] == "status":
                return dict(binary="persona-hub", version=slot, pid=42)
            expected = "old" if request["kind"] == "deploy" else "next"
            self.assertEqual((self.root / "bin/persona-manager").read_text(), expected)
            self.assertEqual((self.root / "bin/personad").read_text(), "next")
            self.assertIn("manager_drain", self.executor.state["pending"])
            events.append(request["kind"])
            slot, join = request["version"], request["kind"]

        def read(path, deadline):
            data, headers = self.read(path, deadline)
            if path.endswith("managers"):
                data["managers"][0].update(version="old", since=join)
            if path.endswith("source_probe=1"):
                data.update(commit=slot, version=slot)
                data["source_admission"].update(version="old", since=join)
            return data, headers

        def ping(path, request, deadline):
            nonlocal join, connection
            if request == {"op": "rejoin"}:
                self.assertEqual((self.root / "bin/persona-manager").read_text(), "old")
                join, connection = "post-withdrawal", "second"
                events.append("rejoin")
                return {"ok": True}
            if not events:
                events.append("legacy")
                return dict(ok=True, version="old", machine_id="local", program="personad")
            reply = self.node_drain(path, request, deadline)
            reply["manager_connection"] = connection
            if proof := reply.get("manager_drain"):
                grant = self.executor.state["pending"].get("manager_release")
                proof["released"] = bool(grant and grant["manager_connection"] == connection)
                reply["settled"] = proof["released"] and self.executor.state["pending"].get("resident_settled", False)
                if proof["released"]:
                    self.assertEqual(connection, "second")
                    self.assertEqual((self.root / "bin/personad").read_text(), "next")
                    proof["receipts"] = [dict(self.receipts[0], state="completed")]
                    events.append("settled" if reply["settled"] else "released")
            return reply

        def advance(_):
            if events == ["legacy"]:
                self.serving = self.inventory = self.info["version"] = "next"
                events.append("promoted")
            else:
                raise TimeoutError("watcher still waiting")

        self.control.side_effect = ping
        with (patch.object(source.update, "edge", edge), patch.object(self.executor.live, "read", side_effect=read),
              patch.object(source.update.time, "sleep", advance), self.assertRaisesRegex(TimeoutError, "watcher still waiting")):
            self.executor.activate(target)
        self.assertEqual(events, ["legacy", "promoted", "deploy", "rollback", "rejoin", "released", "settled"])
        self.assert_restored()

    def test_drain_requires_the_verified_machine_and_the_whole_cohort(self):
        watched = self.root / "bin/persona-manager"
        original = watched.stat().st_ino
        for field in ("machine_uid", "inventory_complete", "uncertain", "epoch", "phase"):
            def ping(*args):
                reply = self.node_drain(*args)
                pending = self.executor.state["pending"]
                if pending["phase"] != "verifying":
                    self.assertNotIn("manager_watch", pending)
                    self.assertEqual((self.root / "bin/personad").read_text(), "new")
                    return reply
                if field == "machine_uid":
                    reply[field] = "other"
                elif (proof := reply.get("manager_drain")) is not None:
                    if field == "uncertain":
                        proof["receipts"] = [dict(self.receipts[0], state="uncertain")]
                    elif field == "epoch":
                        proof["epoch"] -= 1
                    elif field == "phase":
                        proof["phase"] = "reverting"
                    else:
                        del proof[field]
                return reply

            self.receipts = [dict(attempt="original", session_id="session", trace_id="trace", state="completed")]
            self.control.side_effect = ping
            with self.subTest(field=field):
                with self.assertRaises((TimeoutError, ValueError)):
                    self.executor.activate(self.after)
                self.assertEqual(watched.stat().st_ino, original)
                self.assertEqual(self.rejoins, 0)
                self.assert_restored()

    def test_release_tracks_late_completions_by_original_identity(self):
        held = dict(attempt="input", trace_id="first", session_id="session", state="held")
        late = dict(attempt="answer", trace_id="second", session_id="session", state="held")
        self.receipts = [held]
        grants = []

        def ping(*args):
            reply = self.node_drain(*args)
            proof = reply.get("manager_drain")
            if proof and reply["manager_connection"] == "new0":
                if proof["released"]:
                    pin = self.executor.state["pending"]["manager_drain"]
                    self.assertCountEqual(pin["receipts"], [held, late])
                    grants.append(self.executor.state["pending"]["manager_release"])
                    proof["receipts"] = [dict(late, state="failed"), dict(held, state="completed")]
                else:
                    proof["receipts"] = [held, late]
            return reply

        self.control.side_effect = ping
        with contextlib.redirect_stdout(io.StringIO()):
            self.executor.activate(self.after)
        self.assertEqual(grants, [dict(resident_generation="host-a", manager_connection="new0")])
        self.assertEqual(self.executor.state["active"], self.after)

    def test_withdrawal_after_release_preserves_originals_and_clears_the_grant(self):
        item = dict(attempt="original", trace_id="trace", session_id="session", state="held")
        self.receipts = [item]
        stages = []

        def ping(path, request, deadline):
            pending = json.loads(self.executor.receipt.read_bytes())["pending"]
            reply = self.node_drain(path, request, deadline)
            if request == {"op": "rejoin"}:
                self.assertNotIn("manager_release", pending)
                self.assertEqual(pending["manager_drain"]["receipts"], [item])
                raise ConnectionError("lost rejoin reply")
            proof = reply.get("manager_drain")
            if proof and proof["released"]:
                self.assertEqual((self.root / "bin/personad").read_text(), "new")
                stages.append((proof["phase"], reply["manager_connection"], reply["settled"]))
                if proof["phase"] == "verifying":
                    proof["receipts"] = [dict(item, trace_id="different", state="completed")]
                else:
                    proof["receipts"] = [dict(item, state="completed")]
            return reply

        self.control.side_effect = ping
        with self.assertRaisesRegex(ValueError, "original tool"), contextlib.redirect_stdout(io.StringIO()):
            self.executor.activate(self.after)
        self.assertEqual(stages, [("verifying", "new0", False), ("reverting", "old1", False), ("reverting", "old1", True)])
        self.assertEqual(self.rejoins, 1)
        self.assert_restored()

    def test_release_observes_a_hold_still_being_persisted(self):
        polls = []

        def ping(*args):
            reply = self.node_drain(*args)
            proof = reply.get("manager_drain")
            if proof and proof["released"]:
                polls.append(self.executor.state["pending"]["manager_release"])
                if len(polls) == 1:
                    proof.update(inventory_complete=False, receipts=None)
                    del reply["manager_drain_epoch"]
                else:
                    state = "held" if len(polls) == 2 else "completed"
                    proof["receipts"] = [dict(attempt="answer", trace_id="trace", session_id="session", state=state)]
            return reply

        self.control.side_effect = ping
        with patch.object(source.update.time, "sleep", lambda _: self.assertLess(len(polls), 3)), \
                contextlib.redirect_stdout(io.StringIO()) as output:
            self.executor.activate(self.after)
        self.assertEqual(polls, [dict(resident_generation="host-a", manager_connection="new0")] * 3)
        self.assertIn("completed=1 failed=0", output.getvalue())

    def test_interrupted_restoration_does_not_reissue_rejoin_or_drop_the_observer_early(self):
        self.check["resident_handover"] = False
        replace = source.update.os.replace

        def interrupt(old, new):
            if new == self.root / "bin/personad" and Path(old).read_text() == "old":
                state = json.loads(self.executor.receipt.read_bytes())
                self.assertTrue(state["pending"]["resident_settled"])
                self.assertEqual(state["pending"]["manager_release"]["manager_connection"], "old1")
                raise KeyboardInterrupt()
            replace(old, new)

        with patch.object(source.update.os, "replace", interrupt), self.assertRaises(KeyboardInterrupt):
            self.executor.activate(self.after)
        self.assertEqual(self.rejoins, 1)
        self.assertEqual((self.root / "bin/personad").read_text(), "new")
        self.executor.state = json.loads(self.executor.receipt.read_bytes())
        self.executor.recover()
        self.assertEqual(self.rejoins, 1)
        self.assert_restored()

    def test_restored_connection_races_the_outgoing_manager_observation(self):
        self.check["resident_handover"] = False
        sampled = []

        def read(path, deadline):
            data, headers = self.read(path, deadline)
            if path.endswith("/managers") and self.executor.state.get("pending", {}).get("phase") == "reverting":
                if (self.root / "bin/persona-manager").read_text() == "old" and not sampled:
                    # Only this first read still sees the outgoing service.
                    data["managers"][0].update(version="new", since="outgoing")
                    sampled.append("outgoing")
            return data, headers

        def advance(_):
            sampled.append("resampled")
            if len(sampled) > 2:
                raise TimeoutError("pinned a mixed Manager and resident observation")

        with patch.object(self.executor.live, "read", side_effect=read), patch.object(source.update.time, "sleep", advance), \
                self.assertRaisesRegex(ValueError, "resident"):
            self.executor.activate(self.after)
        self.assertEqual(sampled, ["outgoing", "resampled"])
        self.assertEqual(self.rejoins, 1)
        self.assert_restored()

    def test_failed_retirement_retains_grant_and_rechecks_late_original(self):
        self.check["resident_handover"] = False
        replace = source.update.os.replace
        calls = []
        late = dict(attempt="late", trace_id="original", session_id="session", state="held")

        def fail(old, new):
            if new == self.root / "bin/personad" and Path(old).read_text() == "old":
                raise OSError("interrupted retirement")
            replace(old, new)

        with patch.object(source.update.os, "replace", fail), self.assertRaisesRegex(RuntimeError, "interrupted retirement"):
            self.executor.activate(self.after)
        saved = self.executor.state["pending"]
        self.assertEqual(saved.get("manager_release", {}).get("manager_connection"), "old1")

        def ping(*args):
            reply = self.node_drain(*args)
            self.assertEqual((self.root / "bin/personad").read_text(), "new")
            proof = reply["manager_drain"]
            self.assertTrue(proof["released"])
            calls.append("held" if not calls else "completed")
            proof["receipts"] = [dict(late, state=calls[-1])]
            reply["settled"] = calls[-1] == "completed"
            return reply

        self.control.side_effect = ping
        with patch.object(source.update.time, "sleep", lambda _: self.assertEqual(calls, ["held"])):
            self.executor.recover()
        self.assertEqual(calls, ["held", "completed"])
        self.assertEqual(self.rejoins, 1)
        self.assert_restored()

    def test_rejoin_ack_alone_cannot_confirm_withdrawal(self):
        def ping(path, request, deadline):
            if request == {"op": "rejoin"}:
                self.assertEqual((self.root / "bin/persona-manager").read_text(), "old")
                return {"ok": True}  # accepted but the original join has not changed
            return self.node_drain(path, request, deadline)

        self.control.side_effect = ping
        self.check["resident_handover"] = False
        with self.assertRaisesRegex(RuntimeError, "rollback_blocked"):
            self.executor.activate(self.after)
        pending = json.loads(self.executor.receipt.read_bytes())["pending"]
        self.assertEqual(pending["phase"], "rollback_blocked")
        self.assertNotIn("manager_release", pending)
        self.assertEqual(sum(c.args[1] == {"op": "rejoin"} for c in self.control.call_args_list), 1)

    def test_snapshot_loss_on_either_path_cannot_be_certified(self):
        self.receipts = [dict(attempt="original", trace_id="t1", session_id="s1", state="held")]

        def ping(*args):
            reply = self.node_drain(*args)
            if (proof := reply.get("manager_drain")) and proof["released"]:
                proof["receipts"] = []
            return reply

        self.control.side_effect = ping
        with self.assertRaisesRegex(RuntimeError, "rollback_blocked: original tool"), contextlib.redirect_stdout(io.StringIO()):
            self.executor.activate(self.after)
        self.assertEqual(self.executor.state["pending"]["manager_drain"]["receipts"], self.receipts)
        self.assertEqual((self.root / "bin/personad").read_text(), "new")

    def test_stale_resident_and_connection_are_rejected_even_with_a_new_hub_join(self):
        for field in ("resident_generation", "manager_connection"):
            def ping(*args):
                reply = self.node_drain(*args)
                if reply.get("manager_connection") == "new" + str(self.rejoins):
                    reply[field] = "different" if field == "resident_generation" else "old" + str(self.rejoins)
                return reply

            self.control.side_effect = ping
            with self.subTest(field=field):
                with self.assertRaisesRegex((ValueError, TimeoutError), "changed|probe would wait"), contextlib.redirect_stdout(io.StringIO()):
                    self.executor.activate(self.after)
                self.assert_restored()

    def test_a_new_producer_after_admission_cannot_be_assumed_drained(self):
        def read(path, deadline):
            data, headers = self.read(path, deadline)
            if path.endswith("source_probe=1") and data["source_update"]["phase"] == "verifying":
                data["source_inventory"]["new-machine"] = "other"
            return data, headers

        with patch.object(self.executor.live, "read", side_effect=read), self.assertRaisesRegex(ValueError, "new producer"):
            self.executor.activate(self.after)
        self.assert_restored()
        self.assertEqual(self.rejoins, 0)

    def test_partial_inventory_never_forgets_an_admitted_attempt(self):
        item = dict(attempt="first", session_id="session", trace_id="trace", state="held")
        count = 0

        def ping(*args):
            nonlocal count
            reply = self.node_drain(*args)
            if proof := reply.get("manager_drain"):
                count += 1
                if count == 1:
                    proof.update(inventory_complete=False, receipts=[item])
                if proof["phase"] == "reverting":
                    expected = dict(item, state="completed") if proof["released"] else item
                    self.assertEqual(self.executor.state["pending"]["manager_drain"]["receipts"], [expected])
                    proof["receipts"] = [dict(item, state="completed")]
            return reply

        self.control.side_effect = ping
        with patch.object(source.update.time, "sleep", lambda _: self.assertEqual(count, 1)), \
                self.assertRaisesRegex(ValueError, "original tool request missing"):
            self.executor.activate(self.after)
        self.assert_restored()

    def test_withdrawal_waits_for_both_post_restore_connections(self):
        original = self.node_drain
        simulated = []

        def ping(path, request, deadline):
            if request == {"op": "rejoin"}:
                simulated.append("busy")
                raise RuntimeError("a task's agent is starting")
            reply = original(path, request, deadline)
            if simulated == ["busy", "put back"]:
                reply["manager_connection"] = "old0"
                self.assertNotIn("manager_release", self.executor.state["pending"])
            return reply

        def advance(_):
            if simulated == ["busy"]:
                self.rejoins += 1
                simulated.append("put back")
            elif simulated == ["busy", "put back"]:
                simulated.append("connected")
            else:
                self.fail("unexpected wait")

        self.check["resident_handover"] = False
        self.control.side_effect = ping
        with patch.object(source.update.time, "sleep", advance), self.assertRaisesRegex(ValueError, "resident"):
            self.executor.activate(self.after)
        self.assertEqual(simulated, ["busy", "put back", "connected"])
        self.assertEqual(sum(c.args[1] == {"op": "rejoin"} for c in self.control.call_args_list), 1)
        self.assert_restored()

    def test_rejected_candidate_restores_the_installed_roles(self):
        self.check["resident_handover"] = False
        with self.assertRaisesRegex(ValueError, "resident"):
            self.executor.activate(self.after)
        self.assert_restored()

    def test_inventory_cannot_substitute_a_third_version(self):
        self.inventory = "unrelated"
        with self.assertRaisesRegex(TimeoutError, "probe would wait"):
            self.executor.activate(self.after)
        self.assert_restored()

    def test_updated_manager_must_still_reach_a_staging_resident(self):
        with patch.object(source.release_report, "request", side_effect=[
                (json.dumps(self.info), {}), (json.dumps(self.info), {}),
                (json.dumps(dict(self.info, capabilities=[])), {}),
                (json.dumps(self.info), {})]), \
                self.assertRaisesRegex(TimeoutError, "probe would wait"):
            self.executor.activate(self.after)
        self.assert_restored()

    def test_activated_node_does_not_report_a_pending_reload(self):
        self.serving = self.inventory = "new"
        with patch.object(source.release_report, "request", side_effect=[
                (json.dumps(self.info), {}), (json.dumps(dict(self.info, version="new")), {}),
                (json.dumps(dict(self.info, version="new")), {})]), \
                contextlib.redirect_stdout(io.StringIO()) as output:
            self.executor.activate(self.after)
        self.assertNotIn("pending_reload", output.getvalue())
        self.assertEqual(self.executor.state["active"], self.after)

    def test_node_only_update_cannot_accept_stdio_while_a_standby_owns_the_listener(self):
        self.after["roles"]["manager"] = self.before["roles"]["manager"]
        self.info = None
        self.control.return_value = dict(ok=True, program="personad", machine_id="local", version="old")
        with (self.root / "node-attach.sock.run").open("wb") as standby, patch.object(Path, "is_socket", return_value=True):
            fcntl.flock(standby, fcntl.LOCK_EX)
            with self.assertRaisesRegex(TimeoutError, "probe would wait"):
                self.executor.activate(self.after)
        self.assertEqual(self.control.call_args_list[0].args[1], {"op": "rejoin"})
        self.assert_restored()


class SourceBridge(unittest.TestCase):
    """The transport, Manager, Node and RPC response move independently."""

    def setUp(self):
        base = self.base = ResidentSourceUpdate()
        base.setUp()
        self.addCleanup(base.doCleanups)
        self.root = base.root
        self.executor = base.executor
        self.target = base.generation("next")
        self.hub = self.remote = "old"
        self.revision = 1
        self.events = []
        self.fault = None
        self.late = 0
        self.unexpected = None
        self.work = dict(tasks=[], runs=[], seats=[], links=[], queue=[], claims=[])
        self.work_reads = []
        self.original = dict(attempt="retained", trace_id="original", session_id="worker")
        for generation in (self.base.before, self.target):
            version = generation["commit"]
            generation["tree"] = version + "-tree"
            file = self.executor.releases / version / "nodes/linux-amd64/persona-node"
            file.parent.mkdir(parents=True)
            file.write_text(version)
            record = dict(input_key=version, version=version, folder=version, path=str(file.relative_to(self.root)),
                          file_sha256=source.digest(file))
            generation["packages"] = {"linux-amd64": {"persona-node": record}}
        self.executor.persist()
        stack = contextlib.ExitStack()
        self.addCleanup(stack.close)
        stack.enter_context(patch.object(source.update, "edge", self.edge))
        stack.enter_context(patch.object(self.executor.live, "read", side_effect=self.read))
        stack.enter_context(patch.object(source.release_report, "request", side_effect=self.relay))
        self.base.control.side_effect = self.control
        stack.enter_context(patch.object(source.update.handover_work, "capture", side_effect=self.capture))
        stack.enter_context(patch.object(subprocess, "check_output", side_effect=self.preflight_node))
        stack.enter_context(contextlib.redirect_stdout(io.StringIO()))

    def preflight_node(self, args, **kwargs):
        self.assertEqual(len(args), 2)
        self.assertEqual(args[1], "node-update-check")
        return json.dumps(dict(version=Path(args[0]).read_text(), program="personad", os="linux",
                               arch="amd64", resident_handover=True)).encode()

    def capture(self, live, deadline):
        pending = self.executor.state["pending"]
        self.work_reads.append((pending["phase"], self.installed("persona-manager")))
        if self.fault == "drift" and self.installed("persona-manager") == "next":
            return dict(self.work, claims=[["seat:task", "task", "ready", "original-launch"]])
        return self.work

    def control(self, *args):
        self.base.serving = self.installed("personad")
        return self.base.node_drain(*args)

    def installed(self, program):
        return (self.root / "bin" / program).read_text()

    def edge(self, root, request, deadline):
        if request["t"] == "status":
            return dict(binary="persona-hub", version=self.hub, pid=42)
        self.assertEqual(self.installed("persona-manager"), "old")
        self.assertEqual(self.remote, "old")
        self.hub = request["version"]
        self.events.append("hub " + self.hub)

    def identity(self, local):
        image = self.installed("personad") if local else self.remote
        return dict(manager_id="assistant", machine_uid="uid" if local else "remote-uid",
                    executable=str(self.root / "bin/personad") if local else "/opt/example/persona-node",
                    program="personad" if local else "persona-node", os="linux", arch="amd64", version=image,
                    connected_at=image + self.installed("persona-manager") + str(self.base.rejoins + self.late),
                    node_update=True, capabilities=["node_update", "node_update_stage", "manager_drain_v1"])

    def read(self, path, deadline):
        self.base.serving = self.base.inventory = self.installed("personad")
        data, headers = self.base.read(path, deadline)
        manager = self.installed("persona-manager")
        since = manager + self.hub + str(self.base.rejoins)
        pending = self.executor.state.get("pending", {})
        if path.endswith("/managers"):
            data["managers"][0]["since"] = since
        if path.endswith("/machines"):
            data["machines"][0]["node_version"] = self.installed("personad")
            data["machines"].append(dict(id="remote", kind="link", manager="assistant", machine_uid="remote-uid",
                                         online=True, node_version=self.remote, os="linux", arch="amd64"))
        if path.endswith("source_probe=1"):
            data.update(version=self.hub, commit=self.hub)
            data["source_inventory"]["local"] = self.installed("personad")
            data["source_inventory"]["remote"] = self.remote
            data["source_admission"]["since"] = since
            if pending:
                current = pending["candidate"] if pending["phase"] == "verifying" else self.executor.state["active"]
                data["source_update"]["commit"] = current["commit"]
            if self.hub == "next":
                if self.fault == "reconnect" and pending.get("manager_watch"):
                    self.late += 1
                    self.fault = None
                data.update(source_peers_complete=True, source_peers_revision=self.revision + self.late,
                            source_peers={"local": self.identity(True), "remote": self.identity(False)})
                if "manager_peers" in pending:
                    data.update(source_peer_epoch=pending["epoch"], source_peer_violations={})
                    if self.unexpected and "manager_watch" in pending:
                        data["source_peer_violations"]["other"] = dict(machine_uid="foreign", connected_at="late",
                                                                       reason=self.unexpected)
                        if self.unexpected == "unapproved":
                            data["source_inventory"]["other"] = "different"
                            data["source_peers"]["other"] = dict(self.identity(False), machine_uid="foreign", version="different")
                if pending.get("manager_watch"):
                    released = "manager_release" in pending
                    done = [dict(id="client", state="completed")] if released else []
                    if self.fault == "lost client" and released:
                        done = []
                        self.fault = None
                    data["source_clients"] = dict(epoch=pending["epoch"], held=not released, in_flight=0,
                                                  anonymous_waiting=0 if released else 1,
                                                  inventory_complete=True, waiting=[] if released else ["client"],
                                                  receipts=done)
                    if self.fault == "reject" and manager == "next":
                        self.fault = None
                        raise ValueError("rejected target")
        return data, headers

    def relay(self, config, path, token, timeout, payload):
        self.assertTrue(token)
        if "/local/" in path:
            return json.dumps(self.identity(True)).encode(), {}
        self.assertEqual(self.hub, "next")
        self.assertTrue(path.startswith("/api/v1/machines/remote/node-update/"))
        action = path.rsplit("/", 1)[1]
        params = payload.get("params")
        info = self.identity(False)
        for key in source.update.peer_update.IDENTITY:
            self.assertEqual(payload[key], info[key])
        if action == "info":
            result = info
        elif action == "begin":
            self.upload = params["version"]
            self.assertEqual(self.installed("persona-manager"), "old")
            result = dict(id="issued-by-node", offset=0)
        elif action == "chunk":
            import base64
            self.assertEqual(base64.b64decode(params["data"]).decode(), self.upload)
            result = dict(offset=len(self.upload))
        elif action == "commit":
            self.remote = self.upload
            self.events.append("node " + self.remote)
            self.revision += 1
            result = dict(accepted=True, id="issued-by-node")
        elif action == "confirm":
            self.assertEqual(params["version"], self.remote)
            result = dict(ok=True)
        elif action == "drain":
            self.assertEqual(params, {})
            manager = self.installed("persona-manager")
            connection = manager + str(self.base.rejoins)
            generation = "remote-host"
            pending = json.loads(self.executor.receipt.read_bytes())["pending"]
            member = pending.get("manager_peers", {}).get("remote")
            result = dict(ok=True, machine_id="remote", machine_uid="remote-uid", program=info["program"],
                          version=self.remote, resident_generation=generation, manager_connection=connection)
            if member:
                grant = member.get("manager_release")
                released = grant == dict(resident_generation=generation, manager_connection=connection)
                if released and pending.get("watch_armed"):
                    self.assertNotEqual(member["manager_watch"], connection)
                receipts = [dict(self.original, state="completed" if released else "held")]
                result.update(manager_drain_epoch=pending["epoch"], settled=member.get("settled", False),
                              manager_drain=dict(epoch=pending["epoch"], phase=pending["phase"], released=released,
                                                 inventory_complete=True, receipts=receipts))
                if result["settled"]:
                    self.assertEqual(member["manager_drain"]["receipts"], receipts)
                    self.events.append("settled " + manager)
                    if self.fault == "lost settlement":
                        self.fault = None
                        raise ValueError("lost settlement acknowledgement")
        else:
            self.fail(action)
        return json.dumps(result).encode(), {}

    def test_promote_and_restore_through_the_same_transport(self):
        self.executor.publish(self.target)
        self.assertEqual(self.executor.state["active"], self.target)
        self.assertEqual(self.events, ["hub next", "node next", "settled next"])
        self.executor.publish(self.executor.state["previous"], rollback=True)
        self.assertEqual(self.events[3:], ["settled old", "node old", "hub old"])
        self.assertEqual(self.executor.state["active"]["commit"], "old")
        self.assertNotIn("migration", self.executor.state)
        self.assertNotIn("pending", self.executor.state)

    def test_settlement_interruption_never_rearms_or_switches_again(self):
        self.fault = "lost settlement"
        with self.assertRaisesRegex(ValueError, "lost settlement"):
            self.executor.publish(self.target)
        pending = json.loads(self.executor.receipt.read_bytes())["pending"]
        self.assertTrue(pending["resident_settled"])
        self.assertTrue(pending["manager_peers"]["remote"]["settled"])
        self.executor.recover()
        self.executor.finish_migration()
        self.assertEqual(self.events.count("hub next"), 1)
        self.assertEqual(self.events.count("node next"), 1)
        self.assertNotIn("hub old", self.events)
        self.assertEqual(self.executor.state["active"], self.target)

    def test_failed_manager_restores_peers_before_retiring_bridge(self):
        self.fault = "reject"
        with self.assertRaisesRegex(ValueError, "rejected target"):
            self.executor.publish(self.target)
        self.assertEqual(self.events, ["hub next", "node next", "settled old", "node old", "hub old"])
        self.assertEqual(self.base.rejoins, 1)
        self.base.assert_restored()

    def test_extra_capable_peer_is_never_enrolled_and_originals_settle(self):
        self.unexpected = "unapproved"
        with self.assertRaisesRegex(RuntimeError, "late work unverified"):
            self.executor.publish(self.target)
        self.assertEqual(self.events, ["hub next", "node next", "settled old", "node old", "hub old"])
        self.assertEqual(self.executor.state["peer_violations"]["other"]["reason"], "unapproved")
        self.base.assert_restored()

    def test_legacy_transient_cannot_disappear_from_the_original_check(self):
        self.unexpected = "legacy_unfenced"
        with self.assertRaisesRegex(RuntimeError, "late work unverified"):
            self.executor.publish(self.target)
        self.assertIn("settled old", self.events)
        self.assertEqual(self.executor.state["peer_violations"]["other"]["reason"], "legacy_unfenced")
        self.base.assert_restored()

    def test_changed_claim_retains_both_observations_through_withdrawal(self):
        self.fault = "drift"
        with self.assertRaisesRegex(RuntimeError, "reconcile the recorded"):
            self.executor.publish(self.target)
        drift = self.executor.state["work_drift"]
        self.assertEqual(drift["original"]["claims"], [])
        self.assertEqual(drift["observations"][0]["changed"]["claims"][0][3], "original-launch")
        self.assertIn(("reverting", "old"), self.work_reads)
        self.base.assert_restored()

    def test_released_held_tool_closing_todo_link_publishes_without_work_drift(self):
        self.work["links"] = [
            ["todo-keep", "local", "worker-1", "spawned", "2030-01-01T11:00:00Z"],
            ["todo-close", "local", "worker-2", "spawned", "2030-01-01T11:00:00Z"],
        ]
        orig_relay = self.relay

        def relay(config, path, token, timeout, payload):
            result = orig_relay(config, path, token, timeout, payload)
            pending = json.loads(self.executor.receipt.read_bytes()).get("pending", {})
            if (path.endswith("/drain") and pending.get("phase") == "verifying"
                    and "manager_release" in pending.get("manager_peers", {}).get("remote", {})
                    and len(self.work["links"]) == 2):
                # Releasing the held tool call legitimately accepts and closes todo-close.
                self.work["links"] = [self.work["links"][0]]
            return result

        with patch.object(source.release_report, "request", side_effect=relay):
            self.executor.publish(self.target)
        self.assertEqual(self.executor.state["active"], self.target)
        self.assertEqual(len(self.work["links"]), 1)
        self.assertEqual(self.work_reads, [("verifying", "old"), ("verifying", "next")])
        self.assertNotIn("work_drift", self.executor.state)
        self.assertNotIn("migration", self.executor.state)
        self.assertNotIn("pending", self.executor.state)

    def test_same_machine_reconnect_cannot_reuse_admission(self):
        self.fault = "reconnect"
        with self.assertRaisesRegex(ValueError, "peer membership changed"):
            self.executor.publish(self.target)
        self.assertNotIn("settled next", self.events)
        self.base.assert_restored()

    def test_missing_owner_receipt_reverses_without_replaying(self):
        self.fault = "lost client"
        with self.assertRaisesRegex(ValueError, "lost or changed client"):
            self.executor.publish(self.target)
        self.assertIn("settled old", self.events)
        self.base.assert_restored()

    def legacy_local_harness(self, *, promo_at_s=0, sessions_reply=None, capabilities=None, flip_busy_on_peer_commit=False):
        """Model a first upgrade where the running local resident lacks manager_drain_v1."""
        state = dict(serving="old", staged_at=None, now=100.0, node_probes_while_draining=0,
                     sessions_calls=0, busy=False if sessions_reply is None else sessions_reply)
        orig_read, orig_relay = self.read, self.relay

        def fake_monotonic():
            return state["now"]

        def fake_sleep(dt):
            state["now"] += dt
            if (state["staged_at"] is not None and promo_at_s is not None
                    and state["now"] - state["staged_at"] >= promo_at_s):
                state["serving"] = "next"

        def local_identity():
            if state["serving"] == "next":
                caps = ["node_update", "node_update_stage", "manager_drain_v1"]
            else:
                caps = list(capabilities) if capabilities is not None else ["node_update", "node_update_stage", "node_update_idle"]
            return dict(
                manager_id="assistant", machine_uid="uid", executable=str(self.root / "bin/personad"),
                program="personad", os="linux", arch="amd64", version=state["serving"],
                connected_at=state["serving"] + self.installed("persona-manager") + str(self.base.rejoins),
                node_update=True, capabilities=caps,
            )

        def draining_local():
            return (state["staged_at"] is not None and state["serving"] == "old"
                    and not self.executor.state.get("pending")
                    and not self.executor.state.get("migration", {}).get("withdrawing"))

        def read(path, deadline):
            if self.installed("personad") == "next" and state["staged_at"] is None:
                state["staged_at"] = state["now"]
            data, headers = orig_read(path, deadline)
            self.base.serving = self.base.inventory = state["serving"]
            if path.endswith("/machines"):
                data["machines"][0]["node_version"] = state["serving"]
            if path.endswith("source_probe=1"):
                data["source_inventory"]["local"] = state["serving"]
                if "source_peers" in data:
                    data["source_peers"]["local"] = local_identity()
            return data, headers

        def control(path, request, deadline):
            if request == {"kind": "ping"}:
                if state["serving"] == "old":
                    if draining_local():
                        state["node_probes_while_draining"] += 1
                    return dict(ok=True, program="personad", version="old", machine_id="local")
                saved = json.loads(self.executor.receipt.read_bytes())
                if "pending" not in saved:
                    manager = self.installed("persona-manager")
                    return dict(ok=True, program="personad", version=state["serving"], machine_id="local",
                                machine_uid="uid", resident_generation="host-a",
                                manager_connection=manager + str(self.base.rejoins))
            self.base.serving = state["serving"]
            return self.base.node_drain(path, request, deadline)

        def relay(config, path, token, timeout, payload):
            if "/local/node-update/info" in path:
                if draining_local():
                    state["node_probes_while_draining"] += 1
                return json.dumps(local_identity()).encode(), {}
            if "/local/node-update/sessions" in path:
                self.assertEqual(payload.get("params"), {})
                state["sessions_calls"] += 1
                body = state["busy"] if isinstance(state["busy"], dict) else {"sessions": [], "update_busy": state["busy"]}
                return json.dumps(body).encode(), {}
            result = orig_relay(config, path, token, timeout, payload)
            if flip_busy_on_peer_commit and path.endswith("/commit") and self.remote == "next":
                state["busy"] = True
            return result

        def preflight(args, **kwargs):
            self.assertEqual(args, [self.root / "bin/personad", "node-update-check"])
            return json.dumps(dict(version=args[0].read_text(), program="personad", os="linux",
                                   arch="amd64", resident_handover=True)).encode()

        stack = contextlib.ExitStack()
        stack.enter_context(patch.object(source.update.time, "monotonic", side_effect=fake_monotonic))
        stack.enter_context(patch.object(source.update.peer_update.time, "monotonic", side_effect=fake_monotonic))
        stack.enter_context(patch.object(source.update.time, "sleep", side_effect=fake_sleep))
        budget_mock = stack.enter_context(patch.object(source.update, "budget"))
        budget_mock.return_value.__enter__.return_value = None
        budget_mock.return_value.__exit__.return_value = False
        stack.enter_context(patch.object(self.executor.live, "read", side_effect=read))
        stack.enter_context(patch.object(source.release_report, "request", side_effect=relay))
        stack.enter_context(patch.object(subprocess, "check_output", side_effect=preflight))
        self.base.control.side_effect = control
        return stack, state

    def test_legacy_local_resident_blocks_before_mutating_when_busy_or_unknown(self):
        cases = [
            ("busy", True, None, RuntimeError, "active host work"),
            ("missing_key", {"sessions": []}, None, ValueError, "incomplete local resident readiness"),
            ("null_busy", {"sessions": [], "update_busy": None}, None, ValueError, "incomplete local resident readiness"),
            ("string_busy", {"sessions": [], "update_busy": "false"}, None, ValueError, "incomplete local resident readiness"),
            ("bad_sessions", {"sessions": "bad", "update_busy": False}, None, ValueError, "incomplete local resident readiness"),
            ("no_idle_cap", False, ["node_update", "node_update_stage"], ValueError, "lacks readiness probe"),
        ]
        for label, reply, caps, exc_type, pattern in cases:
            with self.subTest(case=label):
                stack, state = self.legacy_local_harness(sessions_reply=reply, capabilities=caps)
                with stack:
                    with self.assertRaisesRegex(exc_type, pattern):
                        self.executor.publish(self.target)
                self.assertEqual(self.events, [])
                self.assertEqual(self.work_reads, [])
                self.assertEqual(self.executor.state["epoch"], 0)
                self.assertNotIn("migration", self.executor.state)
                self.assertEqual(self.installed("personad"), "old")
                self.assertEqual(self.installed("persona-manager"), "old")

    def test_prepare_checks_legacy_local_readiness_before_staging_packages(self):
        stack, state = self.legacy_local_harness(sessions_reply=True)
        with stack, \
                patch.object(source, "live", return_value=self.executor.live), \
                patch.object(source.update, "source_revision", return_value={"platform": "linux-amd64"}), \
                patch.object(source.update.Executor, "adopt_programs"), \
                patch.object(source.update.Executor, "stage", return_value=self.target), \
                patch.object(source.update.Executor, "stage_packages") as stage_packages:
            with self.assertRaisesRegex(RuntimeError, "active host work"):
                source.apply("prepare", self.executor, {})
        stage_packages.assert_not_called()
        self.assertEqual(state["sessions_calls"], 1)

    def test_legacy_local_resident_promotes_separately_when_promotion_exceeds_manager_cut_budget(self):
        stack, state = self.legacy_local_harness(promo_at_s=24, sessions_reply=False)
        with stack:
            self.executor.publish(self.target)
            self.assertEqual(self.executor.state["active"], self.target)
            self.assertEqual(self.executor.state["previous"]["commit"], "old")
            self.assertEqual(state["sessions_calls"], 2)
            self.assertEqual(state["node_probes_while_draining"], 0)
            self.assertEqual(self.events, ["hub next", "node next", "settled next"])
            self.assertEqual(self.work_reads, [("verifying", "old"), ("verifying", "next")])
            self.executor.publish(self.executor.state["previous"], rollback=True)
        self.assertEqual(self.events[3:], ["settled old", "node old", "hub old"])
        self.assertEqual(self.executor.state["active"]["commit"], "old")
        self.assertNotIn("migration", self.executor.state)
        self.assertNotIn("pending", self.executor.state)
        self.executor.verify(self.base.before, installed=True)

    def test_legacy_local_resident_rechecks_readiness_after_peer_deploy_before_staging(self):
        node_ino = (self.root / "bin/personad").stat().st_ino
        manager_ino = (self.root / "bin/persona-manager").stat().st_ino
        stack, state = self.legacy_local_harness(promo_at_s=0, sessions_reply=False, flip_busy_on_peer_commit=True)
        with stack:
            with self.assertRaisesRegex(RuntimeError, "active host work"):
                self.executor.publish(self.target)
        self.assertEqual(state["sessions_calls"], 2)
        self.assertEqual((self.root / "bin/personad").stat().st_ino, node_ino)
        self.assertEqual((self.root / "bin/persona-manager").stat().st_ino, manager_ino)
        self.assertEqual(self.events, ["hub next", "node next", "node old", "hub old"])
        self.assertEqual(self.work_reads, [])
        self.base.assert_restored()

    def test_legacy_local_resident_promotion_timeout_rolls_back_without_waking_manager(self):
        manager_ino = (self.root / "bin/persona-manager").stat().st_ino
        stack, state = self.legacy_local_harness(promo_at_s=None, sessions_reply=False)
        with stack:
            with self.assertRaisesRegex(TimeoutError, "deadline expired"):
                self.executor.publish(self.target)
        self.assertEqual(state["node_probes_while_draining"], 0)
        self.assertEqual((self.root / "bin/persona-manager").stat().st_ino, manager_ino)
        self.assertEqual(self.base.rejoins, 0)
        self.assertEqual(self.events, ["hub next", "node next", "node old", "hub old"])
        self.assertEqual(self.work_reads, [])
        self.base.assert_restored()

    def test_legacy_local_resident_failed_manager_cut_restores_staged_node_and_hub(self):
        self.fault = "reject"
        stack, state = self.legacy_local_harness(promo_at_s=24, sessions_reply=False)
        with stack:
            with self.assertRaisesRegex(ValueError, "rejected target"):
                self.executor.publish(self.target)
        self.assertEqual(state["node_probes_while_draining"], 0)
        self.assertEqual(self.events, ["hub next", "node next", "settled old", "node old", "hub old"])
        self.assertEqual(self.base.rejoins, 1)
        self.base.assert_restored()

    def test_capable_local_resident_defers_binary_replacement_until_after_settlement(self):
        # Model a live resident watcher that reloads into a new resident_generation as soon as
        # bin/personad is replaced on disk. Before defer_node, replacing bin/personad before
        # arm_drain invalidated the pinned generation mid-handover and hit rollback_blocked.
        local_gen, local_ver = ["host-a"], ["old"]
        replaced_before_settle = []
        orig_read, orig_relay = self.read, self.relay

        def control(path, request, deadline):
            if request == {"kind": "ping"}:
                pending = json.loads(self.executor.receipt.read_bytes()).get("pending", {})
                if not pending.get("resident_settled") and self.installed("personad") != "old":
                    replaced_before_settle.append(pending.get("phase"))
                    local_ver[0], local_gen[0] = self.installed("personad"), "host-b"
                manager = self.installed("persona-manager")
                reply = dict(ok=True, program="personad", version=local_ver[0], machine_id="local",
                             machine_uid="uid", resident_generation=local_gen[0],
                             manager_connection=manager + str(self.base.rejoins))
                pin = pending.get("manager_drain")
                if pin and pin["resident_generation"] == local_gen[0] and pin["version"] == local_ver[0]:
                    released = pending.get("manager_release") == dict(
                        resident_generation=local_gen[0], manager_connection=reply["manager_connection"])
                    reply.update(manager_drain_epoch=pending["epoch"],
                                 settled=pending.get("resident_settled", False) and released,
                                 manager_drain=dict(epoch=pending["epoch"], phase=pending["phase"],
                                                    released=released, inventory_complete=True, receipts=[]))
                return reply
            return self.base.node_drain(path, request, deadline)

        def read(path, deadline):
            data, headers = orig_read(path, deadline)
            if path.endswith("/machines"):
                data["machines"][0]["node_version"] = local_ver[0]
            if path.endswith("source_probe=1"):
                data["source_inventory"]["local"] = local_ver[0]
                if "source_peers" in data:
                    data["source_peers"]["local"] = dict(self.identity(True), version=local_ver[0])
            return data, headers

        def relay(config, path, token, timeout, payload):
            if "/local/" in path:
                return json.dumps(dict(self.identity(True), version=local_ver[0])).encode(), {}
            return orig_relay(config, path, token, timeout, payload)

        with patch.object(self.executor.live, "read", side_effect=read), \
                patch.object(source.release_report, "request", side_effect=relay):
            self.base.control.side_effect = control
            self.executor.publish(self.target)
        self.assertEqual(replaced_before_settle, [])
        self.assertEqual(self.installed("personad"), "next")
        self.assertEqual(self.executor.state["active"], self.target)
        self.assertNotIn("pending", self.executor.state)
        self.assertNotIn("migration", self.executor.state)
        self.assertEqual(self.events, ["hub next", "node next", "settled next"])

    def test_single_host_capable_resident_defers_binary_replacement_until_settled(self):
        # Single-host activate() without remote peers also defers bin/personad until settled
        # on both forward cuts and single-host rollbacks when serving != target.
        self.base.info = dict(program="personad", version="old",
                              capabilities=["node_update", "node_update_stage", "manager_drain_v1"])
        seen_installed = []

        def ping(path, request, deadline):
            reply = self.base.node_drain(path, request, deadline)
            if request == {"kind": "ping"}:
                pending = json.loads(self.executor.receipt.read_bytes()).get("pending", {})
                if not pending.get("resident_settled"):
                    seen_installed.append((pending.get("rollback"), self.installed("personad")))
            return reply

        def read(path, deadline):
            data, headers = self.base.read(path, deadline)
            if path.endswith("/machines"):
                data["machines"][0]["node_version"] = self.base.serving
            elif path.endswith("source_probe=1"):
                data["source_inventory"]["local"] = self.base.serving
            return data, headers

        self.base.control.side_effect = ping
        with patch.object(self.executor.live, "read", side_effect=read), \
                patch.object(source.release_report, "request", side_effect=self.base.relay):
            self.executor.activate(self.base.after)
            self.assertTrue(seen_installed)
            self.assertEqual(set(seen_installed), {(False, "old")})
            self.assertEqual(self.installed("personad"), "new")
            self.assertEqual(self.executor.state["active"], self.base.after)
            # Now simulate the resident having activated "new" and rolling back to "old".
            seen_installed.clear()
            self.base.serving = self.base.inventory = self.base.info["version"] = "new"
            self.executor.activate(self.base.before, rollback=True)
        self.assertTrue(seen_installed)
        self.assertEqual(set(seen_installed), {(True, "new")})
        self.assertEqual(self.installed("personad"), "old")
        self.assertEqual(self.executor.state["active"], self.base.before)

    def test_interrupted_deferred_resident_staging_finishes_without_rearming(self):
        replace = source.update.os.replace
        interrupted = []
        fail_gate = [False]

        def gate_check(target, refresh=False):
            if fail_gate[0]:
                raise ValueError("late background gate failure must not wedge post-settlement recovery")

        def fail_once(old, new):
            if new == self.root / "bin/personad" and Path(old).read_text() == "next" and not interrupted:
                saved = json.loads(self.executor.receipt.read_bytes())["pending"]
                self.assertTrue(saved["resident_settled"])
                self.assertTrue(saved["observer_retiring"])
                interrupted.append("retiring")
                raise OSError("interrupted deferred node install")
            replace(old, new)

        with patch.object(source.update, "check_target", side_effect=gate_check), \
                patch.object(source.update.os, "replace", fail_once), self.assertRaisesRegex(OSError, "interrupted"):
            self.executor.publish(self.target)
        self.assertEqual(interrupted, ["retiring"])
        self.assertEqual(self.installed("personad"), "old")
        fail_gate[0] = True
        with patch.object(source.update, "check_target", side_effect=gate_check):
            self.executor.recover()
            self.executor.finish_migration()
        self.assertEqual(self.installed("personad"), "next")
        self.assertEqual(self.executor.state["active"], self.target)
        self.assertEqual(self.events.count("hub next"), 1)
        self.assertNotIn("hub old", self.events)

    def install_role(self, generation, role):
        record = generation["roles"][role]
        path = self.root / record["path"]
        path.unlink(missing_ok=True)
        path.hardlink_to(self.executor.stored(record))

    def pre_watch_rollback_blocked_state(self):
        """Construct the exact pre-watch rollback_blocked snapshot observed when the local resident promoted early."""
        bridge = dict(self.base.before, commit="next", tree="next-tree", partial=True, admission=True,
                      roles=dict(self.base.before["roles"], hub=self.target["roles"]["hub"]))
        self.hub = "next"
        self.remote = "next"
        self.revision = 2
        self.install_role(self.target, "hub")
        self.install_role(self.target, "node")
        self.install_role(self.base.before, "manager")
        self.executor.state = dict(
            epoch=57,
            active=bridge,
            previous=self.base.before,
            migration=dict(
                origin=self.base.before, target=self.target, original_previous=None, local="local",
                hub=self.target["roles"]["hub"], rollback=False, withdrawing=True,
                peers={"remote": dict(
                    version="next",
                    identity=dict(manager_id="assistant", machine_uid="remote-uid", os="linux",
                                  arch="amd64", program="persona-node", executable="/opt/example/persona-node"),
                    before=self.base.before["packages"]["linux-amd64"]["persona-node"],
                    after=self.target["packages"]["linux-amd64"]["persona-node"],
                )},
            ),
            pending=dict(
                epoch=57, phase="rollback_blocked", candidate=self.target,
                changed=["manager", "node"], machines=["local", "remote"],
                local_machines=["local"], local_node="local", child=False,
                rollback=False, edge_requested=False,
                admit_managers=["next", "old"],
                resident=dict(manager="assistant", uid="uid", version="old"),
                manager_drain=dict(resident_generation="exited-old", manager_connection="old0",
                                   version="old", receipts=[]),
                manager_peers={"remote": dict(
                    machine_uid="remote-uid",
                    manager_drain=dict(resident_generation="remote-host", manager_connection="old0",
                                       version="next", receipts=[]),
                )},
                peers_revision=2,
            ),
        )
        self.executor.persist()

    def test_recover_rebinds_pre_watch_promoted_local_resident_and_settles_peers(self):
        self.pre_watch_rollback_blocked_state()
        local_gen = "promoted-next"

        def control(path, request, deadline):
            if request == {"kind": "ping"}:
                pending = json.loads(self.executor.receipt.read_bytes()).get("pending", {})
                reply = dict(ok=True, program="personad", version="next", machine_id="local",
                             machine_uid="uid", resident_generation=local_gen, manager_connection="old0")
                pin = pending.get("manager_drain")
                if pin and pin["resident_generation"] == local_gen and pin["version"] == "next":
                    released = pending.get("manager_release") == dict(
                        resident_generation=local_gen, manager_connection="old0")
                    reply.update(manager_drain_epoch=pending["epoch"],
                                 settled=pending.get("resident_settled", False) and released,
                                 manager_drain=dict(epoch=pending["epoch"], phase=pending["phase"],
                                                    released=released, inventory_complete=True, receipts=[]))
                return reply
            return self.base.node_drain(path, request, deadline)

        orig_read, orig_relay = self.read, self.relay

        def read(path, deadline):
            data, headers = orig_read(path, deadline)
            if path.endswith("/machines"):
                data["machines"][0]["node_version"] = "next"
            if path.endswith("source_probe=1"):
                data["source_inventory"]["local"] = "next"
                if "source_peers" in data:
                    data["source_peers"]["local"] = dict(self.identity(True), version="next")
            return data, headers

        def relay(config, path, token, timeout, payload):
            if "/local/" in path:
                return json.dumps(dict(self.identity(True), version="next")).encode(), {}
            return orig_relay(config, path, token, timeout, payload)

        with patch.object(self.executor.live, "read", side_effect=read), \
                patch.object(source.release_report, "request", side_effect=relay):
            self.base.control.side_effect = control
            self.executor.recover()
            self.executor.finish_migration()
        self.assertEqual(self.events, ["settled old", "node old", "hub old"])
        self.assertEqual(self.installed("personad"), "old")
        self.assertEqual(self.installed("persona-manager"), "old")
        self.assertEqual(self.executor.state["active"], self.base.before)
        self.assertNotIn("pending", self.executor.state)
        self.assertNotIn("migration", self.executor.state)

    def test_recover_refuses_rebind_after_watch_or_with_receipts_or_unresolved_ledger(self):
        cases = ("watch_armed", "manager_watch", "non_empty_receipts", "manager_replaced", "unresolved_sealed_ledger")
        for kind in cases:
            with self.subTest(kind=kind):
                self.pre_watch_rollback_blocked_state()
                pending = self.executor.state["pending"]
                if kind == "watch_armed":
                    pending["watch_armed"] = True
                elif kind == "manager_watch":
                    pending["manager_watch"] = "old0"
                elif kind == "non_empty_receipts":
                    pending["manager_drain"]["receipts"] = [dict(self.original, state="held")]
                elif kind == "manager_replaced":
                    self.install_role(self.target, "manager")
                self.executor.persist()
                local_gen = "promoted-next"

                def control(path, request, deadline):
                    if request == {"kind": "ping"}:
                        reply = dict(ok=True, program="personad", version="next", machine_id="local",
                                     machine_uid="uid", resident_generation=local_gen, manager_connection="old0")
                        if kind != "unresolved_sealed_ledger":
                            p = json.loads(self.executor.receipt.read_bytes()).get("pending", {})
                            pin = p.get("manager_drain")
                            if pin and pin["resident_generation"] == local_gen and pin["version"] == "next":
                                reply.update(manager_drain_epoch=p["epoch"], settled=False,
                                             manager_drain=dict(epoch=p["epoch"], phase=p["phase"],
                                                                released=False, inventory_complete=True, receipts=[]))
                        return reply
                    return self.base.node_drain(path, request, deadline)

                self.base.control.side_effect = control
                with self.assertRaisesRegex(RuntimeError, "rollback_blocked"):
                    self.executor.recover()
                saved = json.loads(self.executor.receipt.read_bytes())["pending"]
                self.assertEqual(saved["phase"], "rollback_blocked")
                self.assertEqual(saved["manager_drain"]["resident_generation"], "exited-old")
                self.assertEqual(saved["resident"]["version"], "old")
                # Restore manager file for next subtest.
                self.install_role(self.base.before, "manager")

    def test_observe_work_retries_transient_cold_start_timeout(self):
        import time as _time
        self.executor.state["migration"] = dict(origin=self.base.before, target=self.target)
        pending = dict(epoch=60, phase="verifying", handover_by=int((_time.time() + 18) * 1000))
        snapshot = dict(tasks=[], runs=[], seats=[], links=[], queue=[], claims=[])
        calls = 0

        def capture(live, deadline):
            nonlocal calls
            calls += 1
            if calls <= 2:
                raise TimeoutError("timed out")
            return snapshot

        with patch.object(source.update.handover_work, "capture", side_effect=capture), \
                patch.object(source.update.time, "sleep"):
            self.executor.observe_work(pending, "pre_watch", _time.monotonic() + 5)
            self.assertEqual(calls, 3)
            self.assertEqual(pending["manager_work"], snapshot)
            calls = 0
            self.executor.observe_work(pending, "rejoined", _time.monotonic() + 5)
            self.assertEqual(calls, 3)

    def test_live_read_allows_slow_assistant_tasks_and_keeps_fast_probe_cap(self):
        now = 200.0
        seen = []
        live = source.update.Live(self.base.root, {}, {})

        def fake_request(config, path, token, timeout, payload=None):
            seen.append((path, timeout))
            if path.startswith("/api/v1/assistant/tasks") and timeout <= 1.0:
                raise TimeoutError("timed out")
            if path.startswith("/api/v1/assistant/tasks"):
                return json.dumps(dict(tasks=[])).encode(), {}
            return json.dumps(dict(ok=True)).encode(), {}

        with patch.object(source.release_report, "request", side_effect=fake_request), \
                patch.object(source.update.time, "monotonic", return_value=now):
            # Slow >1s /api/v1/assistant/tasks read succeeds with min(4, remaining(deadline)).
            tasks_view, _ = live.read("/api/v1/assistant/tasks?manager=assistant", now + 5.0)
            self.assertEqual(tasks_view, dict(tasks=[]))
            self.assertAlmostEqual(seen[-1][1], 4.0)
            # Clamped to remaining(deadline) when < 4s remain.
            live.read("/api/v1/assistant/tasks?manager=assistant", now + 2.5)
            self.assertAlmostEqual(seen[-1][1], 2.5)
            # Fast probes keep the 1s cap.
            live.read("/api/v1/health?source_probe=1", now + 5.0)
            self.assertAlmostEqual(seen[-1][1], 1.0)

    def test_recover_settles_abandoned_held_receipts_and_cycles_legacy_resident(self):
        import time as _time
        for mode in ("new_resident", "legacy_resident", "tight_budget", "uncertain_still_blocks"):
            with self.subTest(mode=mode):
                self.events.clear()
                self.pre_watch_rollback_blocked_state()
                self.install_role(self.base.before, "node")
                abandoned = dict(attempt="abandoned-1", trace_id="t-held", session_id="s-held", state="held")
                receipts = [dict(abandoned)]
                if mode == "uncertain_still_blocks":
                    receipts.append(dict(attempt="ambig-1", trace_id="t-unc", session_id="s-unc", state="uncertain"))
                pending = self.executor.state["pending"]
                pending.update(
                    epoch=60, defer_node=True, watch_armed=True, withdrawal_started=True,
                    manager_watch="old0", admit_managers=["old"],
                    manager_drain=dict(resident_generation="wedged-old", manager_connection="old0",
                                       version="old", receipts=list(receipts)),
                )
                pending["manager_peers"]["remote"]["manager_watch"] = "prev0"
                self.executor.persist()
                sealed_ledger = self.root / "manager-tools.sealed"
                sealed_ledger.write_text("orphaned-ep60-held-entries")
                local_state = dict(version="old", gen="wedged-old", conn="old1", cycles=[])
                now = [100.0]
                remote_timeouts = []

                def fake_mono():
                    return now[0]

                def fake_sleep(dt):
                    now[0] += dt

                def sync_local_from_disk():
                    installed = self.installed("personad")
                    if installed != local_state["version"]:
                        local_state["cycles"].append(f"{local_state['version']}->{installed}")
                        local_state["version"] = installed
                        local_state["gen"] = f"fresh-{len(local_state['cycles'])}"
                        local_state["conn"] = f"old-fresh-{len(local_state['cycles'])}"

                def control(path, request, deadline):
                    if request == {"kind": "ping"}:
                        sync_local_from_disk()
                        p = json.loads(self.executor.receipt.read_bytes()).get("pending", {})
                        reply = dict(ok=True, program="personad", version=local_state["version"],
                                     machine_id="local", machine_uid="uid",
                                     resident_generation=local_state["gen"],
                                     manager_connection=local_state["conn"])
                        pin = p.get("manager_drain")
                        if pin and pin["resident_generation"] == local_state["gen"] and pin["version"] == local_state["version"]:
                            released = p.get("manager_release") == dict(
                                resident_generation=local_state["gen"], manager_connection=local_state["conn"])
                            settled_flag = (mode in ("new_resident", "tight_budget")) and p.get("resident_settled", False) and released
                            reply.update(manager_drain_epoch=p["epoch"], settled=settled_flag,
                                         manager_drain=dict(epoch=p["epoch"], phase=p["phase"],
                                                            released=released, inventory_complete=True,
                                                            receipts=list(receipts)))
                        return reply
                    return self.base.node_drain(path, request, deadline)

                orig_read, orig_relay = self.read, self.relay

                def read(path, deadline):
                    sync_local_from_disk()
                    data, headers = orig_read(path, deadline)
                    if path.endswith("/machines"):
                        data["machines"][0]["node_version"] = local_state["version"]
                    if path.endswith("source_probe=1"):
                        data["source_inventory"]["local"] = local_state["version"]
                        if "source_peers" in data:
                            data["source_peers"]["local"] = dict(self.identity(True), version=local_state["version"])
                    return data, headers

                def relay(config, path, token, timeout, payload):
                    if "/remote/node-update/drain" in path:
                        remote_timeouts.append(timeout)
                    if "/local/node-update/sessions" in path:
                        return json.dumps(dict(sessions=[], update_busy=False)).encode(), {}
                    return orig_relay(config, path, token, timeout, payload)

                with patch.object(self.executor.live, "read", side_effect=read), \
                        patch.object(source.release_report, "request", side_effect=relay), \
                        patch.object(source.update.time, "monotonic", side_effect=fake_mono), \
                        patch.object(source.update.time, "sleep", side_effect=fake_sleep), \
                        patch.object(source.update, "budget") as budget_mock:
                    budget_mock.return_value.__enter__.return_value = None
                    budget_mock.return_value.__exit__.return_value = False
                    self.base.control.side_effect = control
                    budget_seconds = 1.4 if mode == "tight_budget" else 4.95
                    if mode == "uncertain_still_blocks":
                        with self.assertRaisesRegex(RuntimeError, "rollback_blocked"):
                            self.executor.recover(now[0] + budget_seconds)
                        saved = json.loads(self.executor.receipt.read_bytes())["pending"]
                        self.assertEqual(saved["phase"], "rollback_blocked")
                        self.assertFalse(saved.get("resident_settled"))
                        self.assertFalse(saved.get("legacy_held_reset"))
                        self.assertTrue(sealed_ledger.exists())
                    else:
                        self.executor.recover(now[0] + budget_seconds)
                        self.assertNotIn("pending", self.executor.state)
                        self.assertEqual(self.installed("personad"), "old")
                        if mode == "tight_budget":
                            self.assertAlmostEqual(now[0], 100.0)
                            self.assertTrue(sealed_ledger.exists())
                        elif mode == "new_resident":
                            self.assertLessEqual(now[0] - 100.0, 0.35)
                            self.assertEqual(local_state["cycles"], [])
                            self.assertTrue(all(t >= 1.5 for t in remote_timeouts))
                            self.assertTrue(sealed_ledger.exists())
                        else:
                            self.assertLessEqual(now[0] - 100.0, 0.35)
                            self.assertEqual(local_state["cycles"], ["old->next", "next->old"])
                            self.assertNotEqual(local_state["gen"], "wedged-old")
                            self.assertTrue(all(t >= 1.5 for t in remote_timeouts))
                            self.assertFalse(sealed_ledger.exists())

    def test_settle_does_not_persist_legacy_held_reset_if_remote_peer_fails(self):
        self.pre_watch_rollback_blocked_state()
        self.install_role(self.base.before, "node")
        pending = self.executor.state["pending"]
        pending.update(
            epoch=60, phase="reverting", resident_settled=True,
            settlement=dict(since="s1", version="old", revision=2),
            manager_release=dict(resident_generation="wedged-old", manager_connection="old1"),
            manager_drain=dict(resident_generation="wedged-old", manager_connection="old0",
                               version="old", receipts=[dict(attempt="a1", trace_id="t1", session_id="s1", state="held")]),
        )
        pending["manager_peers"]["remote"]["manager_release"] = dict(
            resident_generation="remote-host", manager_connection="old1")
        self.executor.persist()
        with patch.object(self.executor, "drain_snapshot", side_effect=[None, TimeoutError("remote unsettled")]):
            with self.assertRaises(TimeoutError):
                self.executor.settle(self.base.before, pending, 100.0, allow_abandoned_held=True)
        saved = json.loads(self.executor.receipt.read_bytes())["pending"]
        self.assertFalse(saved.get("legacy_held_reset"))


class SourceProbes(unittest.TestCase):
    def test_receipt_identity_and_terminal_states_are_immutable(self):
        original = dict(attempt="owner", trace_id="trace", session_id="s", state="completed")
        for change in (dict(state="failed"), dict(state="held"), dict(session_id="other"), dict(trace_id="other")):
            with self.subTest(change=change), self.assertRaises(ValueError):
                source.update.tool_receipts([original], [dict(original, **change)], True)
        for invalid in (None, [original, original], [dict(original, attempt="")], [dict(original, state="unknown")]):
            with self.subTest(invalid=invalid), self.assertRaises(ValueError):
                source.update.tool_receipts([], invalid, True)
        with self.assertRaises(ValueError):
            source.update.tool_receipts([dict(original, state="uncertain")], [dict(original, state="held")], True)
        self.assertEqual(source.update.tool_receipts([original], [], False), [original])

    def test_resident_reconnect_retries_only_a_clean_eof(self):
        live = source.update.Live(Path(), {}, {})
        generation = {"roles": {"node": dict(path="bin/personad", version="new")}}
        pending = dict(epoch=4, local_node="local", candidate=generation, resident=dict(version="old", uid="uid"))
        answer = dict(ok=True, program="personad", version="new", machine_id="local", machine_uid="uid",
                      resident_generation="r1", manager_connection="m1")
        with (patch.object(source.update.socket, "socket") as connect, patch.object(source.update.time, "sleep") as wait,
              patch.object(source.update.time, "monotonic", return_value=10)):
            sock = connect.return_value.__enter__.return_value
            stream = sock.makefile.return_value.__enter__.return_value
            stream.readline.side_effect = [b"", json.dumps(answer).encode() + b"\n", b'{"ok":']
            deadline = 11
            self.assertEqual(source.update.observe(lambda: live.resident_probe(pending, deadline), deadline), answer)
            with self.assertRaises(json.JSONDecodeError):
                live.resident_probe(pending, deadline)
            self.assertEqual(connect.call_count, 3)
            wait.assert_called_once()
            sock.settimeout.assert_called_with(1)

    def test_warm_only_rows_are_never_frozen_as_connected(self):
        live = source.update.Live(Path(), {}, {})
        rows = [{"id":"warm", "online":True}, {"id":"joined", "online":True}]
        manager = {"builtin":True,"online":True,"since":"now","deploy":"child"}
        for probe in ({"source_inventory": {"joined":"v"}}, {}):
            responses = {"/api/v1/machines":{"machines":rows}, "/api/v1/managers":{"managers":[manager]},
                         "/api/v1/health?source_probe=1":probe, "/api/v1/machines/joined/stat":{"stats":[]}}
            def read(path, _):
                if path.endswith("warm/stat"):
                    raise TimeoutError()
                return responses[path], {}
            with patch.object(live, "read", side_effect=read):
                self.assertEqual(live.roster(1)[0], [rows[1]])

    def test_old_peers_use_real_roster_and_sleeping_machine_stays_outside_the_cohort(self):
        import time
        live = source.update.Live(Path(), {}, {})
        serving = {"id": "live", "online": True, "kind": "local", "node_version": "old"}
        manager = {"builtin": True, "online": True, "since": "joined", "version": "old"}
        bodies = {
            "/api/v1/machines": {"machines": [serving, {"id": "sleeping", "online": False}]},
            "/api/v1/managers": {"managers": [manager]},
            "/api/v1/health?source_probe=1": {"ok": True, "version": "old", "commit": "old"},
            "/api/v1/machines/live/stat": {"stats": []},
            "/api/v1/assistant?manager=assistant": {"conversations": []}, "/": b"shell",
        }
        roles = {"hub": {"built_from": "old", "version": "old"}, "web": {}, "node": {"version": "old"}}
        generation = {"roles": roles, "min_schema_version": {}, "managed": False}
        with patch.object(live, "read", side_effect=lambda path, _: (bodies[path], {})):
            rows, _ = live.roster(time.monotonic() + 1)
            self.assertEqual(rows, [serving])
            live.smoke(generation, {"machines": ["live"]}, time.monotonic() + 1)
            roles["node"]["version"] = "new"
            with patch.object(source.update.time, "sleep", side_effect=TimeoutError("old stdio")):
                with self.assertRaisesRegex(TimeoutError, "old stdio"):
                    live.smoke(generation, {"machines": ["live"], "local_node": "live"}, time.monotonic() + 1)

    def test_legacy_web_fingerprint_ignores_only_unattested_compressed_copies(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            (root / "assets").mkdir()
            js = root / "assets/main-abcdefgh.js"
            js.write_bytes(b"verified plain file")
            before = source.update.web_files(root)
            js.with_suffix(".js.br").write_bytes(b"old compressed bytes")
            self.assertEqual(source.update.web_files(root), before)
            js.write_bytes(b"changed")
            self.assertNotEqual(source.update.web_files(root), before)

    def test_cold_build_keeps_go_settings_and_update_source(self):
        with tempfile.TemporaryDirectory() as home:
            repo = Path(home)
            (repo / "server").mkdir()
            (repo / "server/build-tags.txt").write_text("public")
            with patch.dict("os.environ", {"GOPROXY": "https://example.org"}), \
                    patch.object(subprocess, "run") as run, patch.object(source.update, "version_of", return_value="k"):
                source.update.build_role(repo, repo, "hub", "persona-hub", "k", "rev", "https://example.org/dl")
            self.assertEqual(run.call_args.kwargs["env"]["GOPROXY"], "https://example.org")
            self.assertIn("-X main.updateURL=https://example.org/dl", " ".join(map(str, run.call_args.args[0])))


class SourcePolicy(unittest.TestCase):
    def test_a_late_signed_failure_trumps_a_clean_local_marker(self):
        target = {"commit": "c" * 40, "tree": "d" * 40, "signed": True}
        signed = {"tree": target["tree"], "gate_receipt": {"result": "fail"}}
        with patch.object(source.update, "require_eligible"), patch.object(source.update, "git", return_value="signers") as git, \
                patch.object(subprocess, "check_output", return_value=json.dumps(signed)):
            with self.assertRaisesRegex(ValueError, "signed receipt"):
                source.update.check_target(target, refresh=True)
            self.assertEqual(git.call_args_list[0].args[1], "fetch")

    def test_no_signer_needed_and_opt_in_checks_the_receipt(self):
        with tempfile.TemporaryDirectory() as work:
            root = Path(work)
            policy = root / source.update.POLICY
            policy.parent.mkdir(parents=True)
            policy.write_text(json.dumps(source.update.DEFAULT_POLICY))
            tree = "a" * 40
            keys = {role: "b" * 64 for role in ("web", "hub", "manager", "node", "link")}
            gate = patch.object(source.update, "require_eligible")
            self.addCleanup(gate.stop)
            gate.start()
            with patch.object(source.update, "git", side_effect=["c" * 40, tree, "", "false"]), \
                    patch.object(source.update, "compute_role_keys", return_value=keys) as classify:
                result = source.update.source_revision(root, "linux-amd64")
                classify.assert_called_once_with(root, tree, "linux-amd64")
                self.assertEqual(result["keys"], keys)
            policy.write_text(json.dumps(dict(source.update.DEFAULT_POLICY, require_signed_tag=True)))
            failed = {"gate_receipt": {"result": "fail"}, "tree": tree}
            with patch.object(source.update, "git", side_effect=["c" * 40, tree, "", "signers"]), \
                    patch.object(subprocess, "check_output", return_value=json.dumps(failed)):
                with self.assertRaisesRegex(ValueError, "signed receipt"):
                    source.update.source_revision(root, "linux-amd64")
