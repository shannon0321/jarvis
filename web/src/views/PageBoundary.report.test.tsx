// @vitest-environment jsdom
// What PageBoundary sends to the hub's error reports when a page crashes: the error, and where in the component tree it
// was caught, so a crash nobody saw happen can be traced from its report alone.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { ErrorReporter, setReporterForTest } from "../lib/error-reports";
import type { ErrorReport } from "../lib/extension-wire";
import { PageBoundary } from "./PageBoundary";
import { PageFailureDetails } from "./PageFailureDetails";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

afterEach(() => {
  setReporterForTest(null);
  vi.restoreAllMocks();
});

function TaskRow(): never {
  throw new TypeError("Cannot read properties of null (reading 'map')");
}

it("reports a page crash with the component stack it was caught in, the error as the innermost cause", async () => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  const sent: ErrorReport[] = [];
  const reporter = new ErrorReporter({
    storage: null,
    send: async (reports) => {
      sent.push(...reports);
      return { ok: true, enabled: true };
    },
    now: Date.now,
    uuid: () => "00000000-0000-4000-8000-000000000001",
    origin: "http://localhost:3000",
    platform: {},
    setTimer: () => 0,
    clearTimer: () => {},
  });
  reporter.setFeatures(["error_reports"]);
  setReporterForTest(reporter);

  const host = document.createElement("div");
  const root = createRoot(host);
  act(() => root.render(<PageBoundary page="/"><TaskRow /></PageBoundary>));
  await reporter.flush();
  act(() => root.unmount());

  expect(sent).toHaveLength(1);
  const [report] = sent;
  expect(report).toMatchObject({ level: "fatal", tags: { mechanism: "page_boundary", category: "null_access" } });
  const [outer, inner] = report.exceptions ?? [];
  // the error stays the innermost cause (the last exception): the hub fingerprints a report by it
  expect(inner).toMatchObject({ type: "TypeError", value: "Cannot read properties of null (reading 'map')" });
  expect(outer.type).toBe("ComponentStack");
  // innermost last, as every report's frames: the component that threw, under the boundary that caught it
  const names = (outer.frames ?? []).map((f) => f.function);
  expect(names.at(-1)).toBe("TaskRow");
  expect(names).toContain("PageBoundary");
});

it("copies the same scrubbed summary after expanding details", async () => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  const writeText = vi.fn(async () => {});
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  document.head.insertAdjacentHTML("beforeend", '<script type="module" src="./assets/main-Abcd1234.js"></script>');
  const host = document.createElement("div");
  const mounted = createRoot(host);
  function Broken(): never {
    const error = new TypeError("Cannot read properties of null (reading 'synthetic-secret')");
    error.stack = `${error}\n    at render (${location.origin}/assets/App-Abcd1234.js?key=synthetic-secret:29:42)`;
    throw error;
  }
  try {
    await act(async () => mounted.render(<PageBoundary page="app"><Broken /></PageBoundary>));
    const details = await vi.waitFor(() => {
      const panel = host.querySelector("details");
      expect(panel).not.toBeNull();
      return panel!;
    });
    expect(details.open).toBe(false);
    expect(host.textContent).toContain("这一页没显示出来，你输入的内容都还在");
    expect(host.textContent).not.toContain("synthetic-secret");
    expect(details.textContent).toContain("复制诊断信息");
    expect(details.textContent).toContain("render /assets/App-Abcd1234.js:29:42");
    details.open = true;
    await act(async () => details.querySelector("button")!.click());
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining("网页版本: Abcd1234"));
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining("render /assets/App-Abcd1234.js:29:42"));
    expect(writeText.mock.calls.flat().join()).not.toContain("synthetic-secret");
  } finally {
    act(() => mounted.unmount());
    document.querySelector('script[src$="Abcd1234.js"]')?.remove();
    vi.unstubAllGlobals();
  }
});

it.each([
  [new RangeError("Invalid time value"), "页面遇到了无效的日期或时间。"],
  [new RangeError("Maximum call stack size exceeded"), "页面超出了浏览器的调用栈上限。"],
  [new RangeError("Invalid array length"), "页面尝试使用无效的列表长度。"],
  [new RangeError("Invalid count value"), "页面尝试按无效的次数重复文本。"],
  [new RangeError("Invalid count value: -1 /private/example.txt"), "这一页没显示出来，你输入的内容都还在。"],
  [new Error("Invalid time value"), "这一页没显示出来，你输入的内容都还在。"],
])("copies only the catalog description for %s", async (error, description) => {
  const writeText = vi.fn(async () => {});
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    act(() => root.render(<PageFailureDetails error={error} stack="\n at Example (/private/example.txt:2:3)" />));
    expect(host.textContent).toContain(description);
    await act(async () => host.querySelector("button")!.click());
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining(description));
    expect(writeText.mock.calls.flat().join()).not.toMatch(/\/private\/|Example|Invalid time value|Invalid count value/);
  } finally {
    act(() => root.unmount());
    vi.unstubAllGlobals();
  }
});
