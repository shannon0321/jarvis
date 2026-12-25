import { useContext, useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { answeredFields, pickedOn, type InteractionDraft } from "../../lib/interaction-drafts";
import { lateOf } from "../../lib/late-question";
import type { Interaction } from "../../lib/types";
import { EASE } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Markdown } from "../../ui/Markdown";
import { SendButton, WriteIn } from "./CardAnswerFields";
import { InteractionCardFrame } from "./InteractionCardFrame";
import { QuestionForm } from "./QuestionForm";
import { useChatCardTapGuard } from "./card-tap-guard";
import { resolve, sendFromTray } from "./interaction-actions";
import { TrayCard } from "./interaction-card-context";
import { useCardKeys } from "./use-card-keys";
import { useDraftSelection, useInteractionDraft } from "./use-interaction-draft";

export function QuestionCard({ ix }: { ix: Interaction }) {
  const qs = ix.questions ?? [], late = lateOf(ix);
  const tray = useContext(TrayCard), staged = tray?.sends === "foot", alone = tray?.sends === "click", direct = alone && qs.length === 1 && !qs[0].multi_select && !late?.final;
  const [draft, update] = useInteractionDraft(ix);
  const qi = Math.max(0, qs.findIndex(({ question }) => question === draft.question));
  // picking on a single-select slides to the next question by itself, a beat later; going anywhere before that (Enter, an
  // arrow, a dot) cancels the slide, or the two would move a question each
  const slide = useRef<number | undefined>(undefined);
  const setQi = (index: number) => {
    clearTimeout(slide.current);
    const question = qs[index]?.question;
    if (question !== undefined) update((previous) => ({ ...previous, question }));
  };
  const picksAt = (i: number) => pickedOn(qs[i], draft);
  const textAt = (i: number) => draft.fields[qs[i].question]?.text ?? "";
  const [busy, setBusy] = useState(false);
  const submitting = useRef(false);
  const q = qs[qi];
  const fieldKey = q?.question ?? "";
  const changeField = (patch: Partial<InteractionDraft["fields"][string]>) =>
    update((previous) => ({
      ...previous,
      fields: { ...previous.fields, [fieldKey]: { ...(previous.fields[fieldKey] ?? { text: "", picked: [] }), ...patch } },
    }));
  const writeIn = useDraftSelection(draft.fields[fieldKey]?.selection, (selection) => changeField({ selection }), fieldKey);
  useEffect(() => () => clearTimeout(slide.current), []);
  const advance = () => setQi(Math.min(qs.length - 1, qi + 1));
  // the owner's own words are the last of the options
  const options = q?.options ?? [], own = late?.fixed ? undefined : options.length + 1;
  // the card's own keys (a hook, so before the early return): digits pick this question's options, Enter is what the
  // send button does, Esc is the card's wherever in it focus sits
  const keys = useCardKeys({
    digit: (n) => {
      if (busy || n > (own ?? options.length)) return false;
      if (n === own) writeIn.ref.current?.focus();
      else toggle(options[n - 1].label);
      return true;
    },
    enter: () => {
      if (busy || (last ? staged || !answers : !answered(qi))) return false;
      if (last) void send();
      else advance();
    },
  });
  // in the tray the digits answer from anywhere on the page (views/cockpit/DecisionDock.tsx), so they are always seen there
  const digits = keys.focused || tray !== null;
  // paging to another question shows a new option set: its answers restart the guard window
  const tapGuard = useChatCardTapGuard(ix, `:q${qi}`);
  if (!q) return null;
  const last = qi === qs.length - 1;
  const answered = (i: number) => (picksAt(i).length) > 0 || Boolean(textAt(i).trim());
  const answers = answeredFields(ix, draft);
  const pages = qs.length > 1 || q.multi_select;
  // in the tray a choice goes by itself, or on to the next question: only words and several ticks wait for the button
  const written = Boolean(textAt(qi).trim()), sends = !tray || (last && !direct ? !staged && Boolean(answers) : written || q.multi_select && answered(qi));

  const fromTray = () => sendFromTray([{ kind: "interaction", id: ix.id, revision: ix.created_at ?? "", interaction: ix }]);
  const send = async () => {
    if (submitting.current || !answers) return;
    submitting.current = true;
    setBusy(true);
    try {
      if (alone) await fromTray();
      else await resolve(ix, { answers });
    } finally {
      submitting.current = false;
      setBusy(false);
    }
  };

  const toggle = (label: string) => {
    if (submitting.current) return;
    const have = picksAt(qi);
    const picked = q.multi_select ? (have.includes(label) ? have.filter((x) => x !== label) : [...have, label]) : staged && have.includes(label) ? [] : [label];
    changeField({ text: "", picked });
    if (direct) {
      submitting.current = true;
      setBusy(true);
      return void fromTray().finally(() => { submitting.current = false; setBusy(false); });
    }
    if (!q.multi_select && !last && picked.length) {
      clearTimeout(slide.current);
      slide.current = window.setTimeout(advance, 380);
    }
    if (last && !q.multi_select && picked.length && qs.every((_, i) => i === qi || answered(i))) tray?.onChosen?.();
  };

  return (
    <InteractionCardFrame
      kicker={q.header || t("chat-interactions.question")}
      waits={!q.header}
      title={q.question}
      titleContent={ix.format === "markdown" ? <Markdown text={q.question} small compact /> : undefined}
      cardKeys={keys}
      tapGuard={tapGuard}
      busy={busy}
      footer={(pages || sends) &&
        <>
          {pages && <span className="flex min-h-7 items-center gap-2">
            {qs.length > 1 && (
              <>
                <button type="button" aria-label={t("chat-interactions.previous_question")} disabled={qi === 0} onClick={() => setQi(qi - 1)} className="touch-hit flex size-6 items-center justify-center rounded-[5px] text-ink-3 enabled:hover:bg-hover disabled:opacity-35">
                  <Icon name="chevronLeft" size={14} />
                </button>
                <span className="flex items-center gap-1">
                  {qs.map((_, i) => (
                    <button
                      key={i}
                      type="button"
                      aria-label={t("chat-interactions.question_n", { n: i + 1 })}
                      onClick={() => setQi(i)}
                      className="rounded-full transition-[width,height,border-width,border-color,background-color] duration-(--dur-state)"
                      style={i === qi ? { width: 9, height: 9, border: "2.5px solid var(--ink)" } : answered(i) ? { width: 7, height: 7, background: "var(--ink-3)" } : { width: 7, height: 7, border: "1.5px solid var(--ink-3)" }}
                    />
                  ))}
                </span>
                <button type="button" aria-label={t("chat-interactions.next_question")} disabled={last} onClick={() => setQi(qi + 1)} className="touch-hit flex size-6 items-center justify-center rounded-[5px] text-ink-3 enabled:hover:bg-hover disabled:opacity-35">
                  <Icon name="chevronRight" size={14} />
                </button>
              </>
            )}
            {q.multi_select && <span className="text-[11.5px] text-ink-3">{t("chat-interactions.multi_select")}</span>}
          </span>}
          {sends && <SendButton ready={last ? Boolean(answers) : answered(qi)} busy={busy} kbd={keys.focused} label={t(!last ? "chat-interactions.next_question" : late?.final ? "decisions.send_confirm" : "chat-interactions.send_answer")} onClick={() => (last ? void send() : advance())} />}
        </>
      }
    >
      <div key={fieldKey} className="flex flex-col gap-0.5" style={{ animation: tray ? "fade-in 160ms ease-out both" : `fade-up 300ms ${EASE} both` }}>
        <QuestionForm question={q} selected={picksAt(qi)} keyboardHints={digits} tick={tray !== null} onChoose={toggle}>
          {own && <WriteIn
            hint={digits && own <= 9 ? own : undefined}
            numbered={!q.multi_select}
            value={textAt(qi)}
            inputRef={writeIn.ref}
            onSelect={writeIn.onSelect}
            onChange={(value) => changeField(value ? { text: value, picked: [] } : { text: value })}
            onEnter={() => (last ? !staged && answers && void send() : answered(qi) && advance())}
            placeholder={t("chat-interactions.custom_placeholder")}
            label={t("chat-interactions.custom_answer")}
          />}
        </QuestionForm>
      </div>
    </InteractionCardFrame>
  );
}
