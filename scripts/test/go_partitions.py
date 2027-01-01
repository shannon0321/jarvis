#!/usr/bin/env python3
"""The large Go packages, how many processes share each one's tests, and exact -run patterns for them.

Top-level tests run once, and their subtests follow the parent.
"""
import re

# A busy SQLite test under -race spends much of its time in the driver. Running the rooms
# suite in one process also makes parallel tests contend in the race runtime. Keep the big
# packages that Tier 1 runs without -race distinct from this scheduling decision.
LARGE = {"./internal/assistant": 16, "./internal/hub": 8, "./internal/node": 6, "./internal/devices": 3,
         "./internal/extmgr": 3, "./internal/voice": 6, "./internal/db": 8, "./internal/db/managerstore": 8,
         "./internal/transcript": 3}
PACKAGES = {"./internal/assistant/rooms": 12, **LARGE}
# Start long unsplit binaries alongside the split packages. In directory order the source scan in
# tzguard starts nearly last, leaving most of the -p slots idle while it finishes under -race.
LONGEST = (*PACKAGES, "./internal/manager", "./internal/proto", "./internal/connector/github",
           "./internal/extension", "./internal/remoteimage", "./internal/tzguard", "./internal/supervise",
           "./internal/rpc")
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
