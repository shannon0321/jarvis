// What waits in a composer to go with the next message, as <persona-context>: one chip each above the input, × to drop it. An Agent is its row in the
// left column in small; of a page it is the passage, or its title for a whole one; a workspace, a repository, a skill, a file and a task by their
// names. A forwarded message is a card of its own (views/chat/ForwardCard.tsx ForwardBars), not a chip.
import { WHOLE, type ContextRef } from "../../lib/links";
import { roomOf } from "../../lib/room-mention";
import { taskOf } from "../../lib/turn-input";
import { EASE } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { t } from "../../i18n";
import { agentOf, AgentWord } from "./AgentRef";
import { RoomRef } from "./RoomRef";

const ICONS: Record<ContextRef["kind"], IconName> = { context: "quote", forward: "quote", edit: "spark", skill: "spark", workspace: "folder", repository: "git", file: "file" };

/** What stands in the chip and its tip. */
function words(r: ContextRef): { /** What its icon does not say. */ kind?: string; label: string; tip: string; icon?: IconName } {
  if (taskOf(r)) return { icon: "todo", label: r.title, tip: r.title };
  if (r.kind === "skill") {
    const label = `${r.title} · ${r.text.split(/\n| · /, 1)[0]}`;
    return { kind: t("link-contextchips.skill"), label, tip: label };
  }
  const whole = r.text === WHOLE, excerpt = r.text.replace(/\s+/g, " ");
  const tip = (kind: string) => `${kind} · ${r.title}\n${whole ? r.url : r.text}`;
  switch (r.kind) {
    case "file": return { kind: t("link-contextchips.file"), label: r.title || r.text, tip: tip(t("link-contextchips.file")) };
    case "workspace": return { kind: t("link-contextchips.workspace"), label: r.title, tip: tip(t("link-contextchips.workspace")) };
    case "repository": return { kind: t("link-contextchips.repository"), label: r.title, tip: tip(t("link-contextchips.repository")) };
  }
  const edit = r.kind === "edit";
  return { kind: edit ? t("link-contextchips.edit") : undefined, label: whole ? r.title || r.url : t("link-contextchips.quoted", { text: excerpt }), tip: tip(t(edit ? "link-contextchips.edit_title" : "link-contextchips.quote")) };
}

export function ContextChipList({ refs, onRemove }: { refs: ContextRef[]; onRemove: (id: string) => void }) {
  if (!refs.length) return null;
  return (
    <div className="flex flex-wrap gap-1.5 px-0.5 pt-0.5" aria-label={t("link-contextchips.label")}>
      {refs.map((r) => {
        const room = roomOf(r), agent = agentOf(r), { kind, label, tip, icon = ICONS[r.kind] } = words(r), tall = r.kind === "skill" || r.kind === "file";
        return (
          <span
            key={r.id}
            title={room ? undefined : agent ? r.title : tip}
            data-context-agent={agent && `${agent.mid}/${agent.sid}`}
            className={`flex ${tall ? "h-8 max-w-full pointer-coarse:min-h-11" : "h-7 max-w-[280px]"} min-w-0 items-center gap-1.5 rounded-full bg-accent-tint pr-1 pl-2.5 ${agent ? "text-meta" : "text-label"} text-ink`}
            style={agent ? undefined : { animation: `pop-in 180ms ${EASE} both` }}
          >
            {room ? <RoomRef url={r.url} title={r.title} /> : agent ? <AgentWord {...agent} title={r.title} /> : <>
              <Icon name={icon} size={12} className="shrink-0 text-ink-3" />
              {kind && <span className="shrink-0 text-submeta font-semibold text-ink-3">{kind}</span>}
              <span className="min-w-0 truncate">{label}</span>
            </>}
            <button
              type="button"
              aria-label={t("link-contextchips.remove_label")}
              title={t("link-contextchips.remove")}
              onClick={() => onRemove(r.id)}
              className={`touch-hit flex ${tall ? "size-7 pointer-coarse:size-11" : "size-5"} shrink-0 items-center justify-center rounded-full text-ink-3 focus-ring-inset transition-colors duration-(--dur-touch) hover:text-ink`}
            >
              <Icon name="x" size={11} />
            </button>
          </span>
        );
      })}
    </div>
  );
}
