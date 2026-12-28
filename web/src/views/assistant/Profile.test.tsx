// @vitest-environment jsdom
// The assistant's own page says in a word what its look is seen doing: the two never contradict each other.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { PERSONA_STATES, type PersonaState } from "../../lib/persona";
import { getState, reset } from "../../lib/store";
import type { AssistantInfo, Session } from "../../lib/types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
vi.mock("../../lib/api", async (original) => ({ ...(await original<typeof import("../../lib/api")>()), api: () => new Promise(() => undefined) }));
const main = vi.hoisted(() => ({ pose: "idle" as PersonaState }));
vi.mock("../../lib/main-pose", () => ({ useMainPose: () => main.pose }));
// the figure the portrait draws says which state it shows; the row of states below draws its own
vi.mock("../../ui/butler/ButlerFilm", () => ({ ButlerFilm: ({ state }: { state: string }) => <i data-figure={state} /> }));
import { Profile } from "./Profile";

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  reset();
  host = document.createElement("div");
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  reset();
});

it.each(PERSONA_STATES.map(({ id }) => id))("%s: the figure and the word are one", (pose) => {
  main.pose = pose;
  // another conversation of the assistant's works whatever Main does: neither of the two speaks of it
  const conversations = ["main", "other"].map((session_id) => ({ session_id, machine_id: "box", title: "", cwd: "/a", state: "working", status: "working" }) as Session);
  Object.assign(getState(), { assistant: { machine_id: "box", main: "main", conversations } satisfies AssistantInfo });
  act(() => root.render(<Profile />));
  const head = host.querySelector("[data-profile-head]")!;
  expect(head.querySelector("[data-figure]")!.getAttribute("data-figure")).toBe(pose);
  const words = PERSONA_STATES.filter(({ id }) => id === "thinking" || id === "working").filter(({ title }) => head.textContent!.includes(title)).map(({ id }) => id);
  expect(words).toEqual(pose === "thinking" || pose === "working" ? [pose] : []);
});
