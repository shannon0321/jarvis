// @vitest-environment jsdom
// A diagram in a reply: nothing it names is fetched by drawing it, and half of one still arriving is no error.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
const drawn = vi.hoisted(() => [] as string[]);
vi.mock("mermaid", () => ({
  default: {
    initialize: () => {},
    parse: async (code: string) => { if (!code.includes("-->")) throw new Error("Parse error on line 1"); },
    render: async (_id: string, code: string) => { drawn.push(code); return { svg: `<svg data-drawn="${drawn.length}" viewBox="0 0 1600 300"></svg>` }; },
  },
}));
import { t } from "../i18n";
import { mermaidProblem, renderMermaid } from "../lib/mermaid";
import { MermaidBlock } from "./Mermaid";
import { ReplyStreaming } from "./ReplyBlocks";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
beforeEach(() => { drawn.length = 0; });
afterEach(() => { vi.useRealTimers(); });

it.each([
  'graph TD; A@{ img: "https://example.com/a.png", label: "x" } --> B',
  'graph TD; A["<img src=https://example.com/a.png>"] --> B',
  'graph TD; A["<VIDEO src=https://example.com/a.mp4>"] --> B',
  "stateDiagram-v2\n a --> b\n classDef c background:url(https://example.com/a.png)",
  '%%{init: {"themeCSS": ".nodeLabel { background-image: url(https://example.com) }"}}%%\ngraph TD; A-->B',
  "graph TD; A-->B; style A fill:\\75 rl(https://example.com)",
  "graph TD; A-->B; style A fill:\\x75rl(https://example.com)",
  "graph TD; A-->B; style A fill:ur\\00006c(https://example.com)",
  'graph TD; A["<img/src=https://example.com/a.png>"] --> B',
  'graph TD; A["<style>@import \'https://example.com\'</style>"] --> B',
])("does not draw one that would load something: %s", async (code) => {
  const refused = await renderMermaid(code, false).catch((e: unknown) => e);
  expect(mermaidProblem(refused).summary).toBe(t("lib-mermaid.loads_network"));
  expect(drawn).toEqual([]);
});

it.each([
  'graph TD; A["C:\\Users\\me\\data"] --> B', 'graph TD; A["$$\\beta_1 \\cdot \\frac{1}{2}$$"] --> B', 'graph TD; A["one\\ntwo"] --> B',
  "classDiagram\n A --> B\n class A { List<Input> rows }", 'graph TD; A["Map<input, output>, List<Image>"] --> B',
  'graph TD; A["img: the picture"] --> B', "graph TD; A[one<br>two] --> B", 'graph TD; A-->B; click A "https://example.com"'])("draws an ordinary one: %s", async (code) => {
  await renderMermaid(code, false);
  expect(drawn).toEqual([code]);
});

it("while the reply arrives, it waits for the next part and calls no half an error; then it draws, or says what is wrong", async () => {
  vi.useFakeTimers();
  const host = document.createElement("div");
  const root = createRoot(host);
  const draw = (code: string, streaming: boolean) => act(async () => root.render(<ReplyStreaming.Provider value={streaming}><MermaidBlock code={code} /></ReplyStreaming.Provider>));
  const wait = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
  const error = () => host.querySelector("details summary")?.textContent;
  await draw("graph TD", true);
  await wait(1900);
  await draw("graph TD; A", true);
  await wait(2100);
  expect(error()).toBeUndefined();
  expect(drawn).toEqual([]);
  await draw("graph TD; A", false);
  await wait(400);
  expect(error()).toBe(t("lib-mermaid.syntax_error_line", { line: "1" }));
  // one finished in the middle of a long reply is drawn before the reply ends
  await draw("graph LR; A-->B", true);
  await wait(2100);
  expect(host.querySelector("[data-drawn]")).not.toBeNull();
  act(() => root.unmount());
});

it("keeps a wide diagram's words at 11px, which scrolls in its own box, and a click opens it large", async () => {
  vi.useFakeTimers();
  const host = document.body.appendChild(document.createElement("div"));
  const root = createRoot(host);
  await act(async () => root.render(<MermaidBlock code={"graph LR; Checkout --> exportConversation"} />));
  await act(async () => { await vi.advanceTimersByTimeAsync(400); });
  vi.useRealTimers();
  const box = host.querySelector<HTMLElement>("[data-mermaid-diagram]")!;
  expect(box.style.getPropertyValue("--least")).toBe("1100px");
  expect(box.className).toContain("overflow-x-auto");
  await act(async () => { box.click(); await vi.dynamicImportSettled(); });
  await vi.waitFor(() => expect(document.querySelector("[data-mermaid-stage]")).not.toBeNull());
  act(() => root.unmount());
  host.remove();
});
