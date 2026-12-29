"""How much of a machine a test run may use (machine_limits.py)."""
import unittest
from unittest import mock

import machine_limits as ml

GB = ml.GIB


class LayoutTests(unittest.TestCase):
    def test_a_16_gb_laptop_gets_three_workers_and_two_go_packages_at_once(self):
        self.assertEqual(ml.layout(10, 16 * GB), (1, 3, 2))
        self.assertEqual(ml.layout(8, 8 * GB), (1, 3, 2))
        self.assertEqual(ml.layout(2, 4 * GB), (1, 1, 2))
        self.assertTrue(ml.is_small(10, 16 * GB))

    def test_the_build_machine_runs_three_shards_of_sixteen_workers(self):
        self.assertEqual(ml.layout(64, 256 * GB), (3, 16, 16))
        self.assertEqual(ml.layout(48, 128 * GB), (3, 16, 16))

    def test_machines_between_them_get_no_more_workers_than_cpus(self):
        self.assertEqual(ml.layout(32, 128 * GB), (2, 12, 16))
        self.assertEqual(ml.layout(16, 32 * GB), (1, 8, 16))
        self.assertEqual(ml.layout(10, 32 * GB), (1, 8, 16))
        self.assertEqual(ml.layout(4, 0), (1, 3, 16))  # memory unknown: not taken for a small machine
        self.assertFalse(ml.is_small(10, 0))

    def test_release_lanes_share_the_budget_including_split_go_packages(self):
        def workers(cpus, memory, **env):
            return ml.overlap_workers(cpus, memory, ml.limits(env, cpus, memory))

        self.assertEqual(workers(8, 8 * GB), 0)
        self.assertEqual(workers(64, 16 * GB), 0)
        self.assertEqual(workers(64, 0), 0)
        self.assertEqual(workers(64, 128 * GB, GO_TEST_P="64"), 0)
        self.assertEqual(workers(64, 128 * GB, WEB_TEST_WORKERS="2"), 2)
        self.assertEqual(workers(32, 64 * GB, GO_TEST_JOBS="1"), 7)
        self.assertEqual(workers(64, 128 * GB), 10)
        self.assertEqual(workers(48, 128 * GB), 5)
        self.assertEqual(workers(64, 128 * GB, GO_TEST_JOBS="1"), 15)

    def test_the_environment_overrides_each_size(self):
        found = ml.limits({"WEB_TEST_SHARDS": "4", "WEB_TEST_WORKERS": "6", "GO_TEST_P": "1"}, cpus=10, memory=16 * GB)
        self.assertEqual(found, {"web-shards": 4, "web-workers": 6, "go-p": 1, "go-jobs": 2, "small": 1})
        self.assertEqual(ml.limits({"GO_TEST_P": ""}, cpus=64, memory=256 * GB),
                         {"web-shards": 3, "web-workers": 16, "go-p": 16, "go-jobs": 0, "small": 0})
        self.assertEqual(ml.limits({"GO_TEST_JOBS": "0"}, cpus=10, memory=16 * GB)["go-jobs"], 0)
        for value in ("0", "-1", "many"):
            with self.subTest(value=value), self.assertRaisesRegex(ValueError, "WEB_TEST_WORKERS"):
                ml.limits({"WEB_TEST_WORKERS": value}, cpus=10, memory=16 * GB)

    def test_a_pinned_run_counts_the_cpus_it_may_use(self):
        with mock.patch.object(ml.os, "sched_getaffinity", create=True, return_value={0, 1, 2}):
            self.assertEqual(ml.cpu_count(), 3)


if __name__ == "__main__":
    unittest.main()
