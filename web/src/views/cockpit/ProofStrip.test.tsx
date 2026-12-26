// @vitest-environment jsdom
// The proof strip over the real store and path presence; the hub is faked and the data made up.
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { t } from "../../i18n";
import { column } from "../../lib/entry";
import { resetPathPresence } from "../../lib/path-presence";
import { getState, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import { ProofStrip, readProof } from "./ProofStrip";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = "2026-11-10T08:00:00Z";
const HOME = "/w/app/home.png", DARK = "/w/app/dark.png", REPORT = "/w/app/report.pdf";
/** A task somebody else looked at, one criterion checked and one only reported, with files named for both. */
const task = (id: string, patch: Partial<Todo> = {}): Todo => ({
  id, title: "Home cards", created_at: at, updated_at: at, pr_url: "https://example.com/pull/7", delivery: { state: "pr" },
  agents: [{ machine_id: "mac", session_id: "w", cwd: "/w/app", linked_at: at }],
  supervision: { supervisor: "conv_main", done_when: ["a", "b"], criteria: [
    { criterion: "a", state: "met", by: "supervisor:conv_main", evidence: `截图 ${HOME} 和 ${DARK}` },
    { criterion: "b", state: "met", by: "agent:mac/w", evidence: `记录在 ${REPORT}` },
  ] },
  ...patch,
});

let host: HTMLDivElement, root: Root;
let there: Set<string>, detail: Todo | undefined, asked: string[], down: boolean;

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"], shouldAdvanceTime: true });
  there = new Set([HOME, DARK, REPORT]);
  detail = undefined;
  asked = [];
  down = false;
  vi.stubGlobal("fetch", async (url: string) => {
    const u = new URL(url, location.href);
    asked.push(u.pathname);
    if (u.pathname.endsWith("/stat")) return Response.json({ stats: u.searchParams.get("paths")!.split("\n").map((path) => there.has(path) ? { path, kind: "file", size: 9 } : { path, kind: "missing" }) });
    if (detail && u.pathname.endsWith(`/todos/${detail.id}`)) return down ? Response.json({ error: "away" }, { status: 503 }) : Response.json({ todo: detail });
    return Response.json({});
  });
  Object.assign(getState(), { machines: [{ id: "mac", name: "MacBook", online: true }], features: ["git_review"] });
  history.replaceState(null, "", "/");
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  document.body.replaceChildren();
  reset();
  resetPathPresence();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const draw = async (ui: ReactNode) => { await act(async () => root.render(ui)); };
/** The paths shown are asked about a moment later, together. */
const answered = async () => { for (let i = 0; i < 3; i++) await act(async () => { await vi.advanceTimersByTimeAsync(60); }); };
const strip = () => host.querySelector<HTMLElement>("[data-proof]");
const facts = () => host.querySelector<HTMLElement>("[data-proof-facts]");
const tiles = () => [...host.querySelectorAll<HTMLButtonElement>("[data-turn-images] button")];
const names = () => tiles().map((tile) => tile.getAttribute("aria-label"));
const waits = () => host.querySelector<HTMLElement>("[data-proof-waits]");
const checked = [t("todos.criteria_checked", { count: "1/2" }), t("todos.criteria_claimed", { count: 1 })].join("·");

describe("on the card that asks", () => {
  it("says how the work stands in one line, then keeps the place of its pictures until they are known", async () => {
    await draw(<ProofStrip todo={task("t1")} compact />);
    expect(facts()!.textContent).toBe([checked, "PR #7" + t("todos.delivery_pr"), t("cockpit.view_changes")].join("·"));
    // the link stands in the line itself: a box around it could shrink under it on a narrow card (measured in a browser)
    expect(facts()!.querySelector("a")!.parentElement).toBe(facts());
    // as high as the tiles to come, whose focus rings have their room in their own row
    expect([waits()?.style.height, tiles()]).toEqual(["44px", []]);
    await answered();
    expect([waits(), names()]).toEqual([null, ["home.png", "dark.png"]]);
    expect(tiles().map((tile) => tile.style.height)).toEqual(["44px", "44px"]);
    // the documents are the page's; the whole strip gives a sideways finger to nobody
    expect(host.textContent).not.toContain("report.pdf");
    expect(strip()!.hasAttribute("data-scroll-x")).toBe(true);
    expect(host.querySelector(".text-red")).toBeNull();
  });

  it("opens the branch's changes of whoever does the task", async () => {
    await draw(<ProofStrip todo={task("t2")} compact />);
    await act(async () => host.querySelector<HTMLButtonElement>("[data-proof-changes]")!.click());
    expect(column().panel).toEqual({ kind: "review", mid: "mac", sid: "w", cwd: "/w/app", scope: "branch" });
  });

  it("offers the changes only where the hub can show them", async () => {
    Object.assign(getState(), { features: ["file_thumb"] });
    await draw(<ProofStrip todo={task("t11")} compact />);
    expect([facts()?.textContent?.startsWith(checked), host.querySelector("[data-proof-changes]")]).toEqual([true, null]);
  });

  it("says in red only that it was sent back", async () => {
    const sent = task("t3");
    await draw(<ProofStrip todo={{ ...sent, supervision: { ...sent.supervision!, state: "rework", round: 2 } }} compact />);
    expect([...host.querySelectorAll(".text-red")].map((el) => el.textContent)).toEqual([t("assistant-tasks.review_rework", { round: 2 })]);
    // first in its line, so that a narrow card cuts the counts before the warning
    expect(facts()!.textContent!.startsWith(t("assistant-tasks.review_rework", { round: 2 }) + "·" + t("todos.criteria_checked", { count: "1/2" }))).toBe(true);
  });

  it("keeps no place for pictures that are gone, nor on a computer that is away", async () => {
    there = new Set();
    await draw(<ProofStrip todo={task("t4")} compact />);
    await answered();
    expect([waits(), tiles(), facts()?.textContent?.startsWith(checked)]).toEqual([null, [], true]);
    await act(async () => root.unmount());
    root = createRoot(host);
    Object.assign(getState(), { machines: [{ id: "mac", name: "MacBook", online: false }] });
    resetPathPresence();
    await draw(<ProofStrip todo={task("t4b")} compact />);
    expect(waits()).toBeNull();
  });

  it("draws nothing for a task with nothing to say or show", async () => {
    await draw(<ProofStrip todo={{ id: "t5", title: "Ask", created_at: at, updated_at: at, agents: [{ machine_id: "mac", session_id: "w", cwd: "/w/app", linked_at: at }] }} compact />);
    expect(host.innerHTML).toBe("");
  });

  it("reads the whole task where the list's row has no evidence, once for each of its revisions", async () => {
    detail = task("t6");
    const light: Todo = { ...task("t6"), light: true, supervision: { ...detail.supervision!, criteria: detail.supervision!.criteria!.map((c) => ({ ...c, evidence: "" })) } };
    await draw(<ProofStrip todo={light} compact />);
    // the checks are said at once
    expect(facts()!.textContent!.startsWith(checked)).toBe(true);
    await answered();
    expect(names()).toEqual(["home.png", "dark.png"]);
    await draw(<ProofStrip todo={{ ...light }} compact />);
    await answered();
    const reads = () => asked.filter((path) => path.endsWith("/todos/t6")).length;
    expect(reads()).toBe(1);
    await draw(<ProofStrip todo={{ ...light, updated_at: "2026-11-10T09:00:00Z" }} compact />);
    await answered();
    expect([reads(), names()]).toEqual([2, ["home.png", "dark.png"]]);
  });

  it("says how it stands where the task cannot be read, and reads again when asked next", async () => {
    detail = task("t10");
    const light: Todo = { ...task("t10"), light: true, supervision: { ...detail.supervision!, criteria: detail.supervision!.criteria!.map((c) => ({ ...c, evidence: "" })) } };
    down = true;
    await draw(<ProofStrip todo={light} compact />);
    await answered();
    expect([facts()!.textContent!.startsWith(checked), tiles()]).toEqual([true, []]);
    down = false;
    await draw(<ProofStrip todo={{ ...light }} compact />);
    await answered();
    expect(names()).toEqual(["home.png", "dark.png"]);
  });

  it("keeps a press in the picture viewer from what stands around the card", async () => {
    const pressed = vi.fn();
    await draw(<div onPointerDown={pressed}><ProofStrip todo={task("t7")} compact /></div>);
    await answered();
    await act(async () => tiles()[0].click());
    for (let i = 0; i < 3; i++) await act(async () => { await vi.dynamicImportSettled(); });
    const viewer = document.body.querySelector<HTMLElement>("[role=dialog][aria-modal=true]")!;
    expect(host.contains(viewer)).toBe(false);
    act(() => void viewer.querySelector("img")!.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, pointerType: "touch" })));
    expect(pressed).not.toHaveBeenCalled();
    act(() => void tiles()[0].dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, pointerType: "touch" })));
    expect(pressed).toHaveBeenCalledTimes(1);
  });
});

