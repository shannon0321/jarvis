import { Suspense, useState } from "react";
import { t } from "../../i18n";
import { isRelayContext, messageOrigin, sourceLabel } from "../../lib/message-source";
import { directly } from "../../lib/handoff";
import { inlineMentionAt } from "../../lib/inline-mentions";
import { href, onLinkClick, type Route } from "../../lib/router";
import { lazyPage } from "../../lib/lazy-page";
import { useStore } from "../../lib/store";
import { isSupervisionWake, parseUserText } from "../../lib/turn-input";
import type { Segment, UserMessage } from "../../lib/timeline-types";
import type { WorkGroupNode } from "../../lib/work-groups";
import { cx } from "../../ui/atoms";
import { Markdown } from "../../ui/Markdown";
import { useChatContext } from "./chat-context";
import { useExpanded } from "./expanded";
import { useFullText } from "./FullText";
import { keepLineBreaks } from "./Messages";
import { useReveal } from "./search-reveal";
import { AttachedPhotos } from "./AttachedPhotos";
import { FileCards } from "./FileCards";
import { Thumb } from "./Steps";
import { ContextGroup } from "./ContextGroup";
import { HEAD_LINE, HEAD_ROOM, HEAD_TOUCH, HEADING, type WorkProps } from "./WorkGroup";
import { resolveA2ASession } from "../../lib/session-address";

export type SourceProps = { msg: UserMessage; mid: string; sid: string };

// Keep the supervision disclosures off the startup path for chats without them.
const SupervisionReportCard = lazyPage(() => import("./SupervisionReportCard").then((m) => m.default));

/** Relayed words and automatic inputs are sources in one chat, never participants or user bubbles. `work`: the turn's first
 *  stretch, which a report is the head of. */
export function SourceMessage({ segment, work, p, ...props }: SourceProps & { segment?: Segment; work?: WorkGroupNode; p: WorkProps }) {
  if (isSupervisionWake(props.msg)) {
    // the line it will be, still without words
    return <Suspense fallback={<div aria-hidden className={cx(HEAD_LINE, HEAD_ROOM, HEAD_TOUCH)}><span className={HEADING}>&nbsp;</span></div>}><SupervisionReportCard msg={props.msg} segment={segment} work={work} p={p} /></Suspense>;
  }
  return <RelayedSourceMessage {...props} />;
}

function RelayedSourceMessage({ msg, mid, sid }: SourceProps) {
  const { scope } = useChatContext();
  const source = msg.source!;
  const provenance = msg.origin ?? messageOrigin(source, msg.injected);
  const sender = useStore((s) => provenance.transport === "relay" && source.conversation_id
    ? resolveA2ASession(s, source.machine_id, source.conversation_id).session : undefined);
  const sourceMachine = source.machine_id || sender?.machine_id;
  const sourceSession = sender?.session_id || source.conversation_id;
  const origin: Extract<Route, { name: "session" }> | undefined = provenance.transport === "relay" && sourceMachine && sourceSession &&
    (sourceMachine !== mid || sourceSession !== sid)
    ? { name: "session", mid: sourceMachine, sid: sourceSession } : undefined;
  const [open, setOpen] = useExpanded(`${scope}source:${msg.id}`);
  const [measuredLong, setMeasuredLong] = useState(false);
  const full = useFullText(msg.injected ? undefined : msg.rawInput?.find((item) => item.kind === "text" && item.full_size), mid, sid);
  const scheduled = provenance.kind === "schedule";
  const text = msg.injected ? msg.injected.detail || msg.injected.line : full.text ? parseUserText(full.text).text : msg.text;
  const long = measuredLong || text.length > 180 || text.split("\n").length > 3;
  useReveal(scope, [msg.id], () => {
    if (open) return;
    setOpen(true);
    return () => setOpen(false);
  });
  const label = sourceLabel(source);
  const contexts = (full.text ? parseUserText(full.text).contexts : msg.contexts).filter((context) =>
    context.kind !== "message-source" && !isRelayContext(context) && !inlineMentionAt(context, text));
  return (
    <div className="chat-source" data-message-source={msg.source!.kind} data-source-conversation={source.conversation_id} data-origin-kind={provenance.kind} data-origin-transport={provenance.transport} data-items={[msg.id, ...msg.images.map((item) => item.id)].join(" ")}>
      {(scheduled || !msg.continuedSource) && (origin ? (
        <a className="chat-source-label touch-hit inline-flex max-w-full overflow-visible focus-ring-inset hover:underline" href={href(origin)}
          onClick={(event) => onLinkClick(event, origin, directly(origin))} title={label}><span className="truncate">@{label}</span></a>
      ) : <span className="chat-source-label" title={label}>@{label}</span>)}
      <div className={cx("chat-source-body", long && !open && "chat-source-folded")} data-source-folded={long && !open || undefined} ref={(el) => {
        if (!el || open) return;
        const line = parseFloat(getComputedStyle(el).lineHeight);
        if (line && el.scrollHeight > line * 3.5 && !measuredLong) setMeasuredLong(true);
      }}>
        <Markdown text={keepLineBreaks(text)} mid={mid} small />
      </div>
      {long && <button type="button" className="chat-source-toggle" onClick={() => setOpen((value) => !value)} aria-expanded={open}>
        {t(open ? "chat-segmentview.collapse" : "chat-segmentview.expand")}
      </button>}
      {contexts.length > 0 && <ContextGroup contexts={contexts} />}
      {msg.images.length > 0 && <div className="flex flex-wrap gap-1.5">{msg.images.map((image) => <Thumb key={image.id} item={image} mid={mid} sid={sid} />)}</div>}
      {msg.photos && <AttachedPhotos paths={msg.photos} mid={mid} sid={sid} />}
      {msg.files && <FileCards files={msg.files} mid={mid} />}
      {!msg.injected && full.more}
    </div>
  );
}
