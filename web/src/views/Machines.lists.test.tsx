// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { connect, flushPushes, getState, reset } from "../lib/store";
import type { Machine, MetricPoint, Session } from "../lib/types";
import { Machines } from "./Machines";
import { MachineDetail } from "./machines/MachineDetail";
import { SpacePage } from "./SpacePage";
import { renderToStaticMarkup } from "react-dom/server";
import { isolateBlock, patched } from "../test-support/shared-suite";

const pagingStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  pagingStubs.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
const { Spark } = await import("./Machines");
const { MachineMetricsSummary } = await import("./machines/MachineMetricsSummary");
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// The machine cards and a machine's page on a hub that pages its Agents list (`sessions_list`, audit item 3). Such a hub
// pushes no sessions over the socket (AGENTS/protocol/protocol.md "Bounded Agents lists"), so the store holds none of a
// computer's agents: the pages read them as the Agents list does (lib/sessions.ts useFullAgentSessions) and, until that
// read is in, say so rather than "No agents running" / "Agent 0". An older hub's pushed lists count as before.
describe("paging", () => {
  isolateBlock();

  beforeAll(() => patched(globalThis, "ResizeObserver", () => {
    (globalThis as unknown as Record<string, unknown>).ResizeObserver ??= pagingStubs.ResizeObserver;
  }));

  class FakeSocket {
    static OPEN = 1;
    static last: FakeSocket;
    readyState = 0;
    onopen: (() => void) | null = null;
    onmessage: ((ev: { data: string }) => void) | null = null;
    onclose: ((ev: { code: number }) => void) | null = null;
    constructor() {
      FakeSocket.last = this;
    }
    send() {}
    close() {
      this.readyState = 3;
    }
  }

  const machines: Machine[] = [
    { id: "mac", name: "MacBook", online: true },
    { id: "nas", name: "NAS", online: true },
  ];

  const row = (machine_id: string, session_id: string, state: Session["state"], patch: Partial<Session> = {}): Session => ({
    machine_id, session_id, title: `任务 ${session_id}`, cwd: "/code", status: state === "working" ? "working" : "idle", state, updated_at: "2026-11-14T00:00:00Z", ...patch,
  });

  // MacBook: two agents in the space "weather", one working, one stopped (not counted) and a Persona conversation (no
  // agent); NAS: one waiting
  const weather = { space_kind: "herdr", space_id: "w1", space_name: "weather" } as const;

  const rows: Session[] = [
    row("mac", "m1", "idle", weather),
    row("mac", "m2", "working", weather),
    row("mac", "m3", "offline"),
    row("mac", "p1", "idle", { assistant: true }),
    row("nas", "n1", "needs_you"),
  ];

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const page = (sessions: Session[]) => ({ sessions, remove: [], has_more: false, revision: "r1", total: sessions.length });

  const counts = { total: rows.length, machine: { mac: 4, nas: 1 }, project: {}, group: {}, state: { idle: 2, working: 1, offline: 1, needs_you: 1 }, revision: "r1" };

  // the complete list's read (summary=0): answered, failed, or held until the test lets it fail
  let full: "ok" | "fail" | "hold";

  let held: (() => void)[];

  let fullReads: number;

  function hub(input: RequestInfo | URL): Promise<Response> {
    const url = new URL(String(input), "http://hub.example.com");
    const path = url.pathname;
    if (path === "/api/v1/sessions") {
      if (!url.search) return Promise.resolve(json({ sessions: rows })); // an older hub's whole list
      if (url.searchParams.has("counts")) return Promise.resolve(json(counts));
      if (url.searchParams.get("summary") === "0") {
        fullReads++;
        if (full === "fail") return Promise.resolve(json({ error: "boom" }, 500));
        if (full === "hold") return new Promise((done) => held.push(() => done(json({ error: "boom" }, 500))));
        return Promise.resolve(json(page(rows)));
      }
      // the bounded first page: only the newest row, as a busy hub's first page holds only some of them
      return Promise.resolve(json(page(rows.slice(-1))));
    }
    const answers: Record<string, unknown> = {
      "/api/v1/machines": { machines },
      "/api/v1/metrics": { machines: [] },
      "/api/v1/interactions": { interactions: [] },
      "/api/v1/machines/mac/metrics": { metrics: { points: [] } },
      "/api/v1/machines/mac/launchers": { launchers: [] },
    };
    return Promise.resolve(path in answers ? json(answers[path]) : json({ error: "not found" }, 404));
  }

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 12; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
  };

  const push = async (message: Record<string, unknown>) => {
    act(() => FakeSocket.last.onmessage?.({ data: JSON.stringify(message) }));
    act(() => flushPushes());
    await flush();
  };

  const card = (name: string) => [...host.querySelectorAll("section")].find((s) => s.querySelector("h2")?.textContent === name);

  const footer = (name: string) => card(name)?.querySelector("[data-agents]");

  const agentsBox = () => host.querySelector("p[data-agents]");

  const agentsHeading = () => [...host.querySelectorAll("h2")].find((h) => h.textContent === "Agent")?.parentElement?.textContent ?? "";

  async function hello(features: string[]) {
    act(() => connect());
    act(() => {
      FakeSocket.last.readyState = 1;
      FakeSocket.last.onopen?.();
    });
    await push({ type: "hello", server_version: "v1", features });
    await flush();
  }

  beforeEach(() => {
    full = "ok";
    held = [];
    fullReads = 0;
    reset();
    localStorage.clear();
    vi.stubGlobal("WebSocket", FakeSocket);
    vi.stubGlobal("fetch", vi.fn(hub));
    history.replaceState(null, "", "/machines");
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset(); // also ends the complete list's read and its retry: a new test starts with none
    vi.unstubAllGlobals();
  });

  describe("on a hub that pages its Agents list", () => {
    it("counts each computer's agents, which the socket never pushed", async () => {
      await hello(["sessions_list", "sessions_lookup"]);
      expect(getState().loaded).toBe(true);
      expect(getState().sessions).toEqual({}); // nothing pushed: what the cards used to read
      act(() => root.render(<Machines />));
      await flush();
      expect(footer("MacBook")?.textContent).toBe("2 个 Agent，1 个在工作");
      expect(footer("NAS")?.textContent).toBe("1 个 Agent");
      expect(fullReads).toBe(1);
    });

    it("says the agents are being read, then that they could not be, never that none run", async () => {
      full = "hold";
      await hello(["sessions_list", "sessions_lookup"]);
      act(() => root.render(<Machines />));
      await flush();
      expect(footer("MacBook")?.textContent).toBe("正在读取 Agent…");
      expect(footer("MacBook")?.getAttribute("data-agents")).toBe("loading");
      await act(async () => { held.forEach((go) => go()); });
      await flush();
      expect(footer("MacBook")?.textContent).toBe("没能读到 Agent");
      expect(footer("NAS")?.getAttribute("data-agents")).toBe("failed");
      expect(host.textContent).not.toContain("没有在跑的 Agent");
    });

    it("lists a computer's agents on its page, by its count", async () => {
      await hello(["sessions_list", "sessions_lookup"]);
      history.replaceState(null, "", "/machines/mac");
      act(() => root.render(<MachineDetail mid="mac" />));
      await flush();
      expect(agentsHeading()).toBe("Agent2");
      expect(host.textContent).toContain("任务 m1");
      expect(host.textContent).toContain("任务 m2");
      expect(host.textContent).not.toContain("任务 m3"); // stopped
      expect(host.textContent).not.toContain("任务 p1"); // a Persona conversation
      expect(agentsBox()).toBeNull();
    });

    it("gives a computer's page no count, and no 'No agents running', while they can't be read", async () => {
      full = "fail";
      await hello(["sessions_list", "sessions_lookup"]);
      act(() => root.render(<MachineDetail mid="mac" />));
      await flush();
      expect(agentsHeading()).toBe("Agent");
      expect(agentsBox()?.getAttribute("data-agents")).toBe("failed");
      expect(agentsBox()?.textContent).toBe("没能读到这台电脑的 Agent，稍后会再试。");
    });
  });

  describe("a space's page on a hub that pages its Agents list", () => {
    const space = () => act(() => root.render(<SpacePage mid="mac" space="weather" />));

    it("lists the space's agents, which the computer's page links to", async () => {
      await hello(["sessions_list", "sessions_lookup"]);
      history.replaceState(null, "", "/machines/mac");
      act(() => root.render(<MachineDetail mid="mac" />));
      await flush();
      expect(host.querySelector('a[href="/space/mac/weather"]')).not.toBeNull();
      history.replaceState(null, "", "/space/mac/weather");
      space();
      await flush();
      expect(host.textContent).toContain("任务 m1");
      expect(host.textContent).toContain("任务 m2");
      expect(host.textContent).not.toContain("找不到这个空间");
    });

    it("is not 'not found' while the agents are read, nor when they can't be: it says so, with Retry", async () => {
      full = "hold";
      await hello(["sessions_list", "sessions_lookup"]);
      space();
      await flush();
      expect(host.textContent).not.toContain("找不到这个空间");
      expect(host.querySelector("[data-agents]")).toBeNull(); // loading
      await act(async () => { held.forEach((go) => go()); });
      await flush();
      expect(host.querySelector("[data-agents]")?.getAttribute("data-agents")).toBe("failed");
      expect(host.textContent).toContain("没能读到这个空间的 Agent");
      expect(host.textContent).not.toContain("找不到这个空间");
      // Retry reads them at once, not at the complete list's next try
      full = "ok";
      const before = fullReads;
      const retry = [...host.querySelectorAll("button")].find((b) => b.textContent === "重试");
      await act(async () => { retry!.click(); });
      await flush();
      expect(fullReads).toBe(before + 1);
      expect(host.textContent).toContain("任务 m2");
    });

    it("still says a space with no agents is not found, once they are read", async () => {
      await hello(["sessions_list", "sessions_lookup"]);
      act(() => root.render(<SpacePage mid="mac" space="gone" />));
      await flush();
      expect(host.textContent).toContain("找不到这个空间");
    });
  });

  describe("on a hub that pushes its sessions", () => {
    it("counts them as before, with no read of its own", async () => {
      await hello([]);
      act(() => root.render(<Machines />));
      await flush();
      expect(footer("MacBook")?.textContent).toBe("2 个 Agent，1 个在工作");
      expect(footer("NAS")?.textContent).toBe("1 个 Agent");
      expect(fullReads).toBe(0);
      act(() => root.render(<MachineDetail mid="mac" />));
      await flush();
      expect(agentsHeading()).toBe("Agent2");
    });
  });
});

