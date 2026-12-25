// A link to an Agent's own words (`/s/<machine>/<session>?at=<item>`): how Main sends the owner to a long reply instead of
// telling it again. Alone on its line it is a card of the receipt family (DESIGN_SYSTEM.md 3.2); among other words it
// is a link like every other (styles.css `text-link`). lib/links.ts opens it, as every link.
import type { ReactNode } from "react";
import { t } from "../i18n";
import { useAgentTitle } from "../lib/agent-title";
import { clickLink, linkHref } from "../lib/links";
import { useLinkManager } from "../lib/manager-choice";
import { decodeURIComponentSafe } from "../lib/uri";
import { Icon } from "./icons";

const CARD = "my-1 inline-flex max-w-full items-center gap-2 rounded-card bg-surface px-3 py-2 align-top text-card-title leading-snug font-medium no-underline! shadow-card transition-colors duration-(--dur-touch) hover:bg-hover [@media(pointer:coarse)]:min-h-11";

export function ReplyLink({ href, mid, sid, words, lone, children }: {
  href: string; mid: string; sid: string; /** What the link says, as plain text. */ words: string; lone: boolean; children?: ReactNode;
}) {
  const agent = useAgentTitle(mid, sid);
  const manager = useLinkManager();
  // words that only repeat the address (a bare link, an id) say nothing to a person
  const named = words && ![href, decodeURIComponentSafe(href)].some((address) => address.includes(words));
  const label = named ? children : agent ?? t("ui-markdown.reply_unnamed");
  return (
    <a
      href={linkHref(href)}
      target="_blank"
      rel="noreferrer noopener"
      title={agent && t("ui-markdown.reply_open", { agent })}
      data-reply-link={lone ? "card" : "words"}
      onClick={(e) => clickLink(e, href, undefined, manager)}
      className={lone ? CARD : undefined}
    >
      {lone ? (
        <>
          <Icon name="agent" size={15} className="shrink-0 text-ink-3" />
          <span className="min-w-0">{label}</span>
          <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
        </>
      ) : label}
    </a>
  );
}
