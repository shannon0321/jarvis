// Dev only (icons.html, not built): the whole set of ui/icons on the grounds it is drawn on. The states first, down to the size
// at which only their shape is left; then a film strip of every motion, each frame held where the motion is at that moment; then the
// icons that become another, on their way; then every icon at the sizes in use.
import { StrictMode, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import "../styles.css";
import { IconButton } from "../ui/atoms";
import { Icon, type IconName } from "../ui/icons";
import { DRAWINGS, type Drawing } from "../ui/icons/drawings";
import { Chevron, IconTurn } from "../ui/icons/IconTurn";
import { StateGlyph, type GlyphState } from "../ui/icons/StateGlyph";

const only = new URLSearchParams(location.search).get("only");
const GROUNDS = ["bg-canvas", "bg-surface", "bg-hover"];
const NAMES = Object.keys(DRAWINGS) as IconName[];
const MOVING = NAMES.filter((name) => typeof DRAWINGS[name] !== "string" && (DRAWINGS[name] as Drawing).move);

const STATES: [string, GlyphState, number?][] = [
  ["idle: somebody is there, with nothing to do", "idle"], ["away: nobody is there", "away"], ["next: a task nobody is on yet", "next"], ["quiet: begun, and waits", "quiet"], ["live: an Agent is at it", "live"],
  ["needs: it waits for you", "needs"], ["unseen: finished, and you have not looked", "unseen"], ["claimed: said to be done, not checked", "claimed"], ["done", "done"], ["refused: checked, and it did not pass", "refused"], ["undone: called off", "undone"], ["failed", "failed"], ["reminder", "reminder"],
  ["0 of 5 parts", "next", 0], ["2 of 5, an Agent is at it", "live", .4], ["3 of 5, it waits", "quiet", .6], ["4 of 5, it waits for you", "needs", .8],
];

/** Holds everything in it at one moment of its motion: `at` is the share of one cycle (of one turn, for what turns). */
function Frame({ at, children }: { at: number; children: ReactNode }) {
  const box = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    // once what is in it has come to its state
    const frame = requestAnimationFrame(() => {
      for (const motion of box.current?.getAnimations({ subtree: true }) ?? []) {
        const { duration } = motion.effect!.getTiming();
        motion.pause();
        motion.currentTime = Number(duration) / ((motion as CSSAnimation).animationName === "spin-long" ? 100 : 1) * at;
      }
    });
    return () => cancelAnimationFrame(frame);
  });
  return <span ref={box}>{children}</span>;
}

/** A state as it comes while it is looked at. */
function Shown({ state, share }: { state: GlyphState; share?: number }) {
  const [now, setNow] = useState<GlyphState>("idle");
  useLayoutEffect(() => setNow(state), [state]);
  return <StateGlyph state={now} share={share} size={24} alone turns />;
}

/** The change to done, held on its way. */
function Closing({ at }: { at: number }) {
  const box = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    for (const motion of box.current?.getAnimations({ subtree: true }) ?? []) { motion.pause(); motion.currentTime = at; }
  });
  return <span ref={box} className="contents"><svg viewBox="0 0 16 16" width="40" height="40" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" data-glyph="done" data-fresh="" className="state-glyph">
    <circle cx="8" cy="8" r="5.75" className="state-close" pathLength={1} opacity=".4" transform="rotate(-90 8 8)" /><path className="state-tick" pathLength={1} d="M5.4 8.3l1.95 1.95 3.4-4" />
  </svg></span>;
}

/** The way from one drawing to the other, or back, held after so many ms. */
function Turning({ at, back, children }: { at: number; back?: boolean; children: (on: boolean) => ReactNode }) {
  const box = useRef<HTMLSpanElement>(null), [on, setOn] = useState(Boolean(back));
  useEffect(() => { box.current!.getBoundingClientRect(); setOn(!back); }, [back]);
  useLayoutEffect(() => {
    for (const motion of box.current!.getAnimations({ subtree: true })) { motion.pause(); motion.currentTime = at; }
  }, [on, at]);
  return <span ref={box}>{children(on)}</span>;
}

const TURNS: [string, (on: boolean, size: number) => ReactNode][] = [
  ...(["copy-check", "send-stop", "fold-unfold"] as const).map((turn): [string, (on: boolean, size: number) => ReactNode] => [turn, (on, size) => <IconTurn turn={turn} on={on} size={size} />]),
  ["what opens in place", (on, size) => <Chevron open={on} size={size} />], ["the same, after its words", (on, size) => <Chevron open={on} from="down" size={size} />],
];

function Turns() {
  return <section data-sheet="turns"><Heading>What becomes another (there and back, in ms)</Heading>
    <div className="grid grid-cols-[10rem_repeat(2,minmax(0,1fr))_auto] items-center gap-x-4 gap-y-1.5 text-label text-ink-2">
      <span />{["there", "back"].map((way) => <span key={way} className="flex justify-around text-[10px] text-ink-3">{WAY.map((at) => <span key={at} className="w-9 text-center">{at}</span>)}</span>)}<span />
      {TURNS.map(([name, draw]) => <div key={name} className="contents">
        <span>{name}</span>
        {[false, true].map((back) => <span key={String(back)} className="flex h-12 items-center justify-around rounded-control bg-surface text-ink">{WAY.map((at) => <Turning key={at} at={at} back={back}>{(on) => draw(on, 36)}</Turning>)}</span>)}
        <span className="flex h-12 items-center gap-2 rounded-control bg-canvas px-3 text-ink">{[12, 14, 16].map((size) => <span key={size} className="flex gap-1">{draw(false, size)}{draw(true, size)}</span>)}</span>
      </div>)}
    </div>
  </section>;
}

