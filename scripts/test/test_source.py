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
        self.info = dict(program="personad", version="old", capabilities=["node_update_stage"])
        self.check = dict(version="new", program="personad", os="linux", arch="amd64", resident_handover=True)
        patches = contextlib.ExitStack()
        self.addCleanup(patches.close)
        patches.enter_context(patch.object(self.executor.live, "read", side_effect=self.read))
        patches.enter_context(patch.object(source.update, "check_target"))
        patches.enter_context(patch.object(source.update, "database_versions", return_value={"hub": 1}))
        self.control = patches.enter_context(patch.object(source.update, "control"))
        patches.enter_context(patch.object(source.release_report, "request", side_effect=self.relay))
        patches.enter_context(patch.object(subprocess, "check_output", side_effect=self.preflight))
        patches.enter_context(patch.object(source.update.time, "sleep", side_effect=TimeoutError("probe would wait")))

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
        version = self.serving if phase == "verifying" else "old"
        inventory = self.inventory if phase == "verifying" else "old"
        local = dict(id="local", kind="local", online=True, node_version=version, manager="assistant", machine_uid="uid")
        commit = pending["candidate"]["commit"] if phase == "verifying" else "old"
        bodies = {
            "/api/v1/machines": {"machines": [local]},
            "/api/v1/managers": {"managers": [dict(builtin=True, online=True, version=manager, since=manager + phase,
                                                    deploy="service")]},
            "/api/v1/health?source_probe=1": dict(ok=True, commit="old", version="old", hub_schema=1,
                                                 source_inventory={"local": inventory},
                                                 source_admission=dict(epoch=pending.get("epoch"), version=manager,
                                                                       since=manager + phase),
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

    def test_refused_executable_restores_the_still_serving_manager(self):
        def read(path, deadline):
            data, headers = self.read(path, deadline)
            if path == "/api/v1/managers":
                data["managers"][0].update(version="old", since="original")
            if path.endswith("source_probe=1"):
                data["source_admission"].update(version="old", since="original")
            return data, headers

        with patch.object(self.executor.live, "read", side_effect=read), self.assertRaisesRegex(TimeoutError, "probe would wait"):
            self.executor.activate(self.after)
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
                (json.dumps(self.info), {}), (json.dumps(dict(self.info, capabilities=[])), {})]), \
                self.assertRaisesRegex(TimeoutError, "probe would wait"):
            self.executor.activate(self.after)
        self.assert_restored()

    def test_activated_node_does_not_report_a_pending_reload(self):
        self.serving = self.inventory = "new"
        with contextlib.redirect_stdout(io.StringIO()) as output:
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


class SourceProbes(unittest.TestCase):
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
