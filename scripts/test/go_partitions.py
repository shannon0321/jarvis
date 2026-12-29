#!/usr/bin/env python3
"""The large Go packages, how many processes share each one's tests, and exact -run patterns for them.

Top-level tests run once, and their subtests follow the parent.
"""
import re

# The packages split into partitions and how many processes share each one's tests. internal/node has grown beyond two
# processes: 4,096 tests took about 569 and 572 seconds in its two partitions before the unchanged 600-second lane cut
# both off while their subtests were still advancing. Three keeps every test exactly once. internal/assistant took 570 s serially on the hub machine (#7644); its tests
# mostly wait on timers and the database. By 2026-11-22 it had about 7,300 tests and three partitions took 420 to 500 s
# each on the CI machine while using about 13% of a core each; with the test database's fsync off
# eight took at most 165 s, with the same CPU time. internal/node, likewise mostly waiting
# (4,300 tests, about 1,060 s of test time, under a core and a half of CPU): three took 360 s, six 186 s.
# internal/devices (about 580 tests, 260 s in one process, mostly link-switch timers) and internal/extmgr (about 1,040
# tests, 145 s) were the other shard's longest packages once the database stopped syncing; three each took 106 s and
# 59 s. internal/hub (about 2,000 tests) took 283 s in one process beside the other managers' partitions; three took
# 112 s. internal/voice (about 290 tests that wait on real timers, one after another) took 305 s in one process and
# was then the longest thing in a whole-module run; six take about a minute.
# internal/db (about 270 store tests, each on its own SQLite file) ran serially in one process and under -race could
# reach a 20-minute -timeout; four processes kept each under a quarter of that.
# A -race run of the concurrent packages (2026-12-22, 48 cores) ended on three of them: internal/transcript, not split,
# started about 61 s in, ran 87 s and finished last at 148 s (the next at 106 s), while one partition of internal/db
# took 97 s and one of internal/hub 95 s. So internal/transcript has three partitions, internal/db eight and
# internal/hub five.
PACKAGES = {"./internal/node": 6, "./internal/assistant": 8, "./internal/hub": 5, "./internal/devices": 3,
            "./internal/extmgr": 3, "./internal/voice": 6, "./internal/db": 8, "./internal/db/managerstore": 8,
            "./internal/transcript": 3}
# The packages go test starts first: those above, and unsplit ones whose CPU-bound tests take about ten times longer
# under -race (one test took 22 to 31 s).
LONGEST = (*PACKAGES, "./internal/connector/github", "./internal/extension", "./internal/remoteimage")
# What `go test -run` selects: tests, examples and fuzz seeds. Benchmarks need -bench and are not listed here.
TEST_NAME = re.compile(r"(?:Test|Example|Fuzz)\w*")
# One argv string must stay well below Linux's 128 KiB limit for a single argument (MAX_ARG_STRLEN).
MAX_PATTERN = 100_000


def names(listing):
    """The runnable names in `go test -list .*` output; the trailing `ok <package>` line and benchmarks are not."""
    return [line.strip() for line in listing.splitlines() if TEST_NAME.fullmatch(line.strip())]


def patterns(test_names, partitions=2, package="the package"):
    """Exact -run patterns, round-robin so the slow tests (listed together by file) spread across partitions."""
    if not test_names:
        raise ValueError("go test -list found no tests in %s: refusing to run an empty partition" % package)
    if len(set(test_names)) != len(test_names):
        raise ValueError("go test -list repeated a test name")
    groups = [test_names[i::partitions] for i in range(partitions)]
    result = ["^(" + "|".join(group) + ")$" for group in groups if group]
    if max(map(len, result)) > MAX_PATTERN:
        raise ValueError("a -run pattern for %s is too long for one argument: raise its partitions" % package)
    return result


def partitioned(package):
    """The PACKAGES entry an import path or ./ path is (not one of its subpackages), or None."""
    package = package.rstrip("/")
    for name in PACKAGES:
        if package == name or package.endswith(name[1:]):
            return name
    return None


def is_partitioned(package):
    return partitioned(package) is not None
