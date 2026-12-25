import { transcriptProse } from "../../lib/transcript-prose";
import { memo } from "react";
import { t } from "../../i18n";
import { getSession } from "../../lib/store";
import type { Item } from "../../lib/types";
import { Markdown } from "../../ui/Markdown";
import { CardItem } from "../extensions/assistant-card-context";
import { useFullText } from "./FullText";
import { MessageActions } from "./MessageActions";
import { ReplyFiles } from "./FileCards";
import { ReplyPorts } from "./PortChips";

/** An answer's prose at the chat's body size with airy editorial leading (1.72). Important: styles.css's `.prose-j`
 *  (14 / 1.7) is outside Tailwind's layers, so it would win over a plain utility. */
const ANSWER = "[&_.prose-j]:text-[length:var(--chat-body)]! [&_.prose-j]:leading-[1.72]!";

/** What the agent said, without a bubble, the chat's body size (15, 16 on a phone) / 1.6. `fade`: it just came in, its
 *  words fade in once. Still streaming, it has the same right-click / long-press menu (copy what is there so far, quote
 *  it); only a finished turn's last reply has the bar under it (`bar`, #5314).
 *  Memo'd: the chat context changes with every streamed item, so each SegmentView re-renders; a finished answer's
 *  props stay the same and it is skipped (#3024). */
export const Answer = memo(function Answer({ item, streaming, mid, sid, fade, bar, cut, usage, usageMs, ttftMs, entityRefs }: {
  item?: Item;
  streaming?: string;
  mid?: string;
  sid?: string;
  fade?: boolean;
  /** The bar under it (ReplyBar): a finished turn's last reply, never narration in a work summary. */
  bar?: boolean;
  /** Its turn ended in a model error or an interruption right after these words (Segment.cut): cindy's line above them. */
  cut?: boolean;
  /** With `bar`: what its exchange used (lib/turn-usage.ts usageKey, a string so the memo holds), its work time, and streaming TTFT. */
  usage?: string;
  usageMs?: number;
  ttftMs?: number;
  /** Main-chat assistant replies enable inline entity reference links (to-dos, agents, decisions, plans). */
  entityRefs?: boolean;
}) {
  // a long answer the hub cut for the page: its start, and "View full text" under it
  const live = streaming !== undefined;
  const full = useFullText(live ? undefined : item, mid, sid);
  const text = transcriptProse(streaming ?? full.text);
  if (!text) return null;
  const cwd = mid && sid ? getSession(mid, sid)?.cwd : undefined;
  return (
    <MessageActions text={text} ts={item?.ts} itemId={item?.id} bar={bar} usage={bar ? usage : undefined} usageMs={bar ? usageMs : undefined} ttftMs={bar ? ttftMs : undefined}>
      {cut && <p className="mb-1 text-[13px] leading-[1.384615] text-ink-2" data-cut-short>{t("chat-messageactions.cut_short")}</p>}
      <div className={ANSWER} data-answer={live ? "streaming" : true} data-items={item?.id}>
        {/* the cards in it are this item's blocks (views/extensions/AssistantCard.tsx): `<item id>/<n>` */}
        <CardItem.Provider value={item?.id ? { id: item.id, text } : null}>
          <Markdown text={text} mid={mid} cwd={cwd} streaming={live || undefined} fade={fade || undefined} lineBreaks entityRefs={entityRefs || undefined} />
        </CardItem.Provider>
      </div>
      {full.more}
      {!live && mid && sid && <ReplyFiles text={text} mid={mid} cwd={cwd} />}
      {!live && mid && sid && <ReplyPorts text={text} mid={mid} sid={sid} cwd={cwd} />}
    </MessageActions>
  );
});
