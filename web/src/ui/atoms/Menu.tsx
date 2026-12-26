import { useEffect, useId, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useLightLayer } from "../../lib/back-close";
import { composing } from "../../lib/send-history";
import { activation, edge, enabled, keyIntent, type MenuItem } from "../menu-model";
import { MenuPanel, type MenuPlacement } from "./MenuPanel";
import { MenuRow, NoteRow, RenameRow } from "./MenuRows";
import { focusables, NARROW_QUERY, useMedia, useYieldToModal } from "../overlay";

/** How long a row's "Close" confirmation waits for the second choice before it asks no more. */
const CONFIRM_MS = 4000;

const errMessage = (e: unknown) => (e instanceof Error ? e.message : String(e));

/** One open submenu: its rows (loaded when they come from a function), the row that opened it and where that row is. */
interface Sub {
  from: number;
  items: MenuItem[];
  rect: { left: number; right: number; top: number; bottom: number };
  loading?: boolean;
  error?: string;
}

/** A menu next to its anchor (a button, or a row's ⋯), or at the pointer (`point`, a right click). ↑ ↓ move, → opens a
 *  submenu and ← goes back, Enter chooses, Esc closes, Tab closes it and moves on, a row's letter chooses it, ⌫
 *  chooses the close action. A row can ask again before it runs (`confirm`), turn into an input (`rename`), open a
 *  submenu (`children`) or show its work and failure inside the menu (`inline`). A menu without those keys is the
 *  plain one it always was. */
