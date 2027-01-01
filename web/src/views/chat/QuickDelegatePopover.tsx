// "Hand to Main chat…" in the menu of an Agent's reply (ReplyBar.tsx): a few words for Main, sent with the reply the way
// Forward to sends one (lib/forward-block.ts), while the page stays where it is. Beside the reply on a wide screen, a
// sheet from the bottom on a phone. It is a layer of its own, as the saved-prompt editor is, so neither the menu that
// opened it nor a reply scrolled away takes the words with it. Once something is typed, only Send or ✕ closes it.
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { t } from "../../i18n";
import { hanLang } from "../../lib/fonts";
import { taskOfAgent } from "../../lib/agent-tasks";
import { fullItem } from "../../lib/api";
import { useAssistantName } from "../../lib/assistant-identity";
import { useLightLayer } from "../../lib/back-close";
import { withContexts } from "../../lib/context-xml";
import { mainConversation } from "../../lib/conversation-role";
import { forwardRef } from "../../lib/forward-block";
import { forwardDraftOf } from "../../lib/forward-draft";
import { useComposition } from "../../lib/ime";
import { queueToSession } from "../../lib/outbox";
import { plainMarkdown } from "../../lib/plain-markdown";
import { navigate } from "../../lib/router";
import { getSession, getState } from "../../lib/store";
import { isClosed } from "../../lib/todos";
import { enterSends, hasFinePointer, NARROW, PHONE, useMedia } from "../../lib/viewport";
import { Button, Dialog, IconButton, toast } from "../../ui/atoms";
import { placeMenu, useEscapeClose, useModalFocus } from "../../ui/overlay";
import { END, leaveAt } from "./chat-scroll-place";

/** The reply being handed over, as its chat knows it. */
interface HandedReply {
  /** The chat it is in ("<computer>/<session>", its draft key) and that chat's title. */
  chatKey: string;
  chatTitle: string;
  itemId: string;
  /** Its words as the page shows them: what goes when the whole of it cannot be read. */
  text: string;
  ts?: string;
}

type Rect = { left: number; right: number; top: number; bottom: number };

const WIDTH = 360;

/** The reply goes to Main as a forward (the whole of it, where the page holds only its start), with the open task its
 *  Agent is on and the words typed under it. The toast comes once the hub has it, or says that it did not go. */
async function handToMain({ chatKey, chatTitle, itemId, text, ts }: HandedReply, words: string) {
  const slash = chatKey.indexOf("/"), mid = chatKey.slice(0, slash), sid = chatKey.slice(slash + 1);
  const whole = await fullItem(mid, sid, itemId).catch(() => undefined);
  const main = mainConversation(getState().assistant);
  if (!main?.mid) return toast(t("inbox.delivery_failed"), "error");
  const session = getSession(mid, sid), machine = getState().machines.find((m) => m.id === mid)?.name;
  const { source, raw } = forwardDraftOf({ mid, sid, assistant: Boolean(session?.assistant), title: chatTitle, items: whole ? [whole] : [], session, machine }, { itemId, text, ts, isUser: false });
  const ref = forwardRef(raw, source);
  // the task its Agent is on goes to Main with the words, as words typed at the task's foot do (cockpit/to-main.ts)
  const task = taskOfAgent(getState().todos, { machine_id: mid, session_id: sid });
  if (task && !isClosed(task)) ref.attrs = { ...ref.attrs, todo_id: task.id };
  const went = await queueToSession(main.mid, main.sid, { text: withContexts([ref], words) }).sent;
  toast(t(went ? "cockpit.sent_to_main" : "inbox.delivery_failed"), went ? "ok" : "error", { label: t("cockpit.see_in_main"), run: () => { leaveAt(main.sid, END); navigate({ name: "persona" }); } });
}

