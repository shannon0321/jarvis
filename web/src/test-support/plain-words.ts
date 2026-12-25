// The owner's rule for a page that people read: no id, no address, no path, no variable, and none of the words for how it is
// built. `unplain(text)` is what in a page's text breaks it; a page's test shuts its technical folds and expects nothing.
const PATTERNS: [string, RegExp][] = [
  ["id", /\b(?=[\w.-]*\d)[a-z][a-z0-9]*(?:[-_][a-z0-9.]+)+\b|\b[a-z]+(?:_[a-z0-9]+)+\b|\b[0-9a-f]{8}-[0-9a-f]{4}-/g],
  ["address", /\bhttps?:\/\/\S*|\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b|\blocalhost\b|\b[\w-]+(?:\.[\w-]+)+:\d+\b/g],
  ["path", /(?:^|[\s(（「])~?\/[\w.-]+(?:\/[\w.-]+)*|(?:^|[\s(（「])~\/\S*|\B\.(?:bashrc|zshrc|profile|config|env)\b/g],
  ["variable", /\b[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+\b/g],
  ["word", /启动器|内置|函数|网关|同步|环境变量|令牌|\bPATH\b|\bhub\b|\bAPI\b|\btokens?\b|\blaunchers?\b|\bbuilt-in\b|\bgateways?\b|\bsync(?:ed)?\b|\bfunctions?\b/gi],
];

/** What in `text` a person cannot read, with why; `names`: what somebody called a computer or a task themselves. */
export function unplain(text: string, names: readonly string[] = []): string[] {
  let rest = text;
  for (const name of names) rest = rest.replaceAll(name, " ");
  return PATTERNS.flatMap(([why, pattern]) => [...rest.matchAll(pattern)].map((m) => `${why}: ${m[0].trim()}`));
}

/** The words a page shows, each piece apart: the text of every element, and what a screen reader is told. */
export function shownText(root: Element): string {
  const out: string[] = [];
  const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT);
  for (let n: Node | null = root; n; n = walk.nextNode()) {
    if (n instanceof Element) out.push(...["aria-label", "title", "placeholder", "alt"].map((k) => (n as Element).getAttribute(k) ?? ""));
    else out.push(n.textContent ?? "");
  }
  return out.filter((s) => s.trim()).join("\n");
}
