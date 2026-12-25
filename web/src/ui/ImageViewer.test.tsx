// @vitest-environment jsdom
import { act, Profiler, type ReactNode, useLayoutEffect } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, type MockInstance, vi } from "vitest";
import { t } from "../i18n";
import { Toasts } from "./atoms";
import { ImageViewer, type ViewerImage } from "./ImageViewer";
import { isolateBlock } from "../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../test-support/shared-suite")).installMediaStub());
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Downloads use an independent fetch after the displayed image loads. Exercise the real viewer and toast UI.
describe("download", () => {
  isolateBlock();

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const source = "/api/v1/machines/computer/file/download?path=%2Fsynthetic%2Fsample.png&inline=1&token=synthetic-token";

  const png = Uint8Array.from(atob("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jB0cAAAAASUVORK5CYII="), (c) => c.charCodeAt(0));

  const createURL = vi.fn<(blob: Blob | MediaSource) => string>(() => "blob:synthetic-download");

  const revokeURL = vi.fn();

  let root: Root;

  let host: HTMLDivElement;

  let saves: { name: string; href: string }[];

  let fetchMock: ReturnType<typeof vi.fn<typeof fetch>>;

  let makeElement: MockInstance<typeof document.createElement>;

  let clock = Date.UTC(2026, 10, 8, 14, 35);

  const nativeFetch = globalThis.fetch;

  const originalCreateURL = URL.createObjectURL;

  const originalRevokeURL = URL.revokeObjectURL;

  const flush = async () => { for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); }); };

  const downloadButton = () => [...document.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("chat-imageviewer.download"))!;

  const anchorsMade = () => makeElement.mock.calls.filter(([tag]) => tag === "a").length;

  // Read the original bytes from either native fetch or jsdom Blobs.
  const blobBytes = async (blob: Blob): Promise<Uint8Array> => {
    if (typeof blob.arrayBuffer === "function") return new Uint8Array(await blob.arrayBuffer());
    return new Promise<Uint8Array>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(new Uint8Array(reader.result as ArrayBuffer));
      reader.onerror = () => reject(reader.error);
      reader.readAsArrayBuffer(blob);
    });
  };

  beforeEach(() => {
    // Keep FileReader's native task scheduling; only UI timeout cleanup and the toast clock are simulated.
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    clock += 10_000;
    vi.setSystemTime(clock);
    (mediaStub.use = (media: string) => ({
      matches: media.includes("prefers-reduced-motion"), media, onchange: null,
      addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
    }));
    vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
    createURL.mockClear(); revokeURL.mockClear();
    URL.createObjectURL = createURL;
    URL.revokeObjectURL = revokeURL;
    saves = [];
    fetchMock = vi.fn<typeof fetch>();
    vi.stubGlobal("fetch", fetchMock);
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      saves.push({ name: this.download, href: this.getAttribute("href") ?? "" });
    });
    makeElement = vi.spyOn(document, "createElement");
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    // Let genuine toast timers remove their state while this test's Toasts is still mounted.
    await act(async () => vi.advanceTimersByTime(6_000));
    await act(async () => root.unmount());
    host.remove();
    URL.createObjectURL = originalCreateURL;
    URL.revokeObjectURL = originalRevokeURL;
    vi.restoreAllMocks(); vi.unstubAllGlobals(); vi.clearAllTimers(); vi.useRealTimers();
  });

  async function openLoaded(name?: string, src = source) {
    await act(async () => root.render(<><Toasts /><ImageViewer images={[{ id: "synthetic-image", src, name, mime: "image/png" }]} start={0} onClose={() => {}} /></>));
    const image = document.querySelector<HTMLImageElement>('[role="dialog"] img')!;
    expect(image?.getAttribute("src")).toBe(src);
    Object.defineProperties(image, { naturalWidth: { configurable: true, value: 1 }, naturalHeight: { configurable: true, value: 1 } });
    await act(async () => image.dispatchEvent(new Event("load")));
    expect(downloadButton().disabled).toBe(false);
    expect(document.body.textContent).not.toContain(t("chat-imageviewer.unreadable"));
    expect(fetchMock).not.toHaveBeenCalled();
  }

  async function clickDownload() {
    await act(async () => downloadButton().click());
    await flush();
  }

  // A blob opened at the top level runs with this app's origin, where the hub's token is.
  it.each([
    ["data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg'%3E%3Cscript%3Esteal()%3C/script%3E%3C/svg%3E", "image/svg+xml", "text/html;charset=utf-8"],
    ["data:text/html,%3Cscript%3Esteal()%3C/script%3E", "text/html", "text/html;charset=utf-8"],
    ["blob:http://hub.example/picked", "image/svg+xml", "text/html;charset=utf-8"],
    ["data:image/png;base64,iVBORw0KGgo=", "image/png", "image/png"],
  ])("opens %s in its own tab without running it", async (src, mime, opened) => {
    const tab = vi.spyOn(window, "open").mockReturnValue(null);
    await openLoaded("<b>name</b>", src);
    fetchMock.mockResolvedValueOnce({ blob: async () => new Blob(["<svg><script>steal()</script></svg>"], { type: mime }) } as Response);
    await act(async () => document.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-imageviewer.open_in_new_tab")}"]`)!.click());
    await flush();
    const blob = createURL.mock.calls[0][0] as Blob;
    expect(blob.type).toBe(opened);
    expect(tab).toHaveBeenCalledWith("blob:synthetic-download", "_blank", "noopener");
    if (mime === "image/png") return;
    const page = new DOMParser().parseFromString(new TextDecoder().decode(await blobBytes(blob)), "text/html");
    expect(page.querySelector("script")).toBeNull();
    expect([...page.body.children].map((e) => [e.tagName, e.getAttribute("src")])).toEqual([["IMG", src]]);
  });

  it.each([
    { status: 403, mime: "application/json", body: '{"error":"Synthetic image source unavailable"}' },
    { status: 503, mime: "text/html", body: "<p>Synthetic image source unavailable</p>" },
  ])("does not save an HTTP $status error body after a loaded image, and allows a successful retry", async ({ status, mime, body }) => {
    await openLoaded("sample photo.png");
    const baselineAnchors = anchorsMade();
    const response = new Response(body, { status, headers: { "Content-Type": mime } });
    const read = vi.spyOn(response, "blob");
    fetchMock.mockResolvedValueOnce(response);
    await clickDownload();
    expect(fetchMock).toHaveBeenCalledWith(source);
    expect(read, "an unsuccessful response must be rejected before reading its body").not.toHaveBeenCalled();
    expect(createURL, "an HTTP refusal must not become a downloadable Blob URL").not.toHaveBeenCalled();
    expect(anchorsMade(), "an HTTP refusal must not create a save link").toBe(baselineAnchors);
    expect(saves, "no error body may be saved as a PNG").toEqual([]);
    expect(document.querySelector('[aria-live="polite"]')?.textContent).toContain(t("chat-imageviewer.download_failed"));
    expect(downloadButton().disabled).toBe(false);

    fetchMock.mockResolvedValueOnce(new Response(png, { status: 200, headers: { "Content-Type": "image/png" } }));
    await clickDownload();
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(createURL).toHaveBeenCalledTimes(1);
    expect(saves).toEqual([{ name: "sample photo.png", href: "blob:synthetic-download" }]);
    const saved = createURL.mock.calls[0][0] as Blob;
    expect(saved.type).toBe("image/png");
    expect(await blobBytes(saved)).toEqual(png);
    expect(revokeURL).not.toHaveBeenCalled();
    await act(async () => vi.advanceTimersByTime(1_000));
    expect(revokeURL).toHaveBeenCalledExactlyOnceWith("blob:synthetic-download");
  });

  it.each([
    { mime: "image/png", name: undefined, expected: "image-1.png" },
    { mime: "image/jpeg", name: undefined, expected: "image-1.jpg" },
    { mime: "image/webp", name: "sample.webp", expected: "sample.webp" },
    { mime: "image/gif", name: undefined, expected: "image-1.gif" },
    { mime: "", name: undefined, expected: "image-1.png" },
  ])("keeps a successful $mime download's existing name and bytes", async ({ mime, name, expected }) => {
    await openLoaded(name);
    const content = new Uint8Array([1, 2, 3, 4]);
    fetchMock.mockResolvedValueOnce(new Response(content, { status: 200, headers: { "Content-Type": mime } }));
    await clickDownload();
    expect(saves).toEqual([{ name: expected, href: "blob:synthetic-download" }]);
    const saved = createURL.mock.calls[0][0] as Blob;
    expect(saved.type).toBe(mime);
    expect(await blobBytes(saved)).toEqual(content);
  });

  it("allows retry after a network failure without saving an error body", async () => {
    await openLoaded("sample.png");
    fetchMock.mockRejectedValueOnce(new TypeError("Synthetic network failure"));
    await clickDownload();
    expect(createURL).not.toHaveBeenCalled();
    expect(saves).toEqual([]);
    expect(document.querySelector('[aria-live="polite"]')?.textContent).toContain(t("chat-imageviewer.download_failed"));
    expect(downloadButton().disabled).toBe(false);

    fetchMock.mockResolvedValueOnce(new Response(png, { headers: { "Content-Type": "image/png" } }));
    await clickDownload();
    expect(saves).toEqual([{ name: "sample.png", href: "blob:synthetic-download" }]);
    expect(await blobBytes(createURL.mock.calls[0][0] as Blob)).toEqual(png);
  });

  it("does not save a successful response whose body cannot be read", async () => {
    await openLoaded("sample.png");
    const body = new ReadableStream({ start(controller) { controller.error(new Error("Synthetic interrupted body")); } });
    fetchMock.mockResolvedValueOnce(new Response(body, { headers: { "Content-Type": "image/png" } }));
    await clickDownload();
    expect(createURL).not.toHaveBeenCalled();
    expect(saves).toEqual([]);
    expect(document.querySelector('[aria-live="polite"]')?.textContent).toContain(t("chat-imageviewer.download_failed"));
    expect(downloadButton().disabled).toBe(false);
  });

  it("keeps an in-flight download bound to the image that was requested when navigating", async () => {
    await act(async () => root.render(<><Toasts /><ImageViewer images={[
      { id: "first", src: source, name: "first.png" },
      { id: "second", src: "/synthetic/second.png", name: "second.png" },
    ]} start={0} onClose={() => {}} /></>));
    let finish!: (response: Response) => void;
    fetchMock.mockReturnValueOnce(new Promise<Response>((resolve) => { finish = resolve; }));
    await clickDownload();
    const next = document.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-imageviewer.next")}"]`)!;
    await act(async () => next.click());
    expect(document.querySelector('[role="dialog"] img')?.getAttribute("src")).toBe("/synthetic/second.png");
    await act(async () => finish(new Response(png, { headers: { "Content-Type": "image/png" } })));
    await flush();
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(source);
    expect(saves).toEqual([{ name: "first.png", href: "blob:synthetic-download" }]);
    expect(await blobBytes(createURL.mock.calls[0][0] as Blob)).toEqual(png);
  });

  it("downloads an embedded data image with its original bytes", async () => {
    const src = `data:image/png;base64,${btoa(String.fromCharCode(...png))}`;
    await openLoaded("embedded.png", src);
    fetchMock.mockImplementationOnce(nativeFetch);
    await clickDownload();
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(src);
    expect(saves).toEqual([{ name: "embedded.png", href: "blob:synthetic-download" }]);
    const saved = createURL.mock.calls[0][0] as Blob;
    expect(saved.type).toBe("image/png");
    expect(await blobBytes(saved)).toEqual(png);
  });
});