/** What a press does, hinted at under the pointer: point at one. */
const HINTED: IconName[] = ["external", "arrowUpRight", "send", "arrowRight", "chevronRight", "arrowLeft", "chevronLeft", "up", "arrowUp", "upload", "share", "arrowDown", "download", "search", "plus", "undo", "pin", "sun", "moon", "expand", "collapse", "gear", "archive", "trash", "pencil", "bell", "terminal", "copy", "retry", "main", "laptop", "server", "macMini", "sidebar", "rail"];
/** The headings of the left column and the buttons of both columns, as they stand and as a press takes them. */
const STANDS: [string, (open: boolean) => ReactNode][] = [
  ["folder", (open) => <Icon name="folder" open={open} size={36} />], ["sidebar", () => <Icon name="sidebar" size={36} />], ["rail", () => <Icon name="rail" size={36} />], ["fold all", (open) => <IconTurn turn="fold-unfold" on={!open} size={36} />],
];
function Hints() {
  return <section data-sheet="hints"><Heading>Held under the pointer</Heading>
    <div className="grid grid-cols-10 gap-2 text-[10px] text-ink-3">
      {HINTED.map((icon) => <span key={icon} className="flex flex-col items-center gap-1.5 rounded-control bg-surface py-2">
        <span className="flex items-center gap-1"><IconButton icon={icon} label={icon} size={48} iconSize={36} /><IconButton icon={icon} label={icon} /></span>{icon}
      </span>)}
      {STANDS.map(([name, draw]) => <span key={name} className="flex flex-col items-center gap-1.5 rounded-control bg-surface py-2">
        <span className="flex items-center gap-1">{[false, true].map((open) => <button key={String(open)} type="button" aria-expanded={open} aria-label={name} className="flex size-12 items-center justify-center rounded-control text-ink-3 hover:bg-hover hover:text-ink">{draw(open)}</button>)}</span>{name}
      </span>)}
    </div>
  </section>;
}

const WAY = [0, 40, 80, 110, 140, 180, 240, 440];
const FRAMES = [0, 1 / 8, 2 / 8, 3 / 8, 4 / 8, 5 / 8, 6 / 8, 7 / 8];
const Heading = ({ children }: { children: ReactNode }) => <h2 className="mt-8 mb-3 text-section font-semibold text-ink first:mt-0">{children}</h2>;

function States() {
  return <section data-sheet="states"><Heading>States</Heading>
    <div className="grid grid-cols-[17rem_repeat(3,minmax(0,1fr))_auto] items-center gap-x-3 gap-y-1.5 text-label text-ink-2">
      {STATES.map(([words, state, share]) => <div key={words} className="contents">
        <span>{words}</span>
        {GROUNDS.map((ground) => <span key={ground} className={`flex h-9 items-center justify-around rounded-control px-3 ${ground}`}>
          {[8, 10, 12, 14, 16, 24].map((size) => <StateGlyph key={size} state={state} share={share} size={size} />)}
        </span>)}
        <span className="flex h-9 items-center gap-2 rounded-control bg-surface px-3">{FRAMES.map((at) => <Frame key={at} at={at}><Shown state={state} share={share} /></Frame>)}</span>
      </div>)}
      <span>work that finishes while it is looked at</span>
      <span className="col-span-4 flex items-center gap-4 rounded-control bg-surface px-3 py-2">{[0, 60, 140, 220, 260, 320, 400, 460].map((at) => <Closing key={at} at={at} />)}</span>
    </div>
  </section>;
}

function Motions() {
  return <section data-sheet="motion"><Heading>What works, moves (eight frames of a cycle)</Heading>
    <div className="grid grid-cols-2 gap-x-6 gap-y-1.5 text-label text-ink-2">
      {MOVING.map((name) => <div key={name} className="flex items-center gap-3">
        <span className="w-24 shrink-0">{name}</span><span className="w-12 shrink-0 text-ink-3">{(DRAWINGS[name] as Drawing).move}</span>
        <span className="flex h-11 flex-1 items-center justify-around rounded-control bg-surface text-ink">{FRAMES.map((at) => <Frame key={at} at={at}><Icon name={name} size={32} live /></Frame>)}</span>
        <span className="flex h-11 w-16 shrink-0 items-center justify-around rounded-control bg-canvas"><Icon name={name} size={14} /><Icon name={name} size={14} live className="text-ink" /></span>
      </div>)}
    </div>
  </section>;
}

function Icons() {
  return <section data-sheet="icons"><Heading>{NAMES.length} icons</Heading>
    <div className="grid grid-cols-8 gap-2 text-[10px] text-ink-3">
      {NAMES.map((name, i) => <div key={name} className={`flex flex-col items-center gap-1.5 rounded-control px-1 py-2 text-ink ${GROUNDS[i % 3]}`}>
        <span className="flex h-6 items-center gap-2.5">{[12, 14, 16, 24].map((size) => <Icon key={size} name={name} size={size} />)}</span><span className="text-ink-3">{name}</span>
      </div>)}
    </div>
  </section>;
}

createRoot(document.getElementById("root")!).render(<StrictMode><main className="min-h-screen w-[1360px] bg-page p-6">
  {(!only || only === "states") && <States />}
  {(!only || only === "motion") && <Motions />}
  {(!only || only === "turns") && <Turns />}
  {(!only || only === "hints") && <Hints />}
  {(!only || only === "icons") && <Icons />}
</main></StrictMode>);
