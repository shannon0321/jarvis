#!/usr/bin/env python3
"""What tier1.sh tests: the Go packages, web files and script tests a branch and its working tree change.

    python3 scripts/test/changed_scope.py go-race  [--base REF]  # changed concurrent Go packages: test them with -race
    python3 scripts/test/changed_scope.py go-plain [--base REF]  # the other changed Go packages: test them without
    python3 scripts/test/changed_scope.py web      [--base REF]  # web test files to run; `--all` for the whole suite
    python3 scripts/test/changed_scope.py web-handover [--base REF]  # why this machine should not run those itself
    python3 scripts/test/changed_scope.py scripts  [--base REF]  # `<dir> <module>...` lines of script unittests
    python3 scripts/test/changed_scope.py release-race [--base REF]  # why a release needs -race on every package

The change is everything between the fork point of REF and the working tree: commits, staged, unstaged and untracked
files. REF defaults to the integration base check-fast.sh uses: origin/main, else the local main. A changed file stands
for the package of the nearest directory above it that holds Go files (testdata, embedded templates and migrations count
for their package); server/go.mod and go.sum stand for no package, release-gate.sh covers a dependency change. Go
packages are ./ paths in server/. The large packages in go_partitions.LARGE run without -race here (AGENTS.md: never race a
whole big package for a routine change); release-gate.sh races them.

The web tests are those close to the change, not everything that reaches it (`vitest related` follows every import and
chose a median of 195 files): the tests that import a changed module, the tests of the same name beside it, those that
name a changed file (they read it) or a key of a changed locale file, the whole suite of a state machine the change is
in, and the guards in WEB_SENTINELS. On 51 recent commits this chose a median of 28 files and found 93% of the tests
those commits edited. It does not find all of what a change breaks: release-gate.sh runs the whole suite. More than
TIER1_WEB_LIMIT (100) files, or the whole suite, is left to the build machine on a laptop-class one (machine_limits.py).
"""
import argparse
import os
from pathlib import Path, PurePosixPath
import posixpath
import re
import subprocess
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))  # siblings; -I leaves the script's directory off the path
import go_partitions  # noqa: E402
import machine_limits  # noqa: E402
import race_packages  # noqa: E402

ROOT = Path(__file__).resolve().parents[2]
# Web files every test depends on: a change to one runs the whole suite.
WEB_SHARED = {"package.json", "package-lock.json", "vite.config.ts", "tsconfig.json", "tsconfig.app.json",
              "tsconfig.test.json", "src/i18n/test-setup.ts", "src/test-support/setup.ts", "scripts/installed-deps.mjs"}
WEB_OUTSIDE = ("e2e/", "dist/", "node_modules/", "public/", "vendor/")
# A changed production Go line with one of these (outside comments and strings) is a change to concurrency: the release that holds
# it races every package, not only the concurrent ones (release-gate.sh).
CONCURRENCY = re.compile(r"""(?x)
      (?<![\w.])go\s+[\w(]
    | (?<![\w.])(?:chan(?!\w)|select\s*\{)
    | <- | \.Go\s*\(
    | (?<![\w.])(?:sync|atomic|errgroup|singleflight)\.\w+
    | (?<![\w.])(?:time|context)\.AfterFunc(?!\w)
    | (?<![\w.])signal\.Notify(?!\w)
    | \.(?:Lock|Unlock|RLock|RUnlock|TryLock|Parallel)\(\)
""")
WEB_MODULES = (".ts", ".tsx", ".js", ".jsx", ".mjs", ".json", ".css")


