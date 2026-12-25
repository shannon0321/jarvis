// @vitest-environment jsdom
import { act, StrictMode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../../i18n";
import type { FileContent } from "../../../lib/file-reader";
import { bytes } from "../../../lib/format";
import { type FileDoc, useFileDoc } from "./FileView";
import { isolateBlock } from "../../../test-support/shared-suite";

const swapped = await vi.hoisted(async () => (await import("../../../test-support/shared-suite")).swappedModules());
vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
const { FileView } = await import("./FileView");
const requests = vi.hoisted(() => [] as {
  path: string;
  signal?: AbortSignal;
  resolve: (file: FileContent) => void;
  reject: (error: Error) => void;
}[]);
vi.mock("../../../lib/api", async (importOriginal) => swapped.mock("../../../lib/api", await importOriginal<object>(), ["api"]));
vi.mock("../../../ui/atoms", async (importOriginal) => swapped.mock("../../../ui/atoms", await importOriginal<object>(), ["toast"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Downloading a paged text file: the node sends text a page at a time, so a Blob of the pages read here could be a
// truncated copy (a read cap, or a page that fails). The download goes through the hub's file/download instead,
// which serves the whole file; a Blob is built only from content that is fully loaded.
describe("download", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../../lib/api", await (async (orig) => ({
      ...(await orig<typeof import("../../../lib/api")>()),
      api: (path: string) => {
        requested.push(path);
        const next = pages.shift();
        return next ? next(path) : Promise.reject(new Error("unexpected request " + path));
      },
    }))(<T,>() => vi.importActual<T>("../../../lib/api")));
  });

  beforeAll(async () => {
    swapped.current.set("../../../ui/atoms", await (async (orig) => ({ ...(await orig<typeof import("../../../ui/atoms")>()), toast: () => {} }))(<T,>() => vi.importActual<T>("../../../ui/atoms")));
  });

  const pages: ((path: string) => Promise<unknown>)[] = [];

  const requested: string[] = [];

  const text = (over: Partial<FileContent>): FileContent => ({ path: "/w/big.log", name: "big.log", size: 300 << 20, mime: "text/plain", truncated: false, is_dir: false, ...over });

  const byLabel = (label: string) =>
    [...document.querySelectorAll("button")].find((b) => b.getAttribute("aria-label") === label || b.textContent?.trim() === label) as HTMLButtonElement | undefined;

  const flush = async () => {
    for (let i = 0; i < 10; i++) await act(async () => { await Promise.resolve(); });
  };

  // jsdom's Blob has no text(); FileReader reads it.
  const readBlob = (b: Blob) =>
    new Promise<string>((resolve, reject) => {
      const r = new FileReader();
      r.onload = () => resolve(String(r.result));
      r.onerror = () => reject(r.error);
      r.readAsText(b);
    });

  let host: HTMLDivElement;

  let root: Root;

  let clicked: { href: string; name: string }[] = [];

  let blobs: Blob[] = [];

  beforeEach(() => {
    pages.length = 0;
    requested.length = 0;
    clicked = [];
    blobs = [];
    vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
    URL.createObjectURL = (b: Blob | MediaSource) => {
      blobs.push(b as Blob);
      return "blob:x";
    };
    URL.revokeObjectURL = () => {};
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      clicked.push({ href: this.getAttribute("href") ?? "", name: this.download });
    });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  async function open(path = "/w/big.log", line?: number) {
    await act(async () => root.render(<FileView mid="m1" path={path} cwd="/w" line={line} onOpenPath={() => {}} />));
    await flush();
  }

  async function click(label: string) {
    const button = byLabel(label);
    expect(button, label).toBeTruthy();
    await act(async () => button!.click());
    await flush();
  }

  async function openAndDownload() {
    await open();
    const button = byLabel(t("session-files-fileview.download"));
    expect(button, "download button").toBeTruthy();
    await act(async () => button!.click());
    await flush();
  }

  describe("FileView download", () => {
    it("saves a paged text file through file/download, not a Blob of the pages read", async () => {
      pages.push(async () => text({ text: "page one\n", next: 2 << 20, revision: "r1" }));
      pages.push(async () => text({ text: "page two\n", next: 0, revision: "r1" }));
      await openAndDownload();
      expect(blobs).toEqual([]);
      expect(clicked).toHaveLength(1);
      expect(clicked[0].href).toContain("/api/v1/machines/m1/file/download?path=%2Fw%2Fbig.log&cwd=%2Fw");
      expect(clicked[0].name).toBe("big.log");
      expect(requested).toHaveLength(1); // the rest is not read into the page first
    });

    it("does not save a partial copy when a later page would fail", async () => {
      pages.push(async () => text({ text: "page one\n", next: 2 << 20, revision: "r1" }));
      pages.push(async () => Promise.reject(new Error("boom")));
      await openAndDownload();
      expect(blobs).toEqual([]);
      expect(clicked.map((c) => c.href)).toEqual([expect.stringContaining("/file/download?")]);
    });

    it("keeps the Blob of the pages for an older node without file.chunk (no revision)", async () => {
      pages.push(async () => text({ text: "page one\n", next: 9 }));
      pages.push(async () => text({ text: "page two\n", offset: 9, next: 0 }));
      await openAndDownload();
      expect(clicked.map((c) => c.href)).toEqual(["blob:x"]); // file/download would answer 409 node_outdated there
      expect(blobs).toHaveLength(1);
      expect(await readBlob(blobs[0])).toBe("page one\npage two\n");
    });

    it("has what is wanted less often as buttons in a wide bar, and behind one in a narrow bar, where the name has their room", async () => {
      pages.push(async () => text({ text: "all of it\n", size: 10, next: 0 }));
      await open();
      const rest = [t("session-files-fileview.copy_path"), t("session-files-fileview.download")], more = byLabel(t("session-filespanel.more"))!;
      for (const label of rest) expect(byLabel(label)!.className).toContain("@max-[28rem]/bar:hidden");
      expect([more.className, more.closest("header")!.className]).toEqual([expect.stringContaining("@min-[28rem]/bar:hidden"), expect.stringContaining("@container/bar")]);
      await act(async () => more.click());
      const rows = [...document.querySelectorAll<HTMLElement>("[role=menuitem]")];
      expect(rows.map((row) => row.textContent)).toEqual(rest);
      await act(async () => rows[1].click());
      await flush();
      expect(clicked).toEqual([{ href: "blob:x", name: "big.log" }]);
    });

    it("still saves a fully loaded text file from what it holds", async () => {
      pages.push(async () => text({ text: "all of it\n", size: 10, next: 0 }));
      await openAndDownload();
      expect(blobs).toHaveLength(1);
      expect(await readBlob(blobs[0])).toBe("all of it\n");
      expect(clicked).toEqual([{ href: "blob:x", name: "big.log" }]);
    });

    it.each(["empty-r1", undefined])("downloads an empty text file when the node omits text (revision %s)", async (revision) => {
      // Go's omitempty removes text and data from a successful zero-byte text response.
      pages.push(async () => text({ size: 0, mime: "text/plain; charset=utf-8", offset: 0, revision }));
      await openAndDownload();
      expect(blobs).toHaveLength(1);
      expect(blobs[0].size).toBe(0);
      expect(clicked).toEqual([{ href: "blob:x", name: "big.log" }]);
    });

    it("does not save a failed legacy read as a partial Blob and can retry the download", async () => {
      pages.push(async () => text({ text: "page one\n", next: 9 }));
      pages.push(async () => { throw new Error("synthetic download failure"); });
      await openAndDownload();
      expect(blobs).toEqual([]);
      expect(clicked).toEqual([]);
      expect(byLabel(t("session-files-fileview.download"))?.disabled).toBe(false);
      pages.push(async () => text({ text: "page two\n", next: 0 }));
      await click(t("session-files-fileview.download"));
      expect(requested[2]).toBe(requested[1]);
      expect(blobs).toHaveLength(1);
      expect(await readBlob(blobs[0])).toBe("page one\npage two\n");
    });

    it("does not export a known revision conflict after an unversioned first page", async () => {
      pages.push(async () => text({ text: "unversioned prefix\n", next: 4 }));
      pages.push(async () => text({ text: "r1 tail\n", next: 8, revision: "r1" }));
      pages.push(async () => text({ text: "r2 tail\n", next: 0, revision: "r2" }));
      await openAndDownload();
      expect(blobs).toEqual([]);
      expect(clicked).toEqual([]);
      expect(host.textContent).toContain(t("session-files-fileview.file_changed"));
      expect(byLabel(t("session-files-fileview.download"))?.disabled).toBe(true);
    });

    it("does not export a capped legacy read or a terminal truncated response", async () => {
      pages.push(async () => text({ text: "only a prefix\n", next: 64 << 20 }));
      await openAndDownload();
      expect(requested).toHaveLength(1);
      expect(blobs).toEqual([]);
      expect(clicked).toEqual([]);
      pages.push(async () => text({ text: "truncated\n", next: 0, truncated: true }));
      await open("/w/other.log");
      await click(t("session-files-fileview.download"));
      expect(blobs).toEqual([]);
      expect(clicked).toEqual([]);
    });

    it("does not download a late old-path read under the previous file name", async () => {
      let finish!: (file: FileContent) => void;
      pages.push(async () => text({ text: "old prefix\n", next: 4 }));
      pages.push(() => new Promise((resolve) => { finish = resolve; }));
      await openAndDownload();
      pages.push(async () => text({ path: "/w/other.log", text: "current file\n", next: 0 }));
      await open("/w/other.log");
      await act(async () => finish(text({ text: "old tail\n", next: 0 })));
      await flush();
      expect(blobs).toEqual([]);
      expect(clicked).toEqual([]);
    });
  });

  describe("FileView paging recovery", () => {
    it("offers reload after a mismatch and displays only the newly read version", async () => {
      pages.push(async () => text({ text: "OLD prefix\n", next: 4, revision: "r1" }));
      pages.push(async () => text({ text: "NEW tail\n", next: 0, revision: "r2" }));
      await open();
      await click(t("session-files-fileview.load_more"));
      expect(host.textContent).toContain(t("session-files-fileview.file_changed_detail"));
      expect(host.textContent).not.toContain("NEW tail");
      expect(byLabel(t("session-files-fileview.load_more"))).toBeUndefined();
      expect(byLabel(t("session-files-fileview.download"))?.disabled).toBe(true);
      pages.push(async () => text({ text: "NEW whole\n", next: 0, revision: "r2" }));
      await click(t("session-files-fileview.reload"));
      expect(requested[2]).not.toContain("offset=");
      expect(host.textContent).toContain("NEW whole");
      expect(host.textContent).not.toContain("OLD prefix");
      expect(byLabel(t("session-files-fileview.download"))?.disabled).toBe(false);
    });

    it("keeps the loaded prefix visible and offers retry after a page failure", async () => {
      pages.push(async () => text({ text: "kept prefix\n", next: 4, revision: "r1" }));
      pages.push(async () => { throw new Error("synthetic read failure"); });
      await open();
      await click(t("session-files-fileview.load_more"));
      expect(host.textContent).toContain("kept prefix");
      expect(host.querySelector('[role="alert"]')?.textContent).toContain("synthetic read failure");
      pages.push(async () => text({ text: "retried tail\n", next: 0, revision: "r1" }));
      await click(t("session-files-fileview.retry"));
      expect(requested[2]).toBe(requested[1]);
      expect(host.textContent).toContain("kept prefix");
      expect(host.textContent).toContain("retried tail");
      expect(host.querySelector('[role="alert"]')).toBeNull();
    });

    it("can retry automatic whole-file reads without an unhandled rejection", async () => {
      const json = (over: Partial<FileContent>) => text({ path: "/w/example.json", name: "example.json", mime: "application/json", size: 20, ...over });
      pages.push(async () => json({ text: '{"ready":', next: 9, revision: "r1" }));
      pages.push(async () => { throw new Error("synthetic automatic failure"); });
      await open("/w/example.json");
      expect(host.querySelector('[role="alert"]')?.textContent).toContain("synthetic automatic failure");
      pages.push(async () => json({ text: 'true}', next: 0, revision: "r1" }));
      await click(t("session-files-fileview.retry"));
      expect(requested[2]).toBe(requested[1]);
      expect(host.textContent).toContain('"ready"');
      expect(host.textContent).toContain("true");
      expect(host.querySelector('[role="alert"]')).toBeNull();
    });

    it("stops automatic JSON reads on a revision change instead of parsing a mixed document", async () => {
      const json = (over: Partial<FileContent>) => text({ path: "/w/example.json", name: "example.json", mime: "application/json", size: 20, ...over });
      pages.push(async () => json({ text: '{"old":', next: 7, revision: "r1" }));
      pages.push(async () => json({ text: 'true}', next: 0, revision: "r2" }));
      await open("/w/example.json");
      expect(host.textContent).toContain(t("session-files-fileview.file_changed"));
      expect(host.textContent).not.toContain('"old"');
      expect(byLabel(t("session-files-fileview.reload"))).toBeTruthy();
      expect(requested).toHaveLength(2);
    });

    it("retries a complete CSV read before parsing it, retaining accepted pages", async () => {
      const csv = (over: Partial<FileContent>) => text({ path: "/w/example.csv", name: "example.csv", mime: "text/csv", size: 40, ...over });
      pages.push(async () => csv({ text: "name,value\n", next: 11, revision: "r1" }));
      pages.push(async () => { throw new Error("synthetic CSV page failure"); });
      await open("/w/example.csv");
      expect(host.textContent).toContain(t("session-files-fileview.sheet_open_failed"));
      pages.push(async () => csv({ text: "synthetic,42\n", next: 0, revision: "r1" }));
      await click(t("session-files-fileview.retry"));
      expect(requested[2]).toBe(requested[1]);
      expect(host.textContent).toContain("synthetic");
      expect(host.textContent).toContain("42");
      expect(host.textContent).not.toContain(t("session-files-fileview.sheet_open_failed"));
    });

    it("keeps a capped CSV preview explicitly partial without requesting the rest", async () => {
      const chunk = "a,b\n".repeat(1 << 19); // the node's 2 MiB pages
      let parsed = 0;
      vi.stubGlobal("Worker", class {
        onmessage: ((event: MessageEvent) => void) | null = null;
        terminate() {}
        postMessage(req: { text: string }) {
          parsed = req.text.length;
          queueMicrotask(() => this.onmessage?.({ data: { sheets: [{ name: "Demo", rows: [["synthetic", "42"]], cols: 2, merges: [], widths: [], cut: false }] } } as MessageEvent));
        }
      });
      for (let i = 0; i < 32; i++) {
        const offset = i * chunk.length;
        pages.push(async () => text({ path: "/w/example.csv", name: "example.csv", mime: "text/csv", size: 66 << 20, text: chunk, offset, next: offset + chunk.length, revision: "r1", truncated: true }));
      }
      await open("/w/example.csv");
      expect(parsed).toBe(64 << 20);
      expect(host.textContent).toContain("synthetic");
      expect(host.textContent).toContain("42");
      expect(host.textContent).toContain(t("session-files-fileview.sheet_partial", { size: bytes(64 << 20) }));
      expect(host.textContent).not.toContain(t("session-files-fileview.sheet_open_failed"));
      expect(requested).toHaveLength(32);
      expect(requested[31]).toContain(`offset=${62 << 20}`);
    });

    it("rejects a changed CSV page before parsing even a bounded preview", async () => {
      const csv = (over: Partial<FileContent>) => text({ path: "/w/example.csv", name: "example.csv", mime: "text/csv", size: 66 << 20, ...over });
      pages.push(async () => csv({ text: "name,value\n", next: 11, revision: "r1" }));
      pages.push(async () => csv({ text: "changed,42\n", next: 22, revision: "r2" }));
      await open("/w/example.csv");
      expect(host.textContent).toContain(t("session-files-fileview.file_changed"));
      expect(host.textContent).not.toContain("changed,42");
      expect(byLabel(t("session-files-fileview.download"))?.disabled).toBe(true);
      expect(requested).toHaveLength(2);
    });

    it("keeps CSV continuation recovery available in source mode", async () => {
      const csv = (over: Partial<FileContent>) => text({ path: "/w/example.csv", name: "example.csv", mime: "text/csv", size: 40, ...over });
      pages.push(async () => csv({ text: "name,value\n", next: 11, revision: "r1" }));
      pages.push(async () => { throw new Error("synthetic CSV source failure"); });
      await open("/w/example.csv");
      await click(t("session-files-fileview.mode_source_file"));
      expect(host.querySelector('[role="alert"]')?.textContent).toContain("synthetic CSV source failure");
      pages.push(async () => csv({ text: "synthetic,42\n", next: 0, revision: "r1" }));
      await click(t("session-files-fileview.retry"));
      expect(requested[2]).toBe(requested[1]);
      expect(host.textContent).toContain("synthetic,42");
      expect(host.querySelector('[role="alert"]')).toBeNull();
    });

    it("stops automatic line seeking after a page failure until retry", async () => {
      pages.push(async () => text({ text: "first line\n", next: 4, revision: "r1" }));
      pages.push(async () => { throw new Error("synthetic line failure"); });
      await open("/w/big.log", 2);
      expect(requested).toHaveLength(2);
      pages.push(async () => text({ text: "target line\n", next: 0, revision: "r1" }));
      await click(t("session-files-fileview.retry"));
      expect(requested).toHaveLength(3);
      expect(host.textContent).toContain("target line");
    });
  });
});

