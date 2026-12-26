// @vitest-environment jsdom
// ⌘K's Filter menu: Needs you and Working are on its first page, one click from the button; every state stays under
// State. Each click goes through the real query helpers (lib/agent-search.ts).
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import * as agentSearch from "../../lib/agent-search";
import { STATE_LABEL } from "../../lib/state-labels";
import { getState, reset } from "../../lib/store";
import type { AgentState, Session } from "../../lib/types";
import { AgentConditionsMenu } from "./AgentConditionsMenu";

// the modules read the colour scheme and this browser's settings when they load
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  const kept = new Map<string, string>();
  g.localStorage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v), removeItem: (k: string) => void kept.delete(k) };
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const agent = (sid: string, state: AgentState, p: Partial<Session> = {}): Session =>
  ({ machine_id: "mac", session_id: sid, title: sid, cwd: "/work/app", status: "idle", state, updated_at: "2026-11-01T09:00:00Z", ...p }) as Session;

// two computers and three states, so both facets are offered
const mixed = [
  agent("a1", "needs_you"), agent("a2", "needs_you", { machine_id: "box" }),
  agent("w1", "working"), agent("w2", "working"), agent("w3", "working"),
  agent("i1", "idle"),
];

let root: Root;
let host: HTMLDivElement;
let anchor: HTMLButtonElement;
let asked: string[];
let closed: number;

function Host({ sessions, initial }: { sessions: Session[]; initial: string }) {
  const [query, setQuery] = useState(initial);
  return <AgentConditionsMenu anchor={anchor} query={query} onQuery={(next) => { asked.push(next); setQuery(next); }} search={agentSearch} sessions={sessions} onClose={() => closed++} />;
}

const open = (sessions: Session[], initial = "") => act(() => root.render(<Host sessions={sessions} initial={initial} />));
const rows = () => [...document.body.querySelectorAll<HTMLElement>('[role="menuitem"]')];
const texts = () => rows().map((row) => row.textContent);
const row = (label: string) => rows().find((el) => el.textContent!.startsWith(label))!;
const click = (label: string) => act(() => row(label).click());
// a toggle row's only picture is its check, hidden while unchecked
const checked = (label: string) => !row(label).querySelector("svg")!.getAttribute("class")!.includes("invisible");
const parted = (label: string) => row(label).previousElementSibling?.getAttribute("role") === "separator";

const all = t("lib-agent-filter.all");
const stateRow = t("palette.cond_state");
const machineRow = t("lib-agent-filter.filter_machine");
const pinnedRow = t("lib-agent-filter.filter_pinned");
const sinceRow = t("palette.cond_since");

beforeEach(() => {
  reset();
  Object.assign(getState(), { machines: [{ id: "mac", name: "Mac Studio", online: true }, { id: "box", name: "Build Box", online: true }] });
  asked = [];
  closed = 0;
  anchor = document.createElement("button");
  host = document.createElement("div");
  document.body.append(anchor, host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  document.body.replaceChildren();
  reset();
});

describe("the Filter menu's first page", () => {
  it("has Needs you and Working, with their counts, above the facets", () => {
    open(mixed);
    expect(texts()).toEqual([`${STATE_LABEL.needs_you}2`, `${STATE_LABEL.working}3`, `${machineRow}${all}`, `${stateRow}${all}`, pinnedRow, `${sinceRow}${all}`]);
    expect([checked(STATE_LABEL.needs_you), checked(STATE_LABEL.working)]).toEqual([false, false]);
    // one hairline, between the two states and the rest
    expect([parted(STATE_LABEL.working), parted(machineRow), parted(stateRow), parted(pinnedRow)]).toEqual([false, true, false, true]);
  });

  it("writes a state into the query with one click, stays open, and takes it out with another", () => {
    open(mixed, "parser");
    click(STATE_LABEL.needs_you);
    expect(asked.at(-1)).toBe("parser state:needs_you");
    expect([checked(STATE_LABEL.needs_you), checked(STATE_LABEL.working)]).toEqual([true, false]);
    click(STATE_LABEL.working);
    expect(asked.at(-1)).toBe("parser state:needs_you state:working");
    expect(row(stateRow).textContent).toBe(`${stateRow}2`);
    click(STATE_LABEL.needs_you);
    expect(asked.at(-1)).toBe("parser state:working");
    click(STATE_LABEL.working);
    expect(asked.at(-1)).toBe("parser");
    expect(closed).toBe(0);
  });

  it("leaves out a state no Agent is in", () => {
    open([agent("i1", "idle"), agent("w1", "working")]);
    expect(texts().slice(0, 2)).toEqual([`${STATE_LABEL.working}1`, `${stateRow}${all}`]);
    expect(parted(stateRow)).toBe(true);
  });

  it("keeps a chosen state no Agent is in, so it can be taken out, in the query's own spelling", () => {
    open([agent("i1", "idle")], "status:Working");
    expect(texts()[0]).toBe(`${STATE_LABEL.working}0`);
    expect(checked(STATE_LABEL.working)).toBe(true);
    click(STATE_LABEL.working);
    expect(asked.at(-1)).toBe("");
    expect(texts()[0]).toBe(pinnedRow);
  });

  it("parts Pinned from them when no facet is offered", () => {
    open([agent("w1", "working"), agent("w2", "working")]);
    expect(texts()).toEqual([`${STATE_LABEL.working}2`, pinnedRow, `${sinceRow}${all}`]);
    expect(parted(pinnedRow)).toBe(true);
  });

  it("keeps every state under State, checked as on the first page", () => {
    open(mixed);
    click(STATE_LABEL.needs_you);
    click(stateRow);
    expect(texts()).toEqual([t("sidebar.back"), all, `${STATE_LABEL.needs_you}2`, `${STATE_LABEL.working}3`, `${STATE_LABEL.idle}1`]);
    expect([checked(all), checked(STATE_LABEL.needs_you), checked(STATE_LABEL.working)]).toEqual([false, true, false]);
    click(STATE_LABEL.idle);
    expect(asked.at(-1)).toBe("state:needs_you state:idle");
    click(t("sidebar.back"));
    expect([checked(STATE_LABEL.needs_you), checked(STATE_LABEL.working)]).toEqual([true, false]);
    expect(row(stateRow).textContent).toBe(`${stateRow}2`);
    expect(closed).toBe(0);
  });
});
