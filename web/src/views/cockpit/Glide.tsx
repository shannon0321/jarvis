import { Component, createRef, type ReactNode } from "react";
import { prefersReducedMotion } from "../../lib/busy-motion";
import { COLLAPSE_MS, DEPTH, play, TICK_MS } from "./motion";

/** The part of the page a row, or the ground under some, takes up. */
interface Span { top: number; bottom: number }
interface Was extends Span { key: string; row: HTMLElement; left: number; width: number; height: number; opacity: number; ground: HTMLElement | null }

const rowsOf = (root: HTMLElement) => [...root.querySelectorAll<HTMLElement>("[data-flip]")];
const groundOf = (row: HTMLElement) => row.closest<HTMLElement>(".ck-ground");
/** How much of its end a row that is still opening or closing does not show. */
const cutOff = (style: CSSStyleDeclaration) => parseFloat(style.clipPath.split(" ")[2] ?? "") || 0;
/** A row that shows all but `short` px of its end. */
const cut = (short: number) => `inset(0px 0px ${Math.max(0, short)}px)`;
/** From the first of some rows to the last. */
const spanOf = (rows: Span[]): Span => ({ top: rows[0].top, bottom: rows.at(-1)!.bottom });

/** Which of `places` stay when the fewest are taken out for the rest to only go up: their positions in the list. */
function inOrder(places: number[]): Set<number> {
  const length: number[] = [], before: number[] = [];
  let last = -1;
  places.forEach((place, i) => {
    length[i] = 1;
    before[i] = -1;
    for (let j = 0; j < i; j++) if (places[j] < place && length[j] >= length[i]) [length[i], before[i]] = [length[j] + 1, j];
    if (last < 0 || length[i] > length[last]) last = i;
  });
  const kept = new Set<number>();
  for (; last >= 0; last = before[last]) kept.add(last);
  return kept;
}

/**
 * Moves a list as one piece when what it holds changes. Every row, heading and ground goes from the span it took up to the one it
 * takes up now, on one curve. What was there and what is there now are one list, in order: what is new opens
 * between its neighbours, what has left closes up between them, and what went past others does both. So nothing lies over
 * anything else on the way, whenever the next change comes. Work that just finished folds into today's heading instead
 * (`data-flip-home`).
 * `order` says what is listed: while it stays, nothing has moved and nothing is measured.
 * A class: only getSnapshotBeforeUpdate sees where things were right before the change.
 */
export class Glide extends Component<{ order: string; children: ReactNode; className?: string }> {
  root = createRef<HTMLDivElement>();
  private running: Animation[] = [];
  /** What is closing up, and the ground it stood on. */
  private leaving = new Map<HTMLElement, HTMLElement | null>();

  /** What is seen, from the top: rows on their way out too. */
  getSnapshotBeforeUpdate(prev: { order: string }): Was[] | null {
    if (prev.order === this.props.order || !this.root.current || prefersReducedMotion()) return null;
    return rowsOf(this.root.current).map((row): Was => {
      const gone = row.closest<HTMLElement>("[data-leaving]"), seen = gone ?? row;
      const { top, bottom, left, width, height } = seen.getBoundingClientRect(), style = getComputedStyle(seen);
      return { key: row.dataset.flip!, row, top, bottom: bottom - cutOff(style), left, width, height, opacity: gone ? Number(style.opacity) : 1, ground: gone ? this.leaving.get(gone) ?? null : groundOf(row) };
    }).sort((a, b) => a.top - b.top);
  }