# Run whenever the web app or a shared fixture changes: guards and scenarios a change far from them can break.
WEB_SENTINELS = (
    "scripts/dependency-graph.test.mjs",
    "src/i18n/catalog.test.ts",
    "src/lib/outbox.test.ts",
    "src/lib/store-reconnect.test.ts",
    "src/ui/theme-contrast.test.ts",
    "src/views/chat/chat-history.golden.test.tsx",
    "src/views/chat/sync/sync-scenarios.test.tsx",
    "src/views/chat/useTranscript.cache.test.tsx",
)
# State machines: a change to a module the first pattern matches runs every test the second one matches.
WEB_SUITES = (
    (r"^src/views/chat/sync/", r"^src/views/chat/sync/"),
    (r"^src/lib/outbox", r"^src/lib/outbox[^/]*$"),
    (r"^src/lib/store", r"^src/lib/store[^/]*$"),
    (r"^src/lib/feed", r"^src/lib/feed[^/]*$"),
    (r"^src/(lib/transcript|views/chat/(use)?[Tt]ranscript)", r"/(use)?[Tt]ranscript[^/]*$|^src/views/chat/sync/"),
)
WEB_LIMIT = 100  # test files; TIER1_WEB_LIMIT overrides, 0 for no limit
TEST_FILE = re.compile(r"\.(?:test|spec)\.[cm]?[jt]sx?$")
CODE_EXTENSION = re.compile(r"(?:\.d)?\.[cm]?[jt]sx?$")
UNWALKED = {"node_modules", "dist", "vendor", "public", ".git"}
TYPE_ONLY = re.compile(r"""\bimport\s+type\s[^;"']*?\bfrom\s*["'][^"']+["']""")
# A relative module a test loads for real: import and export-from, import(), require, importActual, and a vi.mock whose
# factory takes the original (a partial mock).
LOADED = re.compile(r"""(?x)
    (?:\bfrom\s*|\bimport\s*\(\s*|\bimport\s+|\brequire\(\s*|\bimportActual(?:<[^()]*>)?\(\s*)
        ["'](\.{1,2}(?:/[^"']*)?)["']
    | \bvi\.mock\(\s*["'](\.{1,2}(?:/[^"']*)?)["']\s*,\s*(?:async\s*)?(?:\(\s*[A-Za-z_]|[A-Za-z_]\w*\s*=>)""")
LOCALE = re.compile(r"^src/i18n/locales/[^/]+/(?!_)([\w-]+)\.json$")


def git(*args):
    return subprocess.run(["git", "-C", str(ROOT), *args], check=True, capture_output=True, text=True).stdout


def default_base():
    """origin/main when the checkout has fetched it, else the local main (as check-fast.sh)."""
    remote = subprocess.run(["git", "-C", str(ROOT), "rev-parse", "--verify", "--quiet",
                             "refs/remotes/origin/main^{commit}"], capture_output=True)
    return "refs/remotes/origin/main" if remote.returncode == 0 else "refs/heads/main"


def changed_files(base):
    """Paths relative to the root that differ between base's fork point and the working tree, untracked included."""
    fork = git("merge-base", base, "HEAD").strip()
    names = git("diff", "--name-only", "--no-renames", "-z", fork).split("\0")
    names += git("ls-files", "--others", "--exclude-standard", "-z").split("\0")
    return sorted({name for name in names if name})


def go_packages(files, server):
    """The ./ package paths of the changed files under server/."""
    found = set()
    for name in files:
        path = PurePosixPath(name)
        if path.parts[:1] != ("server",) or len(path.parts) < 3:
            continue  # outside the module, or a file at its root (go.mod, go.sum, build-tags.txt)
        parts = path.parts[1:-1]
        for i, part in enumerate(parts):
            if part in race_packages.SKIPPED_DIRS or part[:1] in "._":
                parts = parts[:i]
                break
        while parts and not any((Path(server, *parts)).glob("*.go")):
            parts = parts[:-1]
        if parts:
            found.add("./" + "/".join(parts))
    return sorted(found)


def go_split(packages, server):
    """(race, plain): the concurrent packages to race, and the exempt and large ones to test without -race."""
    race, plain = [], []
    for package in packages:
        concurrent = race_packages.classify(Path(server, package)) and go_partitions.partitioned(package) not in go_partitions.LARGE
        (race if concurrent else plain).append(package)
    return race, plain


