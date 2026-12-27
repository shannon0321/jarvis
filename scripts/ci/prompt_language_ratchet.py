"""Keep CJK text out of English prompt templates."""
from pathlib import Path
import re
import sys


SOURCES = (
    Path(__file__).resolve().parents[2] / "server/internal/prompts",
    Path(__file__).resolve().parents[2] / "server/internal/assistant/tooldocs/tool_docs",
)
SOURCE = SOURCES[0]
CJK = re.compile(r"[\u3040-\u30ff\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]")
COMMENT = re.compile(r"{{-?\s*/\*.*?\*/\s*-?}}", re.S)
# Templates whose CJK text is data, not prompt wording: path under SOURCE -> why.
DATA = {
    "inbox/kinds/larkcli.md": "a marker older stored items hold",
}


def scan(root):
    return scan_texts({p.relative_to(root).as_posix(): p.read_text(encoding="utf-8") for p in root.rglob("*.md")})


def scan_texts(texts):
    """The templates with CJK text among those given as {name relative to SOURCE: text}, by directory."""
    counts = {}
    for name, text in sorted(texts.items()):
        if name not in DATA and CJK.search(COMMENT.sub("", text)):
            counts.setdefault(str(Path(name).parent), []).append(name)
    return counts


def main():
    failed = False
    for root in SOURCES:
        if not root.exists():
            continue
        findings = scan(root)
        for names in findings.values():
            for name in names:
                print(f"prompt language: {name} contains CJK text", file=sys.stderr)
                failed = True
    if failed:
        return 1
    print("prompt language: clean")
    return 0


if __name__ == "__main__":
    sys.exit(main())