// The viewer fits its picture to the room (#11511): one the browser already has (complete before its load event, the
// first open from the lazy chunk), one whose load lands before the mount's effects and one that loads later, each fitted
// in every commit it shows in, with a spinner while one is still coming (never for one complete); another picture starts
// at 1× and is never drawn at the last one's size; two fingers zoom; the round and bar buttons carry the 44 px target.
describe("fit", () => {
  isolateBlock();

  afterEach(() => { mediaStub.use = mediaStub.none; });

  // jsdom has no layout: every element is a 358 × 600 box (the room, the area has no padding without the stylesheet),
  // and a picture's state comes from `pictures` by its address
  const ROOM = { width: 358, height: 600 };

  let pictures: Record<string, { complete: boolean; width: number; height: number }>;

  let root: Root;

  let host: HTMLDivElement;

  // the picture as each commit left it, while it shows, and the commits that rendered the loading spinner
  let drawn: { src: string | null; width: string; height: string; scale: string }[];

  let spun: number;

  const picture = () => document.querySelector<HTMLImageElement>('[role="dialog"] img')!;

  const spinner = () => document.querySelector('[role="dialog"] [role="status"]');

  const area = () => picture().parentElement!;

  beforeEach(() => {
    (mediaStub.use = (media: string) => ({ matches: false, media, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
    vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
    vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(ROOM.width);
    vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(ROOM.height);
    const state = (img: HTMLImageElement) => pictures[img.getAttribute("src") ?? ""] ?? { complete: false, width: 0, height: 0 };
    vi.spyOn(HTMLImageElement.prototype, "complete", "get").mockImplementation(function (this: HTMLImageElement) { return state(this).complete; });
    vi.spyOn(HTMLImageElement.prototype, "naturalWidth", "get").mockImplementation(function (this: HTMLImageElement) { return state(this).complete ? state(this).width : 0; });
    vi.spyOn(HTMLImageElement.prototype, "naturalHeight", "get").mockImplementation(function (this: HTMLImageElement) { return state(this).complete ? state(this).height : 0; });
    Element.prototype.setPointerCapture ??= () => {};
    pictures = {};
    drawn = [];
    spun = 0;
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  function record() {
    const img = document.querySelector<HTMLImageElement>('[role="dialog"] img');
    if (img && img.style.visibility !== "hidden") drawn.push({ src: img.getAttribute("src"), width: img.style.width, height: img.style.height, scale: img.style.scale });
    if (spinner()) spun++;
  }

  async function open(images: ViewerImage[], extra?: ReactNode) {
    await act(async () =>
      root.render(
        <Profiler id="viewer" onRender={record}>
          <ImageViewer images={images} start={0} onClose={() => {}} />
          {extra}
        </Profiler>,
      ),
    );
  }

  async function load(src: string, width: number, height: number) {
    pictures[src] = { complete: true, width, height };
    await act(async () => picture().dispatchEvent(new Event("load")));
  }

  const pointer = (type: string, pointerId: number, clientX: number, clientY: number) =>
    act(() => void area().dispatchEvent(new PointerEvent(type, { pointerId, clientX, clientY, isPrimary: pointerId === 1, pointerType: "touch", bubbles: true })));

  it("fits a picture the browser already has, with no load event for it, from its first commit", async () => {
    pictures["/a.png"] = { complete: true, width: 256, height: 256 };
    await open([{ id: "a", src: "/a.png" }]);
    const img = picture();
    expect(img.style.visibility).not.toBe("hidden");
    expect(img.style.animation).toContain("pop-in");
    // 256 × 256 scaled up into 358 × 600: as wide as the room, centred in its height
    expect([img.style.width, img.style.height, img.style.left, img.style.top, img.style.scale]).toEqual(["358px", "358px", "0px", "121px", "1"]);
    expect(drawn.length).toBeGreaterThan(0);
    expect(drawn.every((d) => d.width === "358px" && d.height === "358px")).toBe(true);
    expect(spun, "no commit renders the spinner for a picture already complete").toBe(0);
  });

  it("keeps a picture fitted when its load lands before the mount's effects (the first open from the lazy chunk)", async () => {
    // fires the load in the mount's own commit, before its passive effects run, as a cached picture's does when the
    // viewer mounts from a Suspense retry
    function LoadsAtMount() {
      useLayoutEffect(() => {
        pictures["/a.png"] = { complete: true, width: 256, height: 256 };
        picture().dispatchEvent(new Event("load"));
      }, []);
      return null;
    }
    await open([{ id: "a", src: "/a.png" }], <LoadsAtMount />);
    expect([picture().style.width, picture().style.scale]).toEqual(["358px", "1"]);
  });

  it("shows a spinner for a picture that loads later, hidden until its size is known, then the picture fitted", async () => {
    await open([{ id: "a", src: "/a.png" }]);
    expect(picture().style.visibility).toBe("hidden");
    expect(picture().style.width).toBe("");
    expect(drawn).toEqual([]);
    expect(spinner()?.textContent).toBe(t("common.loading"));
    await load("/a.png", 512, 256);
    expect(spinner()).toBeNull();
    expect(picture().style.visibility).not.toBe("hidden");
    expect(picture().style.animation).toContain("pop-in");
    expect([picture().style.width, picture().style.height, picture().style.top]).toEqual(["358px", "179px", "210.5px"]);
    expect(drawn.every((d) => d.width === "358px" && d.height === "179px")).toBe(true);
  });

  it("says a picture that would not load could not be read, without the spinner", async () => {
    await open([{ id: "a", src: "/a.png" }]);
    expect(spinner()).not.toBeNull();
    await act(async () => picture().dispatchEvent(new Event("error")));
    expect(spinner()).toBeNull();
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(t("chat-imageviewer.unreadable"));
  });

  it("zooms the fitted picture with two fingers", async () => {
    pictures["/a.png"] = { complete: true, width: 256, height: 256 };
    await open([{ id: "a", src: "/a.png" }]);
    await pointer("pointerdown", 1, 100, 300);
    await pointer("pointerdown", 2, 200, 300);
    await pointer("pointermove", 2, 300, 300);
    expect(Number(picture().style.scale)).toBeCloseTo(2);
  });

  it("starts the next picture at 1× and its own fit, never drawn at the last one's size", async () => {
    pictures["/a.png"] = { complete: true, width: 256, height: 256 };
    pictures["/b.png"] = { complete: true, width: 512, height: 256 };
    await open([{ id: "a", src: "/a.png" }, { id: "b", src: "/b.png" }]);
    await pointer("pointerdown", 1, 100, 300);
    await pointer("pointerdown", 2, 200, 300);
    await pointer("pointermove", 2, 300, 300);
    await pointer("pointerup", 2, 300, 300);
    await pointer("pointerup", 1, 100, 300);
    expect(Number(picture().style.scale)).toBeCloseTo(2);
    drawn = [];
    await act(async () => void window.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight" })));
    expect(picture().getAttribute("src")).toBe("/b.png");
    expect([picture().style.width, picture().style.height, picture().style.scale, picture().style.translate]).toEqual(["358px", "179px", "1", "0px 0px"]);
    const next = drawn.filter((d) => d.src === "/b.png");
    expect(next.length).toBeGreaterThan(0);
    expect(next).toEqual(next.map(() => ({ src: "/b.png", width: "358px", height: "179px", scale: "1" })));
    expect(spun, "no spinner for either picture, both complete").toBe(0);
  });

  it("gives the round buttons and the bar's buttons the touch target", async () => {
    await open([{ id: "a", src: "/a.png" }]);
    const button = (name: string) => [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find((b) => b.getAttribute("aria-label") === name || b.textContent?.trim() === name)!;
    for (const name of [t("chat-imageviewer.close"), t("chat-imageviewer.open_in_new_tab"), t("chat-imageviewer.download")]) expect(button(name).classList).toContain("touch-hit");
  });
});
