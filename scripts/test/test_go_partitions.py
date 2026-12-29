"""Partition selection for the local Go test runner."""
from pathlib import Path
import re
import unittest

import go_partitions as gp

SERVER = Path(__file__).resolve().parents[2] / "server"

LISTING = """TestAlpha
TestBeta
BenchmarkGamma
ExampleDelta
FuzzEpsilon
TestZeta
ok  \texample/server/internal/node\t0.123s
"""


class PartitionTests(unittest.TestCase):
    def test_names_keep_runnable_tests_and_drop_benchmarks_and_the_summary(self):
        self.assertEqual(gp.names(LISTING), ["TestAlpha", "TestBeta", "ExampleDelta", "FuzzEpsilon", "TestZeta"])

    def test_every_test_runs_in_exactly_one_partition(self):
        names = ["Test%03d" % i for i in range(101)]
        for partitions in (1, 2, 3):
            patterns = gp.patterns(names, partitions)
            self.assertEqual(len(patterns), partitions)
            matched = [[n for n in names + ["Test0010x", "XTest001"] if re.fullmatch(p, n)] for p in patterns]
            self.assertEqual(sorted(sum(matched, [])), names)  # disjoint, complete, nothing else
            self.assertLessEqual(max(map(len, matched)) - min(map(len, matched)), 1)  # round-robin

    def test_a_pattern_never_matches_a_longer_name_or_a_prefix(self):
        (pattern,) = gp.patterns(["TestA"], 1)
        self.assertEqual(pattern, "^(TestA)$")
        self.assertFalse(re.search(pattern, "TestAB"))
        self.assertFalse(re.search(pattern, "Test"))

    def test_an_empty_listing_never_becomes_an_empty_run(self):
        with self.assertRaisesRegex(ValueError, "no tests"):
            gp.patterns(gp.names("ok  \texample/server/internal/node\t0.1s\n"))

    def test_repeated_names_and_oversized_patterns_fail(self):
        with self.assertRaisesRegex(ValueError, "repeated"):
            gp.patterns(["TestA", "TestA"])
        with self.assertRaisesRegex(ValueError, "too long"):
            gp.patterns(["Test%06d%s" % (i, "x" * 40) for i in range(6000)], 2)

    def test_only_the_packages_themselves_are_partitioned(self):
        for name in ("node", "assistant", "assistant/rooms"):
            self.assertEqual(gp.partitioned("./internal/" + name), "./internal/" + name)
            self.assertEqual(gp.partitioned("./internal/%s/" % name), "./internal/" + name)
            self.assertEqual(gp.partitioned("github.com/example/persona/server/internal/" + name), "./internal/" + name)
        self.assertFalse(gp.is_partitioned("github.com/example/persona/server/internal/node/hostinfo"))
        self.assertFalse(gp.is_partitioned("github.com/example/persona/server/internal/nodeupdate"))
        self.assertFalse(gp.is_partitioned("github.com/example/persona/server/internal/assistantwire"))
        self.assertFalse(gp.is_partitioned("github.com/example/persona/server/internal/assistant/fleet"))

    def test_the_store_package_is_split_into_eight_and_its_helpers_are_not(self):
        module = "github.com/example/persona/server/internal/db"
        self.assertEqual(gp.PACKAGES["./internal/db"], 8)
        for name in ("./internal/db", "./internal/db/", module):
            self.assertEqual(gp.partitioned(name), "./internal/db")
        for name in (module + "/dbtest", module + "/wiringstore", "./internal/db/dbtest",
                     "github.com/example/persona/server/internal/hub/db"):
            self.assertFalse(gp.is_partitioned(name), name)

    def test_the_packages_that_ended_the_race_run_are_split(self):
        self.assertEqual({name: gp.PACKAGES[name] for name in
                          ("./internal/transcript", "./internal/hub", "./internal/assistant", "./internal/assistant/rooms")},
                         {"./internal/transcript": 3, "./internal/hub": 8,
                          "./internal/assistant": 16, "./internal/assistant/rooms": 12})

    def test_every_package_named_here_has_tests(self):
        self.assertEqual(len(set(gp.LONGEST)), len(gp.LONGEST))
        for name in gp.LONGEST:
            with self.subTest(name=name):
                self.assertTrue(list((SERVER / name).glob("*_test.go")))


if __name__ == "__main__":
    unittest.main()
