import { Component, createRef, type ReactNode } from "react";
import { exitsPlay, prefersReducedMotion } from "../../lib/busy-motion";
import { COLLAPSE_MS, DEPTH, HEAD_ANSWER_DELAY_MS, HEAD_LIT_MS, play, SPRING_END, SPRING_TIMES, springDone, TICK_MS, Way } from "./motion";

/** The part of the page a row, or the ground under some, takes up (legacy flat-list mode for MissionRail). */
interface Span { top: number; bottom: number }
interface Was extends Span { key: string; row: HTMLElement; left: number; width: number; height: number; opacity: number; ground: HTMLElement | null }

/** One measured unit of a unified tree, relative to the tree root's upper-left edge. */
interface TreeStand {
  el: HTMLElement;
  key: string;
  inSheet?: string;
  zone?: string;
  up?: string;
  holds: string[];
  sticky: boolean;
  section?: string;
  top: number;
  bottom: number;
  left: number;
  width: number;
  height: number;
  titleLeft: number;
  trunkX?: number;
  trunkStart?: number;
  elbowY: number;
}

interface PlateState { x: number; y: number; vx: number; vy: number; h: number; vh: number; under?: string; flying?: boolean }
interface SeenUnit extends TreeStand { y: number; vy: number; h: number; vh: number; leaving?: boolean; look?: HTMLElement; plate?: PlateState }
interface MovingUnit { top: Way; tall: Way; gone?: SeenUnit; look?: HTMLElement; plate?: { x: Way; y: Way; h: Way; clipUnder?: string } }
interface RailLine { x: number; top: number; bottom: number; vt?: number; vb?: number }
interface RailTrack { x: number; topAt: (t: number) => number; botAt: (t: number) => number; vtAt: (t: number) => number; vbAt: (t: number) => number }
interface GroundSeen { top: number; bottom: number; vt: number; vb: number }
interface SectionSeen { top: number; v: number }
interface FocusSaved { flipKey: string; selector: string }
interface ScrollSaved { key: string; viewTop: number; scrollTop: number }

interface TreeSnapshot {
  before: Map<string, SeenUnit>;
  looks: Map<string, HTMLElement>;
  railsBefore: Map<string, RailLine>;
  groundsBefore: Map<string, GroundSeen>;
  sectionsBefore: Map<string, SectionSeen>;
  focus?: FocusSaved;
  scroll?: ScrollSaved;
  scroller: HTMLElement | null;
}

type GlideSnapshot = { mode: "list"; rows: Was[] } | { mode: "tree"; data: TreeSnapshot } | { mode: "focus"; focus?: FocusSaved } | null;

const MAX_PLATES = 3;
const DEFAULT_ELBOW_Y = 10.5;
const rowsOf = (root: HTMLElement) => [...root.querySelectorAll<HTMLElement>("[data-flip]")];
const groundOf = (row: HTMLElement) => row.closest<HTMLElement>(".ck-ground");
const cutOff = (style: CSSStyleDeclaration) => parseFloat(style.clipPath.split(" ")[2] ?? "") || 0;
const cut = (short: number) => `inset(0px 0px ${Math.max(0, short)}px)`;
const spanOf = (rows: Span[]): Span => ({ top: rows[0].top, bottom: rows.at(-1)!.bottom });

function clockNow(): number {
  if (typeof document !== "undefined" && document.timeline && typeof document.timeline.currentTime === "number") {
    return document.timeline.currentTime;
  }
  return performance.now();
}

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

const SCRUB_ATTRS = ["data-flip", "data-sheet", "data-up", "data-zone", "data-holds", "data-rail-stop", "data-ground", "id"];

function scrubClone(el: HTMLElement): HTMLElement {
  const clean = (node: Element) => {
    for (const attr of SCRUB_ATTRS) node.removeAttribute(attr);
  };
  clean(el);
  el.style.visibility = "";
  el.style.transform = "";
  el.style.clipPath = "";
  for (const child of el.querySelectorAll("[data-flip], [data-sheet], [data-up], [data-zone], [data-holds], [data-rail-stop], [data-ground], [id]")) clean(child);
  return el;
}

