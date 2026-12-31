// Ported from cindy's MessageActionBar.tsx (Apache-2.0) and modified; see NOTICE.
// The bar under a finished turn's last reply (#5314), after cindy's MessageActionBar as it sits under an assistant
// message, at the owner's request (2026-11-12): Copy message (a ✓ once copied, the copy icon again on the next hover),
// Start a new session where the session can branch, ⋯ More message actions (Quote, Hand to Main chat on an Agent's reply,
// Forward, Use as context), then when the reply was written ("5 minutes ago", the exact time as its tooltip). The pointer over the reply (the element the bar
// is in: MessageActions') or keyboard focus in the bar shows it; it stays REPLY_BAR_LINGER_MS after the pointer leaves,
// then fades (at once with reduced motion), and an open ⋯ menu keeps it. Narration inside a work summary and a reply
// still streaming have no bar: their right-click / long-press menu (MessageActions) has every action, and touch screens
// have MessageActions' copy + ⋯ under the chat's last one instead. The chat's last reply (`pinned`, #5285) keeps its time on screen in its
// place at the end of the bar; the buttons still come only with the pointer. After the time, what the exchange cost or its
// tokens, with cindy's usage card (TurnUsage, #5426): it comes with the pointer like the buttons (cindy shows it on hover),
// and an open card keeps the bar. All of it watches the pointer itself, so the reply around it draws nothing again, and
// none of it is on the first screen (MessageActions loads it lazily).
// MessageActions' menus and text selection share this chunk when opened.
import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { t } from "../../i18n";
import { copyQuietly } from "../../lib/clipboard";
import { mainConversation } from "../../lib/conversation-role";
import { withAddress } from "../../lib/leaving-page";
import { clock } from "../../lib/format";
import { exactTime, relativeTime } from "../../lib/relative-time";
import { getState } from "../../lib/store";
import { workDuration } from "../../lib/work-groups";
import { Button, copyText, cx, Dialog, Menu, toast, type MenuItem } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { IconTurn } from "../../ui/icons/IconTurn";
import { REPLY_BAR_FADE_MS, REPLY_BAR_LINGER_MS } from "../../ui/motion";
import { createTooltipController, TooltipRoot, TooltipTrigger, UiTooltipContent } from "../../ui/UiTooltip";
import { isNoHover } from "../../ui/media-query";
import type { ForwardPick } from "../../lib/forward";
import type { Action } from "./MessageActions";
import { TurnUsage, useUsageWords } from "./TurnUsage";
import { forkReplyID, useChatActions, type ChatActions } from "./chat-actions";
import type { RewindRestore } from "../../lib/rewind";

/** How long the exchange worked, once, quietly after the time of its answer ("Worked for 35m 40s"). */
function WorkTime({ ms, className }: { ms: number; className?: string }) {
  return <span data-work-time className={cx("flex h-6 cursor-default items-center text-[12px] whitespace-nowrap text-ink-3", className)}>{t("lib-work-groups.worked_for", { duration: workDuration(ms) })}</span>;
}

/** The left edge of what shows `el`: the nearest box that clips it sideways (the chat's scroller), or the window's. */
function shownLeft(el: HTMLElement): number {
  for (let box = el.parentElement; box; box = box.parentElement) {
    const style = getComputedStyle(box);
    if (style.overflowX !== "visible" || /paint|strict|content/.test(style.contain)) return Math.max(0, box.getBoundingClientRect().left);
  }
  return 0;
}

/** Place the hover bar beside your bubble (0.375rem away) only when it still exists and fits inside the chat. */
export function placeSideBar(row: HTMLElement, bar: HTMLElement, setBelow: (below: boolean) => void): void {
  if (!row.isConnected || !bar.isConnected) return;
  const gap = 0.375 * (parseFloat(getComputedStyle(document.documentElement).fontSize) || 16);
  setBelow(!(row.getBoundingClientRect().left - gap - bar.offsetWidth >= shownLeft(row)));
}

