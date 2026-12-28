import { useState } from "react";
import { t } from "../../i18n";
import { DECISION_CUSTOM_ACTION, draftReady, selectedPreset, supportsCustom, type CardDraft } from "../../lib/decision-drafts";
import { useComposition } from "../../lib/ime";
import type { DecisionAction, ExternalDecision } from "../../lib/types";
import { Button, cx } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";
import { CardFrame } from "../../ui/CardFrame";
import { useClamped } from "../../ui/use-clamped";
import { useCardTapGuard } from "../chat/card-tap-guard";
import { Choice } from "../chat/Choice";
import { OutgoingWords } from "../people/OutgoingWords";

/** What a decision's card says beside its question: that it is risky. The line over the card names its source and its task. */
const RISK = <div className="mb-1 flex"><span className="inline-flex h-5 items-center rounded-chip bg-red-tint px-1.5 text-label font-medium text-red">{t("decisions.risk_high")}</span></div>;

function DeepLink({ href }: { href?: string }) {
  if (!href) return null;
  return (
    <a href={href} target="_blank" rel="noopener noreferrer" aria-label={t("decisions.open_link")} title={t("decisions.open_link")}
      className="touch-hit flex size-7 shrink-0 items-center justify-center rounded-control text-ink-2 hover:bg-hover hover:text-ink">
      <Icon name="external" size={14} />
    </a>
  );
}

/** What it is about and what hangs on it: two lines, and the rest when asked for. */
function BriefSummary({ text }: { text: string }) {
  const [whole, setWhole] = useState(false);
  const { ref, cut } = useClamped<HTMLSpanElement>(whole, "y", text);
  return <>
    <span ref={ref} className={cx("block", !whole && "line-clamp-2")}>{text}</span>
    {cut && <button type="button" aria-expanded={whole} onClick={() => setWhole(!whole)} className="touch-hit font-medium text-ink-2 hover:text-ink">{t(whole ? "cockpit.show_less" : "decisions.show_all")}</button>}
  </>;
}

interface DecisionQuestionViewProps {
  d: ExternalDecision;
  draft: CardDraft;
  /** The answer is on its way. */
  busy: boolean;
  /** Who sends what is chosen: the click itself (`direct`), the card's own button, or the tray the card stands in (`staged`). */
  mode?: "direct" | "own" | "staged";
  /** Over the message box, where a long summary would take the room of the conversation, and which the card leaves as it is sent. */
  brief?: boolean;
  onEdit: (draft: CardDraft) => void;
  /** `answer`: this one, in place of the draft. */
  onSubmit: (answer?: CardDraft) => void;
  /** `staged`: the owner is through with it, by a choice or ⌘↩ in their own words. */
  onChosen?: () => void;
  /** Takes one that waits no more off the list. */
  onDismiss: () => void;
}

