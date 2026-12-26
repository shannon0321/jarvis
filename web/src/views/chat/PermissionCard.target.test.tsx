// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import type { DraftImage } from "../../lib/drafts";
import { clearMemoryPages, feedCacheScope, writeMemoryPage } from "../../lib/feed-cache";
import { loadPages } from "../../lib/lazy-page";
import { getState, reset } from "../../lib/store";
import type { Interaction, Item, Machine, Session } from "../../lib/types";
import type { ViewerAction, ViewerImage } from "../../ui/ImageViewer";
import { PermissionCard } from "./PermissionCard";
import {
  extractCoordinateAction,
  latestTurnScreenshot,
  MAX_TARGET_THUMB_HEIGHT,
  swipeGeometry,
  validateCoordinates,
} from "./permission-target";
import { publishTranscript, unpublishTranscript } from "./transcript-share";
import type { Transcript } from "./useTranscript";

const resolve = vi.hoisted(() => vi.fn(async (_ix: Interaction, _body: Record<string, unknown>) => true));
const sendToSession = vi.hoisted(() => vi.fn(async (_mid: string, _sid: string, _out: { text: string; images?: { mime: string; data: string }[] }) => true));
const viewerProps = vi.hoisted(() => ({ current: null as null | { images: ViewerImage[]; start: number; onClose: () => void; actions?: (i: number) => ViewerAction[] } }));
const editorProps = vi.hoisted(() => ({ current: null as null | { src: string; doneTitle?: string; onDone: (img: DraftImage, state: unknown) => void; onCancel: () => void } }));

