import { useRef, useState } from "react";
import { t } from "../../i18n";
import { href, onLinkClick, type Route } from "../../lib/router";
import { mergeRefs } from "../../lib/tap-guard";
import type { Interaction, ScreenDialog } from "../../lib/types";
import { Button, Kbd, SECRET_INPUT } from "../../ui/atoms";
import { SendButton, WriteIn } from "./CardAnswerFields";
import { Choice } from "./Choice";
import { InteractionCardFrame } from "./InteractionCardFrame";
import { useChatCardTapGuard } from "./card-tap-guard";
import { ScrollFold } from "./fold-scroll";
import { resolve } from "./interaction-actions";
import { useCardKeys } from "./use-card-keys";
import { useDraftField } from "./use-interaction-draft";
import { useTerminalInput } from "./use-terminal-input";

/** A terminal dialog's words under its question (#6638): at most six lines in view, the rest a scroll inside them. */
const DETAIL_FOLD = "mb-2 max-h-[6lh] text-[12.5px] leading-relaxed whitespace-pre-wrap text-ink-2";

export function PlainScreenCard({ ix }: { ix: Interaction }) {
  const input = useTerminalInput();
  const writeIn = useRef<HTMLInputElement>(null);
  const d = ix.dialog;
  const options = d?.options ?? [];
  const dismissible = d?.question_dismissible !== false;
  const terminalOnly = !dismissible && !options.length;
  // a dialog read into its options is a question on the computer's screen: drawn as every question card is (option
  // rows, the write-in row, the button that sends), with nothing beside its answers that puts it away or ends the Agent
  const choosing = options.length > 0;
  const terminal: Route = { name: "session", mid: ix.machine_id, sid: ix.session_id, view: "term" };
  // an answered question shown again starts from its earlier pick
  const draft = useDraftField(ix, ix.dialog?.rev ?? "terminal", "", options.filter((o) => !o.kind && o.checked).map((o) => o.key));
  const text = draft.text;
  const field = options.find((o) => o.kind === "type_something");
  const written = field && text.trim() ? field.key : undefined;
  const picked = written ?? options.find((o) => o.key === draft.picked[0])?.key;
  const choose = (key: string) => draft.change({ text: "", picked: [key] });
  const answer = () => picked && void go({ option: picked, ...(written && { text }) }, "answer");
  const [busy, setBusy] = useState<string | null>(null);
  const go = async (body: Record<string, unknown>, key: string) => {
    setBusy(key);
    await resolve(ix, body);
    setBusy(null);
  };
  // digits pick the options by place (the computer's own numbers); with no options Enter sends the text. A "type
  // something" option's digit only puts the focus in its field, as a tap does
  const keys = useCardKeys({
    digit: (n) => {
      const o = options[n - 1];
      if (!o || busy !== null) return false;
      if (o.kind === "type_something") writeIn.current?.focus();
      else choose(o.key);
      return true;
    },
    enter: () => {
      if (terminalOnly || busy !== null || choosing && !picked) return false;
      if (choosing) answer();
      else void go({ text, keys: ["enter"] }, "text");
    },
  });
  const tapGuard = useChatCardTapGuard(ix);
  return (
    <InteractionCardFrame
      kicker={d?.header || t("chat-interactions.screen_kicker")}
      title={d?.question || t("chat-interactions.screen_title")}
      cardKeys={keys}
      tapGuard={tapGuard}
      // only a screen read without options can be left to the computer: what it asks is not on the card
      onDismiss={!dismissible || choosing ? undefined : () => go({ dismiss: true }, "dismiss")}
      busy={busy !== null}
      footer={choosing ? <SendButton ready={Boolean(picked)} busy={busy !== null} kbd={keys.focused} label={t("chat-interactions.send_answer")} onClick={answer} /> : <div className="flex w-full min-w-0 flex-col gap-2">
        <div className="flex min-w-0 items-center gap-2">
        {terminalOnly ? (
          <a href={href(terminal)} onClick={(e) => onLinkClick(e, terminal)} className="touch-hit text-[13px] font-medium text-accent-ink hover:underline">
            {t("chat-interactions.screen_open_terminal")}
          </a>
        ) : (
          <>
            <input
              {...draft.input}
              ref={ix.secret ? mergeRefs(input, draft.input.ref) : draft.input.ref}
              type="text"
              value={text}
              onChange={(e) => draft.change({ text: e.target.value })}
              placeholder={t("chat-interactions.type_and_enter")}
              autoComplete="off"
              autoCapitalize={ix.secret ? "off" : undefined}
              autoCorrect={ix.secret ? "off" : undefined}
              {...(ix.secret ? SECRET_INPUT : {})}
              className="h-8 min-w-0 flex-1 rounded-control bg-surface px-2.5 text-[13px] text-ink shadow-btn outline-none placeholder:text-ink-3"
            />
            <Button tone="primary" busy={busy === "text"} disabled={busy !== null} onClick={() => go({ text, keys: ["enter"] }, "text")}>
              {t("chat-interactions.send")}
              {keys.focused && <Kbd>Enter</Kbd>}
            </Button>
          </>
        )}
        </div>
      </div>}
    >
      {/* long words (a command the hub did not read as one, #6638) fold as the chat's long blocks do, so the choices
          under them are in view: six lines that scroll inside and fade while there is more */}
      {d?.detail && <ScrollFold className={DETAIL_FOLD} data-screen-detail>{d.detail}</ScrollFold>}
      {terminalOnly ? (
        <p className="text-[13px] text-ink-2">{t("chat-interactions.screen_answer_in_terminal")}</p>
      ) : choosing ? (
        <div className="flex flex-col gap-0.5">
          {options.map((o, i) =>
            o.kind === "type_something" ? (
              <WriteIn
                key={o.key}
                inputRef={mergeRefs(writeIn, draft.input.ref)}
                onSelect={draft.input.onSelect}
                value={text}
                disabled={busy !== null}
                onChange={(value) => draft.change(value ? { text: value, picked: [] } : { text: value })}
                onEnter={() => written && answer()}
                placeholder={o.label}
                label={o.label}
                hint={keys.focused && i < 9 ? i + 1 : undefined}
              />
            ) : (
              <Choice key={o.key} on={picked === o.key} label={o.label} desc={o.detail} hint={keys.focused && i < 9 ? i + 1 : undefined} disabled={busy !== null} onClick={() => choose(o.key)} marker />
            ),
          )}
        </div>
      ) : (
        <pre className="max-h-56 overflow-auto rounded-[8px] bg-tooltip-bg px-3 py-2 font-mono text-[11.5px] leading-[1.5] whitespace-pre text-tooltip-fg">{ix.screen}</pre>
      )}
    </InteractionCardFrame>
  );
}

