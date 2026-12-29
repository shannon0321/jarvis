// The tray over Main's message box: everything that waits for the owner, and the one place it is answered. One question is a
// card whose choice is sent by the click. Several are a deck that shows one card: a choice slides on to the next question with
// none, its place in the run opens them all to jump to, and the foot sends what is chosen in one go while the rest goes on waiting. What
// is sent leaves the tray at once and becomes the receipt in Main (carry.ts); refused, it comes back with its choice. A worker's question
// can be left to Main instead, as words in its box, and where there is work to check, Main can be asked to have another model look at it
// (to-main.ts). The tray opens by itself and never takes the keyboard: a question asked for (revealNeed) does.
import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type ComponentProps, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent, type RefObject } from "react";
import { flushSync } from "react-dom";
import { t } from "../../i18n";
import { focusComposer } from "../../lib/card-keys";
import { foldTray, needShown, questionOf, setOpenNeed, shownQuestion, useCockpit } from "../../lib/cockpit";
import { clearChoice, isChosen } from "../../lib/decision-batch";
import { supportsCustom } from "../../lib/decision-drafts";
import { onMoves, useAway } from "../../lib/decision-echo";
import { uuid } from "../../lib/format";
import { addContext } from "../../lib/links";
import type { MissionNeed } from "../../lib/mission";
import { MissionContext } from "../../lib/mission-store";
import { prefillPersona } from "../../lib/outbox";
import type { OwnerAction } from "../../lib/owner-actions";
import { hasProof } from "../../lib/proof";
import { href } from "../../lib/router";
import { composing } from "../../lib/send-history";
import { EDITABLE } from "../../lib/shortcuts";
import { TAP_GUARD_MS } from "../../lib/tap-guard";
import { openAsk, type Todo } from "../../lib/todos";
import { isConnectionApproval, isLauncherApproval, isSecretHandoff } from "../../lib/tool-detail";
import { hasFinePointer } from "../../lib/viewport";
import { Button, cx, IconButton, Menu, useMenu, type MenuItem } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { escapeLayerOpen } from "../../ui/overlay";
import { openingCard, useChatTapGuardView } from "../chat/card-tap-guard";
import { sendFromTray } from "../chat/interaction-actions";
import { TrayCard } from "../chat/interaction-card-context";
import { ownerOnly } from "../chat/PermissionCard";
import { begin, carrying, look, move, stands, useDockMoves } from "./carry";
import "./cockpit.css";
import "../../ui/work-mark.css";
import { useMissionPart } from "./mission-context";
import { play, playOut } from "./motion";
import { NeedBody } from "./NeedCard";
import { useRailControls } from "./rail-context";
import { askerOf, NeedSource } from "./NeedSource";
import { askedTask, draftToMain, useHandOver } from "./to-main";
import { useTrayItems, type TrayItem } from "./tray-items";
import { useSwipe } from "./use-swipe";

/** How long a question stands open by itself before it keeps its place. */
const STAYS_MS = 1000;
/** How long a choice is seen on its card before the next question comes. */
const CHOSEN_MS = 120;
/** A card going and the next one coming: how long, and how far from its place each is seen. */
const SLIDE_MS = 220;
const SLIDE_PX = 24;
/** Controls that use Enter themselves. */
const PRESSED = "button, a[href], summary, [role=button]";
/** Parts of the open card whose arrival or departure changes the tray's height. */
const PARTS = ".ck-write, [data-card-frame-actions], [data-proof-waits], [data-proof] [data-turn-images]";
/** Whoever has the keyboard there has a use of its own for a digit. */
const ELSEWHERE = `${EDITABLE}, .xterm, [role=menu], [role=listbox], [role=dialog]`;
/** Minimum queued plain worker questions before QueuePeek offers one-click batch drafting to Main. */
const BATCH_HAND_MIN = 3;
const UNSAFE_DECISION_CATEGORY = /(permission|secret|taint|ask_owner|security|auth|pairing|credential)/i;

export interface BatchHandEntry { todo: Todo; need: MissionNeed }

