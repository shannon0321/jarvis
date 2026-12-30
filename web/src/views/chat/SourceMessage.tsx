import { Suspense, useState } from "react";
import { t } from "../../i18n";
import { messageOrigin, sourceContent, sourceLabel } from "../../lib/message-source";
import { directly } from "../../lib/handoff";
import { href, onLinkClick, type Route } from "../../lib/router";
import { lazyPage } from "../../lib/lazy-page";
import { useStore } from "../../lib/store";
import { isSupervisionWake, parseUserText } from "../../lib/turn-input";
import type { Segment, UserMessage } from "../../lib/timeline-types";
import type { WorkGroupNode } from "../../lib/work-groups";
import { cx } from "../../ui/atoms";
import { Disclosure, DisclosurePanel, DisclosureTrigger } from "../../ui/Disclosure";
import { Chevron } from "../../ui/icons/IconTurn";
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
  const session = useStore((s) => provenance.transport === "relay" && source.conversation_id
    ? resolveA2ASession(s, source.machine_id, source.conversation_id).session : undefined);
  const sourceMachine = source.machine_id || session?.machine_id;
  const sourceSession = session?.session_id || source.conversation_id;
  const origin: Extract<Route, { name: "session" }> | undefined = provenance.transport === "relay" && sourceMachine && sourceSession &&
    (sourceMachine !== mid || sourceSession !== sid)
    ? { name: "session", mid: sourceMachine, sid: sourceSession } : undefined;
  const [open, setOpen] = useExpanded(`${scope}source:${msg.id}`);
  const [measuredLong, setMeasuredLong] = useState(false);
  const full = useFullText(msg.injected ? undefined : msg.rawInput?.find((item) => item.kind === "text" && item.full_size), mid, sid);
  const scheduled = provenance.kind === "schedule";
  const { text, contexts, notice, preview } = sourceContent(full.text ? parseUserText(full.text, source) : msg);
  const long = !notice && (measuredLong || text.length > 180 || text.split("\n").length > 3);
  useReveal(scope, [msg.id], () => {
    if (open) return;
    setOpen(true);
    return () => setOpen(false);
  });
  const label = sourceLabel(source);
  const name = notice ? label : `@${label}`;
  const sender = origin ? (
    <a className={cx("chat-source-label touch-hit inline-flex overflow-visible focus-ring-inset hover:underline", notice && "max-w-1/2")}
      href={href(origin)} onClick={(event) => onLinkClick(event, origin, directly(origin))} title={label}><span className="truncate">{name}</span></a>
  ) : <span className={cx("chat-source-label", notice && "max-w-1/2 shrink-0")} title={label}>{name}</span>;
  return (
    <div className={cx("chat-source", notice && "px-2 py-0")} data-message-source={source.kind} data-source-conversation={source.conversation_id} data-origin-kind={provenance.kind} data-origin-transport={provenance.transport} data-items={[msg.id, ...msg.images.map((item) => item.id)].join(" ")}>
      {notice ? (
        <Disclosure open={open} onOpenChange={setOpen} className="w-full min-w-0">
          <div className="flex items-center gap-2" data-disclosure-anchor>
            {origin && sender}
            <DisclosureTrigger className="flex min-h-11 min-w-0 flex-1 items-center gap-2 rounded-control text-left text-meta text-ink-3 hover:text-ink" aria-label={label}>
              {!origin && sender}
              <span className="min-w-0 flex-1 truncate">{!open && preview}</span>
              <Chevron open={open} from="down" size={14} />
            </DisclosureTrigger>
          </div>
          <DisclosurePanel>
            <div className="chat-source-body pb-2 [overflow-wrap:anywhere]">
              <Markdown text={notice} small lineBreaks untrusted />
            </div>
          </DisclosurePanel>
        </Disclosure>
      ) : (scheduled || !msg.continuedSource) && sender}
      {text && <div className={cx("chat-source-body", long && !open && "chat-source-folded")} data-source-folded={long && !open || undefined} ref={(el) => {
        if (!el || open) return;
        const line = parseFloat(getComputedStyle(el).lineHeight);
        if (line && el.scrollHeight > line * 3.5 && !measuredLong) setMeasuredLong(true);
      }}>
        <Markdown text={keepLineBreaks(text)} mid={mid} small />
      </div>}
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