def concurrency_change(lines):
    """"<file>: <line>" of the first changed Go line that touches concurrency, or "". lines are (file, line) pairs."""
    for name, line in lines:
        # Test concurrency stays in its own binary, classified by race_packages.
        if name.endswith("_test.go"):
            continue
        code = race_packages.strip(line)[0]
        if CONCURRENCY.search(code):
            return "%s: %s" % (name, " ".join(line.split())[:100])
    return ""


def changed_go_lines(base):
    """(file, line) for every Go line of server/ added or removed between base's fork point and the working tree."""
    fork = git("merge-base", base, "HEAD").strip()
    name = ""
    for line in git("diff", "-U0", "--no-renames", "--no-ext-diff", fork, "--", "server/*.go").splitlines():
        if line.startswith("diff --git "):
            name = line.rsplit(" b/", 1)[-1]
        elif line[:1] in ("+", "-") and not line.startswith(("+++", "---")):
            yield name, line[1:]
    for name in git("ls-files", "--others", "--exclude-standard", "-z", "--", "server/*.go").split("\0"):
        if name:
            for line in Path(ROOT, name).read_text(encoding="utf-8", errors="replace").splitlines():
                yield name, line


def release_race(base):
    """Why the release from base needs -race on every package, or "" when the concurrent ones are enough."""
    for name in changed_files(base):
        if name in ("server/go.mod", "server/go.sum"):
            return "%s changed: dependencies may bring their own concurrency" % name
    return concurrency_change(changed_go_lines(base))


def web_files(files, web):
    """The changed web files `vitest related` can trace, or ["--all"] when a file every test depends on changed."""
    found = []
    for name in files:
        if not name.startswith("web/"):
            continue
        relative = name[len("web/"):]
        if relative in WEB_SHARED:
            return ["--all"]
        if not relative.startswith(WEB_OUTSIDE) and relative.endswith(WEB_MODULES) and Path(web, relative).is_file():
            found.append(relative)
    return found


def web_sources(web):
    """Every web/ file that can be a test or a module, as web/ relative paths."""
    found = []
    for directory, subdirectories, names in os.walk(str(web)):
        subdirectories[:] = [name for name in subdirectories if name not in UNWALKED]
        relative = os.path.relpath(directory, str(web))
        for name in names:
            if name.endswith(WEB_MODULES):
                found.append(name if relative == "." else posixpath.join(relative.replace(os.sep, "/"), name))
    return found


def module_keys(path):
    """The names an import of path can resolve to: with and without its code extension, and its directory's for an
    index module."""
    bare = CODE_EXTENSION.sub("", path)
    keys = {path, bare}
    if posixpath.basename(bare) == "index":
        keys.add(posixpath.dirname(bare))
    return keys


def loaded_modules(test, text):
    """The web/ relative names a test file loads by a relative path."""
    directory = posixpath.dirname(test)
    found = set()
    for match in LOADED.finditer(TYPE_ONLY.sub("", text)):
        specifier = (match.group(1) or match.group(2)).split("?")[0]
        target = posixpath.normpath(posixpath.join(directory, specifier))
        found.update((target, CODE_EXTENSION.sub("", target)))
    return found


def names_file(text, path):
    """Whether text holds path's file name as a path or a whole string, as a test that reads the file does."""
    return re.search(r"""["'`/]%s["'`?]""" % re.escape(posixpath.basename(path)), text) is not None