describe("markdown", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../../lib/api", await (async (original) => ({
      ...(await original<typeof import("../../../lib/api")>()),
      api: async (route: string) => {
        requested.push(route);
        const path = new URL(route, "https://hub.invalid").searchParams.get("path");
        if (path === "/w/README.md") {
          return { path, name: "README.md", size: 24, mime: "text/markdown", text: `![asset](${referencedFile.name})`, next: 0, revision: "doc-r1", truncated: false, is_dir: false };
        }
        if (path === referencedFile.path) return referencedFile;
        throw new Error(`unexpected request: ${route}`);
      },
    }))(<T,>() => vi.importActual<T>("../../../lib/api")));
  });

  beforeAll(async () => {
    swapped.current.set("../../../ui/atoms", await (async (original) => ({ ...(await original<typeof import("../../../ui/atoms")>()), toast: vi.fn() }))(<T,>() => vi.importActual<T>("../../../ui/atoms")));
  });

  const requested: string[] = [];

  let referencedFile: FileContent;

  const file = (over: Partial<FileContent>): FileContent => ({
    path: "/w/diagram.png",
    name: "diagram.png",
    size: 9,
    mime: "image/png",
    truncated: false,
    is_dir: false,
    ...over,
  });

  const flush = async () => {
    for (let i = 0; i < 16; i++) await act(async () => { await Promise.resolve(); await new Promise((resolve) => setTimeout(resolve, 0)); });
  };

  let host: HTMLDivElement;

  let root: Root;

  beforeEach(() => {
    requested.length = 0;
    vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  async function open(mid: string, reply: FileContent) {
    referencedFile = reply;
    await act(async () => root.render(<FileView mid={mid} path="/w/README.md" cwd="/w" onOpenPath={() => {}} />));
    await flush();
    const img = host.querySelector<HTMLImageElement>('[data-testid="file-markdown"] img');
    expect(img).not.toBeNull();
    expect(img!.dataset.machine).toBe(reply.path);
    expect(requested.filter((route) => new URL(route, "https://hub.invalid").searchParams.get("path") === reply.path)).toHaveLength(1);
    return img!;
  }

  describe("FileView Markdown machine images", () => {
    it("uses the encoded inline download URL for a streamed PNG descriptor", async () => {
      const img = await open("stream-machine", file({ stream: true, revision: "9-1" }));
      expect(img.getAttribute("src")).toBe("/api/v1/machines/stream-machine/file/download?path=%2Fw%2Fdiagram.png&cwd=&inline=1&token=");
    });

    it("keeps a legacy base64 PNG as a data URL", async () => {
      const img = await open("legacy-machine", file({ data: "cG5nLWRhdGE=" }));
      expect(img.getAttribute("src")).toBe("data:image/png;base64,cG5nLWRhdGE=");
    });

    it("does not turn a referenced non-image into an image source", async () => {
      const img = await open("text-machine", file({ path: "/w/notes.txt", name: "notes.txt", size: 10, mime: "text/plain", data: "bm90ZXMgYm9keQ==" }));
      expect(img.getAttribute("src")).toBeNull();
    });
  });
});

