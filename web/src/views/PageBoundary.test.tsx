import { describe, expect, it } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { isChunkError } from "../lib/chunk-error";
import { reserveChunkReload } from "../lib/chunk-recovery";
import { PageBoundary } from "./PageBoundary";

describe("PageBoundary", () => {
  it("recognizes browser JS and Vite CSS errors specifically", () => {
    expect(isChunkError(new TypeError("Failed to fetch dynamically imported module: /assets/Page-abc.js"))).toBe(true);
    expect(isChunkError(new TypeError("Importing a module script failed."))).toBe(true);
    expect(isChunkError(new Error("Unable to preload CSS for /assets/Page-abc.css"))).toBe(true);
    expect(isChunkError(new TypeError("Failed to fetch"))).toBe(false);
  });

  it("allows a reload once per failing build and requires a durable reservation", () => {
    const data = new Map<string, string>();
    const storage = { getItem: (key: string) => data.get(key) ?? null, setItem: (key: string, value: string) => void data.set(key, value) };
    expect(reserveChunkReload(storage, "first")).toBe(true);
    expect(reserveChunkReload(storage, "first")).toBe(false);
    expect(reserveChunkReload(storage, "second")).toBe(true);
    expect(reserveChunkReload(storage, "first")).toBe(false);
    const refused = () => { throw new DOMException("Session storage is disabled"); };
    expect(reserveChunkReload({ ...storage, getItem: refused }, "third")).toBe(false);
    expect(reserveChunkReload({ ...storage, setItem: refused }, "third")).toBe(false);
    expect(reserveChunkReload({ ...storage, setItem: () => {} }, "third")).toBe(false);
  });

  it("draws its child until it fails and leaves diagnostics folded", () => {
    expect(renderToStaticMarkup(<PageBoundary page="x"><p>page</p></PageBoundary>)).toBe("<p>page</p>");
    const boundary = new PageBoundary({ page: "x", children: null });
    boundary.state = PageBoundary.getDerivedStateFromError(new Error("Unable to preload CSS for /assets/Page-abcdefgh.css?token=private-value"));
    const html = renderToStaticMarkup(<>{boundary.render()}</>);
    expect(html).toContain("这一页没能加载");
    expect(html).toContain("重新加载");
    expect(html).not.toMatch(/private-value|Page-abcdefgh/);
  });
});