/** A reply can offer a native fork from either its toolbar or its context menu. */
export function moreActions(itemId: string | undefined, fork: ((itemId: string) => void) | undefined, chat?: boolean): Action[] {
  const reply = forkReplyID(itemId);
  if (!reply || !fork) return [];
  return [{ key: "fork", label: t(chat ? "chat-messageactions.fork_chat" : "chat-messageactions.fork"), icon: "fork", onSelect: () => fork(reply) }];
}

/** Selection is opened from a message action, never drawn on the first screen. */
export function SelectMessageText({ open, onClose, text }: { open: boolean; onClose: () => void; text: string }) {
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={t("chat-messageactions.select_text")}
      footer={
        <>
          <Button tone="quiet" onClick={onClose}>{t("chat-messageactions.done")}</Button>
          <Button tone="primary" onClick={() => { void copyText(withAddress(text)); onClose(); }}>{t("chat-messageactions.copy_all")}</Button>
        </>
      }
    >
      <div className="max-h-[50vh] overflow-y-auto text-sm leading-relaxed whitespace-pre-wrap text-ink select-text [overflow-wrap:anywhere]">{text}</div>
    </Dialog>
  );
}

/** "Save as Prompt…" on a message of yours (#7329): the saved prompt editor over the page, filled with its words (a chunk of
 *  its own, settings/SavedPromptDialog). */
export function savePromptActions(text: string): Action[] {
  if (!text.trim()) return [];
  return [{
    key: "save-prompt", label: t("chat-messageactions.save_as_prompt"), icon: "book",
    onSelect: () => import("../settings/SavedPromptDialog").then(
      (m) => m.openSavedPromptDialog(text),
      (e: unknown) => toast(e instanceof Error ? e.message : String(e), "error"), // the chunk would not load
    ),
  }];
}

/** "Delete", last and in red, on a message only on this device (#4626, the apps' long press): in the right-click / long-press
 *  menu, and for your own bubbles in ⋯. */
export function deleteActions(onDelete: (() => void) | undefined): Action[] {
  return onDelete ? [{ key: "delete", label: t("chat-outboxbubbles.delete"), icon: "trash", danger: true, onSelect: onDelete }] : [];
}

/** "Hand to Main chat…" on a reply Forward can take, in a chat that is not Main while there is a Main: a few words for Main
 *  go with it, and the page stays (QuickDelegatePopover, a chunk of its own, opened beside `at`). */
export function handOverActions(chat: ChatActions | null, itemId: string | undefined, text: string, ts: string | undefined, at: () => { left: number; right: number; top: number; bottom: number }): Action[] {
  if (!chat?.forward || chat.assistant || !itemId || !mainConversation(getState().assistant)?.mid) return [];
  return [{
    key: "hand-to-main", label: t("palette.hand_to_main"), icon: "main",
    onSelect: () => {
      const beside = at();
      return import("./QuickDelegatePopover").then(
        (m) => m.openQuickDelegate({ chatKey: chat.draftKey, chatTitle: chat.title, itemId, text, ts }, beside),
        (e: unknown) => toast(e instanceof Error ? e.message : String(e), "error"), // the chunk would not load
      );
    },
  }];
}

/** `list` with `rows` right above Forward, or at its end where there is none. */
function aboveForward<T extends { key: string }>(list: T[], rows: T[]): T[] {
  const found = list.findIndex((a) => a.key === "forward"), at = found < 0 ? list.length : found;
  return [...list.slice(0, at), ...rows, ...list.slice(at)];
}

type Rewind = NonNullable<ChatActions["rewind"]>;

/** "Rewind to here" (#2436) on a message of yours: "Conversation only" / "Code and conversation", the second asking again (it puts files back too). Off
 *  with the reason as its hint while the session cannot ("Claude only", "Working"…). Each choice waits for the node inside the
 *  menu (it drives Claude's own /rewind, up to a minute) and shows the failure there. */
export function rewindActions(messageId: string | undefined, text: string, rewind: { block: string; code?: boolean; run: Rewind["run"] } | undefined): Action[] {
  if (!messageId || !rewind || !text.trim()) return [];
  const go = (restore: RewindRestore) => () => rewind.run(messageId, text, restore);
  return [
    {
      key: "rewind",
      label: t("rewind.menu"),
      icon: "undo",
      hint: rewind.block || undefined,
      disabled: Boolean(rewind.block),
      onSelect: () => {},
      children: [
        { key: "rewind-conversation", label: t("rewind.conversation"), inline: true, onSelect: go("conversation") },
        ...(rewind.code === false ? [] : [{ key: "rewind-code", label: t("rewind.code_and_conversation"), danger: true, confirm: t("rewind.confirm_code"), inline: true, onSelect: go("code_and_conversation") }]),
      ],
    },
  ];
}