export function Menu({
  items,
  anchor,
  point,
  onClose,
  align = "left",
  side = "bottom",
  width = 208,
  maxHeight,
  header,
  headerAsWritten = false,
  focusScoped = false,
  container,
}: {
  items: MenuItem[];
  anchor: HTMLElement | null;
  /** Opens at this pointer position instead of next to `anchor`. */
  point?: { x: number; y: number };
  onClose: () => void;
  align?: "left" | "right";
  side?: "top" | "bottom";
  width?: number;
  /** A cap under the window's own height: a long list (a queue of 20) stays beside its button instead of covering
   *  the page. Its submenus keep the window's. */
  maxHeight?: number;
  header?: string;
  /** The header is or holds a name (a space's, a tab's, a worktree's): drawn as written. A label header is drawn in
   *  capitals, which would rewrite the name ("weather" as "WEATHER"). */
  headerAsWritten?: boolean;
  /** Only this menu and its trigger own its keyboard actions (terminal toolbar). */
  focusScoped?: boolean;
  /** Where the menu is put instead of the page's body: a full-screen layer above the menus' own (the image editor),
   *  whose look (its `dark`) the menu then takes. */
  container?: Element | null;
}) {
  const id = useId();
  const [subs, setSubs] = useState<Sub[]>([]); // the open submenus: depth d (d ≥ 1) is subs[d - 1]
  const [actives, setActives] = useState<number[]>([-1]); // the highlighted row of each level
  const [confirming, setConfirming] = useState<string | null>(null);
  const [renaming, setRenaming] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [failure, setFailure] = useState<{ depth: number; text: string } | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const asking = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const loads = useRef(0);
  const rows = useRef<(HTMLElement | null)[][]>([]);
  // The highlight last moved by a key, not the pointer: a row it lands on past a cut edge is scrolled into view
  const keyed = useRef(false);
  // What had the focus as the menu opened (its button, a row's ⋯), read on the first render, before a row can take it.
  const [opener] = useState(() => {
    const el = document.activeElement;
    return el && el !== document.body && (el instanceof HTMLElement || el instanceof SVGElement) ? el : null;
  });
  // On a narrow screen Back closes the menu first, like the drawer and the sheets, instead of leaving the page (#5132).
  // A row that opens a sheet or a panel takes the menu's entry over (back-close reuses an entry closed a tick before).
  useLightLayer(true, onClose, useMedia(NARROW_QUERY));
  useYieldToModal(true, onClose);

  const levels = [items, ...subs.map((s) => s.items)];
  // the key handler is registered once and reads this: what the menu is now
  const live = useRef({ levels, actives, subs, confirming, renaming, busy });
  live.current = { levels, actives, subs, confirming, renaming, busy };

  const setActive = (depth: number, index: number) => {
    setActives((a) => {
      const next = a.slice(0, depth + 1);
      for (let i = next.length; i < depth; i++) next[i] = -1;
      next[depth] = index;
      return next;
    });
    const it = live.current.levels[depth]?.[index];
    // moving to another row takes the question back; the pointer leaving (-1) does not: a finger lifting off sends that
    if (index >= 0 && it?.key !== live.current.confirming) setConfirming(null);
  };
  const closeSubsTo = (depth: number) => {
    setSubs((s) => (s.length > depth ? s.slice(0, depth) : s));
    setActives((a) => (a.length > depth + 1 ? a.slice(0, depth + 1) : a));
  };
  const openSub = (depth: number, index: number, focus: boolean) => {
    const { levels: ls, subs: open } = live.current;
    const it = ls[depth]?.[index];
    const el = rows.current[depth]?.[index];
    if (!it?.children || !el) return;
    if (open[depth]?.from === index) {
      if (focus) setActives((a) => [...a.slice(0, depth + 1), a[depth + 1] >= 0 ? a[depth + 1] : edge(open[depth].items, false)]);
      return;
    }
    const r = el.getBoundingClientRect();
    const rect = { left: r.left, right: r.right, top: r.top, bottom: r.bottom };
    const token = ++loads.current;
    const put = (sub: Sub) => {
      setSubs((s) => [...s.slice(0, depth), sub]);
      setActives((a) => [...a.slice(0, depth + 1), focus ? edge(sub.items, false) : -1]);
    };
    setFailure(null);
    if (typeof it.children !== "function") return put({ from: index, items: it.children, rect });
    put({ from: index, items: [], rect, loading: true });
    const settle = (patch: Partial<Sub>) => {
      if (loads.current !== token) return; // another row's submenu has replaced it since
      setSubs((s) => s.map((x, d) => (d === depth ? { ...x, ...patch, loading: false } : x)));
      const items = patch.items;
      if (focus && items) setActives((a) => [...a.slice(0, depth + 1), edge(items, false)]);
    };
    it.children().then((list) => settle({ items: list }), (e) => settle({ error: errMessage(e) }));
  };

  // A click on a row focuses that row, and the row is gone once the menu closes: a Dialog the row opens notes it as
  // where the focus goes back, and closing it left the focus on body. From the keyboard the focus never left the
  // menu's button (the highlight is drawn), so give it back there first: to the opener, else the anchor, else the
  // anchor's first control (a sidebar row whose ⋯ shows only under the pointer). Only when the focus is still ours:
  // in this menu, or lost to body.
  const handBack = () => {
    const active = document.activeElement;
    const ours = !active || active === document.body || active.closest("[data-menu]")?.getAttribute("data-menu") === id;
    if (!ours) return;
    for (const el of [opener, anchor, ...(anchor ? focusables(anchor) : [])]) {
      if (!el?.isConnected) continue;
      el.focus({ preventScroll: true });
      if (document.activeElement === el) return;
    }
  };
  const run = async (depth: number, it: MenuItem) => {
    setConfirming(null);
    setFailure(null);
    handBack();
    if (!it.inline) {
      void it.onSelect();
      if (!it.submenu && !it.keepOpen) onClose();
      return;
    }
    setBusy(it.key);
    try {
      await it.onSelect();
      onClose();
    } catch (e) {
      setFailure({ depth, text: errMessage(e) });
      setBusy(null);
    }
  };
  const choose = (depth: number, index: number, focus: boolean) => {
    const { levels: ls, confirming: asked, busy: working } = live.current;
    const it = ls[depth]?.[index];
    if (!it || working) return;
    switch (activation(it, asked)) {
      case "children":
        return openSub(depth, index, focus);
      case "rename":
        setFailure(null);
        return setRenaming(it.key);
      case "confirm":
        setFailure(null);
        setConfirming(it.key);
        clearTimeout(asking.current);
        asking.current = setTimeout(() => setConfirming(null), CONFIRM_MS); // the question lapses if nobody answers
        return;
      case "run":
        return void run(depth, it);
    }
  };
  const commitRename = async (depth: number, key: string, rename: NonNullable<MenuItem["rename"]>, name: string) => {
    setBusy(key);
    setFailure(null);
    try {
      await rename.commit(name);
      handBack(); // the input had it
      onClose();
    } catch (e) {
      setFailure({ depth, text: errMessage(e) });
      setBusy(null);
    }
  };
  const hover = (depth: number, index: number) => {
    clearTimeout(timer.current);
    const { levels: ls, subs: open } = live.current;
    const it = ls[depth]?.[index];
    if (!enabled(it)) return;
    keyed.current = false;
    setActive(depth, index);
    // a submenu opens (and the one beside it closes) a moment after the pointer settles on a row, so a pointer
    // crossing rows on its way to the submenu does not swap it
    if (it.children) timer.current = setTimeout(() => openSub(depth, index, false), 100);
    else if (open.length > depth) timer.current = setTimeout(() => closeSubsTo(depth), 100);
  };
  useEffect(() => () => {
    clearTimeout(timer.current);
    clearTimeout(asking.current);
  }, []);

  useEffect(() => {
    // pointerdown, not mousedown: lifting the finger after a long press that opened the menu sends a compatibility
    // mousedown at the finger, outside the menu, which closed it at once. A tap outside still closes it.
    const down = (e: PointerEvent) => {
      // A pointer target may be window/document, not an Element: only an actual Node can go to contains.
      const t = e.target;
      if ((t instanceof Element && t.closest(`[data-menu="${CSS.escape(id)}"]`)) || (t instanceof Node && anchor?.contains(t))) return;
      onClose();
    };
    const key = (e: KeyboardEvent) => {
      const { levels: ls, actives: act, subs: open, renaming: renamed } = live.current;
      if (composing(e) || renamed) return; // an input in the menu takes its own keys
      const target = e.target instanceof Element ? e.target : null;
      if (focusScoped && e.target !== anchor && target?.closest("[data-menu]")?.getAttribute("data-menu") !== id) return;
      const typing = target instanceof HTMLElement && (target.matches("input, textarea, select") || target.isContentEditable);
      // a field elsewhere on the page keeps its letters and its Backspace
      if (typing && (e.key.length === 1 || e.key === "Backspace" || e.key === "Delete")) return;
      const depth = open.length;
      const intent = keyIntent(e, ls[depth], act[depth] ?? -1, depth);
      if (intent.type === "none") return;
      if (intent.type === "leave") {
        // the focus is on the menu's button (the highlight is drawn), so the browser's Tab goes on from there; not
        // stopped either, so a Dialog the menu sits in still keeps Tab inside
        handBack();
        return onClose();
      }
      e.preventDefault();
      e.stopPropagation();
      keyed.current = true;
      if (intent.type === "close") {
        handBack(); // a row the pointer chose to confirm may have it
        onClose();
      } else if (intent.type === "back") closeSubsTo(depth - 1);
      else if (intent.type === "move") setActive(depth, intent.index);
      else choose(depth, intent.index, true);
    };
    addEventListener("pointerdown", down);
    addEventListener("keydown", key, true);
    return () => {
      removeEventListener("pointerdown", down);
      removeEventListener("keydown", key, true);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- the handlers read `live`; only the menu's anchor and close change them
  }, [anchor, onClose, id, focusScoped]);

  const cancelRename = (depth: number) => {
    // Restore focus to the opener and keep the renamed row highlighted for the next menu key.
    const index = live.current.levels[depth]?.findIndex((it) => it.key === live.current.renaming) ?? -1;
    handBack();
    setRenaming(null);
    setFailure(null);
    keyed.current = true;
    if (index >= 0) setActive(depth, index);
  };

  const panel = (depth: number, place: MenuPlacement, sub?: Sub) => {
    const items = levels[depth];
    const levelRows = rows.current[depth] ??= [];
    const heading = sub ? undefined : header;
    const readingLabel = items.length > 0 && items.every((item) => item.note) ? heading ?? items[0].label : undefined;
    return (
      <MenuPanel
        key={sub ? `${sub.from}-${depth - 1}` : "root"}
        id={id}
        rowCount={items.length}
        active={actives[depth] ?? -1}
        renaming={renaming}
        failure={failure?.depth === depth ? failure.text : undefined}
        rows={levelRows}
        keyed={keyed}
        place={place}
        maxHeight={sub ? undefined : maxHeight}
        header={heading}
        headerAsWritten={headerAsWritten}
        readingLabel={readingLabel}
        loading={sub?.loading}
        loadError={sub?.error}
        onMouseEnter={() => clearTimeout(timer.current)}
        onMouseLeave={() => live.current.subs.length <= depth && setActive(depth, -1)}
      >
        {items.map((item, index) => {
          const refCb = (el: HTMLElement | null) => {
            levelRows[index] = el;
          };
          const { key, rename } = item;
          const row = item.heading ? (
            <div key={key} ref={refCb} role="presentation" className="relative z-10 px-2.5 pt-2 pb-1 text-[11px] font-medium text-ink-3">
              {item.label}
            </div>
          ) : item.note ? (
            <NoteRow key={key} item={item} refCb={refCb} />
          ) : renaming === key && rename ? (
            <RenameRow
              key={key}
              label={item.label}
              rename={rename}
              busy={busy === key}
              onCommit={(name) => void commitRename(depth, key, rename, name)}
              onCancel={() => cancelRename(depth)}
              refCb={refCb}
            />
          ) : (
            <MenuRow
              key={key}
              item={item}
              asking={confirming === key}
              working={busy === key}
              refCb={refCb}
              onHover={() => !item.disabled && hover(depth, index)}
              onChoose={() => choose(depth, index, false)}
            />
          );
          return [
            item.divider && index > 0 && <div key={`${key}-sep`} role="separator" className="mx-1.5 my-1 h-px bg-line/80" />,
            row,
          ];
        })}
      </MenuPanel>
    );
  };

  return createPortal(
    <>
      {panel(0, { anchor, point, align, side, width })}
      {subs.map((sub, i) => panel(i + 1, { rect: sub.rect, width }, sub))}
    </>,
    container ?? document.body,
  );
}
