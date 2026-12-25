import { PRODUCT } from "./compatibility";
import { isHiddenSystemContext, tagAttrs } from "./hidden-context";
import type { Session } from "./types";

type StoredTitle = Pick<Session, "title" | "title_manual" | "title_source">;
const contextStart = new RegExp(`^<${PRODUCT}-context\\s+(?:kind|title|checkpoint)=`);
const contextHead = new RegExp(`^<${PRODUCT}-context\\b`);
const contextBlock = new RegExp(`^<(${PRODUCT}-context)\\b[^>]*>[\\s\\S]*?</\\1>`);

/** A native thread can be named after a clipped first message with context attachments.
 * Only unwrap the leading transport blocks. The quoted body and hidden model-only blocks are never a display name. */
export function readableSessionTitle(session: StoredTitle): string {
  const title = session.title?.trim() ?? "";
  if (session.title_manual || session.title_source === "manual") return title;
  if (title === "<persona-context kind=") return "";
  if (!contextStart.test(title)) return title;
  let rest = title;
  let contextName = "";
  while (contextStart.test(rest)) {
    const headEnd = rest.indexOf(">");
    const head = headEnd < 0 ? rest : rest.slice(0, headEnd);
    const attrs = tagAttrs(head.replace(contextHead, ""));
    if (!contextName && attrs.title?.trim() && !isHiddenSystemContext(attrs)) {
      contextName = attrs.title.trim();
    }
    const block = contextBlock.exec(rest);
    if (!block) return contextName;
    rest = rest.slice(block[0].length).trimStart();
  }
  return rest.split("\n", 1)[0].trim() || contextName;
}
