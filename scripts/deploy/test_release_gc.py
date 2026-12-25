import fcntl
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import operation_lock
from operation_lock import REMOTE
from release_gc import digest, finish_backup, PROGRAMS, publish_backup, verified


class ReleaseRetentionTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.home = Path(temp.name)
        self.bin = self.home / "bin"
        self.bin.mkdir()
        self.root = self.home / "releases/hub"
        self.root.mkdir(parents=True)
        self.lock = (self.root / ".publish.lock").open("a")
        self.addCleanup(self.lock.close)
        fcntl.flock(self.lock, fcntl.LOCK_EX)

    def publish(self, number):
        commit = f"{number:040x}"
        for name in PROGRAMS:
            scratch = self.bin / "staged"
            scratch.write_text(name + commit)
            scratch.replace(self.bin / name)
        proof = " ".join([commit] + [digest(self.bin / name) for name in PROGRAMS])
        with patch("release_gc.time.time_ns", return_value=number):
            publish_backup(self.home, self.lock, proof)
        return self.root / ("hub-" + commit), proof

    def test_keep_three_verified_generations_and_references(self):
        compile(REMOTE, "remote", "exec")
        first, _ = self.publish(1)
        (self.root / "rollback").symlink_to(first.name)
        second, _ = self.publish(2)
        (self.root / "current").write_text(second.name)
        third, _ = self.publish(3)
        fourth, proof = self.publish(4)
        fifth, _ = self.publish(5)
        latest, _ = self.publish(6)
        self.assertFalse(third.exists())
        for generation in (first, second, fourth, fifth, latest):
            self.assertIsNotNone(verified(generation))
        (self.root / "rollback").unlink()
        finish_backup(self.home, self.lock, proof)
        self.assertTrue(first.exists())  # stale proof
        self.publish(7)
        self.assertFalse(first.exists())
        self.assertTrue(second.exists())

    def test_incomplete_switch_corruption_and_unowned_files_are_preserved(self):
        first, _ = self.publish(1)
        second, _ = self.publish(2)
        third, _ = self.publish(3)
        (second / "persona-hub").write_text("bad")
        (third / "switch.pending").touch()
        cutover = self.root / "sqlite-cutover" / ("a" * 40)
        cutover.mkdir(parents=True)
        (cutover / "plan.json").write_text("{}")
        special = [self.bin / "program.prev", self.bin / "nodes/data",
                   self.home / "agy-language-server/history/data", self.root / "recovery"]
        for path in special:
            path.parent.mkdir(parents=True, exist_ok=True)
            path.touch()
        for i in range(4, 8):
            self.publish(i)
        self.assertTrue(first.exists())
        (cutover / "sqlite-authoritative").touch()
        (cutover / "activate-manager").write_text(cutover.name)
        self.publish(8)
        self.assertFalse(first.exists())
        self.assertTrue(all(path.exists() for path in [second, third, cutover, *special]))

    def test_busy_lock_and_symlink_cannot_authorize_collection(self):
        first, proof = self.publish(1)
        outside = self.home / "outside"
        first.rename(outside)
        first.symlink_to(outside)
        with (self.root / ".publish.lock").open("a") as other:
            with self.assertRaises(BlockingIOError):
                publish_backup(self.home, other, proof)
        for i in range(2, 6):
            self.publish(i)
        self.assertTrue(first.is_symlink())
        self.assertTrue((outside / PROGRAMS[0]).is_file())

    def test_lock_owner_accepts_proof_only_after_success(self):
        self.lock.close()
        cfg = {"hub": {"machine": "local"}, "machines": [{"id": "local", "hostnames": ["local"]}]}
        for result in (1, 0):
            with (patch.object(operation_lock, "load", return_value=cfg),
                  patch.object(operation_lock.socket, "gethostname", return_value="local"),
                  patch.object(operation_lock, "service_environment", return_value={}),
                  patch.object(operation_lock, "data_dir", return_value=self.home),
                  patch.object(operation_lock.signal, "signal"),
                  patch.object(operation_lock.sys, "argv", ["lock", "--", "deploy"]),
                  patch.object(operation_lock.subprocess, "Popen") as child,
                  patch.object(operation_lock, "finish_backup") as finish):
                def launched(*args, **kwargs):
                    Path(kwargs["env"]["PERSONA_DEPLOY_RECEIPT"]).write_text("proof")
                    return child.return_value
                child.side_effect = launched
                child.return_value.wait.return_value = result

                def check_lock(home, stream, proof):
                    self.assertEqual(proof, "proof")
                    with (self.root / ".publish.lock").open("a") as other:
                        with self.assertRaises(BlockingIOError):
                            fcntl.flock(other, fcntl.LOCK_EX | fcntl.LOCK_NB)
                finish.side_effect = check_lock
                self.assertEqual(operation_lock.main(), result)
                self.assertEqual(finish.call_count, int(result == 0))
