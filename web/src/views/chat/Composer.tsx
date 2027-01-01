import { memo, Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { hanLang } from "../../lib/fonts";
import { removeFile } from "../../lib/composer-files";
import { dragHasEntry } from "../../lib/entry-drag";
import { transferFiles, releaseAttachments } from "../../lib/attachments";
import { useComposition } from "../../lib/ime";
import { lazyPage } from "../../lib/lazy-page";
import { activateComposer, getContexts, registerComposer, removeContext, type ComposerHandle } from "../../lib/links";
import { addressRanges, isInlineMention, linkedMentionRanges } from "../../lib/inline-mentions";
import { removeQuote, setQuotes, useQuotes, type DraftImage } from "../../lib/drafts";
import { composerDraft } from "../../lib/skill-mentions";
import type { ComposerCommand as Command } from "../../lib/extension-prompts";
import type { SlashTarget } from "../../lib/cli-slash-commands";
import { LOOP_TEXT } from "../../lib/loop-command";
import { WORKFLOWS_COMMAND } from "../../lib/background-panel";
import { permissionsCommand } from "../../lib/permissions-command";
import { hasFinePointer } from "../../lib/viewport";
import { AttachmentTray } from "../../ui/AttachmentTray";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { t } from "../../i18n";
import { ContextChips, ContextChipList } from "../link/ContextChips";
import { ComposerActions, ComposerPlus } from "./ComposerActions";
import { ComposerMenus, useComposerMenus } from "./ComposerMenus";
import type { EditingLast, Outgoing } from "./composer-types";
import { DraftMentions } from "./DraftMentions";
import { FileTiles } from "./FileTiles";
import { ForwardBars } from "./ForwardCard";
import { QuoteBars } from "./Quote";
import type { MentionSource } from "./ComposerPanel";
import type { PlanMode } from "./conversation-permission";
import { useComposerAttachments } from "./use-composer-attachments";
import { useComposerDraft, useComposerDraftScope, type ComposerPrompt } from "./use-composer-draft";
import { useComposerDraftEvents } from "./use-composer-draft-events";
import { useComposerField } from "./use-composer-field";
import { useComposerKeys } from "./use-composer-keys";
import { useComposerSubmit } from "./use-composer-submit";
import { useSendHistory } from "./useSendHistory";
import type { VoiceOffer } from "./voice/VoiceParts";

export type { EditingLast, Outgoing } from "./composer-types";

// Drawn only while an attached image is edited: its own chunk, fetched by the idle preload or the first edit (lib/lazy-page.ts).
const ImageEditor = lazyPage(() => import("../../ui/ImageEditor").then((m) => m.ImageEditor), { idle: true });
const ComposerOverlay = lazyPage(() => import("./ComposerOverlays").then((m) => m.ComposerOverlay));
const preloadComposerOverlay = () => void ComposerOverlay.preload().catch(() => {});
// Skill-aware history labels are needed only when recall search opens, not on the first screen.
const HistorySearch = lazyPage(() => import("./HistorySearch").then((m) => m.HistorySearch));

/** How long "Not sent yet" stays under the box after Enter was pressed while blocked. */
const NUDGE_MS = 4000;

export const AGENT_COMMANDS: Command[] = [
  { word: t("chat-composer.cmd_continue_word"), desc: t("chat-composer.cmd_continue_desc"), text: t("chat-composer.cmd_continue_text") },
  { word: t("chat-composer.cmd_commit_word"), desc: t("chat-composer.cmd_commit_desc"), text: t("chat-composer.cmd_commit_text") },
  { word: t("chat-composer.cmd_report_word"), desc: t("chat-composer.cmd_report_desc"), text: t("chat-composer.cmd_report_text") },
  // Persona's own (cindy's /workflows): the chat page opens the Background tasks panel instead of sending it (#5421)
  { word: WORKFLOWS_COMMAND, desc: t("chat-composer.cmd_workflows_desc"), text: WORKFLOWS_COMMAND },
  // the agent's own commands: the palette names it beside them (agentCommands)
  { word: "/model", desc: t("chat-composer.cmd_model_desc"), text: "/model ", agent: true },
  // Persona's own: opens the permission picker with every mode instead of sending it (#6476, lib/permissions-command.ts)
  permissionsCommand(),
  { word: "/loop", desc: t("chat-composer.cmd_loop_desc"), text: LOOP_TEXT, agent: true },
];

// memo: a chat renders again for each transcript item, and this box takes none of them (ChatView keeps its props stable)
export const Composer = memo(function Composer({
  draftKey,
  editor,
  placeholder,
  machineId,
  agent,
  working,
  needsYou,
  disabled,
  commands = AGENT_COMMANDS,
  slashTarget,
  onSend = async () => false,
  onStop,
  onEditLastMessage,
  editingLast,
  steerWhileBusy,
  loadingDraft,
  sending,
  stopping,
  autoFocus,
  carryDraft,
  deferredAttachments,
  bar,
  suggestion,
  suggestionRisky,
  mention,
  planMode,
  onFocusChange,
  blocked,
  voice,
  shared,
  note,
}: {
  draftKey: string;
  /** Prompt editing reuses selection, menus and serialization, without chat sends, uploads, history or stored drafts. */
  editor?: ComposerPrompt;
  placeholder: string;
  machineId?: string;
  /** The session's agent (Session.agent): which of the hub's image limits its messages are held to (lib/image-limits.ts);
   *  none for a conversation not started yet. */
  agent?: string;
  working?: boolean;
  steerWhileBusy?: boolean;
  /** Waits on a question, plan or approval card: no suggestion pill then (iOS status.isActive). */
  needsYou?: boolean;
  disabled?: boolean;
  commands?: Command[];
  slashTarget?: SlashTarget;
  /** False: it did not go and nothing shows it (the chat keeps one that failed as a failed bubble, true), so the words go
   *  back into the box. */
  onSend?: (m: Outgoing) => Promise<boolean>;
  onStop?: () => void;
  /** Ctrl/⌘+Enter while the agent works or waits: after the message is queued, hands the queue over now (the queue panel's
   *  Send now). Absent where the agent cannot take messages now; Ctrl/⌘+Enter then queues as Enter does. */
  /** Starts editing the last Claude prompt in this box (↑ in it while empty, Esc twice; #4503, #2945). */
  onEditLastMessage?: () => void;
  /** Set while the box edits the last message: a bar says so, Esc or × cancels, and a send rewinds first. */
  editingLast?: EditingLast;
  /** A rewind is fetching the draft: keep receiving draft events but prevent typing or sending until it finishes. */
  loadingDraft?: boolean;
  /** A message is on its way, and no turn has begun on it yet: the button is Stop from the press on. */
  sending?: boolean;
  /** A stop is on its way: the button shows it and takes no more presses. */
  stopping?: boolean;
  autoFocus?: boolean;
  /** A new `draftKey` can be the same conversation at a newly known address (the assistant's chat, whose computer is
   *  read after a cached first view; PersonaAssistant): the words and pictures in the box stay rather than being swapped. */
  carryDraft?: boolean;
  /** A draft with no Agent yet owns its pictures across navigation and delays uploads until Send. */
  deferredAttachments?: { images: DraftImage[] };
  /** The controls under the box (ComposerBar.tsx). */
  bar?: React.ReactNode;
  suggestion?: string;
  /** The suggestion is risky (Session.suggestion_risky): it is only filled in, with no one-tap send. */
  suggestionRisky?: boolean;
  /** Turns on the @ menu: the chat's files and folder, and other sessions. */
  mention?: MentionSource;
  /** The + / @ panel's Plan mode check row (#5324, conversation-permission.tsx `usePlanMode`), where the session has modes. */
  planMode?: PlanMode;
  /** The text box gains / loses focus (on a phone: the keyboard comes up / goes down). */
  onFocusChange?: (focused: boolean) => void;
  /** Nothing can be sent yet: the send button says what to do first and opens it; the box still takes typing and keeps
   *  the draft. `onNudge`: a card over the box says so already, and lights up when a send is tried; Send is quiet then. */
  blocked?: { label: string; onClick?: () => void; onNudge?: () => void };
  /** Voice chat: with an empty box and an idle agent it takes the send button's place, round;
   *  otherwise it is a plain icon before send / stop. "explain": its click says why a call cannot start here. */
  voice?: VoiceOffer;
  /** A public draft accepts only explicit picks, never private context or machine paths. */
  shared?: { pick?: (files: File[]) => void; pickLabel: string };
  /** A line of the caller's inside the box, over what is typed. */
  note?: React.ReactNode;
}) {

  const editingPrompt = Boolean(editor);
  const scope = useComposerDraftScope(draftKey, editingPrompt);
  const input = useRef<HTMLTextAreaElement>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const box = useRef<HTMLDivElement>(null);
  const [focused, setFocused] = useState(false);
  const [dragging, setDragging] = useState(false);
  const ime = useComposition();
  const focusAfter = (caret?: number) => requestAnimationFrame(() => {
    if (!scope.isOpen()) return;
    input.current?.focus({ preventScroll: true });
    if (caret !== undefined) input.current?.setSelectionRange(caret, caret);
  });

  const attachments = useComposerAttachments({
    scope, agent, machineId, deferred: deferredAttachments, disabled: Boolean(disabled || editor),
  });
  const { images: atts, files, uploading, filesReady } = attachments;
  const canPick = !shared || Boolean(shared.pick);
  const addFiles = (files: FileList | File[], pasted = false) => {
    if (!shared) return void attachments.addFiles(files, pasted);
    if (!disabled && scope.canWrite()) shared.pick?.(Array.from(files));
  };
  const { text: draft, contexts, readText, changeText, setText, setSerialized, clear } = useComposerDraft({
    scope, editor, carryDraft, hasImages: attachments.hasImages, openImages: attachments.open,
  });
  const quotes = useQuotes(draftKey).list;
  const quote = quotes.length > 0;
  const detachedContexts = contexts.filter((ref) => !isInlineMention(ref));
  const mentions = useMemo(() => mention?.addresses ? addressRanges(draft, mention.addresses) : linkedMentionRanges(contexts, draft), [contexts, draft, mention?.addresses]);
  const field = useComposerField(input, { draft, draftKey, disabled, autoFocus, editingPrompt, composing: ime.composing });
  const menus = useComposerMenus({
    draft, draftKey, contexts, input, fileInput, within: box, focusAfter, editor, disabled, machineId,
    mention, planMode, commands, slashTarget, composing: ime.composing, tracker: ime.tracker, focused, changeText,
  });

  useComposerDraftEvents({
    scope, enabled: !editingPrompt, canTake: !disabled && !blocked, editingLast, input, readText, setSerialized,
    addImage: attachments.addImage,
    onReplace: (caret) => { menus.reopen(); menus.setCaret(caret); },
  });
  // AI Edit is a separate send action registered for the active conversation.
  const external = {
    send: async (text: string) => !scope.canWrite() || disabled || blocked || loadingDraft ? false : onSend({ text, images: [] }),
    ready: () => scope.canWrite() && !disabled && !blocked,
    holds: () => hasContent || files.length > 0,
  };
  const externalNow = useRef(external);
  useLayoutEffect(() => { externalNow.current = external; });
  const registered = useRef<ComposerHandle>(null);
  useLayoutEffect(() => {
    if (editingPrompt || shared) return;
    const handle: ComposerHandle = {
      key: draftKey,
      send: (text) => externalNow.current.send(text),
      ready: () => externalNow.current.ready(),
      holds: () => externalNow.current.holds(),
      focus: () => input.current?.focus({ preventScroll: true }),
    };
    registered.current = handle;
    const leave = registerComposer(handle);
    return () => { registered.current = null; leave(); };
  }, [draftKey, editingPrompt, shared]);

  // An untouched edit occupies the current history position until the owner types or recalls another entry.
  const editStart = useRef<string | null>(null);
  if (!editingLast) editStart.current = null;
  else if (editStart.current === null) editStart.current = draft;
  const history = useSendHistory({
    draftKey,
    draft: composerDraft(contexts, draft),
    setDraft: (text) => {
      if (editingLast) {
        setQuotes(draftKey, []);
        editingLast.cancel();
      }
      setSerialized(text);
    },
    setCaret: menus.setCaret,
    input,
    disabled: disabled || editingPrompt,
    editing: editStart.current,
  });
  const cancelEdit = () => {
    if (!editingLast) return;
    setQuotes(draftKey, []);
    getContexts(draftKey).forEach((r) => removeContext(draftKey, r.id));
    clear();
    releaseAttachments(attachments.takeImages());
    editingLast.cancel();
    focusAfter();
  };

  const { submit, spent } = useComposerSubmit({
    scope, disabled: Boolean(disabled || editingPrompt || loadingDraft), blocked: Boolean(blocked),
    editingLast, suggestion, working, deferred: Boolean(deferredAttachments), steerWhileBusy,
    readText, clearText: clear, pickerCommand: menus.pickerCommand, hasImages: attachments.hasImages,
    reading: attachments.reading, takeImages: attachments.takeImages, restoreImages: attachments.restoreImages, input, box, onSend, record: history.record,
  });
  const hasContent = Boolean(draft.trim() || atts.length || detachedContexts.length || quote);
  const canSend = (hasContent || filesReady) && !uploading && !disabled && !loadingDraft;
  const showStop = working && !hasContent && !files.length ? onStop : undefined;
  const roundVoice = voice?.mode === "start" && !canSend && !showStop && !sending && !blocked && !disabled;
  const pill = suggestion && suggestion !== spent && !editingLast && !blocked && !draft && !atts.length &&
    !contexts.length && !quote && !working && !needsYou && !disabled ? suggestion : null;
  const fieldPlaceholder = pill && hasFinePointer() ? t("chat-composer.suggestion", { suggestion: pill }) : placeholder;
  const fillSuggestion = (text: string) => {
    setText(text);
    menus.dismiss();
    menus.setCaret(text.length);
    focusAfter(text.length);
  };

  const [nudge, setNudge] = useState(0);
  useEffect(() => {
    if (!nudge) return;
    const timer = setTimeout(() => setNudge(0), NUDGE_MS);
    return () => clearTimeout(timer);
  }, [nudge]);
  const nudgeBlocked = (repeat: boolean) => {
    setNudge((n) => n + 1);
    if (!repeat) blocked?.onNudge?.();
  };
  const keys = useComposerKeys({
    draftKey, disabled, working, loadingDraft, editingPrompt, editingLast: Boolean(editingLast), draft, contexts, input,
    busy: ime.busy, onEditLastMessage, cancelEdit, changeText, setCaret: menus.setCaret,
    editBox: () => ({
      offered: Boolean(onEditLastMessage),
      busy: Boolean(working || needsYou || disabled || blocked || loadingDraft),
      holds: Boolean(readText() || attachments.hasImages() || files.length || attachments.reading() || contexts.length || quote),
      menu: Boolean(menus.menuOpen || history.searching || document.querySelector("[role=dialog],[role=menu]")),
    }),
    pickerCommand: menus.pickerCommand, historyKey: history.onKeyDown, menuKey: menus.onKeyDown, menuOpen: menus.menuOpen,
    pill, fillSuggestion, blocked: Boolean(blocked), nudgeBlocked, submit,
  });
  const blur = () => {
    keys.resetEscape();
    ime.onBlur();
    setFocused(false);
    onFocusChange?.(false);
  };
  useEffect(() => {
    // Disabling a focused textarea can drop focus without delivering a blur event.
    if (disabled && focused) blur();
  }, [disabled, focused]);

  return (
    <div
      ref={box}
      className="relative"
      inert={loadingDraft || undefined}
      onDragOver={(e) => {
        if (!editor && canPick && (e.dataTransfer.types.includes("Files") || dragHasEntry(e.dataTransfer))) {
          e.preventDefault();
          setDragging(true);
        }
      }}
      onDragLeave={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node)) setDragging(false);
      }}
      onDrop={(e) => {
        setDragging(false);
        if (!e.dataTransfer.files.length && !dragHasEntry(e.dataTransfer)) return; // dragged words: the browser types them
        e.preventDefault();
        if (!shared && menus.dropEntry(e)) return;
        addFiles(e.dataTransfer.files);
      }}
    >
      <ComposerMenus {...menus.panels} />
      {history.searching && (
        <Suspense fallback={null}><HistorySearch draftKey={draftKey} textOnly={Boolean(shared)} onPick={history.pick} onClose={history.closeSearch} /></Suspense>
      )}
      {pill && (
        <Suspense fallback={null}>
          <ComposerOverlay text={pill} onFill={() => fillSuggestion(pill)} onSend={suggestionRisky ? undefined : () => void submit(pill)} />
        </Suspense>
      )}
      <div className="@container/composer flex min-w-0 flex-col">
        <div
          data-composer-box
          data-draft={draftKey}
          className={cx(
            "relative flex flex-col gap-1.5 rounded-[16px] border border-line bg-float px-2.5 py-2 transition-[background-color,border-color,box-shadow,translate,transform] duration-200 ease-(--ease-out-strong) motion-reduce:transition-none",
            dragging
              ? "border-accent shadow-[0_0_0_2px_var(--accent),var(--shadow-float)]"
              : "focus-within:border-line-strong focus-within:bg-surface",
          )}
        >
          {editingLast && (
            <div role="status" data-testid="composer-editing" className="flex min-w-0 items-center gap-1.5 pt-0.5 pr-0.5 pl-2 text-[11.5px] whitespace-nowrap" style={{ animation: "fade-in 160ms ease-out both" }}>
              <Icon name="pencil" size={12} className="shrink-0 text-accent-ink" />
              <span className="shrink-0 font-medium text-ink-2">{t("rewind.editing")}</span>
              {hasFinePointer() && <span className="min-w-0 truncate text-ink-3">{t("rewind.editing_hint")}</span>}
              <span className="flex-1" />
              <button
                type="button"
                aria-label={t("rewind.cancel_editing")}
                title={t("rewind.cancel_editing")}
                disabled={loadingDraft}
                onClick={cancelEdit}
                className="touch-hit flex size-6 shrink-0 items-center justify-center rounded-full text-ink-3 transition-colors hover:bg-hover-2 hover:text-ink-2"
              >
                <Icon name="x" size={12} />
              </button>
            </div>
          )}
          {note}
          {editor ? <ContextChipList refs={detachedContexts} onRemove={(id) => editor.onChange(draft, contexts.filter((r) => r.id !== id))} /> : <ContextChips draftKey={draftKey} />}
          <ForwardBars draftKey={draftKey} onRemove={() => input.current?.focus()} />
          {quote && (
            <QuoteBars
              draftKey={draftKey}
              quotes={quotes}
              onRemove={(id) => {
                removeQuote(draftKey, id);
                input.current?.focus();
              }}
            />
          )}
          {atts.length > 0 && (
            <div className="px-0.5 pt-0.5">
              <AttachmentTray attachments={atts} onOpen={attachments.setEditing} onRemove={attachments.removeImage} />
            </div>
          )}
          {files.length > 0 && (
            <div className="px-0.5 pt-0.5">
              {shared
                ? <AttachmentTray scroll attachments={files} onRemove={(id) => removeFile(draftKey, id)} />
                : <FileTiles draftKey={draftKey} files={files} />}
            </div>
          )}
          {menus.loop && (
            <div role="status" className={cx("flex items-center gap-1.5 px-2 text-[11.5px]", menus.loop.missing ? "text-ink-3" : "text-ink-2")}>
              <Icon name="loop" size={12} className="shrink-0" />
              <span className="min-w-0 truncate">{menus.loop.text}</span>
            </div>
          )}
          {nudge > 0 && blocked && (
            <div role="status" data-testid="composer-nudge" className="flex items-center gap-1.5 px-2 text-[11.5px] text-ink-2" style={{ animation: "fade-in 160ms ease-out both" }}>
              <Icon name="info" size={12} className="shrink-0 text-accent-ink" />
              <span className="min-w-0 truncate">{t("chat-composer.blocked_hint", { label: blocked.label })}</span>
            </div>
          )}
          <div data-composer-toolbar className="flex min-w-0 items-end gap-1.5 [@media(pointer:coarse)]:gap-2">
            <input
              ref={fileInput}
              type="file"
              multiple
              hidden
              onChange={(e) => {
                const { files } = e.currentTarget;
                if (files) addFiles(files);
                e.currentTarget.value = "";
              }}
            />
            {canPick && <ComposerPlus open={shared ? undefined : menus.plusOpen} pickLabel={shared?.pickLabel}
              disabled={Boolean(disabled || (editor && !mention))} uploading={uploading}
              onClick={shared ? () => fileInput.current?.click() : menus.togglePlus} />}
            <div data-composer-fields className="relative flex min-w-0 flex-1 flex-col justify-center py-[3px]">
              <div className="relative min-w-0">
                <DraftMentions input={input} text={draft} ranges={mentions} metrics={field.fieldMetrics} imeComposing={ime.composing} />
                <textarea
                  ref={input}
                  data-composer-input
                  rows={1}
                  value={draft}
                  lang={hanLang(draft || fieldPlaceholder)}
                  disabled={disabled}
                  {...ime.handlers}
                  readOnly={loadingDraft}
                  aria-busy={loadingDraft || undefined}
                  onFocus={() => {
                    if (registered.current && !editingPrompt) activateComposer(registered.current);
                    setFocused(true);
                    onFocusChange?.(true);
                  }}
                  onBlur={blur}
                  onChange={(e) => menus.onChange(e.target.value, e.target.selectionStart)}
                  onSelect={menus.trackCaret}
                  onClick={menus.trackCaret}
                  onPaste={(e) => {
                    const files = canPick ? transferFiles(e.clipboardData) : [];
                    if (!files.length) return;
                    e.preventDefault();
                    addFiles(files, true);
                  }}
                  onKeyDown={keys.onKeyDown}
                  placeholder={fieldPlaceholder}
                  aria-label={editor?.label ?? t("chat-composer.message")}
                  title={!editor && hasFinePointer() ? (onEditLastMessage ? t("composer.history_hint_edit") : t("composer.history_hint")) : undefined}
                  style={{ maxHeight: field.maxHeight }}
                  className={cx(
                    field.fieldMetrics,
                    "relative block min-h-[24px] w-full resize-none bg-transparent outline-none placeholder:truncate placeholder:text-ink-3 placeholder-shown:text-ellipsis disabled:opacity-50",
                    mentions.length > 0 && !ime.composing ? "text-transparent caret-ink" : "text-ink",
                  )}
                />
                {field.showExpand && (
                  <button
                    type="button"
                    data-testid="composer-expand"
                    aria-label={t("chat-composer.expand")}
                    title={t("chat-composer.expand")}
                    onPointerDown={preloadComposerOverlay}
                    onFocus={preloadComposerOverlay}
                    onClick={field.expand}
                    className="touch-hit absolute top-0 right-0 flex size-7 items-center justify-center rounded-[8px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
                  >
                    <Icon name="expand" size={14} />
                  </button>
                )}
              </div>
            </div>
            <ComposerActions
              voice={voice} roundVoice={roundVoice} editingPrompt={editingPrompt}
              onStop={showStop} sending={sending} stopping={stopping} blocked={blocked} nudge={nudge}
              steer={Boolean(steerWhileBusy && !draft.trimStart().startsWith("/"))}
              canSend={canSend} onSend={() => void submit()}
            />
          </div>
        </div>
        {bar}
      </div>
      {field.expanded && (
        <Suspense fallback={null}>
          <ComposerOverlay
            editLabel={editor?.label}
            value={draft}
            mentions={mentions}
            contexts={contexts}
            placeholder={placeholder}
            selection={[input.current?.selectionStart ?? draft.length, input.current?.selectionEnd ?? draft.length]}
            onChange={(v, at) => {
              changeText(v, at);
              menus.reopen();
            }}
            onCollapse={field.collapse}
            canSend={canSend && !blocked}
            blocked={Boolean(blocked)}
            onSend={(sel, repeat) => {
              field.collapse(sel);
              if (blocked) nudgeBlocked(Boolean(repeat));
              else void submit();
            }}
          />
        </Suspense>
      )}
      {attachments.editing && (
        <Suspense fallback={null}>
          <ImageEditor
            src={attachments.editing.edited?.source ?? attachments.editing.url}
            start={attachments.editing.edited}
            onCancel={() => attachments.setEditing(null)}
            onDone={attachments.finishEdit}
          />
        </Suspense>
      )}
    </div>
  );
});