describe("on the task's page", () => {
  it("shows the pictures and the documents, and says nothing the page already says", async () => {
    await draw(<ProofStrip todo={task("t8")} />);
    await answered();
    expect(names()).toEqual(["home.png", "dark.png"]);
    expect(tiles()[0].style.height).toBe("60px");
    expect(host.querySelector(`button[title="${REPORT}"]`)?.textContent).toContain("report.pdf");
    expect([facts(), host.querySelector("[data-proof-changes]")]).toEqual([null, null]);
  });

  it("is no element where none of the named files is there", async () => {
    there = new Set();
    await draw(<ProofStrip todo={task("t9")} />);
    await answered();
    expect(host.innerHTML).toBe("");
  });
});

describe("what is kept of the tasks read", () => {
  it("keeps the 64 asked after latest, and reads any other again", async () => {
    const reads: string[] = [];
    vi.stubGlobal("fetch", async (url: string) => {
      const id = /\/todos\/([^/]+)$/.exec(new URL(url, location.href).pathname)?.[1];
      if (id) reads.push(id);
      return Response.json(id ? { todo: task(id) } : { stats: [] });
    });
    const row = (i: number): Todo => ({ ...task(`kept${i}`), light: true });
    for (let i = 0; i < 64; i++) readProof(row(i));
    await answered();
    expect(reads).toHaveLength(64);
    // asked after again, the first is the latest of them: the next new one takes the second's place
    readProof(row(0));
    readProof(row(64));
    await answered();
    reads.length = 0;
    for (const i of [0, 2, 64, 1]) readProof(row(i));
    await answered();
    expect(reads).toEqual(["kept1"]);
  });
});
