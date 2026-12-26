// @vitest-environment jsdom
// A to-do that waits for another says for which, in a neutral word (#11090). The data is made up.
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { getState } from "../lib/store";
import type { Todo } from "../lib/todos";
import type { Session } from "../lib/types";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});

vi.mock("react-dom", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react-dom")>()),
  createPortal: (children: React.ReactNode) => children,
}));

const { TaskDetails } = await import("../test-support/task-details");

const now = new Date().toISOString();
const sessions = [{ machine_id: "m1", session_id: "ci", title: "ci", cwd: "/work/app", status: "idle", state: "idle", updated_at: now } as Session];
const todo = (id: string, sid: string, patch: Partial<Todo> = {}): Todo =>
  ({ id, title: `Task ${id}`, created_at: now, updated_at: now, origin: "conv", agents: [{ machine_id: "m1", session_id: sid, linked_at: now }], ...patch });

const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);
const before = { ...getState() };
afterEach(() => seed(before));

describe("a waiting to-do", () => {
  it("names the one it waits for, once, with the way there, and nothing says that it is at work", () => {
    const api = todo("api", "ci", { title: "Build API" });
    const pending = todo("verify", "", { agents: [], after: [api.id], prerequisite_blockers: [api.id], launch_state: "waiting_prerequisites" });
    seed({ todos: [api, pending], todosLoaded: true, sessions: { m1: sessions }, interactions: [] });
    const page = document.createElement("div");
    page.innerHTML = renderToStaticMarkup(<TaskDetails selectedId={pending.id} />);
    const band = page.querySelector("[data-wait-chain]")!;
    expect([band.textContent!.includes(t("cockpit.waiting_on")), [...band.querySelectorAll("[data-blocker-title]")].map((line) => line.textContent)]).toEqual([true, [api.title]]);
    expect(band.querySelector(`button[data-blocker="task:${api.id}"]`)).not.toBeNull();
    expect(page.textContent!.split(api.title)).toHaveLength(2);
    expect(page.querySelector('[data-shape="arc"], [data-mark="live"]')).toBeNull();
  });
});