/** Strict allowlist for batch hand-off to Main: only plain, ordinary worker questions. Permission approvals, secret
 *  inputs, owner-only (`ask_owner`) and S5.1 taint-fenced cards, terminals, pairings, reminders, recovery cards and
 *  high-risk or confirmation-gated decisions are never eligible. */
export function batchHandable(need: MissionNeed): BatchHandEntry | undefined {
  const todo = askedTask(need);
  if (!todo) return undefined;
  const { action } = need;
  switch (action.kind) {
    case "interaction": {
      const ix = action.interaction;
      if (
        ix.kind !== "question"
        || ownerOnly(ix)
        || Boolean(ix.hook_route)
        || Boolean(ix.private)
        || Boolean(ix.secret)
        || Boolean(ix.fields?.length)
        || isSecretHandoff(ix)
        || isLauncherApproval(ix)
        || isConnectionApproval(ix)
        || Boolean(ix.interactive_terminal_id)
        || Boolean(ix.dialog)
        || Boolean(ix.connection)
        || Boolean(ix.elicitation)
        || ix.reversible === false
      ) return undefined;
      return { todo, need };
    }
    case "decision": {
      const d = action.decision;
      if (
        !supportsCustom(d)
        || d.card.risk_level === "high"
        || d.card.actions.some((a) => a.confirm || a.style === "danger")
        || UNSAFE_DECISION_CATEGORY.test(d.card.category ?? "")
        || UNSAFE_DECISION_CATEGORY.test(d.source)
      ) return undefined;
      return { todo, need };
    }
    case "task_action": {
      if (action.action.kind !== "question") return undefined;
      const ask = openAsk(todo);
      if (
        todo.view?.actions?.some((a) => a.id === action.action.id && a.requires_confirm)
        || ask?.default === "never"
        || ask?.why_owner === "irreversible"
        || ask?.why_owner === "visible_to_others"
        || ask?.why_owner === "only_owner_knows"
        || Boolean(ask?.resume_terminal)
        || todo.view?.asks?.some((a) => a.kind === "tool" || a.kind === "secret" || a.kind === "plan" || a.kind === "signin")
      ) return undefined;
      return { todo, need };
    }
    case "room_question":
    case "pairing":
    case "terminal_input":
      return undefined;
    default: {
      const exhaustive: never = action;
      return exhaustive;
    }
  }
}

/** Combines multiple ordinary worker questions into one unsent draft in Main's composer with each unique task attached. */
async function batchDraftToMain(entries: readonly BatchHandEntry[]) {
  if (!entries.length) return;
  const list = entries.map(({ todo, need }) => (need.ask === todo.title ? `- ${need.ask}` : `- ${todo.title}: ${need.ask}`)).join("\n");
  const key = await prefillPersona(t("decisions.hand_many_to_main_words", { count: entries.length, list }));
  const seen = new Set<string>();
  for (const { todo } of entries) {
    if (seen.has(todo.id)) continue;
    seen.add(todo.id);
    addContext(key, { id: uuid(), kind: "context", title: todo.title, url: href({ name: "todos", id: todo.id }), text: "", attrs: { todo_id: todo.id } });
  }
}

/** What is seen of the questions that are `gone` from the tray: the whole of it, or where others wait on, the one open in it. */
const cardOf = (gone: (need: MissionNeed) => boolean, { needs, open }: { needs: readonly MissionNeed[]; open?: MissionNeed }, tray: HTMLElement | null) =>
  needs.every(gone) ? tray : open && gone(open) ? tray?.querySelector<HTMLElement>("[data-open-need]") : null;

/** A scoped tray keeps its own open card and takes keys only within the tray when `aside` is set.
 *  A shared chat stages answers from all its private runs and submits them from the newest deck. */
