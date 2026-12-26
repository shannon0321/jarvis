// @vitest-environment jsdom
import { expect, it, vi } from "vitest";
import type { MissionNeed } from "../../lib/mission";
import type { Todo } from "../../lib/todos";
import type { Interaction } from "../../lib/types";
import { askedTask } from "./to-main";

vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

const todo = { id: "t", title: "Example task", plan_id: "p" } as Todo;
const need = (ix: Partial<Interaction>) => ({ key: "k", ask: "Allow Bash?", from: todo.title, at: 0, todo,
  action: { kind: "interaction", id: "ix", revision: "1", interaction: { id: "ix", kind: "permission", ...ix } } }) as MissionNeed;

it("leaves no card to Main that only the owner may answer, and leaves the others as they were", () => {
  expect(askedTask(need({ hook_route: "ask_owner" }))).toBeUndefined();
  expect(askedTask(need({ hook_route: "ask_owner", kind: "question" }))).toBeUndefined();
  for (const hook_route of [undefined, "ask_supervisor"]) expect(askedTask(need({ hook_route }))).toBe(todo);
});