def web_tests(files, web):
    """The web test files to run for the changed files (root relative), sorted, or ["--all"]."""
    web = Path(web)
    if web_files(files, web) == ["--all"]:
        return ["--all"]
    changed = [name[len("web/"):] for name in files
               if name.startswith("web/") and not name[len("web/"):].startswith(("node_modules/", "dist/", "e2e/"))]
    shared = [name for name in files if name.startswith(("spec/", "schema/"))]
    if not changed and not shared:
        return []
    sources = web_sources(web)
    text = {}

    def read(path):
        if path not in text:
            text[path] = Path(web, path).read_text(encoding="utf-8", errors="replace")
        return text[path]

    tests = [path for path in sources if TEST_FILE.search(path)]
    selected = {path for path in changed if path in tests}
    modules = [path for path in changed if not TEST_FILE.search(path)]
    for namespace in [match.group(1) for match in map(LOCALE.match, modules) if match]:
        key = re.compile(r"""["'`]%s\.""" % re.escape(namespace))  # a changed locale file: the tests naming its keys
        selected.update(test for test in tests if key.search(read(test)))
    keys = set().union(*map(module_keys, modules)) if modules else set()
    for test in tests:
        if keys & loaded_modules(test, read(test)):
            selected.add(test)
        elif any(names_file(read(test), path) for path in modules):
            selected.add(test)
    for path in modules:
        stem = CODE_EXTENSION.sub("", path)
        if stem != path:
            selected.update(test for test in tests if test.startswith(stem + "."))
        for changes, suite in WEB_SUITES:
            if re.search(changes, path):
                selected.update(test for test in tests if re.search(suite, test))
    for name in shared:
        path = PurePosixPath(name)
        directory = "/".join(path.parts[:3]) if path.parts[:2] == ("spec", "fixtures") and len(path.parts) > 3 else name
        selected.update(test for test in tests if directory in read(test) or names_file(read(test), name))
    selected.update(path for path in WEB_SENTINELS if path in tests)
    return sorted(selected)


def handover(selection, small, limit):
    """Why a laptop-class machine should leave the selected web tests to the build machine, or ""."""
    if not small or limit <= 0 or not selection:
        return ""
    if selection == ["--all"]:
        return "the change needs the whole web suite"
    if len(selection) > limit:
        return "the change selects %d web test files, more than %d" % (len(selection), limit)
    return ""


def script_tests(files, scripts):
    """`<dir> <module>...` lines: each changed test_*.py, and the test_<name>.py beside each changed <name>.py."""
    by_dir = {}
    for name in files:
        path = PurePosixPath(name)
        if path.parts[:1] != ("scripts",) or len(path.parts) not in (2, 3) or path.suffix != ".py":
            continue
        directory, stem = ("test" if len(path.parts) == 2 else path.parts[1]), path.stem
        module = stem if stem.startswith("test_") else "test_" + stem
        if Path(scripts, directory, module + ".py").is_file():
            by_dir.setdefault(directory, set()).add(module)
    return ["%s %s" % (directory, " ".join(sorted(modules))) for directory, modules in sorted(by_dir.items())]


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("kind", choices=("go-race", "go-plain", "web", "web-handover", "scripts", "release-race"))
    parser.add_argument("--base", help="the integration base (default: origin/main, else main)")
    args = parser.parse_args(argv)
    if args.kind == "release-race":
        reason = release_race(args.base or default_base())
        if reason:
            print(reason)
        return 0
    files = changed_files(args.base or default_base())
    if args.kind.startswith("go-"):
        race, plain = go_split(go_packages(files, ROOT / "server"), ROOT / "server")
        lines = race if args.kind == "go-race" else plain
    elif args.kind == "web":
        lines = web_tests(files, ROOT / "web")
    elif args.kind == "web-handover":
        limit = os.environ.get("TIER1_WEB_LIMIT") or str(WEB_LIMIT)
        if not limit.isdigit():
            print("changed_scope: TIER1_WEB_LIMIT must be a number, not %r" % limit, file=sys.stderr)
            return 2
        small = machine_limits.limits()["small"]
        reason = handover(web_tests(files, ROOT / "web"), small, int(limit))
        lines = [reason] if reason else []
    else:
        lines = script_tests(files, ROOT / "scripts")
    for line in lines:
        print(line)
    return 0


if __name__ == "__main__":
    sys.exit(main())