export function DecisionQuestionView({ d, draft, busy, brief, mode = "own", onEdit, onSubmit, onChosen, onDismiss }: DecisionQuestionViewProps) {
  const { card } = d;
  const ime = useComposition();
  const allowCustom = supportsCustom(d);
  const isCustomSelected = allowCustom && draft.selection === DECISION_CUSTOM_ACTION;
  const customIndex = card.actions.length + 1;
  const preset = selectedPreset(d, draft), ready = draftReady(d, draft);
  const locked = busy || Boolean(draft.gone);
  const needsConfirm = Boolean(preset ? preset.confirm : card.actions.some((a) => a.confirm));

  /** A click on it is enough to send it. */
  const goes = (pick: DecisionAction) => mode === "direct" && !pick.confirm && pick.style !== "danger" && card.risk_level !== "high";
  const sends = mode === "own" || mode === "direct" && ready && (!preset || !goes(preset) || Boolean(draft.error));

  const guard = useCardTapGuard(`${d.id}@${d.state_hash}`);

  function toggle(selection: string) {
    const pick = card.actions.find((a) => a.id === selection);
    if (pick && goes(pick)) return onSubmit({ selection, customText: "" });
    // chosen before the question changed, it is chosen again, with the words it had
    const again = draft.selection === selection;
    onEdit(again && draft.stale ? { selection, customText: draft.customText } : { selection: again ? "" : selection, customText: "" });
    if (pick && (!again || draft.stale)) onChosen?.();
  }

  function onKeyDown(e: React.KeyboardEvent<HTMLElement>) {
    if (locked || ime.busy(e.nativeEvent)) return;
    if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
      e.preventDefault();
      if (mode !== "staged") onSubmit();
      else if (ready) onChosen?.();
      return;
    }
    if (e.target instanceof HTMLTextAreaElement || e.metaKey || e.ctrlKey || e.altKey || !/^[1-9]$/.test(e.key)) return;
    const index = Number(e.key);
    const choice = card.actions[index - 1]?.id ?? (allowCustom && index === customIndex ? DECISION_CUSTOM_ACTION : undefined);
    if (choice) {
      e.preventDefault();
      toggle(choice);
    }
  }

  return (
    <CardFrame
      kind="ask"
      as="article"
      rootRef={(el) => { guard.ref.current = el as HTMLDivElement | null; }}
      data={{
        "data-decision": d.id,
        "data-decision-state": d.state,
      }}
      onKeyDown={onKeyDown}
      identity={card.risk_level === "high" && RISK}
      identityTrailing={<DeepLink href={card.deep_link} />}
      title={card.title}
      // a card that releases words shows them in full below, where its summary would say them a second time
      reason={d.message ? undefined : brief && card.summary ? <BriefSummary text={card.summary} /> : card.summary}
      reasonData={{ "data-decision-summary": "" }}
      evidence={card.facts?.length ? (
        <dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5 rounded-chip bg-inset px-2.5 py-1.5 text-label">
          {card.facts.map((f, i) => [
            <dt key={`k${i}`} className="break-words text-ink-3">{f.k}</dt>,
            <dd key={`v${i}`} className="min-w-0 whitespace-pre-wrap break-words text-ink-2 [overflow-wrap:anywhere]">{f.v}</dd>,
          ])}
        </dl>
      ) : undefined}
      evidenceLabel={card.facts?.length ? t("decisions.evidence_toggle", { count: card.facts.length }) : undefined}
      actions={draft.gone ? <Button size="sm" testId="decision-dismiss" onClick={onDismiss}>{t("decisions.dismiss")}</Button>
        : sends && <Button size="sm" tone={preset?.style === "danger" ? "danger" : "primary"} busy={busy && !brief} disabled={locked || !ready} testId="decision-submit" onClick={() => onSubmit()}>
            {needsConfirm ? t("decisions.send_confirm") : t("decisions.send")}
          </Button>}
    >
      {d.message?.text && d.room_id && <OutgoingWords room={d.room_id} text={d.message.text} />}

      {draft.error && <Notice tone="danger" compact role="alert" data-decision-item-error className="mt-2" message={draft.error} details={draft.details} />}

      <div role="group" aria-label={t("decisions.options_label")} className="mt-2 flex min-w-0 flex-col gap-ring max-sm:gap-0.5">
        {card.actions.map((action, i) => {
          const selected = draft.selection === action.id;
          return (
            <Choice
              key={action.id}
              on={selected}
              hint={i + 1}
              label={action.label}
              recommended={card.recommend === action.id}
              danger={action.style === "danger"}
              wrap
              disabled={locked}
              tick
              marker={mode !== "own"}
              testId={`decision-action-${action.id}`}
              data={selected ? { "data-decision-option-selected": "true" } : undefined}
              labelData={{ "data-decision-option-label": "" }}
              onClick={() => toggle(action.id)}
            />
          );
        })}

        {allowCustom && (
          // chosen, it opens into the field: one frame round both, and that is the field's edge too
          <div data-decision-custom-option data-decision-custom-open={isCustomSelected ? "true" : undefined} className={cx("flex min-w-0 flex-col", isCustomSelected && "ck-write")}>
            <Choice
              on={isCustomSelected}
              ariaExpanded={isCustomSelected}
              hint={customIndex}
              label={t("decisions.custom_option")}
              wrap
              disabled={locked}
              tick
              testId="decision-custom-option"
              onClick={() => toggle(DECISION_CUSTOM_ACTION)}
            />
            {isCustomSelected && (
              <textarea
                autoFocus
                rows={2}
                maxLength={500}
                disabled={locked}
                value={draft.customText}
                onChange={(e) => onEdit({ selection: DECISION_CUSTOM_ACTION, customText: e.target.value })}
                {...ime.handlers}
                onBlur={ime.onBlur}
                placeholder={t("decisions.custom_placeholder")}
                aria-label={t("decisions.custom_placeholder")}
                data-testid="decision-custom-input"
                // it grows with the words, whole lines at a time: the room under them is outside what scrolls, so no line is cut at the frame
                className="mb-2 block max-h-[6lh] min-h-[2lh] w-full min-w-0 resize-none bg-transparent pr-2.5 pl-8.5 text-base leading-snug text-ink outline-none field-sizing-content placeholder:text-ink-3 sm:text-meta"
              />
            )}
          </div>
        )}
      </div>
    </CardFrame>
  );
}
