import { Suspense, useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import { useQuickPrompts } from "../../lib/extension-declared";
import { promptCommands, type ComposerCommand as Command } from "../../lib/extension-prompts";
import { useSavedPromptRows } from "../../lib/saved-prompt-rows";
import { cliSlashRows, commandSource, rememberCommands, slashQuery, type SlashTarget } from "../../lib/cli-slash-commands";
import { LOOP_TEXT, loopHint } from "../../lib/loop-command";
import { composerEntryDrop, droppedEntry } from "../../lib/entry-drag";
import { uuid } from "../../lib/format";
import { lazyPage } from "../../lib/lazy-page";
import { hasFinePointer } from "../../lib/viewport";
import { addContext, newContext, type ContextRef } from "../../lib/links";
import { inlineMention, inlineMentionRanges, matchAddresses, taskMentionURL } from "../../lib/inline-mentions";
import { mentionAt, replaceToken, sessionQuote, workspaceContext, type MentionToken } from "../../lib/mentions";
import { machineWithHub } from "../../lib/mesh";
import { roomMention } from "../../lib/room-mention";
import { skillContext } from "../../lib/skill-mentions";
import { getState } from "../../lib/store";
import { toast } from "../../ui/atoms";
import { PERMISSIONS_COMMAND, requestPermissionPicker } from "../../lib/permissions-command";
import { hasSlashSkillQuery, openPickerCommand, rankCommands } from "../../lib/composer-commands";
import { t } from "../../i18n";
import type { ImeState } from "../../lib/ime";
import type { ComposerPanelHandle, MentionRow, MentionSource, PanelPick } from "./ComposerPanel";
import type { PlanMode } from "./conversation-permission";
import type { ComposerPrompt } from "./use-composer-draft";
import { useSkillCatalog, type CatalogMemory } from "./useSkillCatalog";
import type { SlashPaletteInput } from "./SlashSkillView";
import { OverlayBoundary } from "../../ui/LazyOverlay";

// The + / @ panel, drawn only while it is open: its own chunk and words, fetched by the idle preload or the first opening.
const ComposerPanel = lazyPage(() => import("./ComposerPanel").then((m) => m.ComposerPanel), { idle: true });
const AssistantComposerPanel = lazyPage(() => import("./AssistantComposerPanel").then((m) => m.AssistantComposerPanel));
const SlashSkillEntry = lazyPage(() => import("./SlashSkillView").then((m) => m.SlashSkillEntry));
// The shared picker shell is already idle-preloaded with @. Load slash-specific rows when the user types /.
const SlashPalette = lazyPage(() => import("./SlashPalette").then((m) => m.SlashPalette));

type Key = KeyboardEvent<HTMLTextAreaElement>;

export function useComposerMenus({
  draft, draftKey, contexts, input, fileInput, within, focusAfter, editor, disabled, machineId,
  mention, planMode, commands, slashTarget, composing, tracker, focused, changeText,
}: {
  draft: string;
  draftKey: string;
  contexts: ContextRef[];
  input: RefObject<HTMLTextAreaElement | null>;
  fileInput: RefObject<HTMLInputElement | null>;
  within: RefObject<HTMLDivElement | null>;
  focusAfter: (caret?: number) => void;
  editor?: ComposerPrompt;
  disabled?: boolean;
  machineId?: string;
  mention?: MentionSource;
  planMode?: PlanMode;
  commands: Command[];
  slashTarget?: SlashTarget;
  composing: boolean;
  tracker: RefObject<ImeState>;
  focused: boolean;
  changeText: (text: string, caret?: number, inserted?: ContextRef) => void;
}) {
  const [dismissed, setDismissed] = useState(false);
  const dismissedMention = useRef<number | null>(null);
  const [active, setActive] = useState(0);
  const [caret, setCaret] = useState(0);
  const [plusOpen, setPlusOpen] = useState(false);
  const panel = useRef<ComposerPanelHandle>(null);
  const skillEnvironment = editor && !mention ? "" : JSON.stringify([machineId, mention?.cwd, mention?.skills]);
  const catalogMemory = useMemo<CatalogMemory>(() => ({}), [skillEnvironment, draftKey]);
  const previousSkillEnvironment = useRef(skillEnvironment);
  useEffect(() => {
    if (!skillEnvironment) return;
    if (previousSkillEnvironment.current && previousSkillEnvironment.current !== skillEnvironment &&
        contexts.some((r) => r.kind === "skill")) {
      toast(t("chat-composer.skills_changed"), "error");
    }
    previousSkillEnvironment.current = skillEnvironment;
  }, [skillEnvironment]);
  useEffect(() => {
    dismissedMention.current = null;
    setPlusOpen(false);
    setDismissed(false);
  }, [draftKey]);

  const quickPrompts = useQuickPrompts();
  // your saved prompts (#7329) after the chat's own commands, read once a box has the focus or a "/"
  const savedPrompts = useSavedPromptRows(focused || draft.startsWith("/"));
  const query = dismissed ? null : slashQuery(draft);
  const source = slashTarget ? commandSource(slashTarget) : mention?.skills;
  const nativeTarget = Boolean(slashTarget);
  const slashSkillActive = Boolean(mention?.skills) && hasSlashSkillQuery(query);
  const readCatalog = !disabled && !composing && query !== null && (source?.commands || slashSkillActive);
  const { catalog, status } = useSkillCatalog(source, machineId ?? slashTarget?.machine, mention?.cwd, catalogMemory, readCatalog);
  const native = catalog?.commands;
  useEffect(() => {
    if (slashTarget && readCatalog) rememberCommands(slashTarget, native);
  }, [slashTarget, readCatalog, native]);
  const allCommands = useMemo(() => {
    const existing = new Map(commands.map((row) => [row.word, row]));
    const cli = cliSlashRows(native ?? []).map((row) => {
      const action = existing.get(row.word);
      existing.delete(row.word);
      return { ...row, confirm: action?.confirm ?? (row.word === "/clear" ? t("chat-composer.cmd_clear_confirm") : undefined) };
    });
    const actions = Array.from(existing.values()).filter((row) => !nativeTarget || !row.agent || row.word === "/model");
    return [...cli, ...actions, ...savedPrompts, ...promptCommands(quickPrompts)];
  }, [commands, native, savedPrompts, quickPrompts, nativeTarget]);
  // Describe a loop only where the session supports it.
  const loop = allCommands.some((c) => c.text === LOOP_TEXT) ? loopHint(draft) : null;
  // Keep an open menu through composition without opening one over the IME candidates.
  const menusShown = useRef({ slash: false, at: false });
  const slashOpen = !disabled && query !== null && (allCommands.length > 0 || slashSkillActive || nativeTarget) && (!composing || menusShown.current.slash);
  const closeSlash = useCallback(() => setDismissed(true), []);
  const rows = useMemo(() => (slashOpen ? rankCommands(allCommands, query, nativeTarget ? allCommands.length : undefined) : []), [slashOpen, query, allCommands, nativeTarget]);
  useEffect(() => setActive(0), [query, skillEnvironment, draftKey]);

  // @: the token just before the caret (lib/mentions.ts)
  const atToken = !disabled && mention && focused && !dismissed && query === null && caret <= draft.length ? mentionAt(mention.addresses ? draft.replace(/＠/gu, "@") : draft, caret) : null;
  // Once a room address has trailing whitespace or matches no roster entry (e.g. CJK/punctuation right after a name), dismiss cleanly.
  const closedAddress = Boolean(mention?.addresses && atToken && (
    /\s$/u.test(atToken.query) ||
    matchAddresses(mention.addresses, atToken.query).length === 0
  ));
  const token = atToken && !closedAddress && (!composing || menusShown.current.at) && atToken.start !== dismissedMention.current &&
    !inlineMentionRanges(contexts, draft).some(({ start, end }) => start <= atToken.start && atToken.start < end) ? atToken : null;
  const mOpen = Boolean(token);
  menusShown.current = { slash: slashOpen, at: mOpen };

  const trackCaret = () => {
    const el = input.current;
    if (el) setCaret(el.selectionStart);
  };
  // `text` at the caret (or the end), a space before it when it would touch a word: a dropped Files entry, a file from the +
  const insertText = (text: string) => {
    const el = input.current;
    const at = el ? Math.min(el.selectionStart, draft.length) : draft.length;
    const before = draft.slice(0, at);
    const lead = before && !/\s$/.test(before) ? " " : "";
    const caret = at + lead.length + text.length;
    changeText(before + lead + text + draft.slice(at), caret);
    setCaret(caret);
    focusAfter(caret);
  };

  // Shared chats attach as links above the input. Other typed @ selections keep their inline labels.
  const pickRow = (r: MentionRow, at: MentionToken | null, attach = false) => {
    let ref: ContextRef | undefined;
    if (r.kind === "session") {
      const q = sessionQuote(r.session);
      ref = newContext("context", q.title, q.url, q.text);
    } else if (r.kind === "room") {
      ref = roomMention(r.id, r.name);
    } else if (r.kind === "task") {
      // A todo_id tag attribute hands a pending question to Main. A mention is a quote only.
      const { id, title } = r.todo;
      ref = newContext("context", "@" + r.name, taskMentionURL(id), JSON.stringify({ todo_id: id, title }));
    } else if (r.kind === "skill") {
      ref = skillContext(r.skill);
    } else if (r.kind === "workspace") {
      const w = workspaceContext(r.workspace, (id) => machineWithHub(id, getState().machines));
      ref = { ...newContext("workspace", w.title, w.url, w.text), attrs: w.attrs };
    } else if (r.kind === "repository") {
      const c = r.context;
      ref = { ...newContext("repository", c.title, c.url, c.text), attrs: c.attrs };
    } else if (r.kind === "file" && !r.dir && mention?.referenceFiles) {
      const path = r.insert.slice(1, -1);
      ref = { id: `file:${path}`, kind: "file", title: r.name, url: "", text: path, attrs: { path, ...mention.referenceFiles } };
    } else if (r.kind === "address" && at) {
      ref = { id: r.id, kind: "context", title: r.name, url: "", text: "", attrs: { room_address: "true" } };
    }
    if (ref) {
      let out: ReturnType<typeof replaceToken> | undefined;
      if (at) {
        if (attach || r.kind === "room") {
          out = replaceToken(draft, at, "");
          changeText(out.text, out.caret, ref);
        } else {
          const name = r.kind === "skill" ? r.skill.name : r.name;
          // A room pick owns its inserted space. Removing it resumes search for a longer address.
          const label = r.kind === "address" ? r.insert : "@" + name.replace(/[\r\n]+/g, " ").trim();
          out = replaceToken(draft, at, r.kind === "address" ? label : label + " ");
          changeText(out.text, out.caret, inlineMention({ ...ref, id: uuid() }, label, at.start));
        }
      } else if (editor) {
        const refs = contexts.filter((existing) => existing.id !== ref.id);
        editor.onChange(draft, [...refs, ref]);
      } else {
        addContext(draftKey, ref);
      }
      if (out) setCaret(out.caret);
      focusAfter(out?.caret);
      return;
    }
    if (r.kind !== "file") return;
    if (!at) return insertText(r.insert);
    if (!r.dir) dismissedMention.current = at.start;
    const out = replaceToken(draft, at, r.insert);
    changeText(out.text, out.caret);
    setCaret(out.caret);
    focusAfter(out.caret);
  };
  // The panel's own rows: the file picker, Plan mode. From a typed @ the token goes first, as cindy's.
  const pickPanel = (p: PanelPick, at: MentionToken | null) => {
    if (p.kind === "row") {
      if (!at) setPlusOpen(false);
      return pickRow(p.row, at);
    }
    if (at) {
      const out = replaceToken(draft, at, "");
      changeText(out.text, out.caret);
      setCaret(out.caret);
    } else setPlusOpen(false);
    if (p.action === "attach") {
      fileInput.current?.click();
      // from the +, the caret goes back to the box as after any other pick (the dialog hands the focus back to it)
      if (!at && hasFinePointer()) focusAfter();
    } else {
      planMode?.toggle();
      focusAfter();
    }
  };
  const closePlus = useCallback((refocus: boolean) => {
    setPlusOpen(false);
    if (refocus) input.current?.focus({ preventScroll: true });
  }, []);
  const togglePlus = () => {
    if (plusOpen) return setPlusOpen(false);
    setPlusOpen(true);
    // one panel at a time: the / palette (and a typed @'s panel) close until the box is typed in again
    setDismissed(true);
    // a touch screen alone: the keyboard goes down and the search box waits for a tap, so no key lands in the covered box
    if (!hasFinePointer()) input.current?.blur();
  };
  // a box turned off takes its + panel with it: it would come back later and take the focus
  useEffect(() => {
    if (disabled) setPlusOpen(false);
  }, [disabled]);

  // A Files panel entry dropped on the box: `@path ` at the caret, as the @ menu types it
  const dropEntry = (e: React.DragEvent): boolean => {
    const entry = droppedEntry(e.dataTransfer);
    if (!entry) return false;
    if (disabled || editor) return true;
    const drop = composerEntryDrop(entry, { mid: machineId, cwd: mention?.cwd });
    if (drop.action === "refuse") {
      toast(drop.toast);
      return true;
    }
    insertText(drop.text);
    return true;
  };

  const pickerCommand = (text: string) => {
    const opened = openPickerCommand(draftKey, text);
    if (opened) changeText("");
    return opened;
  };

  const pick = (c: Command | MentionRow) => {
    if ("kind" in c) {
      setDismissed(true);
      // A slash skill replaces the command with its attached reference.
      pickRow(c, { start: 0, end: draft.length, query: "" }, true);
      return;
    }
    if (c.terminalOnly) {
      toast(c.desc, "info");
      return;
    }
    if (c.confirm && !confirm(c.confirm)) return;
    // `/permissions` opens the permission menu at once; where the chat has no picker it goes in the box as any command
    if (!c.native && c.text === PERMISSIONS_COMMAND && requestPermissionPicker(draftKey)) {
      changeText("");
      setDismissed(true);
      return;
    }
    changeText(c.text);
    setDismissed(true);
    input.current?.focus({ preventScroll: true });
  };

  const onChange = (text: string, nextCaret: number) => {
    const closedAt = dismissedMention.current;
    if (closedAt !== null && mentionAt(text, nextCaret)?.start !== closedAt) dismissedMention.current = null;
    changeText(text, nextCaret);
    setDismissed(false);
    setCaret(nextCaret);
  };
  const onKeyDown = (e: Key): boolean => {
    const pickEnter = e.key === "Enter" && !e.ctrlKey && !e.metaKey && !e.shiftKey && !e.altKey;
    const pickKey = pickEnter || e.key === "Tab";
    const arrow = e.key === "ArrowDown" || e.key === "ArrowUp";
    if (token && (arrow || pickKey) && panel.current?.key(e.key)) {
      e.preventDefault();
      return true;
    }
    if (slashOpen && rows.length) {
      if (arrow) {
        e.preventDefault();
        setActive((a) => (a + (e.key === "ArrowDown" ? 1 : rows.length - 1)) % rows.length);
        return true;
      }
      if (pickKey) {
        e.preventDefault();
        pick(rows[Math.min(active, rows.length - 1)]);
        return true;
      }
    }
    if (e.key === "Escape" && (token || slashOpen)) {
      e.preventDefault();
      e.stopPropagation();
      if (token) dismissedMention.current = token.start;
      setDismissed(true);
      return true;
    }
    return false;
  };
  const slash: SlashPaletteInput | null = slashOpen ? {
    rows, active, onHover: setActive, onPick: pick, onClose: closeSlash,
    query, source: mention, skills: catalog?.skills, within, status, ime: tracker,
  } : null;
  return {
    loop, menuOpen: slashOpen || mOpen, plusOpen, togglePlus, trackCaret, setCaret,
    dropEntry, onChange, onKeyDown, pickerCommand,
    dismiss: () => setDismissed(true),
    reopen: () => setDismissed(false),
    panels: {
      slash, slashSkillActive,
      mention, machineId, planMode, skillEnvironment, catalogMemory, panel, token, closePlus, pickPanel,
      plusOpen: plusOpen && !disabled,
      attach: disabled || editor || mention?.addresses ? undefined : machineId ? "files" as const : "images" as const,
    },
  };
}

export function ComposerMenus({
  slash, slashSkillActive, mention, machineId, planMode, skillEnvironment, catalogMemory,
  panel, token, closePlus, pickPanel, plusOpen, attach,
}: ReturnType<typeof useComposerMenus>["panels"]) {
  const MentionPanel = mention?.workspaces || mention?.repositories ? AssistantComposerPanel : ComposerPanel;
  const commandPalette = (props: SlashPaletteInput) => (
    <SlashPalette {...props} loading={props.status === "loading"} cliLoading={props.status === "loading"} failed={props.status === "error"} active={Math.min(props.active, Math.max(props.rows.length - 1, 0))} />
  );
  return (
    <>
      {slash && (
        <Suspense fallback={null}>
          {slashSkillActive ? (
            <OverlayBoundary open onClose={slash.onClose} fallback={commandPalette(slash)}>
              <Suspense fallback={commandPalette(slash)}>
                <SlashSkillEntry {...slash} />
              </Suspense>
            </OverlayBoundary>
          ) : commandPalette(slash)}
        </Suspense>
      )}
      {token && (
        <Suspense fallback={null}>
          <MentionPanel key={skillEnvironment} memory={catalogMemory} from="at" query={token.query} source={mention} machineId={machineId} attach={attach} plan={planMode} onPick={(p) => pickPanel(p, token)} onClose={closePlus} handle={panel} />
        </Suspense>
      )}
      {plusOpen && (
        <Suspense fallback={null}>
          <MentionPanel key={skillEnvironment} memory={catalogMemory} from="plus" source={mention} machineId={machineId} attach={attach} plan={planMode} onPick={(p) => pickPanel(p, null)} onClose={closePlus} />
        </Suspense>
      )}
    </>
  );
}
