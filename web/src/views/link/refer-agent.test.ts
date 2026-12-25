// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from "vitest";
import { getContexts, registerComposer, removeContext } from "../../lib/links";
import { getState } from "../../lib/store";
import type { Session } from "../../lib/types";
import { referInMain } from "./refer-agent";

const agent = { machine_id: "m1", session_id: "s1", title: "Release worker", cwd: "/w" } as Session, key = "m1/main";
beforeEach(() => {
  Object.assign(getState(), { assistant: { machine_id: "m1", main: "main", conversations: [] } });
  for (const { id } of getContexts(key)) removeContext(key, id);
  history.replaceState(null, "", "/s/m1/s1");
  document.body.innerHTML = "<textarea></textarea>";
});

it("puts an Agent over Main's box by its name, goes there with the keyboard, and sends nothing", () => {
  const send = vi.fn(), box = document.querySelector("textarea")!, leave = registerComposer({ key, send, focus: () => box.focus() });
  referInMain(agent);
  expect(getContexts(key)).toEqual([expect.objectContaining({ kind: "context", title: "Release worker", url: "persona://session/m1/s1" })]);
  expect([location.pathname, document.activeElement === box, box.value, send.mock.calls.length]).toEqual(["/", true, "", 0]);
  // Main is told whose it is and where it works, as an @ in the box would tell it
  expect(getContexts(key)[0].text).toContain("/w");
  // the same one again stands there once, also when it has said something since
  referInMain({ ...agent, last_text: "Done with the first half." });
  expect(getContexts(key)).toHaveLength(1);
  leave();
});

it("waits with the keyboard until the box can take it, as on a phone whose page still comes", async () => {
  const box = document.querySelector("textarea")!; let there = false;
  const leave = registerComposer({ key, send: vi.fn(), focus: () => { if (there) box.focus(); } });
  referInMain(agent);
  expect(document.activeElement).not.toBe(box);
  there = true;
  await vi.waitFor(() => expect(document.activeElement).toBe(box));
  leave();
});