  componentDidUpdate(_props: unknown, _state: unknown, before: Was[] | null) {
    const root = this.root.current;
    if (!before?.length || !root) return;
    // what was still on its way has been seen where it was: from there on it goes to where it stands now
    this.rest();
    const rows = rowsOf(root);
    const now = rows.map((row) => row.getBoundingClientRect());
    if (!now[0]?.height) return;
    // read with the rest, before anything moves: once it is on its way it measures where it came from
    const home: DOMRect | undefined = now[rows.findIndex((row) => "flipHome" in row.dataset)];
    const place = new Map(rows.map((row, i) => [row.dataset.flip!, i]));
    const stayed = before.filter(({ key }) => place.has(key));
    const kept = new Map([...inOrder(stayed.map(({ key }) => place.get(key)!))].map((i) => [stayed[i].key, stayed[i]]));
    const grounds = new Map<HTMLElement, { from: Span[]; to: Span[] }>();
    const spans = (ground: HTMLElement) => grounds.get(ground) ?? grounds.set(ground, { from: [], to: [] }).get(ground)!;
    for (const was of before) if (was.ground) spans(was.ground).from.push(was);

    // from the end: what is new opens at the end of all that stood before the next row that stayed
    let next = before.length;
    for (let i = rows.length - 1; i >= 0; i--) {
      const row = rows[i], to = now[i], was = kept.get(row.dataset.flip!), ground = groundOf(row);
      if (was) next = before.indexOf(was);
      const edge = before[next - 1]?.bottom ?? before[0].top;
      const from: Span = was ?? { top: edge, bottom: edge };
      const down = from.top - to.top, short = to.height - (from.bottom - from.top);
      if (Math.abs(down) >= .5 || short >= .5) {
        this.run(row, [{ transform: `translateY(${down}px)`, clipPath: cut(short) }, { transform: "none", clipPath: cut(0) }]);
      }
      if (!ground) continue;
      const part = spans(ground);
      part.to.unshift(to);
      if (!part.from.length) part.from.push(from);
    }
    for (const [ground, { from, to }] of grounds) {
      if (!to.length) continue;
      const was = spanOf(from), is = spanOf(to);
      this.run(ground, [{ transform: `translateY(${was.top - is.top}px) scaleY(${(was.bottom - was.top) / (is.bottom - is.top)})` }, { transform: "none" }], "::before");
    }

    // and what has left closes up at the end of the row before it that stayed
    const frame = root.getBoundingClientRect();
    let edge = now[0].top;
    for (const was of before) {
      if (kept.get(was.key) === was) edge = now[place.get(was.key)!].bottom;
      else if (was.bottom > was.top && was.bottom > frame.top && was.top < frame.bottom) this.leave(root, was, was.key.startsWith("fresh:") && home?.height ? home : undefined, edge, frame);
    }
  }

  componentWillUnmount() {
    this.rest();
  }

  private run(el: HTMLElement, frames: Keyframe[], pseudoElement?: string) {
    const animation = play(el, frames, { ...DEPTH, pseudoElement });
    if (animation) this.running.push(animation);
    return animation;
  }

  private rest() {
    for (const animation of this.running.splice(0)) animation.cancel();
    for (const box of this.leaving.keys()) box.remove();
    this.leaving.clear();
  }

  /** The row itself, or its likeness where it stands elsewhere now, on its way out: it closes up at `edge`, or folds into `home`. */
  private leave(root: HTMLElement, { row, ground, top, bottom, left, width, height, opacity }: Was, home: DOMRect | undefined, edge: number, frame: DOMRect) {
    // the ground it stood on goes with it once that is gone too
    const box = document.createElement("div");
    if (ground) box.className = "ck-ground";
    box.dataset.leaving = ground?.isConnected ? "row" : "ground";
    box.inert = true;
    box.setAttribute("aria-hidden", "true");
    Object.assign(box.style, { left: `${left - frame.left}px`, top: `${top - frame.top}px`, width: `${width}px` });
    const line = row.isConnected ? row.cloneNode(true) as HTMLElement : row;
    box.append(line);
    root.append(box);
    let animation: Animation | undefined;
    if (home) {
      // on a way of its own, over the rest: no longer a line of the list
      delete line.dataset.flip;
      animation = play(box, [{ transform: "none", opacity: 1 }, { opacity: 1, offset: .45 }, { transform: `translateY(${home.top + home.height / 2 - (top + bottom) / 2}px) scale(.94,.42)`, opacity: 0 }], { duration: COLLAPSE_MS, easing: "cubic-bezier(.5,0,.2,1)", fill: "forwards" });
    } else {
      this.leaving.set(box, ground);
      animation = this.run(box, [{ transform: "none", clipPath: cut(height - (bottom - top)), opacity }, { transform: `translateY(${edge - top}px)`, clipPath: cut(height), opacity: 0 }]);
    }
    const gone = () => box.remove();
    if (animation) animation.finished.then(gone, gone);
    else gone();
  }

  render() {
    return <div ref={this.root} className={this.props.className}>{this.props.children}</div>;
  }
}

/** The tick of finished work: its stroke is drawn once. */
export function DrawnTick() {
  return (
    <svg viewBox="0 0 20 20" aria-hidden className="size-5 shrink-0 text-green" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round">
      <circle cx="10" cy="10" r="8.6" opacity=".35" />
      <path pathLength="1" d="m6.2 10.4 2.6 2.6 5-5.6" ref={(el) => {
        if (!el || el.dataset.drawn) return;
        el.dataset.drawn = "true";
        el.style.strokeDasharray = "1";
        play(el, [{ strokeDashoffset: 1 }, { strokeDashoffset: 0 }], { duration: TICK_MS, delay: 120, fill: "backwards" });
      }} />
    </svg>
  );
}
