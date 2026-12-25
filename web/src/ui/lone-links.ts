// Marks a link that has a line of a reply to itself (`data-lone`): one to an Agent's message is drawn as a card there
// (ReplyLink.tsx). In a list, a quote or a table it stays part of its row.
import type { Element, ElementContent, Root } from "hast";

/** The link that is all of `line`, also with marks around it (`**[…](…)**`). */
function linkOf(line: readonly ElementContent[]): Element | undefined {
  const [only, more] = line.filter((n) => n.type !== "text" || n.value.trim());
  if (more || only?.type !== "element") return;
  return only.tagName === "a" ? only : /^(?:strong|em)$/.test(only.tagName) ? linkOf(only.children) : undefined;
}

/** The rehype plugin. */
export function rehypeLoneLinks() {
  return (tree: Root) => {
    for (const p of tree.children) {
      if (p.type !== "element" || p.tagName !== "p") continue;
      const lines: ElementContent[][] = [[]];
      for (const n of p.children) {
        if (n.type === "element" && n.tagName === "br") lines.push([]);
        else lines.at(-1)!.push(n);
      }
      for (const link of lines.map(linkOf)) if (link) link.properties = { ...link.properties, dataLone: true };
    }
  };
}
