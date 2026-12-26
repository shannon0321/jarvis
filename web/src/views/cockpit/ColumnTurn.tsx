// The pages of the right column give their place to each other inside it: what lies deeper comes over the last one from the right,
// and goes out there again. Nothing beside it moves.
import { Component, createRef, type KeyboardEvent, type ReactNode } from "react";
import { exitsPlay } from "../../lib/busy-motion";
import { columnScroll, lastMove } from "../../lib/entry";
import { setLit } from "../../lib/lit";
import { EDITABLE } from "../../lib/shortcuts";
import { endPress } from "../../ui/overlay";
import { asItStands, DEPTH, play, playOut } from "./motion";

interface Props {
  /** What it shows: a task by its id. */
  page: string;
  /** How many steps were taken in it. */
  depth: number;
  /** How far down it was when it was left for something opened from it. */
  at?: number;
  /** What has the middle: the column changes at once along with it. Null: the whole screen turns, a phone's. */
  beside: string | null;
  children: ReactNode;
}
interface Was { page: HTMLElement; from: string; returningFrom?: string; held: boolean; stands: () => void }
/** The keyboard goes to a page's name, else to its first row; one whose code is still on its way has it itself until then. */
export const enter = (page: HTMLElement) => (page.querySelector<HTMLElement>("h2[tabindex]") ?? page.querySelector<HTMLElement>("[data-rail-stop]") ?? page).focus({ preventScroll: true });
/** Words half written somewhere keep the keyboard. */
const writing = () => Boolean(document.activeElement?.matches(EDITABLE) && (document.activeElement as HTMLTextAreaElement).value);

/** A class: only getSnapshotBeforeUpdate sees the page as it stood. */
export class ColumnTurn extends Component<Props> {
  private page = createRef<HTMLDivElement>();
  private going?: { key: string; el: HTMLElement };
  private coming?: Animation;

  private list = () => this.page.current?.querySelector<HTMLElement>("[data-rail-scroll], [data-task-scroll]");
  private scrolled = () => this.list()?.scrollTop ?? 0;
  private comeBack() { const { at } = this.props, list = this.list(); if (at && list) list.scrollTop = at; }

  componentDidMount() { columnScroll(this.scrolled); this.comeBack(); }
  componentWillUnmount() { columnScroll(undefined); setLit(null); }

  getSnapshotBeforeUpdate(prev: Props): Was | null {
    if (prev.page === this.props.page) return null;
    const page = this.page.current!;
    const returningFrom = this.going?.el.isConnected && this.going.key === this.props.page
      ? getComputedStyle(this.going.el).transform
      : undefined;
    return { page, from: getComputedStyle(page).transform, returningFrom, held: page.contains(document.activeElement), stands: asItStands(page) };
  }

  componentDidUpdate(prev: Props, _state: unknown, was: Was | null) {
    if (!was) return;
    const { depth, beside } = this.props, page = this.page.current!, way = depth > prev.depth ? "on" : lastMove(), back = way === "back", turns = way && beside === prev.beside;
    this.going?.el.remove();
    this.coming?.cancel();
    // the press that turned it ends with it: its second half would open whatever has come under the pointer or has the keyboard now.
    // And the row under the pointer has gone without a word, with the light it cast
    endPress();
    setLit(null);
    this.comeBack();
    if (was.held || turns && !writing()) {
      const from = back && (
        [...page.querySelectorAll<HTMLElement>("[data-rail-task]")].find((row) => row.dataset.railTask === prev.page)
        ?? [...page.querySelectorAll<HTMLElement>("[data-blocker]")].find((row) => row.dataset.blocker === `task:${prev.page}`)
        ?? [...page.querySelectorAll<HTMLElement>("[data-wait-row]")].find((row) => row.dataset.waitRow === prev.page)
      );
      if (from) from.focus({ preventScroll: true }); else enter(page);
    }
    if (!turns || beside === null || !exitsPlay()) return;
    this.going = { key: prev.page, el: was.page };
    playOut(was.page, page.parentElement!, [{ transform: was.from }, { transform: `translateX(${back ? "100%" : "-24%"})` }], DEPTH, was.stands);
    const start = was.returningFrom && was.returningFrom !== "none" ? was.returningFrom : undefined;
    this.coming = play(page, back ? [{ transform: start ?? "translateX(-24%)" }, { transform: "none" }]
      : [{ transform: start ?? "translateX(100%)", zIndex: 1 }, { transform: "none", zIndex: 1 }], DEPTH);
  }

  /** Up and down go from row to row, in the list of all and in a goal alike. */
  private onKeyDown = (e: KeyboardEvent) => {
    const step = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0, target = e.target as HTMLElement;
    if (!step || e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented || target.closest(EDITABLE)) return;
    const stops = [...this.page.current!.querySelectorAll<HTMLElement>("[data-rail-stop]")].filter((el) => el.getClientRects().length && !el.closest("[inert]"));
    const here = target.closest("[data-rail-stop]") ?? target.closest("[data-flip]")?.querySelector("[data-rail-stop]") ?? null;
    const next = stops[Math.min(stops.length - 1, Math.max(0, stops.indexOf(here as HTMLElement) + step))];
    if (!next) return;
    e.preventDefault();
    next.focus();
  };

  render() {
    return (
      <div onKeyDown={this.onKeyDown} className="relative min-h-0 flex-1 overflow-clip bg-inherit">
        <div key={this.props.page} ref={this.page} data-column-page tabIndex={-1} className="absolute inset-0 flex min-w-0 flex-col bg-inherit outline-none">{this.props.children}</div>
      </div>
    );
  }
}
