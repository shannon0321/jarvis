import contextlib
import fcntl
import io
import itertools
import os
from pathlib import Path
import shutil
import tempfile
import unittest
from unittest.mock import patch

import operation_lock
from operation_lock import REMOTE
import release_gc
from release_gc import digest, finish_backup, PROGRAMS, publish_backup, verified

DAY = 24 * 3600 * 10**9
COMMIT, SHORT, OTHER, TIME = "5e" * 20, "5e5e5e5e5e", "f9e8d7c6b5", "202601020304"


class ReleaseRetentionTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.base = Path(temp.name)
        self.home = self.base / "state"
        self.bin = self.home / "bin"
        self.bin.mkdir(parents=True)
        self.root = self.home / "releases/hub"
        self.root.mkdir(parents=True)
        # Nothing this machine runs or has installed takes part.
        self.proc, self.units = self.base / "proc", self.base / ".config/systemd/user"
        (self.proc / "self").mkdir(parents=True)
        for patcher in (patch.object(release_gc, "PROC", self.proc),
                        patch.object(release_gc, "SYSTEMD", self.base / "etc"),
                        patch.dict(os.environ, HOME=str(self.base), XDG_DATA_HOME=str(self.base / "data"))):
            patcher.start()
            self.addCleanup(patcher.stop)
        os.environ.pop("XDG_CONFIG_HOME", None)
        self.numbers = itertools.count(100)
        self.lock = (self.root / ".publish.lock").open("a")
        self.addCleanup(self.lock.close)
        fcntl.flock(self.lock, fcntl.LOCK_EX)

    def age(self, folder, when):
        for path in (folder, *folder.rglob("*")):
            os.utime(path, ns=(when, when), follow_symlinks=False)

    def publish(self, number, run=publish_backup):
        """Deployment `number`, eight days after the one before it."""
        commit, now = f"{number:08x}" * 5, number * 8 * DAY
        for name in PROGRAMS:
            scratch = self.bin / "staged"
            scratch.write_text(name + commit)
            scratch.replace(self.bin / name)
        proof = " ".join([commit] + [digest(self.bin / name) for name in PROGRAMS])
        with patch("release_gc.time.time_ns", return_value=now):
            self.retired = run(self.home, self.lock, proof)
        self.age(self.root / ("hub-" + commit), now)
        return self.root / ("hub-" + commit), proof

    def deploy(self, times=1):
        """The next deployments. After three of them the newest releases are generations."""
        for _ in range(times):
            generation, _ = self.publish(next(self.numbers))
        return generation

    def discard(self, path):
        shutil.rmtree(path) if path.is_dir() and not path.is_symlink() else path.unlink()

    def release(self, name, when=DAY):
        """A release made by hand, long ago unless told otherwise."""
        folder = self.root / name
        (folder / "web/assets").mkdir(parents=True)
        for file in ("persona-hub", "web/assets/main.js"):
            (folder / file).write_text(name)
        self.age(folder, when)
        return folder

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
        with contextlib.redirect_stdout(io.StringIO()) as output:
            finish_backup(self.home, self.lock, proof)
        self.assertIn("skipped", output.getvalue())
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
        self.age(second, 2 * 8 * DAY)
        self.age(third, 3 * 8 * DAY)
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
        with (self.root / "another.lock").open("a") as other:
            self.assertIsNone(publish_backup(self.home, other, proof))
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

    def test_a_release_is_known_by_the_build_in_its_name(self):
        releases = [self.release(name) for name in (
            f"hot-{SHORT}-{TIME}", f"hot-{SHORT}-{TIME}.aBcDeF", f"hot-v1.2.3-4-g{SHORT}-{TIME}",
            f"rollback-{COMMIT}", f"rollback-{SHORT}-before-{OTHER}-20260102030405", f"rollback-before-{SHORT}.xYz123",
            f"web-before-{COMMIT}", f"web-{TIME}.prev.aBcDeFgH", f"web.prev.{TIME}", f"linux-nodes-{SHORT}-{TIME}-prev",
            f"local-{SHORT}", f"{SHORT}-{TIME}.previous-web", f"previous-{SHORT}-{TIME}", f".rollout-{SHORT}",
            COMMIT, TIME)]
        others = [self.release(name) for name in (
            "diagnostic-maps", "diagnostics", "web.prev", "nodes.prev", "sqlite-cutover-notes", f"copy of {SHORT}",
            # Not what the publisher wrote, so nobody can say what it is.
            f"hub-{SHORT}", f"hub-{COMMIT}")]
        locks = [self.root / name for name in (".publish.lock", ".mirror.lock", f"{SHORT}.lock")]
        for lock in locks:
            lock.touch()
        self.release("elsewhere").rename(self.base / "elsewhere")
        alias = self.root / f"hot-{OTHER}-{TIME}"
        alias.symlink_to(self.base / "elsewhere")
        os.utime(alias, ns=(DAY, DAY), follow_symlinks=False)
        self.deploy(3)
        self.assertEqual([path.name for path in releases if path.exists()], [])
        self.assertEqual([path.name for path in others + locks if not path.exists()], [])
        self.assertTrue((alias / "web/assets/main.js").exists())

    def test_a_release_stays_for_a_week_after_the_last_change_in_it(self):
        self.deploy(3)
        now = 103 * 8 * DAY
        for number in range(3):
            self.release(f"hot-{number:010x}", now)  # newer, so that only their age keeps the others
        over, folder, below = (self.release(f"hot-{SHORT}-{name}") for name in ("over", "folder", "below"))
        self.age(over, now - 7 * DAY - 1)
        os.utime(folder, ns=(0, now - 7 * DAY))
        os.utime(below / "web/assets/main.js", ns=(0, now - 7 * DAY))
        self.deploy()
        self.assertEqual([path.exists() for path in (over, folder, below)], [False, True, True])
        self.deploy()
        self.assertEqual([path.exists() for path in (folder, below)], [False, False])

    def test_the_three_newest_stay_beside_three_verified_generations(self):
        generations = [self.publish(number)[0] for number in (1, 2, 3)]
        copies = [self.release(f"hot-{SHORT}-{day}", day * DAY) for day in (100, 101, 102, 103)]
        self.publish(50)
        self.assertEqual([path.exists() for path in generations], [False, True, True])
        self.assertEqual([path.exists() for path in copies], [False, False, True, True])

    def test_a_damaged_generation_does_not_count_as_a_backup(self):
        generations = [self.publish(number)[0] for number in (1, 2, 3)]
        for number in (4, 5):
            damaged, _ = self.publish(number)
            (damaged / "persona-hub").write_text("bad")
            self.age(damaged, number * 8 * DAY)
        self.publish(6)
        self.assertEqual([path.exists() for path in generations], [False, True, True])

    def test_a_generation_stays_for_a_week_too(self):
        generations = [self.publish(number)[0] for number in (1, 2, 3)]
        for days, generation in enumerate(generations, 1):
            self.age(generation, 4 * 8 * DAY - days * DAY)
        self.publish(4)
        self.assertEqual([path.exists() for path in generations], [True, True, True])
        self.publish(5)
        self.assertEqual([path.exists() for path in generations], [True, False, False])

    def test_a_copy_of_the_live_commit_stays_until_another_is_live(self):
        self.deploy(3)
        live = f"{next(self.numbers) + 1:08x}" * 5
        copies = [self.release(name) for name in (
            f"rollback-{SHORT}-before-{live[:10]}", f"hot-v1.2.3-4-g{live[:8]}-{TIME}")]
        self.deploy()
        self.assertEqual([copy.exists() for copy in copies], [True, True])
        self.deploy()
        self.assertEqual([copy.exists() for copy in copies], [False, False])

    def test_a_reference_from_outside_keeps_a_release(self):
        def link(path, target):
            path.parent.mkdir(parents=True, exist_ok=True)
            path.symlink_to(target)
            return path

        def write(path, text):
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)
            return path

        def installed(release):
            program = self.bin / "persona-node"
            os.link(release / "persona-hub", program)
            return program

        def finished_cutover(commit, rehearsal):
            plan = self.root / "sqlite-cutover" / commit
            write(plan / "sqlite-authoritative", "")
            write(plan / "activate-manager", commit)
            write(plan / "plan.json", f'{{"rehearsal_dir": "{rehearsal}"}}')
            return plan

        service = '[Service]\nExecStart="{}/persona-hub" run\n'.format
        references = {
            "an installed hard link": installed,
            "a link to a program": lambda release: link(self.bin / "tool", release / "persona-hub"),
            "a link far below the state root": lambda release: link(self.home / "a/b/c", release),
            "a link by way of another": lambda release: link(
                self.bin / "tool", link(self.base / "alias", release) / "persona-hub"),
            "a link in a folder that stays": lambda release: link(self.root / "web.prev/x", f"../{release.name}/web"),
            "a pointer link": lambda release: link(self.root / "previous", release.name),
            "a pointer by name": lambda release: write(self.root / "current", release.name + "\n"),
            "a pointer by full commit": lambda release: write(self.root / "rollback", COMMIT),
            "a receipt in prose": lambda release: write(self.root / "receipt", f"Go back to {release.name}."),
            "a finished cutover of its commit": lambda release: finished_cutover(COMMIT, "/nowhere"),
            "a finished cutover rehearsed in it": lambda release: finished_cutover("a" * 40, release / "web"),
            "a unit's link": lambda release: link(self.units / "default.target.wants/a.service", release / "a.service"),
            "a unit's program": lambda release: write(self.units / "a.service", service(release)),
            "a unit kept elsewhere": lambda release: link(
                self.units / "a.service", write(self.base / "dotfiles/a.service", service(release))),
            "a unit of a package": lambda release: write(self.base / "data/systemd/user/a.service", service(release)),
            "a unit for every user": lambda release: write(self.base / "etc/user/a.service", service(release)),
            "a unit of the machine": lambda release: write(self.base / "etc/system/a.service", service(release)),
        }
        self.deploy(3)
        # Closed to the services as well, or leading nowhere: neither is in the way.
        write(self.units / "private.service", "").chmod(0)
        (self.units / "removed.service").symlink_to("nowhere.service")
        closed = write(self.home / "assistant/scratch/file", "").parent
        closed.chmod(0)
        self.addCleanup(closed.chmod, 0o700)
        for label, refer in references.items():
            with self.subTest(label):
                release = self.release(f"rollback-{SHORT}-before-{OTHER}")
                reference = refer(release)
                self.deploy()
                self.assertIsNotNone(self.retired)
                self.assertTrue(release.exists())
                self.discard(reference)
                self.deploy()
                self.assertFalse(release.exists())

    def test_a_link_through_one_release_into_another_keeps_both(self):
        self.deploy(3)
        near, far = self.release(f"hot-{SHORT}"), self.release(f"hot-{OTHER}")
        (near / "tool").symlink_to(far / "persona-hub")
        self.age(near, DAY)
        (self.bin / "tool").symlink_to(near / "tool")
        self.deploy()
        self.assertTrue(near.exists() and far.exists())

    def test_links_inside_a_release_neither_keep_it_nor_lead_out_of_it(self):
        outside = self.home / "assistant/files"
        outside.mkdir(parents=True)
        (outside / "kept").write_text("kept")
        plain, copy = self.release(f"hot-{SHORT}-{TIME}"), self.release(f"hot-{SHORT}-{TIME}.aBcDeF")
        for release in (plain, copy):
            (release / "alias").symlink_to("persona-hub")
            (release / "web/latest").symlink_to(release / "web/assets")
            (release / "web/broken").symlink_to(release / "gone")
            (release / "folder").symlink_to(outside)
            (release / "file").symlink_to(outside / "kept")
            self.age(release, DAY)
        self.deploy(3)
        self.assertFalse(plain.exists() or copy.exists())
        self.assertEqual((outside / "kept").read_text(), "kept")

    def test_a_process_keeps_the_release_it_uses(self):
        def maps(process, path):
            info = path.stat()
            device = f"{os.major(info.st_dev):02x}:{os.minor(info.st_dev):02x}"
            (process / "maps").write_text("7f00-7f01 rw-p 00000000 00:00 0 \n"
                                          f"7f01-7f02 r-xp 00000000 {device} {info.st_ino}    {path} (deleted)\n")

        def renamed(process, release):
            # Keep the process as the only owner. Installed bin/ entries pin a release independently.
            alias = self.base / "old"
            os.link(release / "persona-hub", alias)
            (process / "exe").symlink_to(alias)

        uses = {
            "its program": lambda process, release: (process / "exe").symlink_to(release / "persona-hub"),
            "its program by another name": renamed,
            "its folder": lambda process, release: (process / "cwd").symlink_to(release / "web"),
            "an open file": lambda process, release: (process / "fd/7").symlink_to(release / "web/assets/main.js"),
            "a mapped file": lambda process, release: maps(process, release / "web/assets/main.js"),
        }
        (self.proc / "1").mkdir()  # shows nothing: another user's, or gone
        self.deploy(3)
        for label, use in uses.items():
            with self.subTest(label):
                release = self.release(f"hot-{SHORT}")
                process = self.proc / "42"
                (process / "fd").mkdir(parents=True)
                use(process, release)
                self.deploy()
                self.assertTrue(release.exists())
                shutil.rmtree(process)
                self.deploy()
                self.assertFalse(release.exists())

    def test_a_release_that_cannot_be_read_whole_is_not_judged_by_the_rest(self):
        self.deploy(3)
        release = self.release(f"hot-{SHORT}")
        scandir = os.scandir

        def closed(folder):
            if str(folder) == str(release / "web/assets"):
                raise PermissionError
            return scandir(folder)

        with patch("release_gc.os.scandir", closed), contextlib.redirect_stdout(io.StringIO()) as output:
            self.publish(next(self.numbers), finish_backup)
        self.assertIn("retention skipped (PermissionError)", output.getvalue())
        self.assertTrue((release / "persona-hub").exists() and (release / "web/assets/main.js").exists())

    def test_a_release_written_to_meanwhile_keeps_what_arrived(self):
        self.deploy(3)
        release = self.release(f"hot-{SHORT}")
        in_use, tree = release_gc.in_use, release_gc.tree

        def while_references_are_read(home):
            (release / "early").write_text("early")
            return in_use(home)

        with patch.object(release_gc, "in_use", while_references_are_read):
            self.deploy()
        self.assertTrue((release / "persona-hub").exists() and (release / "early").exists())
        (release / "early").unlink()
        self.age(release, DAY)
        listed = []

        def after_the_last_listing(folder):
            contents = tree(folder)
            listed.append(folder)
            if listed.count(release) == 2:
                (release / "late").write_text("late")
            return contents

        with patch.object(release_gc, "tree", after_the_last_listing):
            with self.assertRaises(OSError):
                self.deploy()
        self.assertEqual((release / "late").read_text(), "late")

    def test_an_unfinished_transition_keeps_every_release(self):
        def dangling():
            (self.root / "current").symlink_to("hub-gone")

        def mismatch():
            commit = f"{next(self.numbers) + 1:08x}" * 5
            self.release("hub-" + commit)

        obstacles = {
            "a pointer to nothing known": lambda: (self.root / "pending").write_text(f"since {TIME}"),
            "a folder in a pointer's place": (self.root / "switching").mkdir,
            "a pointer too long to be one": lambda: (self.root / "log").write_text("-" * 65537),
            "a cutover without its marker": lambda: (self.root / "sqlite-cutover" / COMMIT).mkdir(parents=True),
            "a dangling pointer": dangling,
            "something else in the backup's place": mismatch,
        }
        self.deploy(3)
        for label, block in obstacles.items():
            with self.subTest(label):
                before = set(self.root.iterdir())
                release = self.release(f"hot-{SHORT}")
                block()
                with contextlib.redirect_stdout(io.StringIO()) as output:
                    self.publish(next(self.numbers), finish_backup)
                self.assertIn("retention skipped", output.getvalue())
                self.assertTrue(release.exists() and before <= set(self.root.iterdir()))
                for path in set(self.root.iterdir()) - before - {release}:
                    self.discard(path)
                self.deploy()
                self.assertFalse(release.exists())

    def test_only_generations_go_where_processes_cannot_be_seen(self):
        generation = self.deploy(3)
        release = self.release(f"hot-{SHORT}")
        (self.proc / "self").rmdir()
        self.deploy(3)
        self.assertFalse(generation.exists())
        self.assertTrue(release.exists())

    def test_the_lock_holder_on_another_machine_runs_the_same_retention(self):
        generation, proof = self.publish(1)
        shutil.rmtree(generation)
        self.lock.close()
        remote = {}
        with (patch.dict(os.environ, PERSONA_HOME=str(self.home)), patch("sys.stdin", io.StringIO(proof + "\n")),
              contextlib.redirect_stdout(io.StringIO()) as output):
            exec(compile(REMOTE, "remote", "exec"), remote)
        remote["f"].close()
        self.assertEqual(output.getvalue(), "READY\nHub backup retention done (0 retired)\n")
        self.assertIsNotNone(verified(generation))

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
