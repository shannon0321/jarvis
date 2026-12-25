// The column on the page's right, the task rail or a side panel, comes, goes or gives its place to the other as one movement: its
// edge sweeps, and the page slides after it as it does after the sidebar's (sidebar-fold.ts). The widths change once, in the layout
// of the change itself; after that only transforms move.
import { Component } from "react";
import { exitsPlay } from "../lib/busy-motion";
import { asItStands, DEPTH, play } from "./cockpit/motion";
import { seePage, slidePage, type SeenPage } from "./sidebar-fold";

interface Props {
  /** The page beside it: what comes or goes along with its page stands at once. */
  page: string;
  /** What stands there, "" for nothing. */
  column: string;
}
interface Was { page: SeenPage; edge: number; column: HTMLElement | null; width: number; stands?: () => void }

const standing = () => document.querySelector<HTMLElement>("[data-stage] > :is([data-rail=standing], aside):not([inert])");
const edgeOf = (...columns: (HTMLElement | null | undefined)[]) => Math.min(innerWidth, ...columns.flatMap((el) => el?.getBoundingClientRect().left ?? []));
const shell = () => document.querySelector<HTMLElement>("[data-app-shell]");

/** Draws nothing. A class: only getSnapshotBeforeUpdate sees where things were right before the change. */
export class RightColumn extends Component<Props> {
  /** The page that was last on the screen. */
  private seen = "";
  private sweeping?: Animation;
  /** The column on its way out: the element itself, no likeness of it. */
  private leaving?: HTMLElement;

  getSnapshotBeforeUpdate(prev: Props): Was | null {
    if (prev.column === this.props.column || this.seen !== this.props.page || !exitsPlay()) return null;
    const column = standing();
    return { page: seePage(), edge: edgeOf(column, this.leaving), column, width: column?.offsetWidth ?? 0, stands: column ? asItStands(column) : undefined };
  }

  componentDidMount() { this.arrive(); }

  componentDidUpdate(_prev: Props, _state: unknown, was: Was | null) {
    if (this.seen !== this.props.page) this.arrive();
    // once its neighbours have the widths they measure as they come, and before the page is painted
    if (was) queueMicrotask(() => this.slide(was));
  }

  componentWillUnmount() { this.rest(); }

  /** A page has come: it is on the screen with the next frame. */
  private arrive() {
    this.rest();
    requestAnimationFrame(() => { this.seen = this.props.page; });
  }

  private slide(was: Was) {
    this.rest();
    const column = standing(), edge = edgeOf(column);
    slidePage(was.page);
    // the one that stands there now rides the edge from where it was; where none does, the one that stood there rides it out
    if (column) this.sweep(column, was.edge - edge, 0);
    else if (was.column) this.sweep(this.putBack(was.column, was), was.edge - innerWidth + was.width, was.width);
  }

  private sweep(column: HTMLElement, from: number, to: number) {
    if (from === to) return;
    const sweeping = this.sweeping = play(column, [{ transform: `translateX(${from}px)` }, { transform: `translateX(${to}px)` }], { ...DEPTH, fill: "forwards" });
    shell()!.dataset.sliding = from > to ? "in" : "out";
    const done = () => { if (this.sweeping === sweeping) this.rest(); };
    void sweeping?.finished.then(done, done);
  }

  /** For the eyes alone, and as it stood. */
  private putBack(column: HTMLElement, { width, stands }: Was) {
    this.leaving = column;
    column.inert = true;
    column.setAttribute("aria-hidden", "true");
    Object.assign(column.style, { position: "absolute", inset: "0 0 0 auto", width: `${width}px` });
    column.querySelectorAll("iframe").forEach((frame) => frame.remove());
    document.querySelector("[data-stage]")!.append(column);
    stands?.();
    return column;
  }

  private rest() {
    this.sweeping?.cancel();
    this.leaving?.remove();
    this.sweeping = this.leaving = undefined;
    delete shell()?.dataset.sliding;
  }

  render() { return null; }
}
