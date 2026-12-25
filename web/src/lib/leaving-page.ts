// Nothing that leaves the page by hand, copied or dragged, carries this browser's device token. File links and pictures
// have it in their address (an <img> cannot send a header), and a browser hands addresses on as they are.
import { BASE, isPagePath } from "./base";
import { getToken } from "./credentials";

/** A reply's Markdown with this hub's address in front of the pages it links to by their path alone: a path means nothing
 *  elsewhere. */
export const withAddress = (md: string): string =>
  md.replace(/(\]\()(\/[^)\s]+)(?=\))/g, (link, open: string, path: string) => isPagePath(path) ? open + location.origin + BASE + path : link);

/** `text`, an address or HTML, without this browser's token. The rest of an address stays, so it still names the file;
 *  another site's own `token` is not ours to take. */
export function withoutToken(text: string): string {
  const token = encodeURIComponent(getToken());
  return token ? ["&amp;token=", "&token=", "?token=", ""].reduce((rest, lead) => rest.replaceAll(lead + token, ""), text) : text;
}

/** What `range` holds, inside what a browser copies around it: the link its words are in, or the list or table its rows
 *  are of. */
function selected(range: Range): Node {
  let part: Node = range.cloneContents();
  const within = (outer: Element) => {
    const copy = outer.cloneNode(false);
    copy.appendChild(part);
    part = copy;
  };
  const at = range.commonAncestorContainer;
  let outer = at instanceof Element ? at : at.parentElement;
  const link = outer?.closest("a[href]");
  if (link) within(link);
  else for (; outer?.matches("ul, ol, table, thead, tbody, tr"); outer = outer.parentElement) within(outer);
  return part;
}

/** The page's `copy` listener. Only a selection with the token in it is written here; every other copy, and one from a
 *  field, stays the browser's own. */
export function copyWithoutToken(e: ClipboardEvent) {
  const selection = window.getSelection();
  if (e.defaultPrevented || !e.clipboardData || !selection || selection.isCollapsed) return;
  if (e.target instanceof Element && e.target.closest("input, textarea")) return;
  const copy = document.createElement("div");
  for (let i = 0; i < selection.rangeCount; i++) copy.append(selected(selection.getRangeAt(i)));
  if (withoutToken(copy.innerHTML) === copy.innerHTML) return;
  // whole, as a browser copies them: a link inside the app means nothing elsewhere without its host
  for (const link of copy.querySelectorAll<HTMLAnchorElement>("a[href]")) link.setAttribute("href", link.href);
  e.clipboardData.setData("text/html", withoutToken(copy.innerHTML));
  e.clipboardData.setData("text/plain", withoutToken(selection.toString()));
  e.preventDefault();
}

/** The page's `dragstart` listener: the same for a link, a picture or a selection dragged out, or into the message box. */
export function dragWithoutToken({ dataTransfer }: DragEvent) {
  for (const type of dataTransfer?.types ?? []) {
    const value = dataTransfer!.getData(type), clean = withoutToken(value);
    if (clean !== value) dataTransfer!.setData(type, clean);
  }
}