const FOCUS_ATTRS = ["data-rail-task", "data-agent-row", "data-supervisor", "data-branch-head", "data-toggle-collab", "data-open-todo"] as const;
const escapeAttr = (value: string) => (typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(value) : value.replace(/["\\]/g, "\\$&"));

function saveFocus(root: HTMLElement): FocusSaved | undefined {
  const active = document.activeElement;
  if (!(active instanceof HTMLElement) || !root.contains(active)) return undefined;
  const unit = active.closest<HTMLElement>("[data-flip]");
  if (!unit?.dataset.flip) return undefined;
  for (const attr of FOCUS_ATTRS) {
    const val = active.getAttribute(attr);
    if (val !== null) return { flipKey: unit.dataset.flip, selector: `[${attr}="${escapeAttr(val)}"]` };
  }
  return { flipKey: unit.dataset.flip, selector: "button, a" };
}

function restoreFocus(root: HTMLElement, saved: FocusSaved | undefined) {
  if (!saved) return;
  if (document.activeElement && document.activeElement !== document.body && root.contains(document.activeElement)) return;
  const unit = root.querySelector<HTMLElement>(`[data-flip="${escapeAttr(saved.flipKey)}"]`);
  if (!unit) return;
  const target = unit.matches(saved.selector) ? unit : unit.querySelector<HTMLElement>(saved.selector);
  target?.focus({ preventScroll: true });
}

export interface GlideProps {
  /** Key string representing structural order, expansion, and geometry-affecting content; unchanged order skips all measurements. */
  order: string;
  children: ReactNode;
  className?: string;
  /** Enables the unified single-tree transaction engine (velocity-preserving DEPTH spring, opaque plates, single trunk lines, rounded ground). */
  tree?: boolean;
  /** Called once a tree change settles (including non-animated/reduced-motion changes). */
  onSettled?: () => void;
}

/**
 * Moves a list or unified tree as one piece when what it holds changes.
 *
 * - Default list mode (`MissionRail`): every row, heading and `.ck-ground` glides on DEPTH; finished `fresh:` rows fold into `data-flip-home`.
 * - Tree mode (`tree` prop, `TaskPage` unified single tree): one transaction `seen → commit → rest → play` on one clock and one critically
 *   damped spring (`Way` with preserved velocity on interruption). Units that keep their order glide; units that cross others travel on an
 *   opaque plate (title-on-title crossfade, capped at 3 plates); shut branches take rows under their head without scaling text; a branch opens
 *   or shuts as one clipped sheet; per-parent solid trunk lines take over (cut by their sheet edge while opening/closing) while `[data-moving]`
 *   hides per-row CSS pieces; `[data-ground]` moves by `clip-path: inset(... round 14px)`.
 */
export class Glide extends Component<GlideProps> {
  root = createRef<HTMLDivElement>();
  plates = createRef<HTMLDivElement>();

  // Legacy flat-list mode state (MissionRail)
  private running: Animation[] = [];
  private leaving = new Map<HTMLElement, HTMLElement | null>();

  // Unified tree mode state
  private stands = new Map<string, TreeStand>();
  private units = new Map<string, MovingUnit>();
  private closing = new Map<string, MovingUnit>();
  private rails = new Map<string, RailTrack>();
  private grounds = new Map<string, { top: Way; bottom: Way }>();
  private groundRects = new Map<string, { top: number; bottom: number }>();
  private groundWrapTops = new Map<HTMLElement, number>();
  private sections = new Map<string, { el: HTMLElement; top: number }>();
  private sectionWays = new Map<string, Way>();
  private runs: Animation[] = [];
  private start = -1e9;
  private moving = false;
  private width = 0;
  private originTop = 0;
  private resizeObserver: ResizeObserver | null = null;

  private readonly handleVisibility = () => {
    if (typeof document !== "undefined" && document.hidden && this.moving) this.settleTree(true);
  };

  componentDidMount() {
    if (!this.props.tree) return;
    document.addEventListener("visibilitychange", this.handleVisibility);
    if (typeof ResizeObserver !== "undefined" && this.root.current) {
      this.resizeObserver = new ResizeObserver((entries) => {
        const nextWidth = entries[0]?.contentRect.width;
        if (this.moving && typeof nextWidth === "number" && this.width > 0 && Math.abs(nextWidth - this.width) >= 1) {
          this.settleTree(true);
        }
      });
      this.resizeObserver.observe(this.root.current);
    }
  }

  componentWillUnmount() {
    this.rest();
    if (this.props.tree) {
      document.removeEventListener("visibilitychange", this.handleVisibility);
      this.resizeObserver?.disconnect();
      this.resizeObserver = null;
      this.settleTree(false);
    }
  }

  getSnapshotBeforeUpdate(prev: GlideProps): GlideSnapshot {
    if (prev.order === this.props.order || !this.root.current) return null;
    if (prefersReducedMotion()) {
      if (this.props.tree) {
        if (this.moving) this.settleTree(false);
        return { mode: "focus", focus: saveFocus(this.root.current) };
      }
      return null;
    }
    if (this.props.tree) {
      if (!exitsPlay()) return { mode: "focus", focus: saveFocus(this.root.current) };
      return { mode: "tree", data: this.captureTreeBefore() };
    }
    return { mode: "list", rows: this.captureListBefore() };
  }

  componentDidUpdate(_props: GlideProps, _state: unknown, snapshot: GlideSnapshot) {
    if (!snapshot || !this.root.current) return;
    if (snapshot.mode === "focus") {
      restoreFocus(this.root.current, snapshot.focus);
      this.props.onSettled?.();
    } else if (snapshot.mode === "tree") {
      this.commitTree(snapshot.data);
    } else {
      this.commitList(snapshot.rows);
    }
  }

  // ── Unified tree engine (`tree` mode) ───────────────────────────────────────

  private nowSec(): number {
    return Math.min(SPRING_END, Math.max(0, (clockNow() - this.start) / 1000));
  }

  /** One layout read of all live tree units and ground offsets relative to the root's upper-left edge. */
  private readTree(): void {
    const root = this.root.current;
    if (!root) return;
    const o = root.getBoundingClientRect();
    this.width = o.width;
    this.originTop = o.top;
    const list = [...root.querySelectorAll<HTMLElement>("[data-flip], [data-sheet]")].filter((el) => !el.closest("[data-plates]"));
    const stands = new Map<string, TreeStand>();
    for (const el of list) {
      const key = el.dataset.flip ?? `sheet:${el.dataset.sheet}`;
      const r = el.getBoundingClientRect();
      const titleEl = el.querySelector<HTMLElement>("[data-flip-title]");
      const titleLeft = titleEl ? titleEl.getBoundingClientRect().left - r.left : 0;
      const inSheet = el.parentElement?.closest<HTMLElement>("[data-sheet]")?.dataset.sheet;
      const anchor = el.querySelector<HTMLElement>(":scope > [data-trunk-anchor], :scope > button > [data-trunk-anchor], [data-trunk-anchor]");
      const anchorRect = anchor && !anchor.closest("[data-flip]")?.isSameNode(el) ? undefined : anchor?.getBoundingClientRect();
      const trunkX = el.dataset.trunkX !== undefined
        ? (r.left - o.left) + Number(el.dataset.trunkX)
        : anchorRect ? anchorRect.left + anchorRect.width / 2 - o.left - 0.5 : undefined;
      const trunkStart = el.dataset.trunkStart !== undefined
        ? Number(el.dataset.trunkStart)
        : anchorRect ? anchorRect.bottom - r.top : undefined;
      // Where its trunk turns into it, as the stylesheet draws it now (it is lower on a touch screen), so that the moving
      // lines meet the resting ones.
      const elbowTop = parseFloat(getComputedStyle(el).getPropertyValue("--ut-elbow-top"));
      const elbowY = Number.isFinite(elbowTop) ? elbowTop + 0.5 : el.dataset.elbowY !== undefined ? Number(el.dataset.elbowY) : DEFAULT_ELBOW_Y;
      const section = el.closest<HTMLElement>("[data-flip-section]")?.dataset.flipSection;
      stands.set(key, {
        el, key, inSheet, zone: el.dataset.zone, up: el.dataset.up, section,
        holds: el.dataset.holds ? el.dataset.holds.split(" ").filter(Boolean) : [],
        sticky: el.dataset.stickyUnit !== undefined,
        top: r.top - o.top, bottom: r.bottom - o.top, left: r.left - o.left, width: r.width, height: r.height,
        titleLeft, trunkX, trunkStart, elbowY,
      });
    }
    this.stands = stands;
    this.sections.clear();
    for (const sec of root.querySelectorAll<HTMLElement>("[data-flip-section]")) {
      const k = sec.dataset.flipSection;
      if (k && !sec.closest("[data-plates]")) this.sections.set(k, { el: sec, top: sec.getBoundingClientRect().top - o.top });
    }
    this.groundRects.clear();
    this.groundWrapTops.clear();
    for (const g of root.querySelectorAll<HTMLElement>("[data-ground]")) {
      const parent = g.offsetParent instanceof HTMLElement ? g.offsetParent : root;
      const pr = parent.getBoundingClientRect();
      this.groundWrapTops.set(g, pr.top - o.top);
      if (g.dataset.ground && g.dataset.groundBox !== undefined) {
        const gr = g.getBoundingClientRect();
        if (gr.height > 0) this.groundRects.set(g.dataset.ground, { top: gr.top - o.top, bottom: gr.bottom - o.top });
      }
    }
  }

  /** Analytical positions and velocities right before commit — zero DOM layout reads when already moving. */
  private captureTreeBefore(): TreeSnapshot {
    const root = this.root.current!;
    if (!this.moving) this.readTree();
    const t = this.moving ? this.nowSec() : SPRING_END;
    const before = new Map<string, SeenUnit>();
    for (const [key, r] of this.stands) {
      const m = this.moving ? this.units.get(key) : undefined;
      before.set(key, {
        ...r,
        y: m?.top ? m.top.at(t) : r.top,
        vy: m?.top ? m.top.v(t) : 0,
        h: m?.tall ? m.tall.at(t) : r.height,
        vh: m?.tall ? m.tall.v(t) : 0,
        plate: m?.plate ? {
          x: m.plate.x.at(t), y: m.plate.y.at(t), vx: m.plate.x.v(t), vy: m.plate.y.v(t),
          h: m.plate.h.at(t), vh: m.plate.h.v(t), under: m.plate.clipUnder,
        } : undefined,
      });
    }
    if (this.moving) {
      // Closing boxes live in `this.closing` separately from live destinations in `this.units`, so a capped overflow
      // row's destination entry is never overwritten by its closing box.
      for (const [key, m] of this.closing) {
        if (!m.gone || before.has(key)) continue;
        before.set(key, {
          ...m.gone,
          y: m.top.at(t), vy: m.top.v(t), h: m.tall.at(t), vh: m.tall.v(t),
          leaving: true,
          look: m.look,
          plate: m.plate ? {
            x: m.plate.x.at(t), y: m.plate.y.at(t), vx: m.plate.x.v(t), vy: m.plate.y.v(t),
            h: m.plate.h.at(t), vh: m.plate.h.v(t), under: m.plate.clipUnder,
          } : undefined,
        });
      }
    }
    const looks = new Map<string, HTMLElement>();
    for (const [key, u] of before) {
      if (!u.leaving || u.plate) {
        if (u.look) looks.set(key, u.look);
        else if (u.el.isConnected) looks.set(key, u.el.cloneNode(true) as HTMLElement);
      }
    }
    const railsBefore = this.moving && this.rails.size
      ? new Map([...this.rails].map(([k, r]) => [k, { x: r.x, top: r.topAt(t), bottom: r.botAt(t), vt: r.vtAt(t), vb: r.vbAt(t) }]))
      : this.linesOf(this.stands);
    const groundsBefore = this.moving && this.grounds.size
      ? new Map([...this.grounds].map(([k, g]) => [k, { top: g.top.at(t), bottom: g.bottom.at(t), vt: g.top.v(t), vb: g.bottom.v(t) }]))
      : new Map([...this.groundRects].map(([k, r]) => [k, { top: r.top, bottom: r.bottom, vt: 0, vb: 0 }]));
    const sectionsBefore = new Map<string, SectionSeen>();
    for (const [k, s] of this.sections) {
      const w = this.moving ? this.sectionWays.get(k) : undefined;
      sectionsBefore.set(k, { top: w ? w.at(t) : s.top, v: w ? w.v(t) : 0 });
    }

    const scroller = root.closest<HTMLElement>("[data-task-scroll], [data-rail-scroll]");
    let scroll: ScrollSaved | undefined;
    if (scroller && scroller.scrollTop > 2) {
      const scrollerTop = scroller.getBoundingClientRect().top;
      const firstVisible = [...before.values()]
        .filter((u) => !u.leaving && !u.sticky && !u.key.startsWith("sheet:"))
        .sort((a, b) => a.y - b.y)
        .find((u) => this.originTop + u.y + u.h > scrollerTop + 4);
      if (firstVisible) {
        scroll = { key: firstVisible.key, viewTop: this.originTop + firstVisible.y - scrollerTop, scrollTop: scroller.scrollTop };
      }
    }
    return { before, looks, railsBefore, groundsBefore, sectionsBefore, focus: saveFocus(root), scroll, scroller };
  }

  private commitTree(snap: TreeSnapshot) {
    const root = this.root.current;
    const layer = this.plates.current;
    if (!root || !layer) return;

    this.stopTree();
    restoreFocus(root, snap.focus);
    this.readTree();

    const { before, looks, railsBefore, groundsBefore, sectionsBefore, scroll, scroller } = snap;
    const after = this.stands;
    if (!before.size || !after.size) {
      this.settleTree(true);
      return;
    }

    const order = [...before.values()].sort((a, b) => a.y - b.y);
    // A sheet acts as a transparent wrapper only when it was already open at rest before AND stays open after.
    // Whenever a sheet opens, shuts, or is interrupted mid-flight, it moves as one sheet unit and owns all of its children.
    const settledSheet = (name: string) => {
      const b = before.get(`sheet:${name}`);
      return Boolean(b && !b.leaving && b.h >= b.height - 0.5 && after.has(`sheet:${name}`));
    };
    const was = order.filter((u) => {
      if (u.inSheet !== undefined && !settledSheet(u.inSheet)) return false;
      if (u.key.startsWith("sheet:") && settledSheet(u.key.slice(6))) return false;
      return true;
    });
    const is = [...after.values()].filter((u) => {
      if (u.inSheet !== undefined && !settledSheet(u.inSheet)) return false;
      if (u.key.startsWith("sheet:") && settledSheet(u.key.slice(6))) return false;
      return true;
    });

    const place = new Map(is.map((u, i) => [u.key, i]));
    // Only units that remained in the same parent and zone can stay in LIS order; units that crossed tiers/branches
    // always travel (never causing a branch head like `wait` or `done` to be ejected from `kept` when many rows cross it).
    const sameHome = (u: SeenUnit) => {
      if (u.leaving) return false;
      const nextUnit = after.get(u.key);
      return Boolean(nextUnit && u.up === nextUnit.up && u.zone === nextUnit.zone && u.inSheet === nextUnit.inSheet);
    };
    const both = was.filter((u) => place.has(u.key) && sameHome(u));
    const keptIdx = inOrder(both.map((u) => place.get(u.key)!));
    const kept = new Set([...keptIdx].map((i) => both[i].key));

    // Anchor scrollTop when reading midway down the tree so changes above the viewport keep visible rows steady.
    // Also account for any native browser CSS overflow-anchor scrollTop adjustment that already happened during commit.
    if (scroll && scroller && kept.has(scroll.key)) {
      const anchor = after.get(scroll.key);
      if (anchor) {
        const scrollerTop = scroller.getBoundingClientRect().top;
        const browserShift = scroller.scrollTop - scroll.scrollTop;
        const delta = this.originTop + anchor.top - scrollerTop - scroll.viewTop;
        let actual = 0;
        if (Math.abs(delta) >= 0.5) {
          const target = Math.max(0, scroller.scrollTop + delta);
          actual = target - scroller.scrollTop;
          if (Math.abs(actual) >= 0.5) {
            scroller.scrollTop = target;
            this.originTop -= actual;
          }
        }
        const totalShift = browserShift + actual;
        if (Math.abs(totalShift) >= 0.5) {
          for (const u of before.values()) {
            u.y += totalShift;
            if (u.plate) u.plate.y += totalShift;
          }
          for (const l of railsBefore.values()) {
            l.top += totalShift;
            l.bottom += totalShift;
          }
          for (const g of groundsBefore.values()) {
            g.top += totalShift;
            g.bottom += totalShift;
          }
          for (const s of sectionsBefore.values()) {
            s.top += totalShift;
          }
        }
      }
    }

    const head = new Map<string, TreeStand>();
    for (const u of after.values()) for (const k of u.holds) head.set(k, u);
    const slot = new Map<string, SeenUnit>();
    for (const u of before.values()) for (const k of u.holds) slot.set(k, u);

    this.units = new Map();
    this.closing = new Map();
    this.sectionWays = new Map();
    this.start = clockNow();
    this.moving = true;

    // Glide container sections (`data-flip-section`, e.g. inspector groups) so borders & sibling wrappers move smoothly
    // while child units subtract their section's translateY (exact additive composition, zero double-translation).
    // Skip any section whose enclosing sheet is opening/shutting as a whole.
    for (const [k, s] of this.sections) {
      const secSheet = s.el.closest<HTMLElement>("[data-sheet]")?.dataset.sheet;
      if (secSheet && !settledSheet(secSheet)) continue;
      const prev = sectionsBefore.get(k);
      if (!prev) continue;
      const way = new Way(prev.top, s.top, prev.v);
      this.sectionWays.set(k, way);
      if (Math.abs(way.from - s.top) >= 0.5 || Math.abs(way.s) > 1e-4) {
        this.playSampled(s.el, (t) => ({ transform: `translateY(${(way.at(t) - s.top).toFixed(2)}px)` }));
      }
    }

    const scrollerBottom = scroller ? scroller.getBoundingClientRect().bottom : undefined;
    const colBotRel = scrollerBottom !== undefined ? scrollerBottom - this.originTop : undefined;

    // Section 5: cap long opening/shutting sheets AND everything standing below them to the column's visible bottom so
    // the edge and what stands under it stay 0 px apart on DEPTH (G2/G5, P-edge46, P-under46).
    const openCuts: { bottom: number; cut: number }[] = [];
    const closeCuts: { bottom: number; cut: number }[] = [];
    if (colBotRel !== undefined) {
      for (const u of is) {
        if (!u.key.startsWith("sheet:")) continue;
        const capH = Math.max(0, Math.min(u.height, colBotRel - u.top));
        if (u.height - capH > 0.5) openCuts.push({ bottom: u.top + u.height, cut: u.height - capH });
      }
      for (const w of was) {
        if (!w.key.startsWith("sheet:") || kept.has(w.key) || after.has(w.key)) continue;
        const capH = Math.max(0, Math.min(w.h, colBotRel - w.y));
        if (w.h - capH > 0.5) closeCuts.push({ bottom: w.y + w.h, cut: w.h - capH });
      }
    }

    let platesUsed = 0;
    const traveled = new Set<string>();
    const answeredHeads = new Set<string>();
    const extendingParents = new Set<string>();

    // Backward pass: what is new opens at the end of all that stood before the next unit that stayed.
    let next = was.length;
    for (let i = is.length - 1; i >= 0; i--) {
      const u = is[i];
      const w = kept.has(u.key) ? before.get(u.key) : undefined;
      if (w) next = was.findIndex((x) => x.key === u.key);
      const p = was[next - 1];
      const edge = p ? p.y + p.h : (was[0]?.y ?? 0);
      const ve = p ? p.vy + p.vh : 0;
      const prevSticky = u.sticky && !w ? before.get(u.key) : undefined;
      const returningSheet = u.key.startsWith("sheet:") && !w ? before.get(u.key) : undefined;
      const openShift = openCuts.reduce((sum, c) => (u.top >= c.bottom - 0.5 ? sum + c.cut : sum), 0);
      const closeShift = w ? closeCuts.reduce((sum, c) => (w.y >= c.bottom - 0.5 ? sum + c.cut : sum), 0) : 0;
      const targetH = u.key.startsWith("sheet:") && colBotRel !== undefined
        ? Math.max(0, Math.min(u.height, colBotRel - (u.top - openShift)))
        : u.height;
      const m: MovingUnit = u.sticky
        ? {
            top: new Way(u.top, u.top, 0),
            tall: new Way(w ? w.h : (prevSticky ? prevSticky.h : 0), u.height, w ? w.vh : (prevSticky ? prevSticky.vh : 0)),
          }
        : returningSheet
          ? {
              top: new Way(returningSheet.y, u.top - openShift, returningSheet.vy),
              tall: new Way(returningSheet.h, targetH, returningSheet.vh),
            }
          : {
              top: new Way((w ? w.y : edge) - closeShift, u.top - openShift, w ? w.vy : ve),
              tall: new Way(w ? w.h : 0, targetH, w ? w.vh : 0),
            };
      this.units.set(u.key, m);
      this.glideUnit(u.el, m, u);

      if (returningSheet) {
        traveled.add(u.key);
        continue;
      }
      if (w?.plate) {
        this.travelUnit(u, m, { ...w.plate, flying: true }, looks.get(u.key), before, after);
        traveled.add(u.key);
        platesUsed++;
        continue;
      }
      if (w) continue;

      const old = before.get(u.key);
      const fromSlot = slot.get(u.key);
      const from: PlateState | undefined =
        (old?.plate && { ...old.plate, flying: true })
        ?? (old && !old.leaving ? { x: old.left, y: old.y, vx: 0, vy: old.vy, h: old.h, vh: old.vh } : undefined)
        ?? (fromSlot ? { x: u.left, y: fromSlot.y, vx: 0, vy: fromSlot.vy, h: u.height, vh: 0, under: fromSlot.key } : undefined);

      if (from && platesUsed < MAX_PLATES) {
        this.travelUnit(u, m, from, looks.get(u.key), before, after);
        traveled.add(u.key);
        platesUsed++;
        if (from.under) answeredHeads.add(from.under);
      } else if (from) {
        // Capped beyond 3 plates: old closes out in 80 ms, new fades in after 80 ms so title is never visible twice (G1).
        this.fadeEl(u.el, [0, 1], 140, 80);
      } else if (!u.sticky && !u.key.startsWith("sheet:") && u.up !== undefined) {
        // Brand-new branch head or row below its parent's prior trunk end: wait until 180 ms when the line reaches it (§2.5).
        const prevEnd = railsBefore.get(u.up)?.bottom ?? -Infinity;
        if (u.top + u.elbowY > prevEnd + 1.5) {
          extendingParents.add(u.up);
          this.fadeEl(u.el, [0, 1], 140, 180);
        }
      }
    }

    // A row that was already visible ELSEWHERE and moved into a newly opening sheet stays its own traveling unit
    // (opaque plate) while the sheet opens around it; a row already inside that sheet keeps unrolling and glides
    // smoothly if another row entered above it inside the same sheet (G1/G6, I1).
    for (const u of after.values()) {
      if (u.inSheet === undefined || settledSheet(u.inSheet) || traveled.has(u.key)) continue;
      const old = before.get(u.key);
      if (!old || (old.leaving && !old.plate)) continue;
      if (old.inSheet === u.inSheet) {
        const oldSheet = before.get(`sheet:${u.inSheet}`);
        const newSheet = after.get(`sheet:${u.inSheet}`);
        if (oldSheet && newSheet) {
          const oldRel = old.y - oldSheet.y;
          const newRel = u.top - newSheet.top;
          if (Math.abs(oldRel - newRel) >= 0.5) {
            const relWay = new Way(oldRel, newRel, old.vy - oldSheet.vy);
            this.playSampled(u.el, (t) => ({ transform: `translateY(${(relWay.at(t) - newRel).toFixed(2)}px)` }));
          }
        }
        continue;
      }
      const from: PlateState = old.plate
        ? { ...old.plate, flying: true }
        : { x: old.left, y: old.y, vx: 0, vy: old.vy, h: old.h, vh: old.vh };
      const m: MovingUnit = { top: new Way(u.top, u.top), tall: new Way(u.height, u.height) };
      this.units.set(u.key, m);
      if (platesUsed < MAX_PLATES) {
        this.travelUnit(u, m, from, looks.get(u.key), before, after);
        traveled.add(u.key);
        platesUsed++;
      } else {
        this.fadeEl(u.el, [0, 1], 140, 80);
      }
    }

    // Forward pass: what left closes up at the end of the preceding unit that stayed, or slips under a shut branch head.
    let edge = is[0]?.top ?? 0;
    for (const w of was) {
      if (kept.has(w.key)) {
        const dest = after.get(w.key)!;
        edge = dest.top + dest.height;
        continue;
      }
      if (traveled.has(w.key)) continue;
      const into = head.get(w.key);
      const startH = w.key.startsWith("sheet:") && colBotRel !== undefined
        ? Math.max(0, Math.min(w.h, colBotRel - w.y))
        : w.h;
      const m: MovingUnit = {
        gone: w,
        look: looks.get(w.key),
        top: new Way(w.y, edge, w.vy),
        tall: new Way(startH, 0, w.vh),
      };
      this.closing.set(w.key, m);
      if (into && platesUsed < MAX_PLATES && m.look) {
        this.slipUnit(w, m, into);
        platesUsed++;
        answeredHeads.add(into.key);
      } else if (m.look) {
        // If `after.has(w.key)` (capped beyond 3 plates), quick-fade in 80 ms before the destination enters at 80 ms.
        this.fadeUnit(w, m, after.has(w.key));
      }
    }

    for (const headKey of answeredHeads) {
      const headEl = after.get(headKey)?.el;
      const lit = headEl?.querySelector<HTMLElement>("[data-head-lit]");
      if (lit && typeof lit.animate === "function") {
        const a = lit.animate([{ opacity: 0 }, { opacity: 1, offset: 0.35 }, { opacity: 0 }], {
          duration: HEAD_LIT_MS, delay: HEAD_ANSWER_DELAY_MS, fill: "both", easing: "ease-out",
        });
        a.startTime = this.start;
        this.runs.push(a);
      }
    }

    this.animateGrounds(before, after, groundsBefore, settledSheet);
    if (this.runs.length > 0) {
      this.animateTrunks(railsBefore, before, after, extendingParents);
      const mine = this.start;
      void Promise.all(this.runs.map((a) => a.finished)).then(() => {
        if (this.start === mine) this.settleTree(true);
      }, () => {});
    } else {
      this.settleTree(true);
    }
  }

  private playSampled(el: Element, frame: (t: number) => Keyframe): Animation | undefined {
    if (typeof el.animate !== "function") return undefined;
    const a = el.animate(SPRING_TIMES.map((t) => ({ ...frame(t), offset: t / SPRING_END })), {
      duration: SPRING_END * 1000, easing: "linear", fill: "both",
    });
    a.startTime = this.start;
    this.runs.push(a);
    return a;
  }

  private fadeEl(el: Element, [a, b]: [number, number], duration: number, delay = 0) {
    if (typeof el.animate !== "function") return;
    const run = el.animate([{ opacity: a }, { opacity: b }], { duration, delay, fill: "both", easing: "ease-out" });
    run.startTime = this.start;
    this.runs.unshift(run);
  }

  private glideUnit(el: HTMLElement, m: MovingUnit, u: TreeStand) {
    const secWay = u.section ? this.sectionWays.get(u.section) : undefined;
    const secTop = u.section ? this.sections.get(u.section)?.top ?? 0 : 0;
    const relFrom = (m.top.from - u.top) - (secWay ? secWay.from - secTop : 0);
    const relTo = (m.top.to - u.top) - (secWay ? secWay.to - secTop : 0);
    const dy = Math.abs(relFrom) >= 0.5 || Math.abs(relTo) >= 0.5 || Math.abs(m.top.s) > 1e-4 || Boolean(secWay && Math.abs(secWay.s) > 1e-4);
    const dh = Math.abs(m.tall.from - u.height) >= 0.5 || Math.abs(m.tall.to - u.height) >= 0.5 || Math.abs(m.tall.s) > 1e-4;
    if (u.sticky) {
      if (dh) {
        this.playSampled(el, (t) => {
          const cutTop = Math.max(0, u.height - m.tall.at(t));
          return {
            transform: `translateY(${(-cutTop).toFixed(2)}px)`,
            clipPath: `inset(${cutTop.toFixed(2)}px 0px 0px 0px)`,
          };
        });
      }
      return;
    }
    if (dy) {
      this.playSampled(el, (t) => {
        const shift = (m.top.at(t) - u.top) - (secWay ? secWay.at(t) - secTop : 0);
        return { transform: `translateY(${shift.toFixed(2)}px)` };
      });
    }
    if (dh) this.playSampled(el, (t) => ({ clipPath: `inset(0px 0px ${Math.max(0, u.height - m.tall.at(t)).toFixed(2)}px 0px)` }));
  }

  private makePlate(look: HTMLElement, left: number, width: number, height: number, closing = false): HTMLDivElement {
    const p = document.createElement("div");
    p.className = closing ? "ck-plate ck-plate-closing" : "ck-plate";
    p.inert = true;
    p.setAttribute("aria-hidden", "true");
    p.style.left = `${left}px`;
    p.style.width = `${width || this.width}px`;
    p.style.height = `${height}px`;
    p.style.zIndex = closing ? "1" : "3";
    p.append(scrubClone(look));
    this.plates.current!.append(p);
    return p;
  }

  private travelUnit(
    u: TreeStand, m: MovingUnit, from: PlateState, look: HTMLElement | undefined,
    before: ReadonlyMap<string, SeenUnit>, after: ReadonlyMap<string, TreeStand>,
  ) {
    const wasTitle = !from.under && !from.flying && look ? before.get(u.key)?.titleLeft : undefined;
    const over = wasTitle !== undefined && u.titleLeft > 0 ? wasTitle - u.titleLeft : 0;
    const fromH = from.h > 0 ? from.h : u.height;
    const maxH = Math.max(fromH, u.height);
    m.plate = {
      x: new Way(from.x + over, u.left, from.vx),
      y: new Way(from.y, u.top, from.vy),
      h: new Way(fromH, u.height, from.vh),
      clipUnder: from.under,
    };
    const plate = this.makePlate(u.el.cloneNode(true) as HTMLElement, u.left, u.width, maxH);
    plate.dataset.of = u.key;
    const newLook = plate.firstElementChild as HTMLElement;

    if (look && !from.under) {
      const old = scrubClone(look.cloneNode(true) as HTMLElement);
      old.classList.add("ck-plate-old");
      old.style.left = `${-over}px`;
      const oldTitle = old.querySelector<HTMLElement>("[data-flip-title]");
      if (oldTitle) oldTitle.style.visibility = "hidden";
      plate.append(old);
      this.fadeEl(old, [1, 0], 90);
      for (const sub of newLook.querySelectorAll("[data-flip-sub]")) this.fadeEl(sub, [0, 1], 140, 80);
      for (const mark of newLook.querySelectorAll("[data-flip-mark]")) this.fadeEl(mark, [0, 1], 120);
    }

    const morphH = Math.abs(fromH - u.height) >= 0.5;
    if (from.under) {
      const headMoving = this.units.get(from.under)?.top;
      const headStand = after.get(from.under);
      const headTopAt = (t: number) => (headMoving ? headMoving.at(t) : (headStand?.top ?? 0));
      const headTall = headStand?.height ?? 0;
      const up = u.top < headTopAt(SPRING_END);
      this.playSampled(plate, (t) => {
        const py = m.plate!.y.at(t);
        const hCut = Math.max(0, maxH - m.plate!.h.at(t));
        if (up) {
          const slotCut = Math.max(0, py + maxH - headTopAt(t));
          return { transform: `translateY(${py.toFixed(2)}px)`, clipPath: `inset(0px 0px ${Math.max(hCut, slotCut).toFixed(2)}px 0px round 10px)` };
        }
        const slotTop = Math.max(0, headTopAt(t) + headTall - py);
        return { transform: `translateY(${py.toFixed(2)}px)`, clipPath: `inset(${slotTop.toFixed(2)}px 0px ${hCut.toFixed(2)}px 0px round 10px)` };
      });
    } else if (morphH) {
      this.playSampled(plate, (t) => ({
        transform: `translateY(${m.plate!.y.at(t).toFixed(2)}px)`,
        clipPath: `inset(0px 0px ${Math.max(0, maxH - m.plate!.h.at(t)).toFixed(2)}px 0px round 10px)`,
      }));
    } else {
      this.playSampled(plate, (t) => ({ transform: `translateY(${m.plate!.y.at(t).toFixed(2)}px)` }));
    }

    if (Math.abs(m.plate.x.from - u.left) >= 0.5 || Math.abs(m.plate.x.s) > 1e-4) {
      for (const part of plate.children) {
        this.playSampled(part, (t) => ({ transform: `translateX(${(m.plate!.x.at(t) - u.left).toFixed(2)}px)` }));
      }
    }

    if (typeof u.el.animate === "function") {
      const hide = u.el.animate([{ visibility: "hidden" }, { visibility: "hidden" }], { duration: SPRING_END * 1000 });
      hide.startTime = this.start;
      this.runs.push(hide);
    }
  }

  private slipUnit(w: SeenUnit, m: MovingUnit, head: TreeStand) {
    const headMoving = this.units.get(head.key)?.top;
    const headTopAt = (t: number) => (headMoving ? headMoving.at(t) : head.top);
    const from: PlateState = w.plate ?? { x: w.left, y: w.y, vx: 0, vy: w.vy, h: w.h, vh: w.vh };
    const plateH = from.h > 0 ? from.h : w.height;
    const down = from.y <= head.top;
    const targetY = down ? head.top : head.top + head.height - plateH;
    m.plate = { x: new Way(from.x, w.left, from.vx), y: new Way(from.y, targetY, from.vy), h: new Way(plateH, plateH, 0), clipUnder: head.key };
    const plate = this.makePlate(m.look!.cloneNode(true) as HTMLElement, w.left, w.width, plateH);
    plate.dataset.of = w.key;
    this.playSampled(plate, (t) => {
      const py = m.plate!.y.at(t);
      if (down) {
        const cutBottom = Math.max(0, py + plateH - headTopAt(t));
        return { transform: `translateY(${py.toFixed(2)}px)`, clipPath: `inset(0px 0px ${cutBottom.toFixed(2)}px 0px round 10px)` };
      }
      const cutTop = Math.max(0, headTopAt(t) + head.height - py);
      return { transform: `translateY(${py.toFixed(2)}px)`, clipPath: `inset(${cutTop.toFixed(2)}px 0px 0px 0px round 10px)` };
    });
  }

  private fadeUnit(w: SeenUnit, m: MovingUnit, quickFade = false) {
    const isSheet = w.key.startsWith("sheet:");
    const box = this.makePlate(m.look!.cloneNode(true) as HTMLElement, w.left, w.width, w.height, true);
    if (w.sticky) {
      // Sticky top bar slides back up under PageHead, staying opaque above scrolled rows.
      box.style.zIndex = "10";
      this.playSampled(box, (t) => {
        const cutTop = Math.max(0, w.height - m.tall.at(t));
        return {
          transform: `translateY(${(w.y - cutTop).toFixed(2)}px)`,
          clipPath: `inset(${cutTop.toFixed(2)}px 0px 0px 0px)`,
        };
      });
      return;
    }
    if (quickFade) {
      this.playSampled(box, (t) => ({
        transform: `translateY(${m.top.at(t).toFixed(2)}px)`,
        clipPath: `inset(0px 0px ${Math.max(0, w.height - m.tall.at(t)).toFixed(2)}px 0px)`,
      }));
      this.fadeEl(box, [1, 0], 80);
      return;
    }
    this.playSampled(box, (t) => ({
      transform: `translateY(${m.top.at(t).toFixed(2)}px)`,
      clipPath: `inset(0px 0px ${Math.max(0, w.height - m.tall.at(t)).toFixed(2)}px 0px)`,
      opacity: isSheet ? 1 : 1 - springDone(t),
    }));
  }

  private linesOf(stands: ReadonlyMap<string, TreeStand>): Map<string, RailLine> {
    const out = new Map<string, RailLine>();
    for (const u of stands.values()) {
      if (u.up === undefined) continue;
      const p = stands.get(u.up);
      if (!p) continue;
      const existing = out.get(u.up) ?? { x: p.trunkX ?? p.left + 7.5, top: p.top + (p.trunkStart ?? 24), bottom: 0 };
      existing.bottom = Math.max(existing.bottom, u.top + u.elbowY);
      out.set(u.up, existing);
    }
    return out;
  }

  private animateTrunks(
    before: ReadonlyMap<string, RailLine>,
    unitsBefore: ReadonlyMap<string, SeenUnit>,
    after: ReadonlyMap<string, TreeStand>,
    extendingParents: ReadonlySet<string>,
  ) {
    const root = this.root.current!;
    const layer = this.plates.current!;
    const now = this.linesOf(after);
    this.rails = new Map();
    if (!now.size && !before.size) return;
    root.toggleAttribute("data-moving", true);

    const mountLine = (key: string, x: number, track: RailTrack) => {
      this.rails.set(key, track);
      const line = document.createElement("span");
      line.className = "ck-trunk-line";
      line.dataset.line = key;
      line.style.left = `${x}px`;
      line.style.zIndex = "2";
      layer.prepend(line);
      this.playSampled(line, (t) => {
        const y0 = track.topAt(t), y1 = track.botAt(t);
        return { transform: `translateY(${y0.toFixed(2)}px) scaleY(${(Math.max(0, y1 - y0) / 100).toFixed(4)})` };
      });
    };

    for (const [key, l] of now) {
      const b = before.get(key);
      const top = new Way(b?.top ?? l.top, l.top, b?.vt ?? 0);
      // Match ANY opening/reopening sheet that holds the bottom-most child of this parent (including `cwait:*` / `cdone:*`).
      const children = [...after.values()].filter((u) => u.up === key);
      let lastChild: TreeStand | undefined;
      for (const u of children) {
        if (!lastChild || u.top + u.elbowY >= lastChild.top + lastChild.elbowY) lastChild = u;
      }
      const sheetName = lastChild?.inSheet;
      const sheetMoving = sheetName ? this.units.get(`sheet:${sheetName}`) : this.units.get(`sheet:${key}`);

      if (sheetMoving) {
        // Cut the opening/reopening sheet's trunk with the exact lower edge of its sheet (zero floating turn-offs).
        // Room in the sheet under its last drawn row is rows still to come (a long list draws the rest once it settles): the
        // trunk runs on into it, to the curtain's edge (`sheetStand.top + sheetMoving.tall.to`, capped at the column's
        // bottom), so that it matches the sheet's exact 20 ms keyframe slope. A sheet drawn whole ends at its last turn-off.
        const sheetStand = after.get(`sheet:${sheetName ?? key}`);
        const drawn = Math.max(...[...after.values()].filter((u) => u.inSheet === (sheetName ?? key)).map((u) => u.bottom));
        const endBot = sheetStand && sheetStand.bottom > drawn + 0.5
          ? Math.max(l.bottom, sheetStand.top + sheetMoving.tall.to)
          : l.bottom;
        const fullBot = new Way(endBot + (top.from - top.to), endBot, top.v(0));
        const outsideBots = children.filter((u) => u.inSheet !== sheetName).map((u) => u.top + u.elbowY);
        const nonSheetEnd = outsideBots.length ? Math.max(...outsideBots) : undefined;
        if (nonSheetEnd !== undefined) {
          const baseBot = new Way(b?.bottom ?? nonSheetEnd, nonSheetEnd, b?.vb ?? 0);
          const botAt = (t: number) => {
            const base = baseBot.at(t);
            const tall = sheetMoving.tall.at(t);
            if (tall <= 0.5) return base;
            return Math.max(base, Math.min(fullBot.at(t), sheetMoving.top.at(t) + tall));
          };
          const vbAt = (t: number) => {
            const tall = sheetMoving.tall.at(t);
            if (tall <= 0.5) return baseBot.v(t);
            const cut = Math.min(fullBot.at(t), sheetMoving.top.at(t) + tall);
            if (baseBot.at(t) >= cut) return baseBot.v(t);
            return fullBot.at(t) <= sheetMoving.top.at(t) + tall ? fullBot.v(t) : sheetMoving.top.v(t) + sheetMoving.tall.v(t);
          };
          mountLine(key, l.x, { x: l.x, topAt: (t) => top.at(t), botAt, vtAt: (t) => top.v(t), vbAt });
        } else {
          const botAt = (t: number) => Math.min(fullBot.at(t), sheetMoving.top.at(t) + sheetMoving.tall.at(t));
          const vbAt = (t: number) => (fullBot.at(t) <= sheetMoving.top.at(t) + sheetMoving.tall.at(t) ? fullBot.v(t) : sheetMoving.top.v(t) + sheetMoving.tall.v(t));
          mountLine(key, l.x, { x: l.x, topAt: (t) => top.at(t), botAt, vtAt: (t) => top.v(t), vbAt });
        }
      } else if (extendingParents.has(key)) {
        // Parent trunk extending to a brand-new child tracks that child's moving elbow and reaches it by 180 ms (§2.5).
        const fromBot = b?.bottom ?? l.top;
        const lastMoving = lastChild ? this.units.get(lastChild.key) : undefined;
        const targetAt = (t: number) => (lastMoving ? lastMoving.top.at(t) + lastChild!.elbowY : l.bottom);
        const targetV = (t: number) => (lastMoving ? lastMoving.top.v(t) : 0);
        const scale = SPRING_END / 0.18;
        const botAt = (t: number) => {
          const p = springDone(Math.min(SPRING_END, t * scale));
          return fromBot + (targetAt(t) - fromBot) * p;
        };
        const vbAt = (t: number) => {
          const p = springDone(Math.min(SPRING_END, t * scale));
          const dp = t < 0.18 ? new Way(0, 1, 0).v(t * scale) * scale : 0;
          return (targetAt(t) - fromBot) * dp + targetV(t) * p;
        };
        mountLine(key, l.x, { x: l.x, topAt: (t) => top.at(t), botAt, vtAt: (t) => top.v(t), vbAt });
      } else {
        // If a closing sheet owned children of this parent (e.g., collapsing `cdone:p1` while `p1` stays), follow its lower edge.
        let closingSheet: MovingUnit | undefined;
        for (const [ck, cm] of this.closing) {
          if (!ck.startsWith("sheet:")) continue;
          const cname = ck.slice(6);
          if ([...unitsBefore.values()].some((u) => u.inSheet === cname && u.up === key)) {
            closingSheet = cm;
            break;
          }
        }
        const bottom = new Way(b?.bottom ?? l.top, l.bottom, b?.vb ?? 0);
        if (closingSheet && b && b.bottom > l.bottom + 1) {
          const fullBot = new Way(b.bottom, b.bottom + (l.top - b.top), b.vb ?? 0);
          const botAt = (t: number) => Math.max(bottom.at(t), Math.min(fullBot.at(t), closingSheet!.top.at(t) + closingSheet!.tall.at(t)));
          const vbAt = (t: number) => {
            const cut = Math.min(fullBot.at(t), closingSheet!.top.at(t) + closingSheet!.tall.at(t));
            if (bottom.at(t) >= cut) return bottom.v(t);
            return fullBot.at(t) <= closingSheet!.top.at(t) + closingSheet!.tall.at(t) ? fullBot.v(t) : closingSheet!.top.v(t) + closingSheet!.tall.v(t);
          };
          mountLine(key, l.x, { x: l.x, topAt: (t) => top.at(t), botAt, vtAt: (t) => top.v(t), vbAt });
        } else {
          mountLine(key, l.x, { x: l.x, topAt: (t) => top.at(t), botAt: (t) => bottom.at(t), vtAt: (t) => top.v(t), vbAt: (t) => bottom.v(t) });
        }
      }
    }

    // Contract a parent's trunk cut cleanly by its closing sheet's lower edge when its branch shuts.
    for (const [key, b] of before) {
      if (now.has(key)) continue;
      const parent = after.get(key);
      if (!parent) continue;
      const destTop = parent.top + (parent.trunkStart ?? 24);
      const top = new Way(b.top, destTop, b.vt ?? 0);
      let sheetClosing = this.closing.get(`sheet:${key}`);
      if (!sheetClosing) {
        for (const [ck, cm] of this.closing) {
          if (!ck.startsWith("sheet:")) continue;
          const cname = ck.slice(6);
          if ([...unitsBefore.values()].some((u) => u.inSheet === cname && u.up === key)) {
            sheetClosing = cm;
            break;
          }
        }
      }
      if (sheetClosing) {
        const fullBot = new Way(b.bottom, b.bottom + (destTop - b.top), b.vb ?? 0);
        const botAt = (t: number) => Math.min(fullBot.at(t), sheetClosing!.top.at(t) + sheetClosing!.tall.at(t));
        const vbAt = (t: number) => (fullBot.at(t) <= sheetClosing!.top.at(t) + sheetClosing!.tall.at(t) ? fullBot.v(t) : sheetClosing!.top.v(t) + sheetClosing!.tall.v(t));
        mountLine(key, b.x, { x: b.x, topAt: (t) => top.at(t), botAt, vtAt: (t) => top.v(t), vbAt });
      } else {
        const bottom = new Way(b.bottom, destTop, b.vb ?? 0);
        mountLine(key, b.x, { x: b.x, topAt: (t) => top.at(t), botAt: (t) => bottom.at(t), vtAt: (t) => top.v(t), vbAt: (t) => bottom.v(t) });
      }
    }
  }

  private animateGrounds(
    before: ReadonlyMap<string, SeenUnit>,
    after: ReadonlyMap<string, TreeStand>,
    groundsBefore: ReadonlyMap<string, GroundSeen>,
    settledSheet: (name: string) => boolean,
  ) {
    const root = this.root.current!;
    this.grounds = new Map();
    for (const g of root.querySelectorAll<HTMLElement>("[data-ground]")) {
      const z = g.dataset.ground;
      if (!z) continue;
      // When the ground lives inside a sheet that is opening or shutting as a whole (e.g. inspector live card),
      // the sheet's own clip-path reveals/closes the ground cleanly under one edge instead of popping it at full size.
      const gSheet = g.closest<HTMLElement>("[data-sheet]")?.dataset.sheet;
      if (gSheet && !settledSheet(gSheet)) continue;
      const f = [...before.values()].filter((u) => u.zone === z && !u.leaving);
      const t = [...after.values()].filter((u) => u.zone === z);
      const rect = this.groundRects.get(z);
      const prev = groundsBefore.get(z);
      if (!prev && !f.length) continue;
      if (!rect && !t.length) continue;
      const fromTop = prev ? prev.top : Math.min(...f.map((u) => u.y));
      const fromBot = prev ? prev.bottom : Math.max(...f.map((u) => u.y + u.h));
      const toTop = rect ? rect.top : Math.min(...t.map((u) => u.top));
      const toBot = rect ? rect.bottom : Math.max(...t.map((u) => u.top + u.height));
      const topWay = new Way(fromTop, toTop, prev?.vt ?? 0);
      const botWay = new Way(fromBot, toBot, prev?.vb ?? 0);
      this.grounds.set(z, { top: topWay, bottom: botWay });
      if (Math.abs(fromTop - toTop) >= 0.5 || Math.abs(fromBot - toBot) >= 0.5 || Math.abs(topWay.s) > 1e-4 || Math.abs(botWay.s) > 1e-4) {
        const boxTop = Math.min(fromTop, toTop);
        const boxBot = Math.max(fromBot, toBot);
        const boxH = Math.max(1, boxBot - boxTop);
        const wrapTop = this.groundWrapTops.get(g) ?? 0;
        g.style.top = `${(boxTop - wrapTop).toFixed(2)}px`;
        g.style.bottom = "auto";
        g.style.height = `${boxH.toFixed(2)}px`;
        this.playSampled(g, (x) => ({
          clipPath: `inset(${Math.max(0, topWay.at(x) - boxTop).toFixed(2)}px 0px ${Math.max(0, boxBot - botWay.at(x)).toFixed(2)}px 0px round 14px)`,
        }));
      }
    }
  }

  private stopTree() {
    for (const a of this.runs.splice(0)) a.cancel();
    this.plates.current?.replaceChildren();
    if (this.root.current) {
      for (const g of this.root.current.querySelectorAll<HTMLElement>("[data-ground]")) {
        g.style.top = "";
        g.style.bottom = "";
        g.style.height = "";
      }
    }
  }

  private settleTree(notify = true) {
    this.stopTree();
    this.rails.clear();
    this.units.clear();
    this.closing.clear();
    this.grounds.clear();
    this.sectionWays.clear();
    this.moving = false;
    this.start = -1e9;
    this.root.current?.removeAttribute("data-moving");
    if (notify) this.props.onSettled?.();
  }

  // ── Legacy flat-list engine (MissionRail) ───────────────────────────────────

  /** What is seen, from the top: rows on their way out too. */
  private captureListBefore(): Was[] {
    return rowsOf(this.root.current!).map((row): Was => {
      const gone = row.closest<HTMLElement>("[data-leaving]"), seen = gone ?? row;
      const { top, bottom, left, width, height } = seen.getBoundingClientRect(), style = getComputedStyle(seen);
      return { key: row.dataset.flip!, row, top, bottom: bottom - cutOff(style), left, width, height, opacity: gone ? Number(style.opacity) : 1, ground: gone ? this.leaving.get(gone) ?? null : groundOf(row) };
    }).sort((a, b) => a.top - b.top);
  }

  private commitList(before: Was[]) {
    const root = this.root.current;
    if (!before.length || !root) return;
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
    return (
      <div ref={this.root} className={this.props.className} data-glide-tree={this.props.tree ? "" : undefined}>
        {this.props.children}
        {this.props.tree && <div ref={this.plates} data-plates="" aria-hidden="true" />}
      </div>
    );
  }
}

/** The tick of finished work: its stroke is drawn once. */
export function DrawnTick({ className = "size-5" }: { className?: string } = {}) {
  return (
    <svg viewBox="0 0 20 20" aria-hidden className={`${className} shrink-0 text-green`} fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round">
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