const NO_STORE = () => () => {};

/** `live`'s value while `open` (a menu that shows it), `closed` otherwise: a closed menu does not render again when it
 *  changes (why "Rewind to here" is off changes each time the session starts or stops working). */
function useWhileOpen(live: Rewind["block"] | undefined, open: boolean, closed: string): string {
  const on = open ? live : undefined;
  const get = on ? on.get : () => closed;
  return useSyncExternalStore(on ? on.subscribe : NO_STORE, get, get);
}

/** What a held reply offers first, in this order; the rest is behind one row. */
const HELD = ["copy", "quote", "select", "hand-to-main", "react"];

/** Menu-only actions and their live disabled reasons load with the existing reply controls, not the transcript. */
export function MessageMenu({ anchor, onClose, primary: actions, itemId, text, rewindText, messageId, isUser, onDelete, more, onSelectText, pick, facts }: {
  anchor: HTMLElement | { x: number; y: number };
  onClose: () => void;
  primary: Action[];
  itemId?: string;
  text: string;
  rewindText: string;
  messageId?: string;
  isUser?: boolean;
  onDelete?: () => void;
  more?: boolean;
  onSelectText: () => void;
  pick?: ForwardPick;
  /** When a finished turn's reply came, how long the turn worked and what it used: the last line, where no bar says it. */
  facts?: { ts?: string; usage?: string; usageMs?: number };
}) {
  const chat = useChatActions();
  const [rest, setRest] = useState(false);
  const used = useUsageWords(facts?.usage, chat?.assistant);
  const rewind = isUser ? chat?.rewind : undefined;
  const block = useWhileOpen(rewind?.block, true, "");
  const own = more ? actions.filter((a) => a.key === "forward" || a.key === "context") : [...actions];
  if (!more && isNoHover()) own.splice(1, 0, {
    key: "select", label: t("chat-messageactions.select_text"), icon: "read", onSelect: onSelectText,
  });
  const primary = aboveForward(own, handOverActions(chat, isUser ? undefined : itemId, text, pick?.ts,
    () => (anchor instanceof HTMLElement ? anchor.getBoundingClientRect() : { left: anchor.x, right: anchor.x, top: anchor.y, bottom: anchor.y })));
  const extras = [
    ...moreActions(forkReplyID(itemId, isUser), chat?.fork, chat?.assistant),
    ...rewindActions(messageId, rewindText, rewind && { block, code: rewind.code, run: rewind.run }),
    ...(isUser && chat?.canCompose ? savePromptActions(text) : []),
    ...deleteActions(onDelete),
  ];
  let items: MenuItem[] = [...primary, ...extras].map((a, i) => ({ ...a, divider: i === primary.length && i > 0 }));
  const send = chat?.forward;
  if (!more && send && pick && !chat?.pick) items.push({
    key: "pick", label: t("chat-messageactions.pick"), icon: "check", divider: true, onSelect: () => send(pick, true),
  });
  if (isNoHover() && !isUser) {
    const others = items.filter((item) => !HELD.includes(item.key)).map((item) => ({ ...item, divider: false }));
    const said = [facts?.ts && clock(facts.ts), facts?.usageMs !== undefined && t("lib-work-groups.worked_for", { duration: workDuration(facts.usageMs) }), used].filter(Boolean).join(" · ");
    items = rest ? others : [
      ...HELD.flatMap((key) => items.filter((item) => item.key === key)),
      ...(others.length ? [{ key: "rest", label: t("chat-messageactions.rest"), icon: "more" as const, divider: true, submenu: true, onSelect: () => setRest(true) }] : []),
      ...(said ? [{ key: "facts", label: said, note: true, dim: true, divider: true, onSelect: () => {} }] : []),
    ];
  }
  return (
    <Menu
      anchor={anchor instanceof HTMLElement ? anchor : null}
      point={anchor instanceof HTMLElement ? undefined : anchor}
      onClose={onClose}
      items={items}
      side={more ? "top" : undefined}
      width={items.some((i) => i.hint || i.key === "fork" || i.key === "hand-to-main") ? 200 : 168}
    />
  );
}