export function DecisionDock({ late, keyboard, onDismissKeyboard, only, aside, batch }: {
  late?: boolean; keyboard: boolean; onDismissKeyboard: () => void; only?: (need: MissionNeed) => boolean; aside?: boolean;
  batch?: { includes: (need: MissionNeed) => boolean; footer: boolean };
}) {
  // what stands in the dock: the open tray, or its one folded line
  const box = useRef<HTMLElement>(null);
  const every = useMissionPart((mission) => mission.needs), away = useAway();
  const scope = batch?.includes ?? only;
  const inRun = batch ? only : undefined;
  const queue = useMemo(() => scope ? every.filter(scope) : every, [every, scope]);
  const all = useMemo(() => inRun ? queue.filter(inRun) : queue, [queue, inRun]);
  // a question that comes while the card of the answer before it is on its way waits until that one has landed
  const waits = useDockMoves() && !box.current;
  const waiting = useMemo(() => waits ? [] : queue.filter(({ action }) => !away(action)), [queue, away, waits]);
  const needs = useMemo(() => inRun ? waiting.filter(inRun) : waiting, [waiting, inRun]);
  const { openTerminal } = useRailControls();
  const cockpit = useCockpit();
  const [openHere, setOpenHere] = useState<string>(), [foldedHere, setFoldedHere] = useState(false);
  const openNeed = only ? openHere : cockpit.openNeed, setOpen = only ? setOpenHere : setOpenNeed, setFolded = only ? setFoldedHere : foldTray;
  const summoned = !only && cockpit.summoned;
  const batchItems = useTrayItems(waiting);
  const items = inRun ? batchItems.filter(({ need }) => inRun(need)) : batchItems;
  /** The open tray. */
  const root = useRef<HTMLElement>(null);
  /** The tray's height shape as last reported, and how to measure it again when a child (ProofStrip) loads asynchronously. */
  const shaped = useRef<{ shape: string; of: () => string }>({ shape: "", of: () => "" });
  const drawn = useCallback((el: HTMLElement | null) => {
    if (!el) return;
    box.current = el;
    root.current = el.localName === "section" ? el : null;
    const sizes = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(() => {
      const next = shaped.current.of();
      if (next === shaped.current.shape) return stands(el);
      if (el.classList.contains("ck-grows") && el.getAnimations?.().some((a) => a.playState === "running")) stands(el);
      shaped.current.shape = next;
      move(el, next);
    });
    sizes?.observe(el);
    return () => { sizes?.disconnect(); box.current = root.current = null; };
  }, []);
  useLayoutEffect(() => begin(Boolean(late)), []); // eslint-disable-line react-hooks/exhaustive-deps -- as the dock was when it came
  // the dock it stands in, also while there is nothing in it
  const dock = useRef<HTMLElement>(null);
  // a card that arrives under a finger is not pressed by it (card-tap-guard.ts)
  useChatTapGuardView();

  // The one that opened by itself stays open too, once it has stood there a moment: a more pressing one that comes in then
  // stands before it, not in its place. As the page loads the questions come one kind after another.
  // Answered, it gives its place to the one after it; past the last it is the first one's turn again.
  const place = useRef(0);
  const open = shownQuestion(needs, openNeed, place.current);
  const opened = open?.key;
  const now = useRef({ all, needs, open });
  useEffect(() => { now.current = { all, needs, open }; });
  useEffect(() => onMoves((ids, back) => {
    if (back) {
      look("comes", dock.current, box.current, [...document.querySelectorAll<HTMLElement>("[data-echo]")].find((card) => card.dataset.echo!.split(" ").every((id) => ids.has(id))));
      return setOpen(now.current.all.find(({ action }) => ids.has(action.id))?.key);
    }
    // the choice just made is seen on the card that goes
    flushSync(() => {});
    look("goes", dock.current, box.current, cardOf(({ action }) => ids.has(action.id), now.current, box.current));
  }), []);
  // One is no longer theirs to answer, and nobody here has answered it: Main has it, another device was quicker, or it ran out.
  const mission = useContext(MissionContext);
  useEffect(() => mission.subscribe(() => {
    const waiting = new Set(mission.read().needs.map(({ key }) => questionOf(key))), left = ({ key }: MissionNeed) => !waiting.has(questionOf(key));
    if (now.current.needs.some(left)) look("leaves", dock.current, box.current, cardOf(left, now.current, box.current));
  }), [mission]);
  useEffect(() => { place.current = Math.max(0, needs.findIndex((need) => need.key === opened)); }, [needs, opened]);
  useEffect(() => {
    const timer = setTimeout(() => setOpen(opened), STAYS_MS);
    return () => clearTimeout(timer);
  }, [opened]); // eslint-disable-line react-hooks/exhaustive-deps -- where it is said stays the same

  const many = items.length > 1;
  const stages = batchItems.length > 1;
  const cards = batchItems.flatMap(({ card }) => card ?? []);
  const chosen = batchItems.flatMap((item) => item.chosen ? item.card! : []);
  const ready = cards.length > 0 && chosen.length === cards.length;
  const folded = (only ? foldedHere : cockpit.trayFolded) || keyboard;

  // The keyboard. The page gives it to the card itself, never to a button of it: one more Enter after an answer must not send the
  // next. A question that was asked for gets its own keys at once (`own`: Enter allows).
  const typing = useRef(false);
  const onIt = () => { const at = document.activeElement; return !at || at === document.body || Boolean(root.current?.contains(at)); };
  const focusCard = (own?: boolean) => {
    const card = root.current?.querySelector<HTMLElement>("[data-open-need]");
    ((own ? card?.querySelector<HTMLElement>("[data-card-keys]") : null) ?? card)?.focus({ preventScroll: true });
  };
  useLayoutEffect(() => {
    if (!summoned || folded || !opened) return;
    // the one asked for may have been answered meanwhile: another that comes after it came by itself
    if (questionOf(opened) === questionOf(openNeed)) focusCard(true);
    needShown();
  }, [summoned, folded, opened]);
  // the answered card takes the focus along as it leaves: the next one gets it, if the answered one had it
  useLayoutEffect(() => {
    if (typing.current && !folded && (!document.activeElement || document.activeElement === document.body)) focusCard();
  }, [opened, items.length, folded]);

  // when the question now open came up by itself: a digit meant for something else does not answer it
  const cameUp = useRef(0), moved = useRef(false);
  useLayoutEffect(() => {
    cameUp.current = moved.current ? 0 : performance.now();
    moved.current = false;
  }, [opened, folded]);

  // a choice is seen for a moment, then the next question comes; whatever the owner does first goes on from there
  const next = useRef<{ timer: number; run: () => void }>(undefined);
  const goOn = () => {
    const at = next.current;
    next.current = undefined;
    if (!at) return;
    clearTimeout(at.timer);
    at.run();
  };
  useEffect(() => () => clearTimeout(next.current?.timer), []);
  // the card that just left, and whether the run goes back; what no card has taken over by now belongs to none (a fold)
  const gone = useRef<Gone>({ back: false });
  const foot = stages && chosen.length > 0 && (batch?.footer ?? true), sendsAll = chosen.length === batchItems.length;
  useLayoutEffect(() => {
    gone.current = { back: false };
    dock.current = box.current?.closest<HTMLElement>("[data-chat-dock]") ?? dock.current;
    // what gives the tray its height: the question asked in it, one of several an Agent asks too, the field and the button that come with its
    // answer, a task's proof tiles as they arrive, and the tray's own foot
    const shapeOf = () => {
      const card = root.current?.querySelector("[data-open-need]"), parts = card?.querySelectorAll(PARTS).length;
      return folded ? "folded" : [opened, card?.querySelector("[data-card-frame-title]")?.textContent, parts, foot].join(" ");
    };
    shaped.current = { shape: shapeOf(), of: shapeOf };
    move(box.current, shaped.current.shape);
  });
  const at = needs.findIndex((need) => need.key === opened);
  const go = (key: string, back: boolean) => {
    clearTimeout(next.current?.timer);
    next.current = undefined;
    if (key === opened) return;
    moved.current = true;
    gone.current.back = back;
    openingCard();
    setOpen(key);
  };
  const step = (by: 1 | -1, aside = 0) => {
    gone.current.aside = aside;
    go(needs[(at + by + needs.length) % needs.length].key, by < 0);
  };
  const swipe = useSwipe(() => root.current?.querySelector<HTMLElement>("[data-open-need]"), step);
  /** On to the next question with no answer; with none left, to the button that sends them all. */
  const onChosen = () => {
    clearTimeout(next.current?.timer);
    next.current = undefined;
    const left = [...items.slice(at + 1), ...items.slice(0, at)].find((item) => item.card && !isChosen(item.card));
    if (left) {
      const run = () => { moved.current = true; setOpen(left.need.key); };
      next.current = { run, timer: window.setTimeout(goOn, CHOSEN_MS) };
      return;
    }
    confirms.current = onIt();
  };
  const confirms = useRef(false);
  useLayoutEffect(() => {
    if (!confirms.current || !ready) return;
    confirms.current = false;
    root.current?.querySelector<HTMLElement>("[data-testid=tray-send]")?.focus({ preventScroll: true });
  });

  const send = () => {
    if (!chosen.length) return;
    clearTimeout(next.current?.timer);
    next.current = undefined;
    void sendFromTray(chosen);
  };

  const fold = () => {
    setFolded(true);
    typing.current = false;
    if (hasFinePointer()) focusComposer();
  };
  const unfold = () => {
    if (keyboard) onDismissKeyboard();
    moved.current = typing.current = true;
    openingCard();
    setFolded(false);
  };

  // The tray's keys, wherever on the page nothing is being typed. While a menu is open the keys are its own, the digits and arrows it does not
  // take too: the focus stays on the button that opened it, and a digit would answer the card under it.
  const onKey = (e: KeyboardEvent) => {
    const box = root.current, at = e.target instanceof Element ? e.target : document.body;
    if (!box || folded || e.defaultPrevented || e.repeat || e.metaKey || e.ctrlKey || e.altKey || e.shiftKey || composing(e)) return;
    if (escapeLayerOpen() || box.closest("[inert]") || at.closest(ELSEWHERE) || document.querySelector("[aria-modal=true], [role=menu]")) return;
    // keys pressed in another tray are its own, and a look beside the page takes none from elsewhere
    if (!box.contains(at) && (aside || at.closest("[data-decision-dock]"))) return;
    const near = at === document.body || at === document.documentElement || box.contains(at);
    if (e.key === "Escape" && near) fold();
    else if (e.key === "Enter" && near && foot && ready && !at.closest(PRESSED)) send();
    else if ((e.key === "ArrowLeft" || e.key === "ArrowRight") && near && many) step(e.key === "ArrowRight" ? 1 : -1);
    else if (/^[1-9]$/.test(e.key) && (next.current || performance.now() - cameUp.current >= TAP_GUARD_MS)) {
      // pressed while the last choice is still seen, it is for the question after it
      if (next.current) flushSync(goOn);
      const answers = box.querySelectorAll<HTMLButtonElement>("[data-open-need] [data-card-frame] button[aria-pressed]"), n = Number(e.key);
      const answer = answers[n - 1] ?? (n === answers.length + 1 ? box.querySelector<HTMLInputElement>("[data-open-need] [data-own-answer]") : null);
      if (!answer || answer.matches(":disabled")) return;
      if (answer instanceof HTMLInputElement) answer.focus();
      else answer.click();
    } else return;
    e.preventDefault();
    e.stopPropagation();
  };
  const latest = useRef(onKey);
  useEffect(() => { latest.current = onKey; });
  useEffect(() => {
    const key = (e: KeyboardEvent) => latest.current(e);
    document.addEventListener("keydown", key);
    return () => document.removeEventListener("keydown", key);
  }, []);
  // Esc in a field of the tray folds it too: what was typed is kept. A held Enter presses one button once.
  const onKeyInside = (e: ReactKeyboardEvent) => {
    if (e.key === "Enter" && e.repeat && !(e.target as Element).closest(EDITABLE)) return e.preventDefault();
    if (e.key !== "Escape" || e.repeat || folded || composing(e.nativeEvent) || escapeLayerOpen() || !e.currentTarget.contains(e.target as Node)) return;
    e.preventDefault();
    e.stopPropagation();
    fold();
  };

  if (!open) return null;
  const count = t("decisions.waiting", { count: needs.length });
  const card = items[at]?.card;
  // a worker's question can be left to Main: it goes into Main's box as words, and the tray makes way for them
  const task = only ? undefined : askedTask(open);
  const toMain = task && (() => { void draftToMain(task, open); fold(); });
  const batchToMain = only ? undefined : (entries: readonly BatchHandEntry[]) => { void batchDraftToMain(entries); fold(); };

  if (folded) return (
    <button ref={drawn} type="button" data-decision-dock="folded" aria-expanded={false} onMouseDown={(e) => e.preventDefault()} onClick={unfold}
      className="ck-tray flex w-full shrink-0 items-start overflow-hidden rounded-card text-left text-meta font-medium text-ink">
      {/* the line stays at the upper edge as the tray closes to it */}
      <span className="flex h-9 min-w-0 flex-1 items-center gap-2.5 px-3.5 [@media(pointer:coarse)]:h-11">
        <span aria-hidden className="ck-dot" data-s="needs" />{count}
        <Icon name="chevron" size={14} className="ml-auto shrink-0 rotate-180 text-ink-3" />
      </span>
    </button>
  );

  return (
    <section ref={drawn} data-decision-dock={many ? "deck" : "one"} aria-label={count} onKeyDownCapture={onKeyInside}
      onFocus={() => { typing.current = true; }} onBlur={(e) => { if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget)) typing.current = false; }}
      className="ck-tray flex min-h-0 w-full shrink flex-col overflow-clip rounded-card">
      {/* a deck's head, and one with its own button, is 44 px on touch, and its buttons stand over the card's own title, which reaches
          up into it: the room a finger needs for them */}
      <header className={cx("@container flex h-10 shrink-0 items-center gap-2.5 pr-2 pl-3.5", (many || toMain) && "pointer-coarse:h-11", many && "max-[400px]:gap-2")}>
        <span aria-hidden data-lead className="ck-dot" data-s="needs" />
        <h3 className="shrink-0 text-meta font-semibold text-ink">{t("decisions.title")}
          {/* where one stands in the run its button says; how many are chosen is heard here */}
          {foot && <span data-tray-count className="sr-only">{t("decisions.chosen_of", { chosen: chosen.length, total: batchItems.length })}</span>}
        </h3>
        {/* a chat's own tray stands in that chat, which the source would name again */}
        {!only && <NeedSource key={opened} need={open} className="ck-swap" />}
        {/* a list left open was the card's before: each card has its own, under a key that is not its name's beside it */}
        {task && toMain && <HandOver key={`to-main:${opened}`} task={task} action={open.action} many={many} draft={toMain} />}
        {many && <Segments items={items} opened={opened} onOpen={(key, i) => go(key, i < at)} className={cx(!toMain && "ml-auto")} />}
        {many && <QueuePeek items={items} at={at} opened={opened} onOpen={go} onBatchToMain={batchToMain} />}
        <IconButton icon="chevron" label={t("decisions.fold")} onClick={fold} size={28} iconSize={14} className={cx("z-2", !many && !toMain && "ml-auto")} />
      </header>
      <div className="ck-deck" {...many && swipe}>
        <DeckCard key={opened} gone={gone} data-open-need data-need={open.action.kind} tabIndex={-1} onFocusCapture={() => setOpen(opened)}
          className="ck-need ck-card min-h-0 overflow-y-auto overscroll-contain px-3.5 pt-ring pb-3 outline-none">
          <TrayCard.Provider value={{ sends: !stages ? "click" : card ? "foot" : "card", onChosen: stages && card ? onChosen : undefined }}><NeedBody need={open} onTerminal={openTerminal} /></TrayCard.Provider>
        </DeckCard>
      </div>
      {/* on the card's own left edge: the clearing word, not its button's padding, stands under the title and the options' marks */}
      {foot && <footer data-tray-foot className="ck-swap flex min-h-12 shrink-0 items-center justify-between gap-2 border-t border-line px-3.5 py-2">
        <Button size="sm" tone="quiet" className="-ml-2.5" testId="tray-clear" onClick={() => chosen.forEach(clearChoice)}>{t("decisions.clear")}</Button>
        {/* primary once it sends everything: while a card answered on its own waits too, as an approval, that card has the primary press */}
        <Button size="sm" tone={sendsAll ? "primary" : "secondary"} testId="tray-send" onClick={send}>{t(sendsAll ? "decisions.send_all" : "decisions.send_chosen", { count: chosen.length })}</Button>
      </footer>}
    </section>
  );
}

