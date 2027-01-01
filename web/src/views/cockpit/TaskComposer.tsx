// The one box at a task's foot. It always talks to Main, about this task, and what is in it already looks like the message it
// becomes: pictures over the words, and these with the same padding, type and address line, so sending takes them from here to the chat.
import { useLayoutEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { hanLang } from "../../lib/fonts";
import { releaseAttachments, transferFiles } from "../../lib/attachments";
import { mainConversation } from "../../lib/conversation-role";
import { storeDraftImages } from "../../lib/drafts";
import { useComposition } from "../../lib/ime";
import { queueToSession } from "../../lib/outbox";
import { getSession, useStore } from "../../lib/store";
import { isClosed, type Todo } from "../../lib/todos";
import { enterSends, hasFinePointer } from "../../lib/viewport";
import { AttachmentTray } from "../../ui/AttachmentTray";
import { toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { COMPOSER_LINES } from "../chat/composer-grow";
import { TaskRef } from "../chat/TaskRef";
import { useComposerAttachments } from "../chat/use-composer-attachments";
import { useComposerDraftScope } from "../chat/use-composer-draft";
import { useShownOffline } from "../ManagerParts";
import { keepNote, noteOf } from "./notes";
import { aboutTask, carryToMain } from "./to-main";

const LINE = 24;

export function TaskComposer({ todo }: { todo: Todo }) {
  const main = mainConversation(useStore((s) => s.assistant));
  const offline = useShownOffline();
  const [text, setText] = useState(() => noteOf(todo.id));
  const scope = useComposerDraftScope(`task-note:${todo.id}`, false);
  const { images, open, addFiles, removeImage, takeImages, reading } = useComposerAttachments({
    scope, agent: main?.mid ? getSession(main.mid, main.sid)?.agent : undefined, disabled: Boolean(offline),
  });
  const note = useRef<HTMLDivElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const sending = useRef(false);
  const ime = useComposition();
  useLayoutEffect(() => {
    const el = field.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(Math.max(LINE, el.scrollHeight), LINE * COMPOSER_LINES)}px`;
  }, [text]);
  useLayoutEffect(() => open(), [scope]);
  // words kept from before are gone on with, not put in front of
  useLayoutEffect(() => field.current?.setSelectionRange(field.current.value.length, field.current.value.length), []);
  if (!main?.mid) return null;
  const { mid, sid } = main;
  const words = text.trim();
  const says = Boolean(words || images.length);
  const label = t(isClosed(todo) ? "cockpit.arrange_next" : "cockpit.arrange");
  const placeholder = offline?.composer ?? `${label}…`;

  const change = (next: string) => {
    setText(next);
    keepNote(todo.id, next);
  };
  const send = () => {
    if (offline || sending.current) return;
    if (reading()) return toast(t("chat-composer.files_uploading"));
    if (!says) return;
    sending.current = true;
    const { id } = queueToSession(mid, sid, { text: aboutTask(todo, words, images.length > 0), images: images.map(({ mime, data }) => ({ mime, data })) });
    keepNote(todo.id, "");
    storeDraftImages(scope.key, []);
    const box = note.current!;
    void carryToMain({ id, sid, todo: todo.id, words: field.current!, lift: () => { box.dataset.sent = "true"; } }).then(() => {
      sending.current = false;
      delete box.dataset.sent;
      setText("");
      if (scope.isOpen()) releaseAttachments(takeImages());
    });
  };

  return (
    <div className="shrink-0 px-4 pt-2 pb-4 max-sm:pb-[max(16px,env(safe-area-inset-bottom))]" data-task-composer data-dialog-footer>
      <div ref={note} className="ck-note bg-card">
        {images.length > 0 && <div className="mb-2"><AttachmentTray attachments={images} onRemove={removeImage} /></div>}
        {(text || images.length > 0) && <TaskRef id={todo.id} title={todo.title} still />}
        <textarea ref={field} rows={1} aria-label={label} value={text} lang={hanLang(text || placeholder)} disabled={Boolean(offline)} placeholder={placeholder}
          onChange={(event) => change(event.target.value)} {...ime.handlers} onBlur={ime.onBlur}
          onPaste={(event) => {
            const files = transferFiles(event.clipboardData);
            if (!files.length) return;
            event.preventDefault();
            void addFiles(files, true);
          }}
          onKeyDown={(event) => {
            if (!enterSends(event, hasFinePointer()) || ime.busy(event.nativeEvent)) return;
            event.preventDefault();
            send();
          }}
          className="block w-full resize-none bg-transparent p-0 text-[length:var(--chat-body)] leading-6 text-ink outline-none placeholder:text-ink-3" />
        <button type="button" aria-label={t("chat-composer.send")} title={t("chat-composer.send")} disabled={!says || Boolean(offline)} onClick={send}
          className="touch-hit !absolute right-2 bottom-1.5 flex size-8 items-center justify-center rounded-[10px] bg-accent text-[#faf9f5] transition-[background-color,scale,opacity] duration-150 ease-(--ease-out-strong) enabled:hover:opacity-90 enabled:active:scale-[0.94] disabled:bg-ink/12 disabled:text-ink-3 motion-reduce:transition-none">
          <Icon name="arrowUp" size={16} />
        </button>
      </div>
    </div>
  );
}
