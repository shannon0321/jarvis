// An Agent goes over to Main's message box: the logo and the name that stood in its row, or in the title of its conversation, leave it, go over in a
// shallow bow and are the reference over the box (refer-agent.ts), while the box opens its room for them. What else stands in the row stays there.
// Where there is no way to see, on a phone, whose column is a page of its own, or while Main is still being made, the reference comes down into its
// place instead. With reduced motion it is simply there.
import { exitsPlay } from "../../lib/busy-motion";
import { agentKey } from "../../lib/pins";
import type { Session } from "../../lib/types";
import { NARROW_QUERY } from "../../ui/overlay";
import { ends } from "../cockpit/growth";
import { DEPTH, LAND, play } from "../cockpit/motion";

/** How high the bow goes over the straight way, at most: it says "goes there", and is no trick. */
const BOW = 34;
/** Main has as long to be there. After that the reference does not come from afar. */
const WAITS_MS = 400;

/** As it stands between the quotes of a selector. */
const quoted = (value: string) => value.replace(/["\\]/g, "\\$&");

interface Look { mark: DOMRect; name: DOMRect }
const look = (el: Element): Look | undefined => {
  const mark = el.querySelector("[data-agent-mark]")?.getBoundingClientRect(), name = el.querySelector(".truncate")?.getBoundingClientRect();
  return mark?.width && name?.width ? { mark, name } : undefined;
};

/** Looks at the Agent where it was asked for, in the press itself: its row or its title, whichever is nearer. The call lets it go over to the draft
 *  `key`; `had`: it stands there already, and answers. */
export function takeOff(s: Session): (key: string, had: boolean) => void {
  const agent = quoted(agentKey(s)), press = globalThis.event as MouseEvent | undefined;
  const far = ({ mark }: Look) => Math.hypot(mark.left - (press?.clientX ?? 0), mark.top - (press?.clientY ?? 0));
  const from = [...document.querySelectorAll(`[data-sidebar-session-key="${agent}"], [data-title-of="${agent}"]`)].flatMap((el) => look(el) ?? []).sort((a, b) => far(a) - far(b))[0];
  return (key, had) => {
    if (!exitsPlay()) return;
    whenThere(`[data-draft="${quoted(key)}"] [data-context-agent="${agent}"]`, (chip) => {
      if (!had) chip.style.visibility = "hidden";
      const narrow = matchMedia(NARROW_QUERY).matches;
      void still(chip, narrow ? 3 * WAITS_MS : WAITS_MS).then(async (stands) => {
        const flies = stands && from && !narrow;
        if (flies) await fly(chip, from);
        // in one frame what flew is gone and the real one is there
        chip.style.visibility = "";
        if (had) play(chip, [{}, { backgroundColor: "var(--line-strong)" }, {}], { duration: 500, easing: "ease-in-out" });
        else if (!flies) play(chip, [{ opacity: 0, transform: "translateY(-10px)" }, { opacity: 1, transform: "none" }], LAND);
      });
    });
  };
}

/** `run` with what `selector` finds, before it is painted for the first time. */
function whenThere(selector: string, run: (el: HTMLElement) => void) {
  const now = document.querySelector<HTMLElement>(selector);
  if (now) return run(now);
  const seen = new MutationObserver(() => {
    const el = document.querySelector<HTMLElement>(selector);
    if (!el) return;
    seen.disconnect();
    run(el);
  });
  seen.observe(document.body, { childList: true, subtree: true });
  setTimeout(() => seen.disconnect(), 8000);
}

/** Where the reference will stand once the box has made its room (chat/GrowingBox.tsx): that grows upwards, and all under it stands still. */
function restOf(chip: HTMLElement): DOMRect {
  const runs = chip.closest("[data-context-room]")?.getAnimations?.() ?? [], at = runs.map((run) => run.currentTime);
  for (const run of runs) run.currentTime = DEPTH.duration;
  const rest = chip.getBoundingClientRect();
  runs.forEach((run, i) => { run.currentTime = at[i]; });
  return rest;
}

/** Whether it comes to stand still within `ms`: the page it is on has turned and is laid out. */
async function still(chip: HTMLElement, ms: number): Promise<boolean> {
  const till = performance.now() + ms;
  for (let was = restOf(chip); performance.now() < till;) {
    await new Promise((done) => { requestAnimationFrame(done); });
    const now = restOf(chip);
    if (now.width && Math.hypot(now.left - was.left, now.top - was.top) < .5) return true;
    was = now;
  }
  return false;
}

async function fly(chip: HTMLElement, from: Look) {
  const rest = restOf(chip), here = chip.getBoundingClientRect(), to = look(chip);
  if (!to) return;
  const plate = document.createElement("div"), bow = document.createElement("div"), ground = document.createElement("span"), copy = chip.cloneNode(true) as HTMLElement;
  const over = { position: "absolute", inset: "0", maxWidth: "none", visibility: "visible", animation: "none" };
  plate.inert = true;
  plate.setAttribute("aria-hidden", "true");
  plate.dataset.flight = "";
  Object.assign(plate.style, { position: "fixed", zIndex: "80", pointerEvents: "none", left: `${rest.left}px`, top: `${rest.top}px`, width: `${rest.width}px`, height: `${rest.height}px` });
  ground.className = chip.className;
  copy.removeAttribute("data-context-agent");
  Object.assign(ground.style, over);
  Object.assign(copy.style, over, { background: "none" });
  bow.append(ground, copy);
  plate.append(bow);
  document.body.append(plate);
  // from logo to logo; the name stands further from it in a row, which has the state between them
  const both = { ...DEPTH, fill: "both" } as const, x = from.mark.left - to.mark.left - (rest.left - here.left);
  const y = from.mark.top + from.mark.height / 2 - (to.mark.top + to.mark.height / 2) - (rest.top - here.top), apart = from.name.left - from.mark.left - (to.name.left - to.mark.left);
  play(copy.querySelector(".truncate"), [{ transform: `translateX(${apart}px)` }, { transform: "none" }], both);
  play(copy.querySelector("button"), [{ opacity: 0 }, { opacity: 1 }], { duration: 120, delay: DEPTH.duration - 120, fill: "both" });
  play(ground, [{ opacity: 0 }, { opacity: 1 }], { duration: DEPTH.duration / 2, fill: "both" });
  play(bow, [{ transform: "none", easing: "ease-out" }, { transform: `translateY(${-Math.min(BOW, Math.hypot(x, y) / 12)}px)`, easing: "ease-in" }, { transform: "none" }], both);
  await ends(play(plate, [{ transform: `translate(${x}px, ${y}px)` }, { transform: "none" }], both), DEPTH.duration);
  plate.remove();
}