/** The head's way to leave a worker's question to Main: its words go into Main's box, unsent (`draft`). Where the task has checks or proof
 *  there is a second way, in the same button: another model checks the work before the owner answers, asked of Main at once. In a narrow
 *  tray the run needs the room, and the button is its mark alone, its words still heard. */
function HandOver({ task, action, many, draft }: { task: Todo; action: OwnerAction; many: boolean; draft: () => void }) {
  const menu = useMenu(), button = useRef<HTMLButtonElement>(null);
  const { hand } = useHandOver(task, t("cockpit.second_opinion_words"), action);
  const review = hasProof(task) ? hand : undefined;
  const label = t("cockpit.hand_to_main");
  return (
    <>
      <Button ref={button} size="sm" tone="quiet" icon="main" testId="tray-to-main" title={label} onClick={review ? () => menu.openAt(menu.anchor ? null : button.current) : draft}
        aria-haspopup={review ? "menu" : undefined} expanded={review ? Boolean(menu.anchor) : undefined} className={cx("z-2 ml-auto", many && "@max-md:px-2")}>
        <span className={many ? "@max-md:sr-only" : undefined}>{label}</span>
        {review && <Chevron from="down" open={Boolean(menu.anchor)} className="text-ink-3" />}
      </Button>
      {menu.anchor && review && <Menu anchor={menu.anchor} align="right" onClose={menu.close} items={[
        { key: "main", label: t("cockpit.draft_in_main"), icon: "main", onSelect: draft },
        { key: "review", label: t("cockpit.second_opinion"), icon: "review", onSelect: review },
      ]} />}
    </>
  );
}

