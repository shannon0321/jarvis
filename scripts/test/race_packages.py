#!/usr/bin/env python3
"""Tell which Go packages of the server module need -race: those whose own code or tests start concurrent work.

    python3 scripts/test/race_packages.py                       # the concurrent packages of server/, one per line
    python3 scripts/test/race_packages.py --exempt              # the packages -race may skip
    python3 scripts/test/race_packages.py -v                    # each concurrent package with its first reason
    python3 scripts/test/race_packages.py ./internal/db ./cmd/x # only among these (./ paths relative to server/)

A package is exempt when none of its .go files, tests included and whatever their build tags, has a go statement, a
channel (`chan`, `<-`, `select`), a sync/atomic, os/signal or golang.org/x/sync import, a time or context AfterFunc,
or an HTTP test server or listener. Such code starts no goroutine and shares nothing through atomics, so a race in its
own tests would need a t.Parallel test and a package variable the code writes; a mutex or sync.Once in it guards
callers elsewhere, whose packages are raced. The rule reads source text with comments and string literals removed, so
every machine gets the same answer. The counts go to stderr.
"""
import argparse
from pathlib import Path
import re
import sys

SERVER = Path(__file__).resolve().parents[2] / "server"
SKIPPED_DIRS = {"testdata", "vendor"}
# One pattern, so a file is read once; the group that matched names the reason.
MARKER = re.compile(r"""(?x)(?<![\w.])(?:
      (?P<go_statement>go\s+[\w(])
    | (?P<channel>chan(?!\w)|select\s*\{)
    | (?P<AfterFunc>(?:time|context)\.AfterFunc(?!\w))
    | (?P<signal_handler>signal\.Notify(?!\w))
    | (?P<server>(?:httptest\.New(?:Unstarted|TLS)?Server|http\.(?:ListenAndServe|Serve)(?:TLS)?|net\.Listen\w*)(?!\w))
    )|(?P<receive_or_send><-)""")
DECLARATION = re.compile(r"^(?:func|type|var|const)\b", re.M)
CONCURRENT_IMPORTS = ("sync/atomic", "os/signal", "golang.org/x/sync/")
# Comments and literals, longest first at each position: a quote inside a comment or another literal is not a literal.
TOKEN = re.compile(r'//[^\n]*|/\*.*?(?:\*/|\Z)|`[^`]*`?|"(?:\\.|[^"\\\n])*"?|\'(?:\\.|[^\'\\\n])*\'?', re.S)
LITERAL = re.compile(r'"#(\d+)"')
IMPORT_BLOCK = re.compile(r"(?<![\w.])import\s*\((.*?)\)", re.S)
IMPORT_LINE = re.compile(r'(?<![\w.])import\s+(?:[\w.]+\s+)?"#(\d+)"')


def strip(source):
    """Go source with comments removed and each string or rune literal replaced by "#<n>"; and the literals."""
    literals = []

    def replace(match):
        token = match.group(0)
        if token.startswith("//"):
            return ""
        if token.startswith("/*"):
            return "\n" if "\n" in token else " "
        literals.append(token[1:-1])
        return '"#%d"' % (len(literals) - 1)

    return TOKEN.sub(replace, source), literals


def imports(code, literals):
    """The import paths of stripped code; they come before its first declaration."""
    header = code[:next((m.start() for m in DECLARATION.finditer(code)), len(code))]
    found = [literals[int(m)] for block in IMPORT_BLOCK.findall(header) for m in LITERAL.findall(block)]
    return found + [literals[int(m)] for m in IMPORT_LINE.findall(header)]


def reason(source):
    """Why one Go file makes its package concurrent, or "" when it does not."""
    code, literals = strip(source)
    for path in imports(code, literals):
        if path in CONCURRENT_IMPORTS or path.startswith(CONCURRENT_IMPORTS[-1]):
            return "import " + path
    match = MARKER.search(code)
    return match.lastgroup.replace("_", " ") if match else ""


def classify(directory):
    """Why a package directory needs -race ("<file>: <reason>"), or "" for an exempt package."""
    for path in sorted(Path(directory).glob("*.go")):
        found = reason(path.read_text(encoding="utf-8", errors="replace"))
        if found:
            return "%s: %s" % (path.name, found)
    return ""


def packages(server=SERVER):
    """Every directory of the module that holds .go files, as ./ paths, sorted."""
    found = set()
    for path in Path(server).rglob("*.go"):
        relative = path.parent.relative_to(server)
        if not any(part in SKIPPED_DIRS or part[:1] in "._" for part in relative.parts):
            found.add("./" + relative.as_posix() if relative.parts else ".")
    return sorted(found)


def normalize(package):
    """A ./ path for a package argument: ./internal/x, internal/x, server/internal/x or ./internal/x/."""
    package = package.strip().rstrip("/")
    package = package[len("./"):] if package.startswith("./") else package
    package = package[len("server/"):] if package.startswith("server/") else package
    return "./" + package if package and package != "." else "."


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--exempt", action="store_true", help="print the packages -race may skip instead")
    parser.add_argument("-v", "--verbose", action="store_true", help="add each concurrent package's first reason")
    parser.add_argument("--server", default=str(SERVER), help="the server module directory")
    parser.add_argument("packages", nargs="*", help="packages to classify (default: every package of the module)")
    args = parser.parse_args(argv)
    server = Path(args.server)
    selected = [normalize(p) for p in args.packages] or packages(server)
    concurrent, exempt = [], []
    for package in dict.fromkeys(selected):
        why = classify(server / package)
        if why:
            concurrent.append("%s\t%s" % (package, why) if args.verbose else package)
        else:
            exempt.append(package)
    for line in exempt if args.exempt else concurrent:
        print(line)
    print("race_packages: %d concurrent, %d exempt from -race, of %d packages"
          % (len(concurrent), len(exempt), len(concurrent) + len(exempt)), file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