describe("paging", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../../lib/api", await (async (original) => ({
      ...(await original<typeof import("../../../lib/api")>()),
      // Deliberately ignore abort: a transport may already have delivered a response when its owner is retired.
      api: (path: string, options?: { signal?: AbortSignal }) => new Promise<FileContent>((resolve, reject) => requests.push({ path, signal: options?.signal, resolve, reject })),
    }))(<T,>() => vi.importActual<T>("../../../lib/api")));
  });

  beforeAll(async () => {
    swapped.current.set("../../../ui/atoms", await (async (original) => ({ ...(await original<typeof import("../../../ui/atoms")>()), toast: vi.fn() }))(<T,>() => vi.importActual<T>("../../../ui/atoms")));
  });

  let doc: FileDoc;

  let root: Root;

  let host: HTMLDivElement;

  function Harness({ mid = "demo", path = "/work/example.txt", cwd = "/work" }: { mid?: string; path?: string; cwd?: string }) {
    doc = useFileDoc(mid, path, cwd);
    return <pre>{doc.text}</pre>;
  }

  const page = (over: Partial<FileContent> = {}): FileContent => ({ path: "/work/example.txt", name: "example.txt", size: 12, mime: "text/plain", is_dir: false, text: "one\n", next: 4, revision: "r1", truncated: true, ...over });

  const outcome = <T,>(promise: Promise<T>) => promise.then((value) => ({ value, error: undefined }), (error: unknown) => ({ value: undefined, error }));

  const flush = async () => { await act(async () => { await Promise.resolve(); }); };

  async function resolve(index: number, file = page()) { await act(async () => requests[index].resolve(file)); }

  async function open(props = {}) { await act(async () => root.render(<Harness {...props} />)); }

  function more() { let pending: Promise<boolean>; act(() => { pending = doc.more(); }); return pending!; }

  function all(cap?: number) { let pending: ReturnType<typeof outcome<string>>; act(() => { pending = outcome(doc.all(cap)); }); return pending!; }

  function read(cap: number) { let pending: ReturnType<typeof outcome<{ text: string; complete: boolean }>>; act(() => { pending = outcome(doc.read(cap)); }); return pending!; }

  beforeEach(() => {
    requests.length = 0;
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => { act(() => root.unmount()); host.remove(); });

  describe("useFileDoc revision paging", () => {
    it("rejects a different revision without appending it or marking the prefix complete", async () => {
      await open();
      await resolve(0, page({ text: "OLD\n" }));
      const pending = more();
      expect(requests[1].path).toContain("offset=4");
      await resolve(1, page({ text: "NEW\n", next: 0, revision: "r2", truncated: false }));
      expect(await pending).toBe(false);
      expect(doc.text).toBe("OLD\n");
      expect(doc.file?.revision).toBe("r1");
      expect(doc.changed).toBe(true);
      expect(doc.next).toBe(4);
      expect((await all()).error).toBeInstanceOf(Error);
      expect(await more()).toBe(false);
      expect(requests).toHaveLength(2);
    });

    it.each([
      ["r1", "r1", "r1"],
      [undefined, undefined, undefined],
      ["r1", undefined, undefined],
      [undefined, "r1", undefined],
    ])("accepts compatible revisions %s / %s with aggregate revision %s", async (first, second, revision) => {
      await open();
      await resolve(0, page({ revision: first }));
      const pending = all();
      await resolve(1, page({ text: "two\n", next: 0, truncated: false, revision: second }));
      expect(await pending).toEqual({ value: "one\ntwo\n", error: undefined });
      expect(doc.file?.revision).toBe(revision);
      expect(doc.next).toBe(0);
      expect(doc.changed).toBe(false);
    });

    it.each([["r1", undefined, "r2"], [undefined, "r1", "r2"]])("compares known revisions even across unversioned pages (%s / %s / %s)", async (first, second, third) => {
      await open();
      await resolve(0, page({ revision: first }));
      const pending = all();
      await resolve(1, page({ text: "two\n", next: 8, revision: second }));
      await resolve(2, page({ text: "changed\n", next: 0, truncated: false, revision: third }));
      expect((await pending).error).toBeInstanceOf(Error);
      expect(doc.text).toBe("one\ntwo\n");
      expect(doc.file?.revision).toBeUndefined();
      expect(doc.changed).toBe(true);
    });

    it("keeps loaded pages after a failure and retries the same offset", async () => {
      await open();
      await resolve(0);
      const failed = all();
      await act(async () => requests[1].reject(new Error("synthetic page failure")));
      expect((await failed).error).toBeInstanceOf(Error);
      expect(doc.text).toBe("one\n");
      expect(doc.next).toBe(4);
      expect(doc.loadingMore).toBe(false);
      expect(doc.changed).toBe(false);
      const retry = all();
      expect(requests[2].path).toBe(requests[1].path);
      await resolve(2, page({ text: "two\n", next: 0, truncated: false }));
      expect(await retry).toEqual({ value: "one\ntwo\n", error: undefined });
      expect(doc.pageError).toBe("");
    });

    it("waits for an admitted manual page without duplicating it and rejects its failure", async () => {
      await open();
      await resolve(0);
      const manual = more();
      const complete = all();
      expect(await more()).toBe(false);
      expect(requests).toHaveLength(2);
      await act(async () => requests[1].reject(new Error("synthetic concurrent failure")));
      expect(await manual).toBe(false);
      expect((await complete).error).toBeInstanceOf(Error);
    });

    it("shares successful pages between simultaneous complete reads", async () => {
      await open();
      await resolve(0);
      const a = all();
      const b = all();
      await resolve(1, page({ text: "two\n", next: 8 }));
      await resolve(2, page({ text: "end\n", next: 0, truncated: false }));
      expect((await a).value).toBe("one\ntwo\nend\n");
      expect((await b).value).toBe("one\ntwo\nend\n");
      expect(requests).toHaveLength(3);
    });

    it("rejects both complete readers when their shared page changes revision", async () => {
      await open();
      await resolve(0);
      const a = all();
      const b = all();
      await resolve(1, page({ text: "changed\n", next: 0, revision: "r2", truncated: false }));
      expect((await a).error).toBeInstanceOf(Error);
      expect((await b).error).toBeInstanceOf(Error);
      expect(doc.text).toBe("one\n");
      expect(requests).toHaveLength(2);
    });

    it("does not return a capped prefix as a complete read", async () => {
      await open();
      await resolve(0);
      expect((await all(4)).error).toBeInstanceOf(Error);
      expect(doc.next).toBe(4);
      expect(requests).toHaveLength(1);
    });

    it("allows an explicitly incomplete bounded preview and can continue it to completion", async () => {
      await open();
      await resolve(0);
      const preview = read(8);
      await resolve(1, page({ text: "two\n", next: 8 }));
      expect((await preview).value).toEqual({ text: "one\ntwo\n", complete: false });
      expect((await all(8)).error).toBeInstanceOf(Error);
      expect(requests).toHaveLength(2);
      const rest = read(12);
      await resolve(2, page({ text: "end\n", next: 0, truncated: false }));
      expect((await rest).value).toEqual({ text: "one\ntwo\nend\n", complete: true });
    });

    it.each(["failure", "revision"])("rejects a bounded preview on %s rather than returning a prefix", async (reason) => {
      await open();
      await resolve(0);
      const preview = read(8);
      if (reason === "failure") await act(async () => requests[1].reject(new Error("synthetic bounded failure")));
      else await resolve(1, page({ text: "changed\n", next: 8, revision: "r2" }));
      expect((await preview).error).toBeInstanceOf(Error);
      expect(doc.text).toBe("one\n");
    });

    it.each([
      { size: 1 }, { size: 0, offset: 4 }, { size: 0, next: 4 }, { size: 0, truncated: true },
      { size: 0, is_dir: true }, { size: 0, stream: true }, { size: 0, mime: "application/octet-stream" },
    ])("does not infer complete text from arbitrary missing content: %j", async (over) => {
      await open();
      await resolve(0, page({ text: undefined, next: 0, truncated: false, ...over }));
      expect((await all()).error).toBeInstanceOf(Error);
      expect((await read(64)).error).toBeInstanceOf(Error);
      expect(requests).toHaveLength(1);
    });

    it.each(["text/plain; charset=utf-8", "application/json"])("recognizes a complete zero-byte %s response with omitted text", async (mime) => {
      await open();
      await resolve(0, page({ text: undefined, size: 0, mime, offset: 0, next: 0, truncated: false }));
      expect((await all()).value).toBe("");
      expect((await read(64)).value).toEqual({ text: "", complete: true });
    });

    it("does not accept a non-advancing page as end of file", async () => {
      await open();
      await resolve(0);
      const pending = all();
      await resolve(1, page({ text: "duplicate\n", next: 4 }));
      expect((await pending).error).toBeInstanceOf(Error);
      expect(doc.text).toBe("one\n");
      expect(doc.next).toBe(4);
    });

    it("does not return an old node's terminal truncated response as a complete file", async () => {
      await open();
      await resolve(0, page({ next: 0, revision: undefined }));
      expect((await all()).error).toBeInstanceOf(Error);
    });
  });

  describe("useFileDoc read ownership", () => {
    it.each(["path", "mid", "cwd"])("retires initial and continuation reads when %s changes", async (key) => {
      await open();
      await resolve(0);
      const staleMore = doc.more;
      const pending = all();
      await open({ [key]: key === "path" ? "/work/other.txt" : "other" });
      await resolve(2, page({ text: "current\n", revision: "current" }));
      await resolve(1, page({ text: "stale\n", next: 0, truncated: false }));
      expect((await pending).error).toMatchObject({ name: "AbortError" });
      expect(await staleMore()).toBe(false);
      expect(doc.text).toBe("current\n");
      expect(doc.file?.revision).toBe("current");
      expect(doc.changed).toBe(false);
      expect(requests).toHaveLength(3);
    });

    it("fences an initial response after a path change", async () => {
      await open();
      await open({ path: "/work/other.txt" });
      await resolve(1, page({ text: "current\n" }));
      await resolve(0, page({ text: "stale\n" }));
      expect(doc.text).toBe("current\n");
    });

    it("rejects a retired bounded preview instead of returning its accepted prefix", async () => {
      await open();
      await resolve(0);
      const pending = read(8);
      await open({ path: "/work/other.txt" });
      await resolve(2, page({ text: "current\n", next: 0, truncated: false }));
      await resolve(1, page({ text: "stale\n", next: 8, revision: "stale" }));
      expect((await pending).error).toMatchObject({ name: "AbortError" });
      expect(doc.text).toBe("current\n");
      expect(doc.changed).toBe(false);
    });

    it("keeps a late old-path failure out of the current document", async () => {
      await open();
      await resolve(0);
      const pending = all();
      await open({ path: "/work/other.txt" });
      await resolve(2, page({ text: "current\n", next: 0, truncated: false }));
      await act(async () => requests[1].reject(new Error("stale synthetic failure")));
      expect((await pending).error).toMatchObject({ name: "AbortError" });
      expect(doc.text).toBe("current\n");
      expect(doc.error).toBe("");
      expect(doc.pageError).toBe("");
      expect(doc.loadingMore).toBe(false);
    });

    it("recovers an initial read failure by reloading", async () => {
      await open();
      await act(async () => requests[0].reject(new Error("synthetic initial failure")));
      expect(doc.error).toBe("synthetic initial failure");
      expect((await all()).error).toBeInstanceOf(Error);
      act(() => doc.reload());
      await resolve(1, page({ text: "recovered\n", next: 0, truncated: false }));
      expect(doc.error).toBe("");
      expect((await all()).value).toBe("recovered\n");
    });

    it("invalidates a read synchronously on reload and ignores its late mismatch", async () => {
      await open();
      await resolve(0);
      const pending = all();
      act(() => doc.reload());
      await resolve(2, page({ text: "fresh\n", next: 0, truncated: false, revision: "fresh" }));
      await resolve(1, page({ text: "stale\n", next: 0, truncated: false, revision: "stale" }));
      expect((await pending).error).toMatchObject({ name: "AbortError" });
      expect(doc.text).toBe("fresh\n");
      expect(doc.changed).toBe(false);
    });

    it("recovers from a revision change by starting at offset zero", async () => {
      await open();
      await resolve(0);
      const failed = all();
      await resolve(1, page({ text: "new tail\n", next: 0, truncated: false, revision: "r2" }));
      expect((await failed).error).toBeInstanceOf(Error);
      act(() => doc.reload());
      expect(requests[2].path).not.toContain("offset=");
      await resolve(2, page({ text: "new whole\n", next: 0, truncated: false, revision: "r2" }));
      expect((await all()).value).toBe("new whole\n");
      expect(doc.changed).toBe(false);
    });

    it("rejects a complete read retired by unmount", async () => {
      await open();
      await resolve(0);
      const pending = all();
      act(() => root.render(null));
      await resolve(1, page({ next: 0, truncated: false }));
      expect((await pending).error).toMatchObject({ name: "AbortError" });
    });

    it("ignores the first StrictMode setup's late response", async () => {
      await act(async () => root.render(<StrictMode><Harness /></StrictMode>));
      expect(requests).toHaveLength(2);
      await resolve(1, page({ text: "current\n" }));
      await resolve(0, page({ text: "stale\n" }));
      await flush();
      expect(doc.text).toBe("current\n");
    });
  });
});