/** Every question as a piece of one thin line, each a way to it: filled once it has its answer. On a narrow phone they are marks alone. */
function Segments({ items, opened, onOpen, className }: { items: readonly TrayItem[]; opened?: string; onOpen: (key: string, index: number) => void; className?: string }) {
  return (
    <div role="group" aria-label={t("decisions.progress")} style={{ "--pieces": items.length } as CSSProperties} className={cx("ck-segs flex max-w-60 shrink-0 items-center", className)}>
      {items.map(({ need, chosen }, i) => {
        const state = chosen ? "chosen" : "waits";
        return <button key={need.key} type="button" data-seg={state} aria-current={need.key === opened ? "step" : undefined} title={need.ask}
          aria-label={t(`decisions.seg_${state}`, { n: i + 1, title: need.ask })} onClick={() => onOpen(need.key, i)} className="ck-seg" />;
      })}
    </div>
  );
}

/** The open question's place in the run, which opens all of them, the most pressing first, to see and jump to; none is answered here.
 *  When 3+ ordinary, unchosen worker questions wait, offers one quiet draft-to-Main action at the foot while keeping
 *  permissions, secrets, owner-only (`ask_owner`) and S5.1 taint cards strictly out of reach. */
function QueuePeek({ items, at, opened, onOpen, onBatchToMain }: {
  items: readonly TrayItem[];
  at: number;
  opened?: string;
  onOpen: (key: string, back: boolean) => void;
  onBatchToMain?: (entries: readonly BatchHandEntry[]) => void;
}) {
  const menu = useMenu();
  const label = t("decisions.queue", { n: at + 1, total: items.length });
  const handable = useMemo(() => items.flatMap((item) => {
    if (item.chosen) return [];
    const entry = batchHandable(item.need);
    return entry ? [entry] : [];
  }), [items]);
  const rows = items.map(({ need, chosen }, i): MenuItem => {
    const holds = need.todo?.view?.unblocks?.length ?? 0;
    return {
      key: need.key,
      label: need.ask,
      detail: [askerOf(need), holds > 0 && t("decisions.queue_unblocks", { count: holds }), chosen && t("decisions.queue_chosen")].filter(Boolean).join(" · ") || undefined,
      tip: need.ask,
      oneLine: true,
      // as in the line beside: amber while it waits, the tray's orange tick once it has its answer
      lead: <span aria-hidden className="flex size-3.5 shrink-0 items-center justify-center">
        {chosen ? <span data-queue-chosen className="flex size-3.5 items-center justify-center rounded-full bg-accent text-card"><Icon name="check" size={9} /></span> : <span className="ck-dot" data-s="needs" />}
      </span>,
      radio: true,
      checked: need.key === opened,
      onSelect: () => onOpen(need.key, i < at),
    };
  });
  if (onBatchToMain && handable.length >= BATCH_HAND_MIN) {
    rows.push({
      key: "batch-to-main",
      label: t("decisions.hand_many_to_main", { count: handable.length }),
      icon: "main",
      divider: true,
      onSelect: () => onBatchToMain(handable),
    });
  }
  return (
    <>
      <button type="button" data-tray-queue aria-haspopup="menu" aria-expanded={Boolean(menu.anchor)} aria-label={label} title={label} onClick={menu.open}
        className="touch-hit z-2 flex h-7 shrink-0 items-center gap-0.5 rounded-chip px-1.5 text-label text-ink-2 tabular-nums transition-colors duration-(--dur-touch) hover:bg-hover hover:text-ink aria-expanded:bg-hover">
        {at + 1}/{items.length}
        <Chevron from="down" open={Boolean(menu.anchor)} className="text-ink-3" />
      </button>
      {menu.anchor && <Menu anchor={menu.anchor} align="right" width={300} items={rows} onClose={menu.close} />}
    </>
  );
}

