// A <br> written in Markdown (a table cell's line break, mostly) as a real line break. The web renders no raw HTML:
// react-markdown shows an html node as its text (or drops it, with skipHtml), so a reply's `L1 <br> (Serving)` in a
// table cell read "<br>". Only a tag that is exactly <br>, <br/> or <br /> (any case, no attribute) becomes mdast's
// break; every other tag, a <br> with an attribute included, stays html and shows as escaped text. Code spans and
// fenced or indented code are code nodes, never html, so a <br> in them stays as written.

interface MdNode {
  type: string;
  value?: string;
  children?: MdNode[];
}

/** One <br> tag and nothing else: no attribute, any case, closed with a slash or not. */
const BR_TAG = /^<br\s*\/?>$/i;
/** An HTML block holding only <br> tags (a line of them after a blank line). */
const BR_ONLY = /^(?:\s*<br\s*\/?>)+\s*$/i;
const BR_EACH = /<br\s*\/?>/gi;

// Where an HTML block can sit (its siblings are blocks); anywhere else an html node is a tag inside a line.
const FLOW = new Set(["root", "blockquote", "listItem", "footnoteDefinition"]);

export default function remarkHtmlBreaks() {
  const walk = (node: MdNode) => {
    const children = node.children;
    if (!children) return;
    const flow = FLOW.has(node.type);
    for (let i = 0; i < children.length; i++) {
      const c = children[i]!;
      if (c.type !== "html") {
        walk(c);
        continue;
      }
      const value = c.value ?? "";
      if (flow) {
        // a line of nothing but <br>: an empty line, as a paragraph of breaks
        if (BR_ONLY.test(value)) children[i] = { type: "paragraph", children: value.match(BR_EACH)!.map(() => ({ type: "break" })) };
        continue;
      }
      if (!BR_TAG.test(value)) continue;
      children[i] = { type: "break" };
      // A <br> that ends its written line is that line's break: the line ending after it is not another one (a
      // reply's lines are breaks of their own, reply-breaks.ts; elsewhere it is a space the break already ends).
      const next = children[i + 1];
      if (next?.type === "text" && next.value) next.value = next.value.replace(/^[ \t]*\r?\n/, "");
    }
  };
  return (tree: MdNode) => walk(tree);
}
