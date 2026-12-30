#!/usr/bin/env python3
"""What tier1.sh tests: the Go packages, web files and script tests a branch and its working tree change.

    python3 scripts/test/changed_scope.py go-race  [--base REF]  # changed concurrent Go packages: test them with -race
    python3 scripts/test/changed_scope.py go-plain [--base REF]  # the other changed Go packages: test them without
    python3 scripts/test/changed_scope.py fast-plan --base REF --plan DIR  # write bounded scope or print full reason
    python3 scripts/test/changed_scope.py web-graph [--base REF]  # Vitest union with the explicit web selection
    python3 scripts/test/changed_scope.py web      [--base REF]  # web test files to run; `--all` for the whole suite
    python3 scripts/test/changed_scope.py web-handover [--base REF]  # why this machine should not run those itself
    python3 scripts/test/changed_scope.py scripts  [--base REF]  # `<dir> <module>...` lines of script unittests
    python3 scripts/test/changed_scope.py release-race [--base REF]  # why a release needs -race on every package

The change is everything between the fork point of REF and the working tree: commits, staged, unstaged and untracked
files. The publisher and Tier 1 walk production imports in reverse at both endpoints. Test imports select
the importing test suite without spreading to its production callers. Only Tier 1 exempts large packages from race.
Web graph selection unions Vitest discovery with the explicit guards, fixtures and state suites in web_tests.
"""
import argparse
from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path, PurePosixPath
import posixpath
import re
import subprocess
import sys
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parent))  # siblings; -I leaves the script's directory off the path
import go_partitions  # noqa: E402
import machine_limits  # noqa: E402
import race_packages  # noqa: E402

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts/deploy"))
import layer_inputs as layers  # noqa: E402