/** `aside`: how far a finger had taken it. */
interface Gone { back: boolean; aside?: number; last?: { card: HTMLElement; top: number } }

/** The one card of the deck that shows. It comes in from the side the run goes to, and the one before it leaves by the other. */
function DeckCard({ gone, ...props }: ComponentProps<"div"> & { gone: RefObject<Gone> }) {
  const box = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const el = box.current!, { last, back, aside } = gone.current;
    if (last && !carrying()) slide(el, last, back ? -SLIDE_PX : SLIDE_PX, aside);
    return () => { gone.current.last = { card: el, top: el.scrollTop }; };
  }, [gone]);
  // The title and the buttons are always there, and what stands between them scrolls (cockpit.css): how high the two are, and on which side
  // something is behind them. The field being written in stays in sight between them, as it grows and as a phone's keyboard takes the room; the
  // owner's own words are at the card's end.
  useEffect(() => {
    const el = box.current!, part = (name: string) => el.querySelector<HTMLElement>(`[data-card-frame${name}]`), [head, row] = [part("-head"), part("-actions")];
    const edges = () => {
      el.toggleAttribute("data-over", el.scrollTop > 0);
      // with no buttons the last of it is the card's own edge
      el.toggleAttribute("data-under", el.scrollHeight - el.clientHeight - el.scrollTop > (row?.offsetHeight ? 1 : 12));
    };
    const fit = () => {
      el.style.setProperty("--head", `${head?.offsetHeight ?? 0}px`);
      el.style.setProperty("--row", `${row?.offsetHeight ?? 0}px`);
      const field = el.querySelector<HTMLElement>(":is(input, textarea):focus");
      if (field?.matches("textarea, [data-own-answer]")) el.scrollTop = el.scrollHeight;
      else field?.scrollIntoView?.({ block: "nearest" });
      edges();
    };
    fit();
    el.addEventListener("scroll", edges, { passive: true });
    const sized = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(fit);
    for (const each of [el, part(""), head, row]) if (each) sized?.observe(each);
    return () => { el.removeEventListener("scroll", edges); sized?.disconnect(); };
  });
  return <div ref={box} {...props} />;
}

function slide(el: HTMLElement, { card, top }: NonNullable<Gone["last"]>, from: number, aside = 0) {
  play(el, [{ opacity: 0, transform: `translateX(${from}px)` }, { opacity: 1, transform: "none" }], { duration: SLIDE_MS });
  if (card === el) return;
  card.removeAttribute("data-open-need");
  card.classList.add("ck-gone");
  playOut(card, el.parentElement!, [{ opacity: 1, transform: aside ? `translateX(${aside}px)` : "none" }, { opacity: 0, transform: `translateX(${aside - from}px)` }], { duration: SLIDE_MS });
  card.scrollTop = top;
}
