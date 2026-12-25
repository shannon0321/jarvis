// @vitest-environment jsdom
// The hub keeps one watch per conversation. Two views of one (an Agent's page, and the task window over it) share it: the
// first to go leaves it to the other, the last one ends it.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
const wire = vi.hoisted(() => ({ sent: [] as string[] }));
vi.mock("../../lib/store", async (load) => ({ ...(await load<typeof import("../../lib/store")>()), send: (m: { type: string }) => { wire.sent.push(m.type); return true; } }));
import { useTranscript } from "./useTranscript";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function View() { useTranscript("mac", "s1"); return null; }

it("closing one of two views of a conversation keeps its updates coming; closing the last ends them", async () => {
  vi.stubGlobal("fetch", async () => Response.json({ items: [], to_seq: 0 }));
  const root = createRoot(document.createElement("div"));
  const draw = async (node: React.ReactNode) => { act(() => root.render(node)); for (let i = 0; i < 8; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); }); };
  const ended = () => wire.sent.filter((type) => type === "unsubscribe").length;
  await draw(<><View key="page" /><View key="window" /></>);
  expect(wire.sent).toContain("subscribe");
  await draw(<><View key="page" /></>);
  expect(ended()).toBe(0);
  await draw(null);
  expect(ended()).toBe(1);
  vi.unstubAllGlobals();
});