# Web files every test depends on: a change to one runs the whole suite.
WEB_SHARED = {"test-scheduling.ts", "package.json", "package-lock.json", "vite.config.ts", "tsconfig.json", "tsconfig.app.json",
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


def affected_packages(packages, server, files):
    """Return mapped paths, affected packages and all surviving packages for one Go build context."""
    production, tests = defaultdict(set), defaultdict(set)
    owners, mapped, seeds, suites = {}, set(), set(), set()
    for pkg in packages:
        directory = Path(pkg["Dir"])
        if not directory.is_relative_to(server):
            continue
        name = pkg["ImportPath"]
        owner = pkg.get("ForTest") or name.removesuffix(".test")
        variant = owner != name
        relative = directory.relative_to(server).as_posix()

        def imports(keys):
            for key in keys:
                for dep in pkg.get(key, ()):
                    yield pkg.get("ImportMap", {}).get(dep, dep).split(" [")[0]

        for dep in imports(["Imports"]):
            (tests if variant else production)[dep].add(owner)
        if variant:
            continue
        owners[name] = "./" + relative
        for dep in imports(["TestImports", "XTestImports"]):
            tests[dep].add(name)
        prefix = "server/" + relative + "/"
        for key in (*layers.GO_FILES, "TestGoFiles", "XTestGoFiles", "TestEmbedFiles", "XTestEmbedFiles"):
            for source in pkg.get(key, ()):
                path = prefix + source
                if path in files:
                    mapped.add(path)
                    (seeds if key in layers.GO_FILES else suites).add(name)
        for path in files:
            if path.startswith(prefix + "testdata/"):
                mapped.add(path)
                suites.add(name)

    pending = list(seeds)
    while pending:
        name = pending.pop()
        suites.update(tests[name])
        pending.extend(production[name] - seeds)
        seeds.update(production[name])
    return mapped, {owners[p] for p in seeds | suites}, set(owners.values())


# Source-scanning tests have no Go import edge to the packages they inspect.
GO_SOURCE_GUARDS = {"./internal/lazyre", "./internal/tzguard", "./internal/i18n"}


def go_packages(files, base):
    changed = {name for name in files if name.startswith("server/")}
    if not changed:
        return []
    for name in sorted(changed):
        if not (ROOT / name).is_file():
            raise ValueError("deleted server input " + name)
    fork = git("merge-base", base, "HEAD").strip()
    slots = min(machine_limits.limits()["go-p"], machine_limits.cpu_count())

    def graph(job):
        server, race = job
        packages = layers.go_list(server, "-test", *race, "-json", "./...", GOMAXPROCS=str(max(1, slots // 4)))
        return affected_packages(packages, server, changed)

    with layers.go_snapshot(ROOT, fork) as before, ThreadPoolExecutor(max_workers=min(4, slots)) as pool:
        jobs = [(server, flags) for server in (before, ROOT / "server") for flags in ([], ["-race"])]
        graphs = list(pool.map(graph, jobs))
    now = graphs[2:]
    for path in sorted(changed):
        if any(path not in mapped for mapped, _, _ in now):
            raise ValueError("unmapped Go input " + path)
    current = now[1][2]
    affected = set.union(*(selected for _, selected, _ in graphs)) & current
    if not affected or now[0][2] != current:
        raise ValueError("unresolved Go test scope")
    if any(name.endswith(".go") for name in changed):
        affected.update(GO_SOURCE_GUARDS & current)
    return sorted(affected)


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
    yield from go_diff_lines(git("diff", "-U0", "--no-renames", "--no-ext-diff", fork, "--", "server/*.go"))
    for name in git("ls-files", "--others", "--exclude-standard", "-z", "--", "server/*.go").split("\0"):
        if name:
            for line in Path(ROOT, name).read_text(encoding="utf-8", errors="replace").splitlines():
                yield name, line


def go_diff_lines(diff):
    name = ""
    for line in diff.splitlines():
        if line.startswith("diff --git "):
            name = line.rsplit(" b/", 1)[-1]
        elif line[:1] in ("+", "-") and not line.startswith(("+++", "---")):
            yield name, line[1:]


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


PROMPTS = "server/internal/prompts/"


def shared_fixture(name):
    return (name.startswith(("spec/", "schema/")) or (name.startswith("server/") and "/testdata/" in name)
            or (name.startswith(PROMPTS) and name.endswith(".md")))


def web_tests(files, web):
    """The web test files to run for the changed files (root relative), sorted, or ["--all"]."""
    web = Path(web)
    if web_files(files, web) == ["--all"]:
        return ["--all"]
    changed = [name[len("web/"):] for name in files
               if name.startswith("web/") and not name[len("web/"):].startswith(("node_modules/", "dist/", "e2e/"))]
    shared = [name for name in files if shared_fixture(name)]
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
        # Template readers can interpolate both the subdirectory and the file name.
        if name.startswith(PROMPTS):
            directory = PROMPTS
        elif name.startswith("server/"):
            directory = str(path.parent) + "/"
        selected.update(test for test in tests if directory in read(test) or names_file(read(test), name))
    selected.update(path for path in WEB_SENTINELS if path in tests)
    return sorted(selected)


def unbounded_web(name, web):
    relative = name.removeprefix("web/")
    path = web / relative
    if not relative.startswith("src/") or not relative.endswith(WEB_MODULES) or not path.is_file():
        return True
    return bool(CODE_EXTENSION.search(relative) and re.search(
        r"""\bimport\s*\(\s*[^\s"']""", path.read_text()))


def web_graph(files, web, base):
    modules = [name for name in files if name.startswith("web/")]
    if any(unbounded_web(name, web) or SHARED.search(name) for name in modules):
        return ["--all"]
    guards = web_tests(files, web)
    if not modules or guards == ["--all"]:
        return guards
    with tempfile.TemporaryDirectory() as directory:
        report = Path(directory, "tests.json")
        try:
            subprocess.run(["node_modules/.bin/vitest", "list", "--changed=" + base, "--filesOnly",
                            "--json=" + str(report)], cwd=web, check=True, stdout=sys.stderr)
            found = json.loads(report.read_text())
            paths = {(web / item["file"]).resolve(strict=True).relative_to(web.resolve()).as_posix()
                     for item in found}
        except (OSError, ValueError, KeyError, TypeError, subprocess.CalledProcessError) as error:
            print("changed_scope: unresolved Vitest graph:", error, file=sys.stderr)
            return ["--all"]
    if not paths or any(not TEST_FILE.search(path) for path in paths):
        return ["--all"]
    return sorted(paths.union(guards))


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


# The full gate owns unbounded changes, including changes to selection itself.
SHARED = re.compile(r"""(?x)
    ^(schema|spec|sdk|integrations|AGENTS|scripts/(test|hooks|ci|gen|deploy)|web/(scripts|vendor|src/test-support))/
    | ^server/(cmd/(persona-hub|persona-manager|password-wasm)|internal/(
        rpc|db|dbpath|hub[^/]*|manager|managerconf|nodecmd|noderunner|residentlock|
        archguard|depguard|testhome|buildtags|passwordpake|devices/(deployment|rollout)|node/(runnergen|residentrelay|reload)
    ))/
    | ^web/src/lib/(types|compatibility)\.ts$
    | wire|schema|proto|sql|lifecycle|update
    | (?:^|/)(go\.(mod|sum|work)|build-tags\.txt|package(-lock)?\.json|\.nvmrc|tsconfig[^/]*\.json)$
    | (?:^|[/_.-])(handover|handoff|drain|resident|reload|reexec|restart|migrat\w*|upgrade|watchdog|generation)(?:[._/-]|$)
""", re.IGNORECASE)


def full_reason(files, root):
    for name in files:
        # Guides are prose; a Go test reads AGENTS/fixtures and the SDK bundle copies AGENTS/sdk.
        if name == "AGENTS.md" or name.startswith("AGENTS/") and not name.startswith(("AGENTS/fixtures/", "AGENTS/sdk/")):
            continue
        if SHARED.search(name) or name.removeprefix("web/") in WEB_SHARED:
            return "shared or lifecycle input " + name
        if name.startswith("web/"):
            if unbounded_web(name, root / "web"):
                return "unresolved web input " + name
        elif name.startswith("server/") and not (root / name).is_file():
            return "deleted server input " + name
        elif name.startswith("scripts/"):
            if not script_tests([name], root / "scripts") or name in ("scripts/source.py", "scripts/privacy_check.py"):
                return "unbounded script " + name
        elif not name.startswith("server/") and not name.endswith(".md"):
            return "unknown input " + name
    return ""


def fast_plan(files, base, plan):
    # A skipped high-risk commit still needs full verification, even if a later edit reverted it.
    log = ("log", "--full-history", "--diff-merges=first-parent", "--format=", "--no-renames")
    changes = git(*log, "--name-status", "-z", base + "..HEAD").split("\0")
    history = changes[1::2]
    for status, path in zip(changes[::2], history):
        if status == "D" and path.startswith(("server/", "web/", "scripts/")):
            return "deleted input " + path
    reason = full_reason(sorted(set(files).union(history)), ROOT) or release_race(base)
    if not reason and any(p.endswith(".go") for p in history):
        patches = git(*log, "-p", "-U0", base + "..HEAD", "--", "server/*.go")
        reason = concurrency_change(go_diff_lines(patches))
    if reason:
        return reason
    try:
        packages = go_packages(files, base)
    except (ValueError, subprocess.CalledProcessError) as error:
        return str(error)
    if any(p.startswith(("./internal/node", "./internal/link", "./cmd/persona-node", "./cmd/persona-link"))
           for p in packages) or any(re.search(r"_(darwin|linux|arm64|amd64)[_.]", name) for name in files):
        (plan / "platforms").touch()
    (plan / "go").write_text(" ".join(packages))
    (plan / "scripts").write_text("".join(row + "\n" for row in script_tests(files, ROOT / "scripts")))
    if any(name.startswith("web/") or shared_fixture(name) for name in files):
        (plan / "web").touch()
    if any(layers.web_input(name) for name in files):
        (plan / "bundle").touch()
    return ""


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("kind", choices=("fast-plan", "go", "web-graph", "go-race", "go-plain", "web", "web-handover", "scripts", "release-race"))
    parser.add_argument("--base", help="the integration base (default: origin/main, else main)")
    parser.add_argument("--plan", type=Path)
    parser.add_argument("--selection", action="store_true")
    args = parser.parse_args(argv)
    base = args.base or default_base()
    if args.kind == "release-race":
        reason = release_race(base)
        if reason:
            print(reason)
        return 0
    files = changed_files(base)
    if args.kind == "fast-plan":
        reason = fast_plan(files, base, args.plan)
        lines = [reason] if reason else []
    elif args.kind.startswith("go"):
        try:
            race, plain = go_split(go_packages(files, base), ROOT / "server")
        except (ValueError, subprocess.CalledProcessError) as error:
            print(f"changed_scope: {error}, full verification required", file=sys.stderr)
            return 3
        lines = {"go": ["race " + " ".join(race), "plain " + " ".join(plain)],
                 "go-race": race, "go-plain": plain}[args.kind]
    elif args.kind == "web-graph":
        lines = web_graph(files, ROOT / "web", base)
    elif args.kind == "web":
        lines = web_tests(files, ROOT / "web")
    elif args.kind == "web-handover":
        limit = os.environ.get("TIER1_WEB_LIMIT") or str(WEB_LIMIT)
        if not limit.isdigit():
            print("changed_scope: TIER1_WEB_LIMIT must be a number, not %r" % limit, file=sys.stderr)
            return 2
        small = machine_limits.limits()["small"]
        selection = sys.stdin.read().splitlines() if args.selection else web_tests(files, ROOT / "web")
        reason = handover(selection, small, int(limit))
        lines = [reason] if reason else []
    else:
        lines = script_tests(files, ROOT / "scripts")
    for line in lines:
        print(line)
    return 0


if __name__ == "__main__":
    sys.exit(main())
