import json
from pathlib import Path
import tempfile
import unittest

from publish_web import BROTLI, digest, GENERATION, HISTORY, MANIFEST, prepare, switch


def shell(generation):
    return f'<script type="module" src="./assets/main-{generation:08}.js"></script>'


class WebPublishTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.live = self.root / "web"

    def build(self, generation):
        dist = self.root / f"build-{generation}"
        (dist / "assets").mkdir(parents=True)
        (dist / "admin/assets").mkdir(parents=True)
        script = f"assets/main-{generation:08}.js"
        style = f"assets/Lazy-{generation:08}.css"
        worker = f"assets/worker-{generation:08}.js"
        admin = f"admin/assets/admin-{generation:08}.js"
        for name in (script, style, worker, admin):
            (dist / name).write_text(f"build {generation}: {name}")
        (dist / "index.html").write_text(shell(generation))
        (dist / MANIFEST).parent.mkdir()
        (dist / MANIFEST).write_text(json.dumps({
            "index.html": {"isEntry": True, "file": script, "dynamicImports": ["lazy"]},
            "lazy": {"file": script, "css": [style]},
            "admin/index.html": {"isEntry": True, "file": admin},
        }))
        return dist, (script, style, worker, admin)

    def publish(self, dist):
        stage = self.root / "stage"
        prepare(self.live, dist, stage)
        switch(self.live, stage)
        return stage

    def test_keeps_two_generations_and_drops_the_older_bundle(self):
        builds = [self.build(i) for i in range(1, 5)]
        for index, (dist, _) in enumerate(builds):
            stage = self.publish(dist)
            self.assertEqual((self.live / "index.html").read_text(), shell(index + 1))
            if index:
                self.assertEqual((stage / "index.html").read_text(), shell(index))
                switch(self.live, stage)
                self.assertEqual((self.live / "index.html").read_text(), shell(index))
                switch(self.live, stage)
                self.remove_stage(stage)
        for name in builds[0][1]:
            self.assertFalse((self.live / name).exists())
        for _, names in builds[1:]:
            for name in names:
                self.assertTrue((self.live / name).exists(), name)
        self.assertEqual(len(json.loads((self.live / HISTORY).read_text())), 3)

    def test_reinstall_does_not_age_out_a_previous_release(self):
        first, old = self.build(1)
        second, _ = self.build(2)
        self.publish(first)
        self.remove_stage(self.publish(second))
        self.remove_stage(self.publish(second))
        self.assertTrue(all((self.live / name).exists() for name in old))
        self.assertEqual(len(json.loads((self.live / HISTORY).read_text())), 2)

    def test_the_bundle_before_goes_back_and_keeps_the_assets_of_the_one_it_replaces(self):
        first, _ = self.build(1)
        second, _ = self.build(2)
        third, new = self.build(3)
        self.publish(first)
        self.remove_stage(self.publish(second))
        before = self.publish(third).rename(self.root / "before")
        prepare(self.live, before, self.root / "stage", former=True)
        switch(self.live, self.root / "stage")
        self.assertEqual((self.live / "index.html").read_text(), shell(2))
        for name in new:
            self.assertTrue((self.live / name).exists(), name)
        # Its record names what each build brought, so the next release still drops the oldest.
        self.assertEqual([sorted(g)[0] for g in json.loads((self.live / HISTORY).read_text())],
                         [f"admin/assets/admin-{n:08}.js" for n in (2, 3, 1)])

    def test_prepared_reverse_keeps_the_same_three_tabs_and_drops_the_fourth(self):
        builds = [self.build(i) for i in range(4)]
        for dist, _ in builds[:3]:
            stage = self.publish(dist)
            if stage.exists():
                self.remove_stage(stage)
        stage, reverse = self.root / "next", self.root / "reverse"
        prepare(self.live, builds[3][0], stage, reverse=reverse)
        self.assertEqual((self.live / "index.html").read_text(), shell(2))
        for path, current in [(stage, 3), (reverse, 2)]:
            switch(self.live, path)
            self.assertEqual((self.live / "index.html").read_text(), shell(current))
            self.assertTrue((self.live / GENERATION).is_file())
            for n, (_, names) in enumerate(builds):
                for name in names:
                    self.assertEqual((self.live / name).exists(), n > 0, name)

    def test_a_reverse_tree_cannot_bless_a_damaged_generation(self):
        first, (entry, *_) = self.build(1)
        second, _ = self.build(2)
        self.publish(first)
        (self.live / entry).write_text("corrupt")
        with self.assertRaisesRegex(ValueError, "generation digest"):
            prepare(self.live, second, self.root / "next", reverse=self.root / "back")

    def test_reverse_adopts_a_pre_manifest_shell_and_preserves_disk_ownership(self):
        first, old = self.build(1)
        (first / MANIFEST).unlink()
        first.rename(self.live)
        second, new = self.build(2)
        stage, reverse = self.root / "next", self.root / "back"
        prepare(self.live, second, stage, reverse=reverse)
        for tree in (stage, reverse):
            switch(self.live, tree)
            self.assertTrue((self.root / ".web-managed").is_file())
            self.assertTrue(all((self.live / name).exists() for name in old + new))
        record = json.loads((self.live / GENERATION).read_bytes())
        self.assertEqual(record["entry"], digest(self.live / old[0]))
        self.assertEqual(record["manifest"], "")
        self.live.rename(self.root / "missing")
        self.assertTrue((self.root / ".web-managed").exists())

    def test_brotli_is_verified_on_publish_retention_and_reverse(self):
        first, (entry, *_) = self.build(1)
        second, _ = self.build(2)
        copy = entry + ".br"
        (first / copy).write_bytes(b"encoded")
        pair = [digest(first / entry), digest(first / copy)]
        (first / BROTLI).write_text(json.dumps({entry: pair}))
        self.publish(first)
        stage, reverse = self.root / "next", self.root / "back"
        prepare(self.live, second, stage, reverse=reverse)
        for tree in (stage, reverse):
            self.assertEqual(json.loads((tree / GENERATION).read_bytes())["brotli"][entry], pair)
            self.assertEqual((tree / copy).read_bytes(), b"encoded")
        (first / copy).write_bytes(b"corrupted candidate")
        with self.assertRaisesRegex(ValueError, "Brotli digest"):
            prepare(self.live, first, self.root / "bad")
        (self.live / copy).write_bytes(b"corrupted retained asset")
        with self.assertRaisesRegex(ValueError, "Brotli digest"):
            prepare(self.live, second, self.root / "damaged", reverse=self.root / "rollback")

    def test_switch_rejects_a_shell_that_lost_its_generation_before_exchange(self):
        first, _ = self.build(1)
        second, _ = self.build(2)
        stage = self.publish(first)
        prepare(self.live, second, stage)
        (stage / GENERATION).unlink()
        with self.assertRaisesRegex(ValueError, "missing Web generation"):
            switch(self.live, stage)
        self.assertTrue((self.root / ".web-managed").is_file())
        self.assertEqual((self.live / "index.html").read_text(), shell(1))
        self.assertEqual((stage / "index.html").read_text(), shell(2))

    def test_going_back_to_no_bundle_takes_the_live_one_away(self):
        dist, _ = self.build(1)
        stage = self.publish(dist)
        self.assertFalse(stage.exists())
        switch(self.live, stage)
        self.assertFalse((self.root / ".web-managed").exists())
        self.assertEqual((self.live.exists(), (stage / "index.html").read_text()), (False, shell(1)))

    def test_bad_manifest_leaves_the_published_bundle_in_place(self):
        first, _ = self.build(1)
        broken, (_, style, _, _) = self.build(2)
        self.publish(first)
        (broken / style).unlink()
        with self.assertRaisesRegex(ValueError, "missing Vite asset"):
            self.publish(broken)
        self.assertEqual((self.live / "index.html").read_text(), shell(1))

    def test_first_publish_preserves_pre_manifest_assets(self):
        self.live.mkdir()
        (self.live / "assets").mkdir()
        (self.live / "assets/old-chunk-Abcd1234.js").write_text("old")
        (self.live / "assets/other.js").write_text("stable")
        dist, _ = self.build(1)
        self.remove_stage(self.publish(dist))
        self.assertEqual((self.live / "assets/old-chunk-Abcd1234.js").read_text(), "old")
        self.assertFalse((self.live / "assets/other.js").exists())

    @staticmethod
    def remove_stage(path):
        import shutil
        shutil.rmtree(path)
