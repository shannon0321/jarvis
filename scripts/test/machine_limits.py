#!/usr/bin/env python3
"""How much of this machine a test run may use: web vitest shards and workers per shard, go test -p, and how many
processes a package that go_test_partitioned.py splits runs at once.

    python3 scripts/test/machine_limits.py web-shards|web-workers|go-p|go-jobs|small|overlap-workers

WEB_TEST_SHARDS, WEB_TEST_WORKERS, GO_TEST_P and GO_TEST_JOBS (0: no bound) override. `small` prints 1 on a
laptop-class machine (at most 12 CPUs and 16 GB), where tier1.sh hands a large web selection to the build machine
instead of running it, else 0. web/test-scheduling.ts gives a plain `vitest run` the same worker limit on such a
machine.
"""
import argparse
import os
import sys

import go_partitions

GIB = 1 << 30


def cpu_count():
    """The CPUs this process may use: the affinity mask where the system has one (a pinned run), else all of them."""
    if hasattr(os, "sched_getaffinity"):
        return len(os.sched_getaffinity(0))
    return os.cpu_count() or 1


def memory_bytes():
    """Physical memory, or 0 when the system does not say."""
    try:
        return os.sysconf("SC_PAGE_SIZE") * os.sysconf("SC_PHYS_PAGES")
    except (AttributeError, OSError, ValueError):
        return 0


def is_small(cpus, memory):
    """A laptop-class machine, such as a 10-core, 16 GB Mac mini: memory is what runs out first there."""
    return cpus <= 12 and 0 < memory <= 16 * GIB + GIB // 2


def layout(cpus, memory):
    """(web shards, web workers per shard, go test -p) for a machine."""
    if cpus >= 48 and memory >= 96 * GIB:
        # measured on the 64-core build machine: three shards of 16 workers ran the suite in 78 s, against 139 to
        # 154 s for one process (more workers in one process stop helping: one Vite server transforms every module)
        return 3, 16, 16
    if cpus >= 24 and memory >= 48 * GIB:
        return 2, cpus * 3 // 8, 16
    if is_small(cpus, memory):
        return 1, max(1, min(3, cpus - 1)), 2
    return 1, max(1, min(8, cpus - 1)), 16


def limits(environ=None, cpus=None, memory=None):
    """The layout of this machine with the environment's overrides, as a dict."""
    environ = os.environ if environ is None else environ
    cpus = cpu_count() if cpus is None else cpus
    memory = memory_bytes() if memory is None else memory
    shards, workers, go_p = layout(cpus, memory)
    found = {"web-shards": shards, "web-workers": workers, "go-p": go_p, "go-jobs": 2 if is_small(cpus, memory) else 0}
    for key, name, least in (("web-shards", "WEB_TEST_SHARDS", 1), ("web-workers", "WEB_TEST_WORKERS", 1),
                             ("go-p", "GO_TEST_P", 1), ("go-jobs", "GO_TEST_JOBS", 0)):
        value = environ.get(name, "")
        if value:
            if not value.isdigit() or int(value) < least:
                raise ValueError("%s must be a number of at least %d, not %r" % (name, least, value))
            found[key] = int(value)
    found["small"] = int(is_small(cpus, memory))
    return found


def overlap_workers(cpus, memory, plan):
    """Workers per Web shard beside Go and unittest, or zero for serial suites."""
    if memory < 48 * GIB or cpus < 24:
        return 0
    # Each split package occupies one -p slot but runs several test processes.
    jobs = plan["go-jobs"]
    extra = sum(min(jobs or n, n) - 1 for n in go_partitions.PACKAGES.values())
    # Split binaries peak together at startup, then drop out as partitions finish.
    # Reserve up to a second -p worth of CPUs for them over the whole Web run.
    slots = plan["go-p"]
    go = slots + min(slots, extra)
    available = cpus - go - 1  # one script suite at a time
    return max(0, min(plan["web-workers"], available // plan["web-shards"]))


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("name", choices=("web-shards", "web-workers", "go-p", "go-jobs", "small", "overlap-workers"))
    args = parser.parse_args(argv)
    try:
        plan = limits()
        if args.name == "overlap-workers":
            print(overlap_workers(cpu_count(), memory_bytes(), plan))
        else:
            print(plan[args.name])
    except ValueError as err:
        print("machine_limits: %s" % err, file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main())
