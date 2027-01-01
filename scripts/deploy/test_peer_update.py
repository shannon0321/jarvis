"""Exercise the publisher against the authenticated Node update protocol, without a live profile."""
import base64
import contextlib
import hashlib
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from deploy import peer_update as peers, source_update as update  # noqa: E402


def package(home, version, data):
    path = home / "releases" / "hub" / version / "nodes" / "linux-amd64" / "persona-node"
    path.parent.mkdir(parents=True)
    path.write_bytes(data)
    record = dict(path=str(path.relative_to(home)), version=version, input_key=version,
                  folder=version, file_sha256=hashlib.sha256(data).hexdigest())
    return dict(commit=version, packages={"linux-amd64": {"persona-node": record}})


class PeerTransport(unittest.TestCase):
    def setUp(self):
        home = tempfile.TemporaryDirectory()
        self.addCleanup(home.cleanup)
        self.root = Path(home.name)
        self.old = package(self.root, "old", b"serving")
        self.new = package(self.root, "new", b"n" * (peers.CHUNK + 8))
        self.peer = dict(machine_uid="uid", manager_id="assistant", program="persona-node",
                         executable="/opt/example/persona-node", version="old", connected_at="first",
                         node_update=True, capabilities=["node_update", "node_update_stage"], os="linux", arch="amd64")
        self.body = dict(version="hub", commit="publication", source_peers_complete=True, source_peers_revision=3,
                         source_inventory={"local": "local", "remote": "old"}, source_admission={"epoch": 3},
                         source_peers={"local": {"version": "local", "manager_id": "assistant"}, "remote": self.peer})
        self.entry = dict(version="old", identity={k: self.peer[k] for k in peers.IDENTITY if k != "executable"})
        self.state = dict(hub=dict(version="hub", built_from="publication"), local="local", peers={"remote": self.entry})
        self.calls, self.saves = [], []
        self.live = update.Live(self.root, {}, {})
        self.fleet = peers.Fleet(self.live, self.state, lambda: self.saves.append(json.loads(json.dumps(self.state))), update.observe)
        stack = contextlib.ExitStack()
        self.addCleanup(stack.close)
        self.transport = stack.enter_context(patch.object(peers.release_report, "request", side_effect=self.relay))
        stack.enter_context(patch.object(peers.time, "monotonic", return_value=1))
        stack.enter_context(patch.object(peers.time, "sleep", side_effect=TimeoutError("no ready observation")))

    def relay(self, config, path, token, timeout, payload=None):
        self.assertTrue(token)
        if path == "/api/v1/health?source_probe=1":
            return json.dumps(self.body).encode(), {}
        self.assertTrue(path.startswith("/api/v1/machines/remote/node-update/"))
        for key in peers.IDENTITY:
            self.assertEqual(payload[key], self.peer[key])
        action = path.rsplit("/", 1)[1]
        self.calls.append(action)
        params = payload.get("params")
        if action == "info":
            reply = self.peer
        elif action == "begin":
            self.begin = params
            self.transaction = "issued-" + params["version"]
            self.image = b""
            reply = dict(id=self.transaction, offset=0)
        elif action == "chunk":
            self.assertEqual(params["id"], self.transaction)
            self.assertEqual(params["offset"], len(self.image))
            data = base64.b64decode(params["data"], validate=True)
            self.assertLessEqual(len(data), peers.CHUNK)
            self.image += data
            reply = dict(offset=len(self.image))
        elif action == "commit":
            self.assertEqual(params, dict(id=self.transaction, stage_while_busy=True))
            self.assertEqual(self.saves[-1]["peers"]["remote"]["upload"]["phase"], "committing")
            self.assertEqual(len(self.image), self.begin["size"])
            self.assertEqual(hashlib.sha256(self.image).hexdigest(), self.begin["sha256"])
            self.peer.update(version=self.begin["version"], connected_at=self.transaction)
            self.body["source_inventory"]["remote"] = self.peer["version"]
            self.body["source_peers_revision"] += 1
            if self.peer["version"] == "new":
                self.peer["capabilities"].append(peers.DRAIN)
            reply = dict(id=self.transaction, accepted=True)
        elif action == "abort":
            self.assertEqual(params["id"], self.transaction)
            reply = {"ok": True}
        elif action == "confirm":
            self.assertEqual(params["version"], self.peer["version"])
            reply = {"ok": True}
        else:
            self.fail(action)
        return json.dumps(reply).encode(), {}

    def test_lost_commit_reply_requires_new_controller_and_verified_return(self):
        self.fleet.plan(self.new, [self.old], 2)
        def lose(*args):
            result = self.relay(*args)
            if args[1].endswith("/commit") and self.peer["version"] == "new":
                raise ConnectionError("lost response")
            return result
        self.transport.side_effect = lose
        self.fleet.deploy()
        self.assertEqual(self.peer["version"], "new")
        self.fleet.deploy(reverse=True)
        self.assertEqual(self.peer["version"], "old")
        self.assertEqual(self.image, b"serving")
        self.assertEqual(self.calls.count("chunk"), 3)
        self.assertEqual(self.calls.count("commit"), 2)
        self.assertEqual(self.calls.count("confirm"), 2)
        self.assertNotIn("abort", self.calls)

    def test_same_machine_reconnect_during_transfer_aborts_only_that_upload(self):
        self.fleet.plan(self.new, [self.old], 2)
        def reconnect(*args):
            value = self.relay(*args)
            if args[1].endswith("/chunk"):
                self.peer["connected_at"] = "other"
                self.body["source_peers_revision"] += 1
            return value
        self.transport.side_effect = reconnect
        with self.assertRaisesRegex(ValueError, "reconnected"):
            self.fleet.deploy()
        self.assertEqual(self.calls.count("abort"), 1)
        self.assertNotIn("commit", self.calls)
        self.assertEqual(self.peer["version"], "old")

    def test_same_version_is_not_a_fresh_peer_after_commit(self):
        self.fleet.plan(self.new, [self.old], 2)
        def stale(*args):
            value = self.relay(*args)
            if args[1].endswith("/commit"):
                self.peer["connected_at"] = "first"
            return value
        self.transport.side_effect = stale
        with self.assertRaisesRegex(TimeoutError, "no ready"):
            self.fleet.deploy()
        self.assertEqual(self.entry["upload"]["phase"], "committing")
        self.assertNotIn("confirm", self.calls)
        self.assertNotIn("abort", self.calls)

    def test_unknown_incomplete_or_unsupported_cohort_cannot_start_an_upload(self):
        self.body["source_peers_complete"] = False
        with self.assertRaises(RuntimeError):
            self.fleet.plan(self.new, [self.old], 2)
        self.body["source_peers_complete"] = True
        self.body["source_peers"]["late"] = dict(self.peer, machine_uid="late")
        self.body["source_inventory"]["late"] = "old"
        with self.assertRaisesRegex(ValueError, "late"):
            self.fleet.plan(self.new, [self.old], 2)
        del self.body["source_peers"]["late"], self.body["source_inventory"]["late"]
        self.peer["capabilities"] = ["node_update"]
        with self.assertRaisesRegex(ValueError, "capability"):
            self.fleet.plan(self.new, [self.old], 2)
        self.assertFalse(self.calls)

    def test_return_image_needs_full_remote_digest_and_matching_gate_tree(self):
        commit, tree = "b"*40, "d"*40
        role = "e"*64
        self.peer.update(version=role)
        name = "source-" + commit + "-fixture"
        image = package(self.root, name, b"accepted")["packages"]["linux-amd64"]["persona-node"]
        proof = dict(self.peer, size=8, revision="original", sha256=image["file_sha256"])
        def read(args, **kwargs):
            if args[:3] == ["go", "version", "-m"]:
                return "\tbuild\tvcs.revision=" + commit + "\n\tbuild\tGOOS=linux\n\tbuild\tGOARCH=amd64\n"
            if args[1] == "merge-base":
                self.assertEqual(args[2:], ["--is-ancestor", commit, "serving"])
                return ""
            return tree
        with patch.object(peers.subprocess, "check_output", side_effect=read), \
                patch("deploy.layer_inputs.compute_role_keys", return_value={"node": role}) as keys:
            result = peers.retained(self.root, self.peer, proof, "serving")
            self.assertEqual((result["input_key"], result["path"]), (role, image["path"]))
            for change in (dict(sha256=proof["sha256"][:12]), dict(sha256="d"*64), dict(machine_uid="other"),
                           dict(connected_at="new"), dict(version=role[:12]), dict(revision="")):
                with self.subTest(change=change), self.assertRaises(ValueError):
                    peers.retained(self.root, self.peer, dict(proof, **change), "serving")
            keys.return_value = {"node": role[:12]}
            with self.assertRaisesRegex(ValueError, "serving role"):
                peers.retained(self.root, self.peer, proof, "serving")

    def test_original_client_receipts_cannot_disappear_or_change(self):
        claim = peers.client_receipts({}, dict(waiting=["original"], receipts=[]))
        self.assertEqual(claim, {"original": "waiting"})
        done = peers.client_receipts(claim, dict(waiting=[], receipts=[dict(id="original", state="completed")]))
        self.assertEqual(done, {"original": "completed"})
        for bad in ([], [dict(id="different", state="completed")], [dict(id="original", state="uncertain")],
                    [dict(id="original", state="failed")]):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                peers.client_receipts(done, dict(waiting=[], receipts=bad))

    def test_transfer_waits_for_transient_local_reconnect_but_rejects_hub_change(self):
        self.fleet.plan(self.new, [self.old], 2)
        self.fleet.deploy()
        # Transient local absence right after restore_resident() retries before starting reverse upload.
        dropped = [True]
        sleeps = []

        def read_once(*args):
            if args[1] == "/api/v1/health?source_probe=1" and dropped[0]:
                dropped[0] = False
                body = dict(self.body, source_peers={"remote": self.peer}, source_inventory={"remote": self.peer["version"]})
                return json.dumps(body).encode(), {}
            return self.relay(*args)

        self.transport.side_effect = read_once
        with patch.object(peers.time, "sleep", side_effect=lambda dt: sleeps.append(dt)), \
                patch.object(update.time, "sleep", side_effect=lambda dt: sleeps.append(dt)):
            self.fleet.deploy(reverse=True)
        self.assertEqual(len(sleeps), 1)
        self.assertEqual(self.peer["version"], "old")
        # A ValueError (Hub identity change) fails immediately without sleeping or retrying.
        self.transport.side_effect = self.relay
        self.body["version"] = "other-hub"
        with patch.object(update.time, "sleep", side_effect=AssertionError("must fail fast on ValueError")), \
                self.assertRaisesRegex(ValueError, "transport Hub changed"):
            self.fleet.deploy()