function QuickDelegatePopover({ reply, at, open, onClose }: { reply: HandedReply; at: Rect; open: boolean; onClose: () => void }) {
  const [words, setWords] = useState("");
  const phone = useMedia(PHONE);
  useAssistantName(); // it has a root of its own, which the app's redraw at a new name does not reach
  const ime = useComposition();
  const field = useRef<HTMLTextAreaElement>(null);
  const sent = useRef(false);
  const held = words.trim() !== "";
  const send = () => {
    if (sent.current) return;
    sent.current = true;
    onClose();
    void handToMain(reply, words);
  };
  const title = t("cockpit.recover_hand");
  const body = (
    <div className="flex flex-col gap-2">
      <p className="truncate border-l-2 border-line pl-2 text-[12px] text-ink-3">{plainMarkdown(reply.text.slice(0, 300))}</p>
      <textarea ref={field} rows={2} value={words} lang={hanLang(words)} aria-label={t("palette.hand_to_main_hint")} placeholder={t("palette.hand_to_main_hint")}
        // a phone's keyboard comes up when the field is tapped, not as the sheet opens
        autoFocus={phone && hasFinePointer()} onChange={(e) => setWords(e.target.value)} {...ime.handlers} onBlur={ime.onBlur}
        onKeyDown={(e) => {
          if (!enterSends(e, hasFinePointer()) || ime.busy(e.nativeEvent)) return;
          e.preventDefault();
          send();
        }}
        className="w-full resize-none rounded-control bg-inset px-3 py-2 text-[13px] text-ink shadow-hairline outline-none placeholder:text-ink-3" />
    </div>
  );
  const button = <Button tone="primary" size={phone ? undefined : "sm"} onClick={send}>{t("chat-composer.send")}</Button>;
  if (phone) return <Dialog open={open} held={held} onClose={onClose} title={title} footer={button}>{body}</Dialog>;
  if (!open) return null;
  return (
    <Beside at={at} label={title} held={held} field={field} onClose={onClose}>
      <div className="flex items-center justify-between gap-2">
        <h2 className="min-w-0 truncate text-meta font-semibold text-ink">{title}</h2>
        <IconButton icon="x" label={t("ui-atoms.close")} onClick={onClose} size={24} iconSize={13} />
      </div>
      {body}
      <div className="flex justify-end">{button}</div>
    </Beside>
  );
}

/** A card beside `at`, placed as a menu is, with the keyboard in `field`. Esc, Back on a narrow screen and a press
 *  outside close it while nothing is typed. */
function Beside({ at, label, held, field, onClose, children }: { at: Rect; label: string; held: boolean; field: React.RefObject<HTMLTextAreaElement | null>; onClose: () => void; children: React.ReactNode }) {
  const card = useRef<HTMLDivElement>(null);
  // held, a Back takes its history entry and the card stands: the next Back gets an entry of its own (ui/atoms/Dialog)
  const [entry, setEntry] = useState(0);
  useLightLayer(true, () => (held ? setEntry((n) => n + 1) : onClose()), useMedia(NARROW), entry);
  useEscapeClose(true, () => { if (!held) onClose(); });
  useModalFocus(card);
  useLayoutEffect(() => {
    const el = card.current!;
    const place = () => {
      const { left, top } = placeMenu(at, el.offsetHeight, { width: WIDTH, align: "left", side: "bottom", screenW: innerWidth, screenH: innerHeight, beside: true });
      el.style.left = `${left}px`;
      el.style.top = `${top}px`;
    };
    place();
    field.current?.focus({ preventScroll: true });
    addEventListener("resize", place);
    return () => removeEventListener("resize", place);
  }, [at, field]);
  useEffect(() => {
    if (held) return;
    const press = (e: PointerEvent) => { if (!card.current?.contains(e.target as Node)) onClose(); };
    addEventListener("pointerdown", press);
    return () => removeEventListener("pointerdown", press);
  }, [held, onClose]);
  return (
    <div ref={card} role="dialog" aria-modal="true" aria-label={label} tabIndex={-1} style={{ width: Math.min(WIDTH, innerWidth - 16), animation: "pop-in 160ms var(--ease-out-strong) both" }}
      className="fixed z-40 flex flex-col gap-2 rounded-[12px] bg-surface p-3 shadow-overlay outline-none">
      {children}
    </div>
  );
}

/** Opens it over the page for `reply`, beside `at` on a wide screen; gone once closed. */
export function openQuickDelegate(reply: HandedReply, at: Rect) {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  function Host() {
    const [open, setOpen] = useState(true);
    useEffect(() => {
      if (open) return;
      const gone = setTimeout(() => {
        root.unmount();
        host.remove();
      }, 400); // after the sheet's exit
      return () => clearTimeout(gone);
    }, [open]);
    return <QuickDelegatePopover reply={reply} at={at} open={open} onClose={() => setOpen(false)} />;
  }
  root.render(<Host />);
}