/** How often the time is worked out again while the pointer is over the reply (cindy's 30 s): only then, so a long chat
 *  holds no timer per reply. */
const TIME_TICK_MS = 30_000;

const BUTTON = "flex size-6 shrink-0 items-center justify-center rounded-full text-ink-3 transition-[background-color,color,scale,transform] duration-150 ease-(--ease-out-strong) hover:bg-hover-2 active:scale-[0.92] motion-reduce:transition-none";
const REVEAL = "transition-[opacity,translate,transform] duration-200 ease-(--ease-out-strong)";

/** `itemId`: where "Start a new session" branches, when the conversation can. `more`: the message's actions (Copy and
 *  Select have their own controls); no ⋯ without any others. `pinned`: the
 *  chat's last message, whose time stays shown without the pointer. `usage`: what the exchange used (lib/turn-usage.ts
 *  usageKey), `usageMs` how long it worked (said after the time), `persona` a Persona conversation's plain cost. */
export function ReplyBar({ text, ts, itemId, more: actions, pinned, usage, usageMs, ttftMs, persona, reaction }: {
  reaction?: React.ReactNode;
  text: string; ts?: string; itemId?: string; more: Action[]; pinned?: boolean; usage?: string; usageMs?: number; ttftMs?: number; persona?: boolean;
}) {
  const chat = useChatActions();
  const branch = moreActions(itemId, chat?.fork, chat?.assistant)[0];
  const ref = useRef<HTMLDivElement>(null);
  const [hovered, setHovered] = useState(false);
  const [visible, setVisible] = useState(false);
  const [copied, setCopied] = useState(false);
  const [now, setNow] = useState(() => Date.now());
  const [menu, setMenu] = useState<HTMLElement | null>(null);
  const more = aboveForward(actions.filter((a) => a.key !== "copy" && a.key !== "select"),
    handOverActions(chat, itemId, text, ts, () => menu!.getBoundingClientRect()));
  const [card, setCard] = useState(false);
  const [tooltip] = useState(() => createTooltipController<string>());

  // the pointer over the reply: the element this bar is in
  useEffect(() => {
    const reply = ref.current?.parentElement;
    if (!reply) return;
    const enter = () => setHovered(true);
    const leave = () => setHovered(false);
    reply.addEventListener("mouseenter", enter);
    reply.addEventListener("mouseleave", leave);
    if (reply.matches(":hover")) enter(); // it came in while the pointer was there
    return () => {
      reply.removeEventListener("mouseenter", enter);
      reply.removeEventListener("mouseleave", leave);
    };
  }, []);

  useEffect(() => {
    if (!hovered) {
      // a quick way back in cancels this, so the bar does not flicker
      const linger = window.setTimeout(() => setVisible(false), REPLY_BAR_LINGER_MS);
      return () => clearTimeout(linger);
    }
    setVisible(true);
    // the ✓ goes on the way back in, not as the bar fades (it would snap back mid-fade)
    setCopied(false);
    setNow(Date.now());
    const tick = window.setInterval(() => setNow(Date.now()), TIME_TICK_MS);
    return () => clearInterval(tick);
  }, [hovered]);

  // a pinned reply's time is on screen without the pointer, so it keeps up by itself (one reply in a chat is pinned)
  useEffect(() => {
    if (!pinned) return;
    setNow(Date.now());
    const tick = window.setInterval(() => setNow(Date.now()), TIME_TICK_MS);
    return () => clearInterval(tick);
  }, [pinned]);

  const time = relativeTime(ts, now);
  // with the pointer, an open ⋯ menu or keyboard focus in it: the whole bar; otherwise nothing, or (`pinned`) the time only
  const shown = visible || Boolean(menu) || card;
  const fade = shown
    ? "translate-y-0 opacity-100"
    : pinned
      ? "pointer-events-none translate-y-[2px] opacity-0 group-has-[:focus-visible]/bar:pointer-events-auto group-has-[:focus-visible]/bar:translate-y-0 group-has-[:focus-visible]/bar:opacity-100 motion-reduce:translate-y-0"
      : "pointer-events-none translate-y-[2px] opacity-0 has-[:focus-visible]:pointer-events-auto has-[:focus-visible]:translate-y-0 has-[:focus-visible]:opacity-100 motion-reduce:translate-y-0";
  const fadeStyle = { transitionDuration: shown ? "200ms" : `${REPLY_BAR_FADE_MS}ms` };
  const copyLabel = t("chat-messageactions.copy_message");
  const moreLabel = t("chat-replybar.more_actions");
  return (
    <div
      ref={ref}
      data-reply-bar
      // hidden on touch screens, which have the copy + ⋯ row (MessageActions); the keyboard shows it (:focus-visible,
      // so a click does not keep it after the pointer leaves)
      className={cx(
        "mt-1.5 hidden h-6 items-center gap-0.5 [@media(hover:hover)]:flex",
        pinned ? "group/bar" : cx(REVEAL, fade),
      )}
      style={pinned ? undefined : fadeStyle}
      onFocus={() => setNow(Date.now())}
    >
      <TooltipRoot controller={tooltip} delay={280} disabled={Boolean(menu)}>
        <UiTooltipContent side="top" sideOffset={6}>
          {(state) => (typeof state.payload === "string" ? state.payload : null)}
        </UiTooltipContent>
      </TooltipRoot>
      {/* the time first, at the reply's left edge, where it stays whether the buttons show or not; the buttons come in
          after it with the pointer */}
      {time && (
        <time dateTime={ts} title={exactTime(ts)} className="flex h-6 cursor-default items-center text-[12px] whitespace-nowrap text-ink-3">
          {time}
        </time>
      )}
      {usageMs !== undefined && <WorkTime ms={usageMs} className="ml-1.5" />}
      <div className={cx("flex items-center gap-0.5", (time || usageMs !== undefined) && "ml-1", pinned && cx(REVEAL, fade))} style={pinned ? fadeStyle : undefined}>
        {reaction}
        <TooltipTrigger
          controller={tooltip}
          payload={copyLabel}
          render={
            <button
              type="button"
              aria-label={copyLabel}
              onClick={async () => {
                if (await copyQuietly(withAddress(text))) setCopied(true);
              }}
              className={cx(BUTTON, !copied && "hover:text-ink")}
            />
          }
        >
          <IconTurn turn="copy-check" on={copied} size={14} />
        </TooltipTrigger>
        {branch && (
          <TooltipTrigger
            controller={tooltip}
            payload={branch.label}
            render={
              <button
                type="button"
                aria-label={branch.label}
                onClick={() => void branch.onSelect()}
                className={cx(BUTTON, "hover:text-ink")}
              />
            }
          >
            <Icon name={branch.icon} size={14} />
          </TooltipTrigger>
        )}
        {more.length > 0 && (
          <TooltipTrigger
            controller={tooltip}
            payload={moreLabel}
            render={
              <button
                type="button"
                aria-label={moreLabel}
                aria-haspopup="menu"
                aria-expanded={Boolean(menu)}
                onClick={(e) => setMenu(menu ? null : e.currentTarget)}
                className={cx(BUTTON, "hover:text-ink", menu && "bg-hover-2 text-ink")}
              />
            }
          >
            <Icon name="more" size={14} />
          </TooltipTrigger>
        )}
      </div>
      {usage &&
        (pinned ? (
          // a pinned reply's time stays; what it cost comes with the pointer, as the buttons do
          <span data-usage-fade className={cx("flex items-center", REVEAL, fade)} style={fadeStyle}>
            <TurnUsage usage={usage} ms={usageMs} ttftMs={ttftMs} persona={persona} onOpen={setCard} />
          </span>
        ) : (
          <TurnUsage usage={usage} ms={usageMs} ttftMs={ttftMs} persona={persona} onOpen={setCard} />
        ))}
      {menu && <Menu anchor={menu} onClose={() => setMenu(null)} items={more} width={more.some((a) => a.hint) ? 200 : 184} />}
    </div>
  );
}
