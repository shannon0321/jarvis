"""Enforce CLI-independent channels and user-owned agent launches."""

import argparse
from pathlib import Path
import re
import subprocess
import sys

from fork_point import fork_point


ROOT = Path(__file__).resolve().parents[2]
SOURCES = ("web/src", "server/internal")
EXTENSIONS = {".go", ".js", ".jsx", ".mjs", ".ts", ".tsx"}
BRANDING = {"web/src/lib/agent-kind.ts", "web/src/ui/AgentMark.tsx"}
IDENTITY = r"\b(?:agent(?:_type|Type)?|engine|cli|harness|launcher|provider(?:Id|ID|Kind)?|source_kind|source_instance_id)\b"
CLI = r"""["'`](?:claude(?:[-_]desktop)?|codex(?:[-_](?:app(?:_server)?|history))?|agy|antigravity|omp|opencode|cursor|pi|grok)["'`]"""
COMPARE = r"\s*(?:===?|!==?|\bis\b)\s*"
CLI_BRANCH = re.compile(
    rf"{IDENTITY}{COMPARE}{CLI}|{CLI}{COMPARE}[^\n;]{{0,60}}{IDENTITY}|"
    rf"\bcase\s+{CLI}|\b(?:isClaude|claudeModes|isAgy|isCodex)\b|"
    rf"\[[^\[\]]{{0,200}}{CLI}[^\[\]]{{0,200}}\]\s*\.\s*includes\(\s*[^)\n;]{{0,80}}{IDENTITY}",
    re.IGNORECASE,
)
FAMILIES = r"(?:gpt|gemini|claude[-_.](?:opus|sonnet|haiku)|(?:opus|sonnet|haiku)[-_.][0-9]|deepseek|qwen|llama|grok|doubao|dola[-_.]seed|kimi|mistral|o[134])"
MODEL = re.compile(
    rf"""(?:["'`/])[^"'`/\n]{{0,45}}(?<![\w.-]){FAMILIES}(?:[-_.][a-z0-9]|\b)[^"'`/\n]{{0,80}}(?:["'`/])""",
    re.IGNORECASE,
)
GO_CLI_CASE = re.compile(rf"^\s*case\s+{CLI}(?:\s*,\s*{CLI})*\s*:\s*$", re.IGNORECASE)
# Any choice made by the name of a CLI that Persona drives, whatever holds it: a comparison, a case, a list it is in.
NAMED = (r"""(?:["'`](?:claude(?:[-_]desktop)?|codex(?:[-_](?:app(?:_server)?|history))?|agy|antigravity)["'`]"""
         r"|\b(?:\w+\.)?(?:claude|codex|codexApp|agy)(?:Agent|Source|Kind|Launcher|RuntimeID)\b)")
CHOICE = re.compile(
    rf"[=!]==?\s*{NAMED}|{NAMED}\s*[=!]=|\bcase\s[^:\n]*?{NAMED}[^:\n]*:|"
    rf"\[[^\[\]]{{0,200}}{NAMED}[^\[\]]{{0,200}}\]\s*\.\s*includes\(|slices\.Contains\(\s*\[\]string\{{[^}}]*{NAMED}"
)
# Where a CLI's name is the point: the table of the CLIs and each one's own adapter.
OWN = re.compile(r"server/internal/(?:harnesspolicy|node/harness/(?:agy|claude|codex))/")
HUNK = re.compile(r"^@@ [^ ]+ \+(\d+)(?:,(\d+))? @@")
TEST = re.compile(r"(?:_test\.go|\.(?:test|spec|conformance)\.[^.]+)$")
GO_FUNCTION = re.compile(r"^func\s+", re.MULTILINE)
SUPERVISION = re.compile(r"supervis|\b(?:roleLeader|ManagedRole\w*|leaderTier)\b", re.IGNORECASE)

AGENT_EXECUTABLE = r"(?:claude|codex|agy|antigravity)(?:\.exe|\.cmd)?"
AGENT_LITERAL = rf"""["'`](?:[^"'`\n]*[/\\])?{AGENT_EXECUTABLE}["'`]"""
DIRECT_AGENT_EXEC = re.compile(
    rf"\b(?:exec|osproc)\.Command(?:Context\(\s*[^,]+,|\()\s*{AGENT_LITERAL}|"
    rf"\b(?:spawn(?:Sync)?|execFile(?:Sync)?)\(\s*{AGENT_LITERAL}",
    re.IGNORECASE,
)
SHELL_AGENT_BYPASS = re.compile(rf"\bcommand\s+{AGENT_EXECUTABLE}\b")
UNATTENDED_AGENT_ACTIVITY = re.compile(
    r"\b(?:cachewarm|startCacheWarm|assistantCachePool|cacheProxyBase|assistantWarm|modelRecoveryLoop|"
    r"keepProbesFresh|startWarmPool|idleCompactBeforeInput|compactIdleMain|"
    r"pollCodexUsage|pollClaudeUsage|runScheduledLimitRetry)\b"
)


def production(path):
    return (Path(path).suffix in EXTENSIONS and not TEST.search(path)
            and not set(Path(path).parts) & {"testdata", "__tests__", "test-support", "node_modules", "dist", "webdist"})


