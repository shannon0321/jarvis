// @vitest-environment jsdom
// `{assistant}`: every text that names the assistant says its name, the one the sidebar shows from the first paint on,
// and a new name reaches all that is on screen without a reload, with what was typed kept.
import { act, memo, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
  // the sidebar's head as this browser showed it last: what there is before the roster is read
  localStorage.setItem("persona.shownAssistant", JSON.stringify({ id: "assistant", name: "Friday" }));
});

import { t } from "../i18n";
import { tRich } from "../i18n/rich";
import { WithAssistantName } from "../lib/assistant-identity";
import { resetRoster, setRoster, type Manager } from "../lib/managers";
import { getState, reset } from "../lib/store";
import type { Todo } from "../lib/todos";
import { todoView } from "../test-support/todo-view";
import { DecisionReceipt } from "./chat/DecisionReceipt";
import { MissionProvider, useMissionPart } from "./cockpit/mission-context";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let assistant: Manager;
/** The roster with its one assistant so named, as the hub then lists it too. */
const named = (name: string, extra: { unnamed?: boolean } = {}) => {
  assistant = { id: "assistant", name, online: true, builtin: true, ...extra } as Manager;
  act(() => setRoster({ managers: [assistant], default: "assistant" }));
};
const ASKS = "lib-interaction-ask.ix_persona_asks";

let host: HTMLDivElement, root: Root;
const draw = async (node: ReactNode) => { await act(async () => root.render(node)); };
const said = (selector: string) => host.querySelector(selector)?.textContent;

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(url.endsWith("/managers") ? { managers: [assistant], default: "assistant" } : {})));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  reset();
  resetRoster();
  vi.unstubAllGlobals();
});

describe("{assistant}", () => {
  it("is the name the sidebar shows, the remembered one until the roster is read", () => {
    expect(t(ASKS)).toBe("Friday 在问你");
    named("小满");
    expect(t(ASKS)).toBe("小满在问你");
  });

  it("takes no space beside Chinese words for a name written in Chinese, and keeps it beside a Latin end", () => {
    const awaits = () => t("cockpit.awaits_main");
    named("小满");
    expect(awaits()).toBe("做完了，等小满验收");
    named("小K");
    expect(awaits()).toBe("做完了，等小K 验收");
    named("Friday");
    expect(awaits()).toBe("做完了，等 Friday 验收");
  });

  it("is Persona for an assistant with no name of its own, never its placeholder", () => {
    named("助手", { unnamed: true });
    expect(t(ASKS)).toBe("Persona 在问你");
  });

  it("gives way to a name the caller hands in, to t() and as a node to tRich()", async () => {
    named("Friday");
    expect(t(ASKS, { assistant: "Otto" })).toBe("Otto 在问你");
    await draw(<p>{tRich(ASKS, { assistant: <b>Kira</b> })}</p>);
    expect([said("b"), said("p")]).toEqual(["Kira", "Kira 在问你"]);
  });
});

describe("a new name", () => {
  // a line of a chat is memoized: a new name reaches it only if what says the name looks for it
  const Line = memo(function Line() {
    return <div data-line=""><DecisionReceipt decisions={[]} line="已定" passedOn /></div>;
  });
  const Screen = () => <><input aria-label="draft" /><p data-own="">{t("cockpit.with_main")}</p><Line /></>;

  it("shows in all that is mounted, with what is typed kept", async () => {
    named("Friday");
    await draw(<WithAssistantName app={Screen} />);
    const draft = host.querySelector("input")!;
    draft.value = "half a sentence";
    named("Kira");
    expect(said("[data-own]")).toBe("Kira 在处理");
    expect(said("[data-line]")).toContain("由 Kira 接着做");
    expect([host.querySelector("input"), draft.value]).toEqual([draft, "half a sentence"]);
  });

  it("is in a task's line, which the mission works out once", async () => {
    named("Friday");
    const todo = { id: "t", title: "Ship it", created_at: "2026-12-01T00:00:00Z", updated_at: "2026-12-01T00:00:00Z", view: todoView("interrupted", { next_actor: "main" }) } as Todo;
    Object.assign(getState(), { assistant: { machine_id: "box", main: "main", conversations: [] }, todos: [todo], todosLoaded: true, loaded: true, conn: "online" });
    const Lines = () => <p data-task="">{useMissionPart((mission) => mission.tasks.get("t")?.line)}</p>;
    await draw(<MissionProvider><Lines /></MissionProvider>);
    expect(said("[data-task]")).toBe("Friday 在处理");
    named("Kira");
    expect(said("[data-task]")).toBe("Kira 在处理");
  });
});
