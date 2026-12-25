// @vitest-environment jsdom
// Going to a task or an Agent from anywhere: a task turns the column, an Agent takes the middle, and Back is the task again where it
// was, over the page it stood beside.
import { afterEach, beforeEach, expect, it } from "vitest";
import { column } from "./entry";
import { goHome, openAgent, openTask } from "./handoff";
import { openLink } from "./links";
import { navigate } from "./router";
import { getState, reset } from "./store";
import type { Todo } from "./todos";

const at = () => location.pathname + location.search;
const landed = (go: () => void) => new Promise<void>((done) => { addEventListener("popstate", () => done(), { once: true }); go(); });

beforeEach(() => { history.pushState(null, "", "/"); });
afterEach(reset);

it.each([["the main conversation", "/"], ["an Agent's", "/s/m1/s9"]])("a task opened beside %s is there again on Back from an Agent, also from a link in it", async (_, from) => {
  history.pushState(null, "", from);
  for (const [go, to] of [[() => openAgent("m1", "s1"), "/s/m1/s1"], [() => openLink("/s/m1/s1?at=msg%230"), "/s/m1/s1?at=msg%230"]] as const) {
    openTask("t1", "Ship it");
    go();
    expect([at(), column()]).toEqual([to, {}]);
    await landed(() => history.back());
    expect([at(), column().task]).toEqual([from, { id: "t1", title: "Ship it" }]);
    await landed(() => history.back());
    expect(column()).toEqual({});
  }
});

it("a task goes by the title the list has, and by the one it was named with where the list has none", () => {
  Object.assign(getState(), { todos: [{ id: "t1", title: " Ship the release ", created_at: "", updated_at: "" } as Todo] });
  openTask("t1", "An old name");
  expect(column().task).toEqual({ id: "t1", title: "Ship the release" });
  openTask("t2", "Named in a reply");
  expect(column().task).toEqual({ id: "t2", title: "Named in a reply" });
});

it("goes down to Main in one step, whatever lies over it, and says where there is no Main to go down to", async () => {
  openTask("t1");
  openAgent("m1", "s1");
  navigate("/settings");
  openTask("t2");
  await landed(() => { expect(goHome()).toBe(true); });
  expect([at(), column()]).toEqual(["/", {}]);
  expect(goHome()).toBe(false);
  history.pushState(null, "", "/s/m1/s1");
  expect(goHome()).toBe(false);
});