def findings(path, source, changed):
    shared = (
        path.startswith(("web/src/", "server/internal/hub/"))
        or re.fullmatch(r"server/internal/node/[^/]+\.go", path)
    ) and path not in BRANDING
    if shared:
        for match in CLI_BRANCH.finditer(source):
            start = source.count("\n", 0, match.start()) + 1
            end = start + match[0].count("\n")
            if changed.intersection(range(start, end + 1)):
                yield start, "CLI identity chooses channel behavior"
    if path.startswith("server/internal/assistant/"):
        functions = [match.start() for match in GO_FUNCTION.finditer(source)]
        for begin, end in zip(functions, functions[1:] + [len(source)]):
            body = source[begin:end]
            if not SUPERVISION.search(body):
                continue
            for match in CLI_BRANCH.finditer(body):
                start = source.count("\n", 0, begin + match.start()) + 1
                end_line = start + match[0].count("\n")
                if changed.intersection(range(start, end_line + 1)):
                    yield start, "CLI identity chooses supervisor behavior"
    for line, text in enumerate(source.splitlines(), 1):
        if line in changed and not text.lstrip().startswith(("//", "*")) and MODEL.search(text) and not GO_CLI_CASE.fullmatch(text):
            yield line, "hard-coded model family literal"


def agent_launch_findings(path, source):
    if path.startswith("server/internal/cachewarm/"):
        yield 1, "prompt-cache proxy is forbidden"
    if not path.startswith(("server/internal/node/", "server/internal/assistant/")):
        return
    # Keep offsets stable for multi-line calls while excluding source comments.
    code = "\n".join("" if line.lstrip().startswith(("//", "*")) else line for line in source.splitlines())
    for pattern, message in (
        (DIRECT_AGENT_EXEC, "agent executable bypasses the user launcher"),
        (SHELL_AGENT_BYPASS, "shell bypasses the user launcher"),
        (UNATTENDED_AGENT_ACTIVITY, "unattended agent activity is forbidden"),
    ):
        for match in pattern.finditer(code):
            yield code.count("\n", 0, match.start()) + 1, message


def choices(path, source):
    """How many places in a shared source choose by a CLI's name, comments left out."""
    if path in BRANDING or OWN.match(path):
        return 0
    return len(CHOICE.findall("\n".join(line for line in source.splitlines()
                                        if not line.lstrip().startswith(("//", "*", "/*")))))


def grown(before, now):
    """What to say when {path: choices} sums to more than before: the files that have more; None when it does not."""
    more = sum(now.values()) - sum(before.values())
    if more <= 0:
        return None
    files = ", ".join(f"{path} {now[path] - before.get(path, 0):+d}" for path in sorted(now) if now[path] > before.get(path, 0))
    return (f"{more} more places choose by a CLI's name than at the fork point ({files}). The number only falls: ask what the "
            "launcher or the session declares (AGENTS/06-wire-contracts-and-extensions.md)")


def git(*args):
    return subprocess.check_output(["git", "-C", ROOT, *args], text=True)


TOKEN = re.compile(r"""\w+|"[^"\n]*"|'[^'\n]*'|`[^`\n]*`|\S""")


def only_removes(added, removed):
    """Whether added is one of the lines it replaced with parts taken out: an edit that only takes something away,
    such as a CLI from a list, makes no new choice by a name."""
    new = TOKEN.findall(added)
    for old in removed:
        rest = iter(TOKEN.findall(old))
        if all(token in rest for token in new):
            return True
    return False


def changed_lines(base):
    """The new or rewritten lines of each production source since base; a line only_removes() leaves as it was."""
    files = {}
    path, removed, number = None, [], 0
    for line in git("diff", "--no-renames", "--unified=0", base, "--", *SOURCES).splitlines():
        if line.startswith("+++ b/"):
            path = line[6:]
        elif match := HUNK.match(line):
            removed, number = [], int(match[1])
        elif not path or not production(path):
            continue
        elif line.startswith("-") and not line.startswith("--- "):
            removed.append(line[1:])
        elif line.startswith("+"):
            if not only_removes(line[1:], removed):
                files.setdefault(path, set()).add(number)
            number += 1
    for path in git("ls-files", "--others", "--exclude-standard", "--", *SOURCES).splitlines():
        if production(path):
            files[path] = set(range(1, len((ROOT / path).read_text().splitlines()) + 1))
    return files


def at(commit, paths):
    """{path: source} of the paths that commit has."""
    reply = subprocess.run(["git", "-C", ROOT, "cat-file", "--batch"], capture_output=True, check=True,
                           input="".join(f"{commit}:{path}\n" for path in paths).encode()).stdout
    found, start = {}, 0
    for path in paths:
        end = reply.index(b"\n", start)
        head, start = reply[start:end].split(), end + 1
        if head[-1] != b"missing":
            found[path], start = reply[start:start + int(head[2])].decode(), start + int(head[2]) + 1
    return found


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", default="refs/heads/main")
    base = fork_point(ROOT, parser.parse_args().base)
    errors = []
    for path, lines in changed_lines(base).items():
        if (ROOT / path).is_file():
            errors.extend(f"{path}:{line}: {message}" for line, message in findings(path, (ROOT / path).read_text(), lines))
    touched = [path for path in git("diff", "--no-renames", "--name-only", base, "--", *SOURCES).splitlines()
               + git("ls-files", "--others", "--exclude-standard", "--", *SOURCES).splitlines() if production(path)]
    now = {path: (ROOT / path).read_text() for path in touched if (ROOT / path).is_file()}
    message = grown(*({path: choices(path, text) for path, text in side.items()} for side in (at(base, touched), now)))
    if message:
        errors.append(message)
    # Scan complete production sources so deleted features cannot remain dormant behind a switch.
    paths = git("ls-files", "--cached", "--others", "--exclude-standard", "--", *SOURCES).splitlines()
    for path in sorted(set(paths)):
        if production(path) and (ROOT / path).is_file():
            errors.extend(f"{path}:{line}: {message}" for line, message in
                          agent_launch_findings(path, (ROOT / path).read_text()))
    if errors:
        print("\n".join(errors), file=sys.stderr)
        return 1
    print("standard CLI channels and user launchers: clean")
    return 0


if __name__ == "__main__":
    sys.exit(main())