vi.mock("./interaction-actions", () => ({ resolve }));
vi.mock("../../lib/outbox", () => ({ sendToSession }));
vi.mock("../../ui/LazyImageViewer", () => ({
  ImageViewer: (props: { images: ViewerImage[]; start: number; onClose: () => void; actions?: (i: number) => ViewerAction[] }) => {
    viewerProps.current = props;
    const actions = props.actions?.(props.start) ?? [];
    return (
      <div data-mock-image-viewer data-label={props.images[props.start]?.label ?? ""}>
        <button type="button" data-mock-viewer-close onClick={props.onClose}>close</button>
        {actions.map((a) => (
          <button key={a.key} type="button" data-mock-viewer-action={a.key} onClick={a.run}>{a.label}</button>
        ))}
      </div>
    );
  },
}));
vi.mock("../../ui/ImageEditor", () => ({
  ImageEditor: (props: { src: string; doneTitle?: string; onDone: (img: DraftImage, state: unknown) => void; onCancel: () => void }) => {
    editorProps.current = props;
    return (
      <div data-mock-image-editor data-src={props.src}>
        <button type="button" data-mock-editor-cancel onClick={props.onCancel}>cancel</button>
        <button
          type="button"
          data-mock-editor-done
          onClick={() => props.onDone({ name: "marked.png", mime: "image/png", data: "bWFya2Vk" }, {})}
        >
          {props.doneTitle}
        </button>
      </div>
    );
  },
}));
vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({
    matches: false, media: query, onchange: null,
    addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const PNG_1X1 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==";

const phoneCard = (patch: Partial<Interaction> = {}): Interaction => ({
  id: "ix_mobile_tap",
  machine_id: "m-mac",
  session_id: "s-phone",
  kind: "permission",
  tool_name: "android_mobile_click_on_screen_at_coordinates",
  tool_title: "Android Phone · Click",
  summary: "Every non-read phone action requires single-use owner approval.",
  hook_route: "ask_owner",
  always_honored: false,
  tool_input: { x: 540, y: 1820 },
  ...patch,
}) as Interaction;

function turnWithScreenshot(opts: {
  tool?: string;
  width?: number;
  height?: number;
  previousTurnOnly?: boolean;
  readImage?: boolean;
} = {}): Item[] {
  const tool = opts.tool ?? "android_mobile_take_screenshot";
  const base: Item[] = [
    { id: "u1", seq: 1, role: "user", kind: "text", text: "Open settings" },
    { id: "tu1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "call-1", tool_name: opts.readImage ? "Read" : tool, tool_input: opts.readImage ? { file_path: "/tmp/logo.png" } : {} },
    {
      id: "im1",
      seq: 3,
      role: "user",
      kind: "image",
      tool_use_id: "call-1",
      image: { mime: "image/png", data: PNG_1X1, ...(opts.width ? { width: opts.width } : {}), ...(opts.height ? { height: opts.height } : {}) },
    },
    { id: "tr1", seq: 4, role: "user", kind: "tool_result", tool_use_id: "call-1", text: "ok" },
  ];
  if (opts.previousTurnOnly) {
    base.push(
      { id: "a1", seq: 5, role: "assistant", kind: "text", text: "Done" },
      { id: "u2", seq: 6, role: "user", kind: "text", text: "Tap next" },
    );
  }
  return base;
}

const transcriptOwner = {};
function publishItems(mid: string, sid: string, items: Item[]) {
  publishTranscript(transcriptOwner, mid, sid, {
    items,
    hasMore: false,
    loading: false,
    firstRead: true,
    error: "",
    loadingEarlier: false,
    preview: null,
    streamEnded: false,
    foregroundEnded: false,
    loadEarlier: async () => undefined,
    expandFold: async () => false,
    reload: () => {},
  } as Transcript);
}

async function withCard(ix: Interaction, use: (ctx: {
  host: HTMLElement;
  preview: () => HTMLButtonElement | null;
  svg: () => SVGSVGElement | null;
  summary: () => HTMLElement | null;
  retarget: () => HTMLButtonElement | null;
  button: (key: string) => HTMLButtonElement | undefined;
  link: () => HTMLAnchorElement | null;
  fact: () => HTMLElement | null;
  pressEnterOn: (el: HTMLElement) => Promise<void>;
}) => Promise<void> | void) {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  try {
    await act(async () => root.render(<PermissionCard ix={ix} />));
    const rootCard = host.querySelector<HTMLElement>("[data-card-keys]")!;
    await act(async () => rootCard.focus());
    await use({
      host,
      preview: () => host.querySelector<HTMLButtonElement>("[data-permission-target-preview]"),
      svg: () => host.querySelector<SVGSVGElement>("[data-permission-target-svg]"),
      summary: () => host.querySelector<HTMLElement>("[data-permission-target-summary]"),
      retarget: () => host.querySelector<HTMLButtonElement>("[data-permission-target-retarget]"),
      button: (key) => Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.replace("Enter", "") === t(key)),
      link: () => host.querySelector<HTMLAnchorElement>("a[data-permission-view-screen]"),
      fact: () => host.querySelector<HTMLElement>("[data-permission-screen-fact]"),
      pressEnterOn: async (el) => {
        await act(async () => {
          el.focus();
          el.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
        });
      },
    });
  } finally {
    act(() => root.unmount());
    host.remove();
  }
}

beforeAll(async () => { await loadPages(); });

beforeEach(() => {
  reset();
  clearMemoryPages();
  resolve.mockReset().mockResolvedValue(true);
  sendToSession.mockReset().mockResolvedValue(true);
  viewerProps.current = null;
  editorProps.current = null;
});

afterEach(() => {
  unpublishTranscript(transcriptOwner, "m-mac", "s-phone");
  unpublishTranscript(transcriptOwner, "m-dev", "s-cua");
  clearMemoryPages();
  reset();
});

describe("permission-target extraction and verification", () => {
  it("extracts click, double-tap, long-press, swipe, computer_run single step and typed text", () => {
    expect(extractCoordinateAction(phoneCard())).toEqual({
      kind: "tap", surface: "mobile", point: { x: 540, y: 1820 }, reference: undefined, text: undefined,
    });
    expect(extractCoordinateAction(phoneCard({
      tool_name: "android_mobile_double_tap_on_screen", tool_input: { x: 200, y: 400 },
    }))?.kind).toBe("double_tap");
    expect(extractCoordinateAction(phoneCard({
      tool_name: "android_mobile_long_press_on_screen_at_coordinates", tool_input: { x: 200, y: 400 },
    }))?.kind).toBe("long_press");
    expect(extractCoordinateAction(phoneCard({
      tool_name: "android_mobile_swipe_on_screen",
      tool_input: { start_x: 540, start_y: 1800, end_x: 540, end_y: 600 },
    }))).toEqual({
      kind: "swipe", surface: "mobile", point: { x: 540, y: 1800 }, end: { x: 540, y: 600 }, reference: undefined, text: undefined,
    });
    expect(extractCoordinateAction(phoneCard({
      tool_name: "computer_run",
      tool_input: { machine: "m-mac", steps: [{ action: "click", x: 320, y: 480 }, { action: "type_text", text: "hello" }] },
    }))).toEqual({
      kind: "tap", surface: "desktop", point: { x: 320, y: 480 }, reference: undefined, text: "hello",
    });
    expect(extractCoordinateAction(phoneCard({
      tool_name: "mcp__persona__persona_call",
      tool_input: { name: "computer_run", arguments: { machine: "m-mac", steps: [{ drag: { from_x: 100, from_y: 200, to_x: 500, to_y: 600 } }] } },
    }))).toMatchObject({
      kind: "swipe", surface: "desktop", point: { x: 100, y: 200 }, end: { x: 500, y: 600 },
    });
    expect(extractCoordinateAction(phoneCard({
      tool_name: "android_mobile_fill_text",
      tool_input: { x: 300, y: 900, text: "search query" },
    }))?.text).toBe("search query");
  });

  it("rejects non-peripheral tools, multi-step coordinates, and ambiguous coordinate spaces", () => {
    expect(extractCoordinateAction(phoneCard({ tool_name: "Bash", tool_input: { command: "ls", x: 10, y: 20 } }))).toBeNull();
    expect(extractCoordinateAction(phoneCard({ tool_name: "launcher_approval", tool_input: { x: 10, y: 20 } }))).toBeNull();
    // Multiple coordinate steps in one computer_run are ambiguous for a single crosshair.
    expect(extractCoordinateAction(phoneCard({
      tool_name: "computer_run",
      tool_input: { steps: [{ action: "click", x: 100, y: 100 }, { action: "click", x: 200, y: 200 }] },
    }))).toBeNull();
    // Normalized / percent / window-relative / fractional (0,1) coordinates must never draw a guessed crosshair.
    for (const bad of [
      { x: 540, y: 1820, normalized: true },
      { x: 50, y: 80, units: "percent" },
      { x: 540, y: 1820, coordinate_space: "points" },
      { x: 100, y: 200, window_id: 18640 },
      { x: 100, y: 200, target: { kind: "window", pid: 626 } },
      { x: 0.5, y: 0.8 },
      { x: -10, y: 200 },
      { x: 540 },
      { start_x: 10, start_y: 20, end_x: 30 },
      { x: 100, y: 200, reference_width: 1080 },
    ]) {
      expect(extractCoordinateAction(phoneCard({ tool_input: bad })), JSON.stringify(bad)).toBeNull();
    }
  });

  it("strictly validates coordinate bounds, natural size, and reference aspect ratio", () => {
    const tap = extractCoordinateAction(phoneCard({ tool_input: { x: 540, y: 1820 } }))!;
    const ok = validateCoordinates(tap, { width: 1080, height: 2400 });
    expect(ok).not.toBeNull();
    expect(ok!.thumb).toEqual({ width: 54, height: MAX_TARGET_THUMB_HEIGHT });
    expect(ok!.at.x).toBeCloseTo(27, 4);
    expect(ok!.at.y).toBeCloseTo(91, 4);

    // Out-of-bounds or zero natural dimensions -> never draw.
    expect(validateCoordinates(tap, { width: 1080, height: 1800 })).toBeNull();
    expect(validateCoordinates(tap, { width: 0, height: 2400 })).toBeNull();

    // Aspect-matched reference dimensions map cleanly; mismatched orientation is rejected.
    const scaled = extractCoordinateAction(phoneCard({
      tool_input: { x: 270, y: 910, reference_width: 540, reference_height: 1200 },
    }))!;
    const mapped = validateCoordinates(scaled, { width: 1080, height: 2400 });
    expect(mapped?.at.x).toBeCloseTo(27, 4);
    expect(mapped?.at.y).toBeCloseTo(91, 4);
    expect(validateCoordinates(scaled, { width: 1440, height: 900 })).toBeNull();

    // Swipe geometry handles normal swipes and collapses degenerate sub-4px distance.
    expect(swipeGeometry({ x: 27, y: 90 }, { x: 27, y: 30 })).not.toBeNull();
    expect(swipeGeometry({ x: 27, y: 30 }, { x: 28, y: 31 })).toBeNull();
  });

  it("picks only the latest real matching-surface screenshot from the current turn", () => {
    // Previous turn screenshot is ignored.
    expect(latestTurnScreenshot(turnWithScreenshot({ width: 1080, height: 2400, previousTurnOnly: true }), "m-mac", "s-phone", "mobile")).toBeNull();
    // Read file images are ignored.
    expect(latestTurnScreenshot(turnWithScreenshot({ width: 1080, height: 2400, readImage: true }), "m-mac", "s-phone", "mobile")).toBeNull();
    // Desktop computer_state screenshot is not reused for a mobile tap.
    expect(latestTurnScreenshot(turnWithScreenshot({ tool: "computer_state", width: 1440, height: 900 }), "m-mac", "s-phone", "mobile")).toBeNull();
    // Matching mobile screenshot is found with dimensions.
    const found = latestTurnScreenshot(turnWithScreenshot({ tool: "android_mobile_take_screenshot", width: 1080, height: 2400 }), "m-mac", "s-phone", "mobile");
    expect(found).toMatchObject({ width: 1080, height: 2400 });
    expect(found?.src).toContain("data:image/png;base64,");
  });
});

describe("PermissionCard visual target approval and redirect flow", () => {
  it("renders compact <=120px thumbnail + --accent crosshair for mobile tap and preserves W2-A + UX-W3-2B", async () => {
    const macLocked: Machine = {
      id: "m-mac", name: "mac-mini", online: true,
      computer: { enabled: true, screen_sharing: true, desktop: "locked", accessibility: "granted", screen_recording: "granted", ready: false },
    };
    Object.assign(getState(), { machines: [macLocked] });
    publishItems("m-mac", "s-phone", turnWithScreenshot({ width: 1080, height: 2400 }));

    const ix = phoneCard();
    await withCard(ix, async ({ host, preview, svg, summary, retarget, button, link, fact, pressEnterOn }) => {
      const btn = preview()!;
      expect(btn).not.toBeNull();
      expect(btn.style.height).toBe("120px");
      expect(btn.style.width).toBe("54px");
      expect(svg()?.getAttribute("data-target-kind")).toBe("tap");
      expect(svg()?.querySelector("[data-target-crosshair-ring]")?.getAttribute("stroke")).toBe("var(--accent)");
      expect(svg()?.querySelector("[data-target-crosshair-dot]")?.getAttribute("fill")).toBe("var(--accent)");
      expect(summary()?.textContent).toBe("在 (540, 1820) 单击");
      expect(retarget()?.textContent).toBe(t("chat-interactions.target_retarget"));

      // Raw JSON stays collapsed behind toggle once visual target is verified.
      expect(button("chat-interactions.show_input")).toBeDefined();
      expect(host.querySelector("pre")).toBeNull();

      // UX-W3-2B live screen link + lock notice stay intact.
      expect(link()?.getAttribute("href")).toBe("/screen/m-mac");
      expect(fact()?.textContent).toBe("mac-mini 已锁屏");

      // W2-A ask_owner guardrails stay intact: no Enter, no Always allow, no hand back.
      expect(host.querySelector("kbd")).toBeNull();
      expect(button("chat-interactions.always_allow")).toBeUndefined();
      expect(button("chat-interactions.hand_back")).toBeUndefined();
      await pressEnterOn(host.querySelector<HTMLElement>("[data-card-keys]")!);
      expect(resolve).not.toHaveBeenCalled();

      // Clicking Allow still explicitly approves.
      await act(async () => button("chat-interactions.allow")!.click());
      expect(resolve).toHaveBeenCalledWith(ix, { allow: true });
    });
  });

  it("renders swipe start circle and directional arrow and optional typed text", async () => {
    publishItems("m-mac", "s-phone", turnWithScreenshot({ width: 1080, height: 2400 }));

    await withCard(phoneCard({
      id: "ix_swipe",
      tool_name: "android_mobile_swipe_on_screen",
      tool_input: { start_x: 540, start_y: 1800, end_x: 540, end_y: 600 },
    }), ({ svg, summary }) => {
      expect(svg()?.getAttribute("data-target-kind")).toBe("swipe");
      expect(svg()?.querySelector("[data-target-swipe-start]")).not.toBeNull();
      expect(svg()?.querySelector("[data-target-swipe-line]")).not.toBeNull();
      expect(svg()?.querySelector("[data-target-swipe-arrow]")).not.toBeNull();
      expect(summary()?.textContent).toBe("从 (540, 1800) 滑动到 (540, 600)");
    });

    await withCard(phoneCard({
      id: "ix_fill",
      tool_name: "android_mobile_fill_text",
      tool_input: { x: 400, y: 900, text: "Order #42" },
    }), ({ host }) => {
      expect(host.querySelector("[data-permission-target-text]")?.textContent).toBe("Order #42");
    });
  });

  it("falls back cleanly to text when no screenshot exists, coordinates are out of bounds, or natural size fails check", async () => {
    // 1. No screenshot in store -> no preview, ask_owner raw input stays visible.
    await withCard(phoneCard(), ({ host, preview, svg }) => {
      expect(preview()).toBeNull();
      expect(svg()).toBeNull();
      expect(host.querySelector("pre")?.textContent).toContain('"x": 540');
    });

    // 2. Out-of-bounds metadata -> no preview, falls back cleanly to text.
    publishItems("m-mac", "s-phone", turnWithScreenshot({ width: 1080, height: 1500 }));
    await withCard(phoneCard({ tool_input: { x: 540, y: 1820 } }), ({ host, preview, svg }) => {
      expect(preview()).toBeNull();
      expect(svg()).toBeNull();
      expect(host.querySelector("pre")?.textContent).toContain('"y": 1820');
    });

    // 3. Screenshot without metadata probes naturalWidth/naturalHeight before drawing crosshair.
    publishItems("m-mac", "s-phone", turnWithScreenshot({}));
    await withCard(phoneCard({ tool_input: { x: 540, y: 1820 } }), async ({ host, preview, svg }) => {
      expect(preview()).toBeNull();
      expect(svg()).toBeNull();
      const probe = host.querySelector<HTMLImageElement>("img.hidden")!;
      expect(probe).not.toBeNull();

      // Valid natural dimensions unlock the verified preview.
      Object.defineProperty(probe, "naturalWidth", { value: 1080, configurable: true });
      Object.defineProperty(probe, "naturalHeight", { value: 2400, configurable: true });
      await act(async () => void probe.dispatchEvent(new Event("load")));
      expect(preview()).not.toBeNull();
      expect(svg()?.getAttribute("data-target-kind")).toBe("tap");

      // If natural dimensions later prove out-of-bounds, crosshair is removed cleanly.
      const visibleImg = host.querySelector<HTMLImageElement>("[data-permission-target-preview] img")!;
      Object.defineProperty(visibleImg, "naturalWidth", { value: 800, configurable: true });
      Object.defineProperty(visibleImg, "naturalHeight", { value: 1200, configurable: true });
      await act(async () => void visibleImg.dispatchEvent(new Event("load")));
      expect(preview()).toBeNull();
      expect(svg()).toBeNull();
    });
  });

  it("opens ImageViewer on click, transitions to ImageEditor, and denies + redirects via outbox on confirm", async () => {
    publishItems("m-mac", "s-phone", turnWithScreenshot({ width: 1080, height: 2400 }));
    const ix = phoneCard({ hook_route: undefined, always_honored: undefined });

    await withCard(ix, async ({ host, preview, pressEnterOn }) => {
      // Clicking thumbnail opens ImageViewer.
      await act(async () => preview()!.click());
      expect(host.querySelector("[data-mock-image-viewer]")).not.toBeNull();
      expect(viewerProps.current?.images[0]?.label).toBe("在 (540, 1820) 单击");

      // While overlay is open, Enter on the underlying card never allows.
      await pressEnterOn(host.querySelector<HTMLElement>("[data-card-keys]")!);
      expect(resolve).not.toHaveBeenCalled();

      // Clicking "圈画改点" in ImageViewer opens ImageEditor with "拒绝并改点此处".
      await act(async () => host.querySelector<HTMLButtonElement>('[data-mock-viewer-action="retarget"]')!.click());
      const done = host.querySelector<HTMLButtonElement>("[data-mock-editor-done]")!;
      expect(done).not.toBeNull();
      expect(done.textContent).toBe("拒绝并改点此处");

      // Confirming explicitly denies the original call and sends marked image to the same session.
      await act(async () => done.click());
      expect(resolve).toHaveBeenCalledTimes(1);
      expect(resolve).toHaveBeenCalledWith(ix, {
        allow: false,
        message: t("chat-interactions.target_denied_message"),
      });
      expect(sendToSession).toHaveBeenCalledTimes(1);
      expect(sendToSession).toHaveBeenCalledWith("m-mac", "s-phone", {
        text: t("chat-interactions.target_redirect_prompt", { action: "在 (540, 1820) 单击" }),
        images: [{ mime: "image/png", data: "bWFya2Vk" }],
      });
      expect(host.querySelector("[data-mock-image-editor]")).toBeNull();
    });
  });

  it("never sends a redirect message when denial fails, and hides retarget on read-only sessions", async () => {
    publishItems("m-mac", "s-phone", turnWithScreenshot({ width: 1080, height: 2400 }));
    resolve.mockResolvedValueOnce(false);

    await withCard(phoneCard(), async ({ host, retarget }) => {
      await act(async () => retarget()!.click());
      const done = host.querySelector<HTMLButtonElement>("[data-mock-editor-done]")!;
      expect(done).not.toBeNull();
      await act(async () => done.click());
      expect(resolve).toHaveBeenCalledTimes(1);
      expect(sendToSession).not.toHaveBeenCalled();
    });

    const readOnly: Session = {
      session_id: "s-phone", machine_id: "m-mac", title: "Phone", status: "idle", cwd: "/tmp",
      capabilities: { read: true, send: false, approve: true, terminal: false },
    };
    Object.assign(getState(), { sessions: { "m-mac": [readOnly] } });

    await withCard(phoneCard(), async ({ host, preview, retarget }) => {
      expect(preview()).not.toBeNull();
      expect(retarget()).toBeNull();
      await act(async () => preview()!.click());
      expect(host.querySelector('[data-mock-viewer-action="retarget"]')).toBeNull();
    });
  });

  it("reuses cached memory transcript items when rendering outside the target chat (e.g. DecisionDock)", async () => {
    localStorage.setItem("persona.token", "tok-test");
    const scope = feedCacheScope();
    writeMemoryPage(scope, {
      machineID: "m-mac",
      sessionID: "s-phone",
      items: turnWithScreenshot({ width: 1080, height: 2400 }),
      hasMore: false,
    });
    await withCard(phoneCard(), ({ preview, svg }) => {
      expect(preview()).not.toBeNull();
      expect(svg()?.getAttribute("data-target-kind")).toBe("tap");
    });
    localStorage.removeItem("persona.token");
  });
});
