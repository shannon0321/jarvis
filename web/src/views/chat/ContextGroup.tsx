import { Suspense, useState } from "react";
import { lazyPage } from "../../lib/lazy-page";
import type { Context } from "../../lib/timeline-types";
import { Collapse, cx } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { t } from "../../i18n";
import { roomOf } from "../../lib/room-mention";
import { RoomRef } from "../link/RoomRef";
import { agentOf, AgentRef } from "../link/AgentRef";

// What a message carries besides what the user wrote. An Agent it is about stands there by its logo and name and leads to it. The rest (picked page
// excerpts, everything a Feishu /agent request hands its agent) is one folded row; open, a list of titles; each title opens to its text.

export const CONTEXT_ICONS: Record<string, IconName> = { instructions: "info", doc: "book", edit: "pencil", skill: "spark", repository: "git", workspace: "folder", file: "file" };
const ContextDetails = lazyPage(() => import("./ContextDetails").then((m) => m.ContextDetails));

export function contextLabel(c: Context): string {
  if (c.kind === "skill") return `${t("link-contextchips.skill")} · ${c.title ?? ""} · ${c.text.split("\n")[0]}`;
  return c.title || c.url || t("chat-contextgroup.quote");
}

export function contextSummary(cs: Context[]): string {
  if (cs.length === 1) return cs[0].kind === "edit" ? t("chat-contextgroup.summary_edit", { label: contextLabel(cs[0]) }) : contextLabel(cs[0]);
  return t("chat-contextgroup.summary_many", { count: cs.length });
}

export function ContextGroup({ contexts }: { contexts: Context[] }) {
  const rest: Context[] = [];
  const links = [];
  for (const [i, c] of contexts.entries()) {
    const to = agentOf(c);
    if (to) links.push(<AgentRef key={i} {...to} title={c.title} url={c.url!} />);
    else if (roomOf(c)) links.push(<RoomRef key={i} title={c.title} url={c.url!} />);
    else rest.push(c);
  }
  return <>
    {links.length > 0 && <div className="flex max-w-full flex-wrap justify-end gap-x-1">{links}</div>}
    {rest.length > 0 && <Folded contexts={rest} />}
  </>;
}

function Folded({ contexts }: { contexts: Context[] }) {
  const [open, setOpen] = useState(false);
  const one = contexts.length === 1;
  return (
    <div className={cx("flex max-w-full flex-col items-end", open && "w-[min(100%,560px)]")}>
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex max-w-full min-w-0 items-center gap-1.5 rounded-control px-2 py-1 text-[12px] whitespace-nowrap text-ink-3 transition-colors duration-100 hover:bg-hover-2 hover:text-ink-2"
      >
        <Icon name={one ? CONTEXT_ICONS[contexts[0].kind] ?? "quote" : "layers"} size={13} className="shrink-0" />
        <span className="min-w-0 truncate">{contextSummary(contexts)}</span>
        <Chevron open={open} from="down" size={13} />
      </button>
      <Collapse open={open} lazy className="w-full">
        <Suspense fallback={null}><ContextDetails contexts={contexts} /></Suspense>
      </Collapse>
    </div>
  );
}
