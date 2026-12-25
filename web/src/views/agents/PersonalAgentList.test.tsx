// @vitest-environment jsdom
// The personal Agents, a page at a time: what narrows them is asked of the hub, and what stood stays until its answer is here.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
vi.hoisted(() => { globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver; });
import { t } from "../../i18n";
import { refreshAgentSessions, resetAgents, type AgentSession } from "../../lib/agents";
import { STATE_LABEL } from "../../lib/state-labels";
import { reset } from "../../lib/store";
import { SESSION_LIST_METRICS as METRICS } from "../../ui/list-metrics";
import { PersonalAgentList } from "./PersonalAgentList";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const agents = Array.from({ length: 120 }, (_, i): AgentSession => ({ id: `example:${i}`, source: "example", sessionKey: `${i}`, provider: "example", title: `Agent ${i}`, canSend: true, unreadCount: 0, rankTimeMs: 1000 - i }));
let host: HTMLDivElement, root: Root, asked: URLSearchParams[], accounts: string[], held: Promise<void> | undefined, few: number | undefined;
/** The hub: `unread` are the first three, "bravo" is the name of nobody. */
const hub = async (url: string) => {
  const { pathname, searchParams: q } = new URL(url, "https://example.invalid");
  if (pathname !== "/api/v1/agents/sessions") return Response.json(pathname === "/api/v1/agents" ? { sources: [{ source: "example", enabled: true }] } : {});
  asked.push(q);
  if (q.has("q")) await held;
  const rows = agents.slice(0, few).filter((s, i) => (!q.get("q") || s.title.includes(q.get("q")!)) && (q.get("state") !== "unread" || i < 3)), at = Number(q.get("cursor") ?? 0), next = at + Number(q.get("limit") ?? 50);
  const counts = { total: rows.length, state: { unread: rows.filter((s) => agents.indexOf(s) < 3).length, idle: rows.filter((s) => agents.indexOf(s) >= 3).length }, machine: {}, project: {}, group: Object.fromEntries(accounts.map((a) => [a, 1])), revision: "r1" };
  return Response.json(q.has("counts") ? counts : { sessions: rows.slice(at, next), remove: [], has_more: next < rows.length, next_cursor: String(next), total: rows.length, revision: "r1", counts });
};
const settle = async () => { for (let i = 0; i < 12; i++) await act(async () => { await vi.advanceTimersByTimeAsync(0); }); };
const chips = () => [...host.querySelectorAll("[role=radio]")].map((el) => el.getAttribute("aria-label"));
const named = (name: string) => [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => (b.getAttribute("aria-label") ?? b.textContent) === name);
const type = async (label: string, text: string) => {
  const input = host.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`)!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, text);
    input.dispatchEvent(new Event("input", { bubbles: true }));
    await vi.advanceTimersByTimeAsync(METRICS.searchDelay);
  });
  await settle();
};
const read = () => Number(host.querySelector<HTMLElement>("[data-paged-sessions]")!.dataset.loadedSessions);
const show = async () => {
  await act(async () => { await refreshAgentSessions(); });
  await act(async () => root.render(<div style={{ overflowY: "auto" }}><PersonalAgentList renderRow={(s) => <span>{s.title}</span>} /></div>));
  await settle();
};

beforeEach(() => {
  vi.useFakeTimers();
  [asked, accounts, held, few] = [[], ["one"], undefined, undefined];
  vi.stubGlobal("fetch", hub);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(METRICS.estimate * 10);
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(METRICS.estimate);
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  resetAgents();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("asks the hub for what is typed and for the state picked, and says how many there are of each", async () => {
  await show();
  expect([chips(), host.querySelector("[data-session-total]")!.textContent]).toEqual([[t("paged-agents.all"), `${STATE_LABEL.unread} 3`, `${STATE_LABEL.idle} 117`], t("paged-agents.count", { count: 120 })]);
  await type(t("paged-agents.search"), "Agent 1");
  expect([asked.at(-1)!.get("q"), host.querySelector("[data-session-total]")!.textContent]).toEqual(["Agent 1", t("paged-agents.count", { count: 31 })]);
  await act(async () => named(`${STATE_LABEL.unread} 1`)!.click());
  await settle();
  expect([read(), asked.at(-1)!.get("state"), asked.at(-1)!.get("q")]).toEqual([1, "unread", "Agent 1"]);
  // the other state's number stays, to be gone to
  expect(chips()).toEqual([t("paged-agents.all"), `${STATE_LABEL.unread} 1`, `${STATE_LABEL.idle} 30`]);
});

it("has nothing over a list that a glance takes in", async () => {
  few = 4;
  await show();
  expect([read(), host.querySelectorAll("input, [role=radio], [data-session-total]").length]).toEqual([4, 0]);
});

it("keeps every number until the new ones are here, and says it when nobody is found", async () => {
  await show();
  let answer!: () => void;
  held = new Promise<void>((resolve) => { answer = resolve; });
  await type(t("paged-agents.search"), "bravo");
  expect(chips()).toHaveLength(3);
  await act(async () => answer());
  await settle();
  expect(chips()).toEqual([t("paged-agents.all")]);
  expect(host.textContent).toContain(t("sidebar.no_match"));
});

it("offers the accounts only where there are several", async () => {
  await show();
  expect(named(t("paged-agents.account"))).toBeUndefined();
  accounts = ["two", "one"];
  await show();
  await act(async () => named(t("paged-agents.account"))!.click());
  const items = [...document.querySelectorAll<HTMLElement>("[role=menuitemradio]")];
  expect(items.map((el) => el.textContent)).toEqual([t("paged-agents.all_accounts"), "one", "two"]);
  await act(async () => items[1]!.click());
  await settle();
  expect(asked.at(-1)!.get("group")).toBe("one");
});

it("draws only the rows in sight, and reads the next ones by its line or once it is scrolled to its end", async () => {
  await show();
  expect(read()).toBe(50);
  expect(host.querySelectorAll("[data-session-row]")).toHaveLength(10 + METRICS.overscan);
  await act(async () => named(t("paged-agents.more"))!.click());
  await settle();
  expect(read()).toBe(100);
  const box = host.firstElementChild as HTMLElement;
  await act(async () => { box.scrollTop = 90 * METRICS.estimate; box.dispatchEvent(new Event("scroll")); });
  await settle();
  expect(read()).toBe(120);
  expect(named(t("paged-agents.more"))).toBeUndefined();
});