/** A multi-select terminal question: ticks (starting from what the computer shows) and the free text, sent together;
 *  the computer's boxes end up as here, one key at a time (node/dialogmulti.go). Drawn as the agent's own multi-select
 *  question is: check rows, the write-in row, the button that sends. */
export function MultiScreenCard({ ix, dialog: d }: { ix: Interaction; dialog: ScreenDialog }) {
  const options = d.options ?? [];
  const field = options.find((o) => o.kind === "type_something");
  const draft = useDraftField(ix, d.rev ?? d.question ?? "options", field?.text ?? "", options.filter((o) => !o.kind && o.checked).map((o) => o.key));
  const picked = new Set(draft.picked);
  const text = draft.text;
  const [busy, setBusy] = useState<string | null>(null);
  const go = async (body: Record<string, unknown>, key: string) => {
    setBusy(key);
    await resolve(ix, body);
    setBusy(null);
  };
  const toggle = (key: string) =>
    draft.change({ picked: picked.has(key) ? draft.picked.filter((option) => option !== key) : [...draft.picked, key] });
  const chat = options.find((o) => o.kind === "chat");
  const answer = text.trim();
  const ready = picked.size > 0 || Boolean(answer);
  const submit = () => void go({ options: options.map((o) => o.key).filter((k) => picked.has(k)), text: answer || undefined }, "multi");
  // digits tick the boxes by place (the computer's own digits); Enter is the send button's send
  const plain = options.filter((o) => !o.kind);
  const keys = useCardKeys({
    digit: (n) => {
      const o = plain[n - 1];
      if (!o || busy !== null) return false;
      toggle(o.key);
      return true;
    },
    enter: () => {
      if (busy !== null || !ready) return false;
      submit();
    },
  });
  const tapGuard = useChatCardTapGuard(ix);
  return (
    <InteractionCardFrame
      kicker={[d.header, t("chat-interactions.multi_select")].filter(Boolean).join(" · ")}
      title={d.question || t("chat-interactions.multi_title")}
      cardKeys={keys}
      tapGuard={tapGuard}
      busy={busy !== null}
      footer={
        <>
          {chat ? (
            <Button busy={busy === chat.key} disabled={busy !== null} onClick={() => go({ option: chat.key }, chat.key)}>
              {t("chat-interactions.say_in_chat")}
            </Button>
          ) : <span />}
          <SendButton ready={ready} busy={busy !== null} kbd={keys.focused} label={d.submit === "Next" ? t("chat-interactions.next_question") : t("chat-interactions.send_answer")} onClick={submit} />
        </>
      }
    >
      {d.detail && <ScrollFold className={DETAIL_FOLD} data-screen-detail>{d.detail}</ScrollFold>}
      <div className="flex flex-col gap-0.5">
        {plain.map((o, i) => (
          <Choice key={o.key} on={picked.has(o.key)} multi label={o.label} desc={o.detail} hint={keys.focused && i < 9 ? i + 1 : undefined} disabled={busy !== null} onClick={() => toggle(o.key)} marker />
        ))}
        {field && (
          <WriteIn
            value={text}
            inputRef={draft.input.ref}
            onSelect={draft.input.onSelect}
            disabled={busy !== null}
            onChange={(value) => draft.change({ text: value })}
            onEnter={() => ready && busy === null && submit()}
            placeholder={t("chat-interactions.other_answer")}
            label={t("chat-interactions.other_answer")}
          />
        )}
      </div>
    </InteractionCardFrame>
  );
}
