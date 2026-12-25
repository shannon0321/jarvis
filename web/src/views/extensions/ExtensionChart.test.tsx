// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { UIItem } from "../../lib/extension-ui";
import { ExtensionChart } from "./ExtensionChart";

vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as unknown as typeof window.matchMedia;
});

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const oneDay: UIItem = {
  type: "chart",
  kind: "bar",
  stacked: true,
  title: "今日热量",
  unit: "kcal",
  series: [
    { name: "午餐", points: [{ label: "今天", value: 900, display: "900 kcal" }] },
    { name: "加餐", points: [{ label: "今天", value: 150, display: "150 kcal" }] },
    { name: "还能吃", tone: "neutral", points: [{ label: "今天", value: 900, display: "900 kcal" }] },
  ],
};

const twoDays: UIItem = {
  type: "chart",
  kind: "bar",
  stacked: true,
  title: "近两天热量对比",
  unit: "kcal",
  series: [
    { name: "午餐", points: [{ label: "周一", value: 800 }, { label: "周二", value: 700 }] },
    { name: "加餐", points: [{ label: "周一", value: 60 }, { label: "周二", value: 90 }] },
  ],
};

describe("stacked bars by category count (#5386)", () => {
  it("draws one category's stacked bar as a horizontal segmented bar", () => {
    const html = renderToStaticMarkup(<ExtensionChart item={oneDay} compact />);
    expect(html).toContain("data-share-bar");
    expect(html).toContain('data-share-segment="0"');
    expect(html).toContain('data-share-segment="1"');
    expect(html).toContain('data-share-segment="2"');
    // the legend still names every part and the rows' numbers stay available to screen readers
    expect(html).toContain("午餐");
    expect(html).toContain("900 kcal");
  });

  it("keeps finite parts visible when their sum overflows", () => {
    const huge: UIItem = {
      ...oneDay,
      series: [
        { name: "a", points: [{ label: "今天", value: Number.MAX_VALUE }] },
        { name: "b", points: [{ label: "今天", value: Number.MAX_VALUE }] },
      ],
    };
    const html = renderToStaticMarkup(<ExtensionChart item={huge} compact />);
    expect(html).toContain('data-share-segment="0"');
    expect(html).toContain('data-share-segment="1"');
    expect(html.match(/flex-grow:0\.5/g)).toHaveLength(2);
  });

  it("routes several categories through the column chart, not the share bar", () => {
    const html = renderToStaticMarkup(<ExtensionChart item={twoDays} compact />);
    expect(html).not.toContain("data-share-bar");
    // the XY chart's screen-reader table keeps both categories' values (SSR has no layout width, so no <svg>)
    expect(html).toContain("周一");
    expect(html).toContain("周二");
  });
});

describe("changing a mounted chart's kind", () => {
  let host: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    // a chart draws once it knows its width
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(private cb: ResizeObserverCallback) {}
        observe() {
          this.cb([{ contentRect: { width: 320 } } as ResizeObserverEntry], this as unknown as ResizeObserver);
        }
        unobserve() {}
        disconnect() {}
      },
    );
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });
  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  });

  const days = ["周一", "周二", "周三"];
  const line: UIItem = { type: "chart", key: "price", kind: "line", title: "收盘价", series: [{ name: "价格", points: days.map((label, i) => ({ label, value: 10 + i })) }] };
  const candles: UIItem = {
    type: "chart",
    key: "price",
    kind: "candlestick",
    title: "收盘价",
    series: [{ name: "价格", points: days.map((label, i) => ({ label, value: 11 + i, open: 10 + i, high: 12 + i, low: 9 + i, close: 11 + i })) }],
  };

  const draw = (item: UIItem) => act(() => root.render(<ExtensionChart item={item} />));

  it("goes from a line to candles and back without remounting", () => {
    draw(line);
    expect(host.querySelector("svg polyline")).not.toBeNull();
    draw(candles);
    expect(host.querySelector("svg polyline")).toBeNull();
    expect(host.querySelectorAll("svg line").length).toBeGreaterThan(0);
    draw(line);
    expect(host.querySelector("svg polyline")).not.toBeNull();
  });
});
