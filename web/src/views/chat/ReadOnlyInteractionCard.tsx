import { t } from "../../i18n";
import { href, onLinkClick, type Route } from "../../lib/router";
import type { Interaction } from "../../lib/types";
import { Markdown } from "../../ui/Markdown";
import { InteractionCardFrame } from "./InteractionCardFrame";

export function ReadOnlyInteractionCard({ ix, kind, hasTerminal }: { ix: Interaction; kind: "plan" | "unsupported"; hasTerminal: boolean }) {
  const plan = kind === "plan";
  const title = t(plan ? "lib-interaction-ask.ix_plan" : "chat-interactions.unsupported_title");
  const hint = t(plan ? "chat-interactions.plan_terminal" : "chat-interactions.unsupported_hint");
  const terminal: Route = { name: "session", mid: ix.machine_id, sid: ix.session_id, view: "term" };
  return (
    <InteractionCardFrame title={title} kicker={t("lib-state-labels.needs_you")} waits footer={null}>
      <div className="flex flex-col gap-2">
        {plan && ix.plan ? <Markdown text={ix.plan} small /> : ix.summary && <p className="whitespace-pre-wrap break-words text-meta text-ink">{ix.summary}</p>}
        <p className="text-meta text-ink-2">{hint}</p>
        {plan && hasTerminal && (
          <a href={href(terminal)} onClick={(event) => onLinkClick(event, terminal)} className="touch-hit self-start text-meta font-medium text-accent-ink hover:underline">
            {t("chat-interactions.screen_open_terminal")}
          </a>
        )}
      </div>
    </InteractionCardFrame>
  );
}
