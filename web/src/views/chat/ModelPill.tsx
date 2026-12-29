// The model opens the model panel and the thinking effort opens the level menu. Under 520 px the launcher
// name gives way, and under 420 px the model uses its short name. A clock marks a choice for the next
// message. The tooltip says what runs until then.
import { memo, type Ref } from "react";
import { t } from "../../i18n";
import { SpeedIcon } from "../../ui/icons/SpeedIcon";
import { speedTitle } from "../../lib/model-speed";
import { agentName } from "../../lib/agent-kind";
import { pillEffort, pillShortName } from "../../lib/model-words";
import { effortTitle } from "../../lib/session-actions";
import type { PillSetup } from "../../lib/session-models";
import type { Session } from "../../lib/types";
import { cx, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { ProviderMark } from "../../ui/model-panel/ProviderMark";
import { BarValue, YIELDS } from "./ComposerBar";
import { useAgentModel, useAssistantModel } from "./conversation-model";
import { UltraMark } from "./Ultracode";

/** The two choices: the model, and its thinking effort. */
export type SetupPart = "model" | "level";

export interface ModelPillProps {
  current: PillSetup;
  /** What the next message runs on, where that is something else. */
  next?: PillSetup;
  /** The model list is read for the first time. */
  loading?: boolean;
  /** Reading the model list failed. */
  failed?: boolean;
  /** No list would name the model, which is not known. */
  unknownModel?: boolean;
  /** Dimmed, takes no clicks. */
  disabled?: boolean;
  /** The choice that is open. */
  open?: SetupPart | null;
  /** Opens a choice at its value, or closes it; without one the value is only there to be read. */
  onModel?: (anchor: HTMLButtonElement) => void;
  onLevel?: (anchor: HTMLButtonElement) => void;
  modelRef?: Ref<HTMLButtonElement>;
  levelRef?: Ref<HTMLButtonElement>;
  /** The workflow mark after the effort (ultracode, Codex's "ultra" effort; #3428). */
  workflow?: { label?: string; title?: string };
}

export function ModelPill({ current, next, loading, failed, unknownModel, disabled, open, onModel, onLevel, modelRef, levelRef, workflow }: ModelPillProps) {
  const shown = next ?? current;
  const unknown = !shown.model;
  const name = shown.model ?? t(loading ? "chat-modelpill.loading" : failed ? "chat-modelpill.failed" : unknownModel ? "chat-modelpill.unknown_model" : "chat-modelpill.default_model");
  const short = pillShortName(name);
  const compact = shown.compactModel ? pillShortName(shown.compactModel) : short;
  // An explicit Agent launcher matches the panel even across engines; a built-in launcher that merely repeats the engine
  // icon (claude/Claude, codex/Codex, agy/Antigravity) says nothing the mark does not.
  const named = shown.launcherName;
  const launcher = named && ![shown.engine, agentName(shown.engine, shown.engineLabel)].some((engine) => engine && engine.toLowerCase() === named.toLowerCase()) ? named : "";
  const words = (setup: PillSetup) => [
    agentName(setup.engine, setup.engineLabel), setup.model ?? name, setup.launcherName || setup.provider, setup.effort && effortTitle(setup.effort), setup.speed && speedTitle(setup.speed),
  ].filter(Boolean).join(" · ");
  const both = next && t("chat-modelpill.current_and_next", { current: words(current), next: words(next) });
  const moves = next && (next.provider !== current.provider || next.model !== current.model);
  const rises = next && next.effort !== current.effort;
  const spoken = [launcher, name, shown.speed && speedTitle(shown.speed)].filter(Boolean).join(" · ");
  const thinking = t("chat-modelpill.effort"), effort = shown.effort && effortTitle(shown.effort);
  return (
    <>
      <BarValue
        data-model-pill={moves ? "pending" : failed ? "failed" : unknown && loading ? "loading" : "ready"}
        label={t(moves ? "chat-modelpill.aria_pending" : "chat-modelpill.aria", { model: spoken })}
        title={both ?? [words(shown), failed && !unknown && t("chat-modelpill.failed")].filter(Boolean).join(" · ")}
        shrinks={cx("min-w-18 @max-[520px]/composer:min-w-12 @max-[340px]/composer:min-w-11", YIELDS)} open={open === "model"} onOpen={onModel && ((e) => onModel(e.currentTarget))} popup="dialog" disabled={disabled} buttonRef={modelRef}
      >
        {moves && <Icon name="clock" size={12} className="shrink-0 text-ink-3" />}
        {/* a name that is known stands still while its list is read, unless nothing can be pressed until then */}
        {loading && (unknown || disabled) && <Spinner size={12} />}
        {/* the list failed: a quiet mark, not a warning; the tooltip says it, the panel says why and retries */}
        {failed && !loading && <Icon name="retry" size={12} className="shrink-0 text-ink-3" />}
        <span aria-hidden data-pill-engine={shown.engine} className="mr-0.5 flex shrink-0 items-center">
          <ProviderMark engine={shown.engine} label={shown.engineLabel} size={14} />
        </span>
        {launcher && <span data-pill-target title={launcher} className="max-w-[160px] min-w-[3ch] shrink truncate text-ink-3 @max-[520px]/composer:hidden">{launcher} ·</span>}
        <span title={name} data-pill-name className={cx("min-w-0 truncate", compact !== short && "@max-[420px]/composer:hidden")}>{short}</span>
        {compact !== short && <span title={name} data-pill-compact className="hidden min-w-0 truncate @max-[420px]/composer:block">{compact}</span>}
        {shown.speed === "fast" && <SpeedIcon />}
        {shown.speed && <span data-pill-speed className="shrink-0 text-submeta text-ink-2">{speedTitle(shown.speed)}</span>}
      </BarValue>
      {(shown.effort || onLevel) && (
        <BarValue
          data-level-pill={rises ? "pending" : "ready"}
          label={effort ? t(rises ? "chat-modelpill.aria_effort_pending" : "chat-modelpill.aria_effort", { effort }) : thinking}
          title={both ?? [thinking, effort].filter(Boolean).join(" · ")}
          open={open === "level"} onOpen={onLevel && ((e) => onLevel(e.currentTarget))} disabled={disabled} buttonRef={levelRef}
        >
          {rises && <Icon name="clock" size={12} className="shrink-0 text-ink-3" />}
          <span data-pill-effort>{shown.effort ? pillEffort(shown.effort) : thinking}</span>
          {workflow && <UltraMark size={12} label={workflow.label} title={workflow.title} />}
        </BarValue>
      )}
    </>
  );
}

/** An Agent's. `away`: its computer is out of reach, so there is nothing to choose. */
export const AgentModelPill = memo(function AgentModelPill({ session, away }: { session: Session; away?: boolean }) {
  const { pill, picker } = useAgentModel(session, away);
  return pill && <><ModelPill {...pill} />{picker}</>;
});

/** A Persona conversation's, and with no `session` what a first message starts with. */
export const AssistantModelPill = memo(function AssistantModelPill({ session, mainStart }: { session?: Session; mainStart?: boolean }) {
  const { pill, picker } = useAssistantModel(session, mainStart);
  return pill && <><ModelPill {...pill} />{picker}</>;
});
