// An Agent that a message is about, as its row in the left column has it: its maker's logo and its name. Over the box it was put on it
// stands still (ContextChipList.tsx); under the message that was sent it leads to the Agent. For a task: chat/TaskRef.tsx.
import { sessionAgent } from "../../lib/agent-kind";
import { useAgentTitle } from "../../lib/agent-title";
import { clickLink, linkHref, linkRoute } from "../../lib/links";
import { resolveA2ASession } from "../../lib/session-address";
import { useStore } from "../../lib/store";
import { AgentMark } from "../../ui/AgentMark";
import { Icon } from "../../ui/icons";

/** The Agent that a context is. One that only quotes it has no address, or that of one message. */
export function agentOf(c: { kind: string; url?: string }): { mid: string; sid: string } | undefined {
  const to = c.kind === "context" && c.url ? linkRoute(c.url) : undefined;
  return to?.kind === "session" ? to : undefined;
}

export function AgentWord({ mid, sid, title }: { mid: string; sid: string; /** Its name when it was put there, for one no list has any more. */ title?: string }) {
  const session = useStore((s) => resolveA2ASession(s, mid, sid).session), name = useAgentTitle(mid, sid) || title;
  const { agent, label } = sessionAgent(session ?? { session_id: sid, archived: true });
  return <>
    <AgentMark agent={agent} label={label} size={14} decorative className="text-current" />
    <span className="min-w-0 truncate">{name}</span>
  </>;
}

export function AgentRef({ mid, sid, title, url }: { mid: string; sid: string; title?: string; url: string }) {
  return (
    <a href={linkHref(url)} onClick={(e) => clickLink(e, url)} title={title} data-agent-ref={`${mid}/${sid}`}
      className="touch-hit flex max-w-full min-w-0 items-center gap-1.5 rounded-control px-2 py-1 text-label font-medium whitespace-nowrap text-accent-ink focus-ring-inset transition-colors duration-(--dur-touch) hover:bg-hover-2">
      <AgentWord mid={mid} sid={sid} title={title} />
      <Icon name="chevronRight" size={11} className="shrink-0 text-ink-3" />
    </a>
  );
}
