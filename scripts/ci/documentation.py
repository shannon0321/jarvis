"""Check repository documentation placement and local links from the entry points: AGENTS.md for agents, and the root
documents people read first on the project's page."""

import posixpath
import re
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
ENTRY = "AGENTS.md"
ROOT_DOCS = ("README.md", "SECURITY.md")


def runtime_input(path):
    return (
        path.startswith("server/internal/prompts/")
        and not path.endswith("/README.md")
        or path.startswith("server/internal/assistant/tooldocs/tool_docs/")
        and not path.endswith("/README.md")
        or re.fullmatch(
            r"server/internal/assistantskills/builtin/[^/]+/(?:SKILL\.md|references/.+\.md)", path
        )
    )


def problems(paths, read):
    docs = {p for p in paths if p.lower().endswith(".md") and not runtime_input(p)}
    for path in sorted(docs):
        if path != ENTRY and path not in ROOT_DOCS and not path.startswith("AGENTS/"):
            yield f"{path}: move this document under AGENTS/"
        if path.startswith("AGENTS/plans/"):
            yield f"{path}: keep task plans in the conversation and put lasting rules in the owning guide"
    pending, reached = [ENTRY, *(p for p in ROOT_DOCS if p in docs)], set()
    while pending:
        path = pending.pop()
        if path in reached:
            continue
        reached.add(path)
        for link in re.findall(r"\]\(([^)\s]+)\)", read(path)):
            relative = link.partition("#")[0]
            if not relative or re.match(r"[a-zA-Z][\w+.-]*:|/", relative):
                continue
            target = posixpath.normpath(posixpath.join(posixpath.dirname(path), relative))
            if target in docs:
                pending.append(target)
            elif target not in paths:
                yield f"{path}: missing link target {target}"
    for path in sorted(docs - reached):
        yield f"{path}: add a link from the owning guide or reference index"


if __name__ == "__main__":
    tracked = subprocess.check_output(["git", "ls-files", "-z"], cwd=ROOT, text=True)
    errors = list(problems(set(tracked.split("\0")), lambda p: (ROOT / p).read_text(encoding="utf-8")))
    if errors:
        raise SystemExit("\n".join(errors))
    print("Documentation placement and links: clean")
