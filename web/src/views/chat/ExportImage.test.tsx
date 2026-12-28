// @vitest-environment jsdom
// The exported picture names the assistant by its name and shows its own face, whatever look it wears: on its replies and at the foot.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { MessagePick } from "../../lib/message-pick";
import type { ExportRequest } from "./Picking";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
// no picture is made: what is drawn to be measured is what this reads
vi.mock("html-to-image", () => ({ toBlob: async () => null, getFontEmbedCSS: async () => "" }));
vi.mock("../../lib/api", async (original) => ({ ...(await original<typeof import("../../lib/api")>()), api: () => new Promise(() => undefined) }));

import { resetRoster, setRoster } from "../../lib/managers";
import { resetManagerChoice } from "../../lib/manager-choice";
import ExportImage from "./ExportImage";

const items: ExportRequest["chat"]["items"] = [
  { id: "q", role: "user", kind: "text", text: "How did the run go?", seq: 1 },
  { id: "a", role: "assistant", kind: "text", text: "All 8 tickets passed.", seq: 2 },
];
const request: ExportRequest = {
  chat: { mid: "box", sid: "main", assistant: true, title: "Main chat", items },
  without: [{ itemId: "a", text: "All 8 tickets passed.", isUser: false }],
  with: [{ itemId: "a", text: "All 8 tickets passed.", isUser: false }],
};
const pick = { subscribe: () => () => {}, include: () => false, setInclude: async () => {} } as unknown as MessagePick;

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  resetManagerChoice();
  setRoster({ default: "assistant", managers: [{ id: "assistant", name: "Friday", online: true }] });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  document.body.innerHTML = "";
  resetRoster();
  resetManagerChoice();
});

const sheet = () => document.querySelector("[data-export-sheet]")!.textContent;
const draw = async () => {
  await act(async () => root.render(<ExportImage request={request} pick={pick} onClose={() => {}} />));
  for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve(); });
};

it("prints the assistant's name on its replies and at the foot", async () => {
  await draw();
  expect(sheet()).toContain("All 8 tickets passed.");
  expect(sheet()).toContain("Friday(Persona)");
  expect(sheet()).not.toContain("Persona(Persona)");
  expect(document.querySelector("[data-export-block] + [data-export-block] span")!.textContent).toBe("Friday");
});

it("says Persona once for an assistant that was never named", async () => {
  setRoster({ default: "assistant", managers: [{ id: "assistant", name: "助手", unnamed: true, online: true }] });
  await draw();
  expect(sheet()).not.toContain("助手");
  expect(sheet()).not.toContain("(Persona)");
  expect(document.querySelector("[data-export-block] + [data-export-block] span")!.textContent).toBe("Persona");
});