// Machines: every card draws its own CPU sparkline. Each one must own its gradient id (no duplicate ids on a page with
// several computers, and no fill borrowed from another card) and be announced as one image with its label.
describe("spark", () => {
  isolateBlock();

  const points = (base: number): MetricPoint[] => [0, 1, 2, 3].map((i) => ({ t: 1000 + i * 60, cpu: base + i * 5 }) as MetricPoint);

  describe("Spark", () => {
    it("gives each instance its own gradient id and a role=img svg", () => {
      const html = renderToStaticMarkup(
        <div>
          <Spark points={points(10)} />
          <Spark points={points(40)} />
        </div>,
      );
      const host = document.createElement("div");
      host.innerHTML = html;
      const svgs = [...host.querySelectorAll("svg")];
      expect(svgs).toHaveLength(2);
      const ids = svgs.map((svg) => svg.querySelector("linearGradient")?.id ?? "");
      expect(ids.every(Boolean)).toBe(true);
      expect(new Set(ids).size).toBe(2);
      for (const [i, svg] of svgs.entries()) {
        expect(svg.getAttribute("role")).toBe("img");
        expect(svg.getAttribute("aria-label")).toBeTruthy();
        const fills = [...svg.querySelectorAll("polygon")].map((p) => p.getAttribute("fill"));
        expect(fills.length).toBeGreaterThan(0);
        for (const f of fills) expect(f).toBe(`url(#${ids[i]})`);
      }
      // every id on the page is unique
      const all = [...host.querySelectorAll("[id]")].map((el) => el.id);
      expect(new Set(all).size).toBe(all.length);
    });
  });

  const now = Math.floor(Date.now() / 1000);

  const memoryTotal = 8 * 1024 ** 3;

  const fixture = {
    machine_id: "mac", online: true,
    latest: { t: now, cpu: 4.5, load: 0, mem_used: memoryTotal / 2, mem_total: memoryTotal, net_rx: 0, net_tx: 1024 },
    points: [
      { t: now - 60, cpu: 1, mem: memoryTotal / 4, rx: 0, tx: 1024 },
      { t: now, cpu: 2, mem: memoryTotal / 2, rx: 0, tx: 2048 },
    ],
  };

  // the metrics' cells: the grid's children (the grid sits in the container its columns are measured against)
  const cells = (host: HTMLElement) => host.querySelector("[data-testid=machine-metrics-summary]")!.children;
  const charts = (host: HTMLElement) => host.querySelectorAll("svg[role=img]");

  function summary(metrics: import("../lib/types").MachineMetrics = fixture, machine: import("../lib/types").Machine = { id: "mac", name: "Mac", online: true }) {
    const host = document.createElement("div");
    host.innerHTML = renderToStaticMarkup(<MachineMetricsSummary machine={machine} metrics={metrics} />);
    return host;
  }

  describe("machine metric summaries", () => {
    it("shows CPU load, memory percentage, bytes and separate network rates including zero", () => {
      const host = summary();
      expect(host.textContent).toContain("4.5%");
      expect(host.textContent).toContain("负载 0.00");
      expect(host.textContent).toContain("50%");
      expect(host.textContent).toContain("4.00 / 8.00 GB");
      expect(host.textContent).toContain("下行 0 B/s");
      expect(host.textContent).toContain("上行 1.00 KB/s");
      const memoryLine = charts(host)[1].querySelector("polyline")!;
      const ys = memoryLine.getAttribute("points")!.split(" ").map((p) => Number(p.split(",")[1]));
      // 25% and 50%, on the same 0–100 scale as CPU (not raw byte values).
      expect(ys).toEqual([29, 20]);
      const network = charts(host)[2];
      const lines = [...network.querySelectorAll("polyline")];
      expect(lines.map((line) => line.getAttribute("stroke"))).toEqual(["var(--orange)", "var(--ai)"]);
      expect(lines[0].getAttribute("points")!.split(" ").map((p) => p.split(",")[1])).toEqual(["38.0", "38.0"]);
      expect(network.querySelector("polygon")).toBeNull();
    });

    it.each([undefined, 0])("falls back from unknown latest memory total (%s) to system memory", (mem_total) => {
      const metrics = { ...fixture, latest: { ...fixture.latest, mem_total }, system: { memory: memoryTotal } };
      expect(summary(metrics).textContent).toContain("50%");
      expect(summary({ ...metrics, system: undefined }, { id: "mac", name: "Mac", online: true, system: { memory: memoryTotal } }).textContent).toContain("50%");
    });

    it("does not turn unknown memory capacity or network measurements into zero", () => {
      const host = summary({ ...fixture, latest: { ...fixture.latest, mem_total: undefined, net_rx: undefined, net_tx: undefined } });
      const cell = cells(host);
      expect(cell[1].textContent).toContain("—");
      expect(cell[1].textContent).not.toContain("0%");
      expect(cell[1].querySelector("svg")).toBeNull();
      expect(cell[2].textContent).toContain("下行 —");
      expect(cell[2].textContent).toContain("上行 —");
    });

    it("preserves 0% memory as a measured value", () => {
      const host = summary({ ...fixture, latest: { ...fixture.latest, mem_used: 0 } });
      expect(cells(host)[1].textContent).toContain("0%");
      expect(cells(host)[1].textContent).toContain("0 B / 8.00 GB");
    });

    it.each(["machine", "metrics"])("hides cached live values when %s says offline", (source) => {
      const host = summary({ ...fixture, online: source !== "metrics" }, { id: "mac", name: "Mac", online: source !== "machine" });
      expect(host.innerHTML).toBe("");
    });

    it("breaks both network lines at gaps and only the missing series at a missing measurement", () => {
      const points = Array.from({ length: 8 }, (_, i) => ({ t: now - (7 - i) * 10, cpu: 1, mem: 0, rx: i, tx: i, ...(i === 2 ? { gap: true } : {}), ...(i === 5 ? { rx: undefined } : {}) }));
      const host = summary({ ...fixture, points });
      const network = charts(host)[2];
      const download = network.querySelector('[data-series="0"]')!;
      const upload = network.querySelector('[data-series="1"]')!;
      expect(download.querySelectorAll("polyline")).toHaveLength(3);
      expect(upload.querySelectorAll("polyline")).toHaveLength(2);
    });

    it("draws a zero-valued download even when the upload series is entirely missing", () => {
      const host = summary({ ...fixture, points: fixture.points.map((p) => ({ ...p, tx: undefined })) });
      const network = charts(host)[2];
      expect(network.querySelectorAll("polyline")).toHaveLength(1);
      expect(network.querySelector("polyline")?.getAttribute("stroke")).toBe("var(--orange)");
    });

    it("retains optional token values and their last-hour history", () => {
      const host = summary({ ...fixture, usage: { today: { in: 1000 }, per_minute: 25, recent: [0, 15, 25] } });
      expect(cells(host)).toHaveLength(4);
      expect(charts(host)).toHaveLength(4);
      expect(host.textContent).toContain("25/分");
      expect(host.textContent).toContain("今天 1K");
    });
  });
});
