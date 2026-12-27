// @vitest-environment jsdom
// Pictures put in the box and never sent free their object URLs when the box goes away or shows another
// conversation (#2378), including ones still being read or a send that fails after the box moved on.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { loadPages } from "../../lib/lazy-page";
import { addQuote, getQuotes, sendDraft, setQuotes, storeDraft, storeDraftImages } from "../../lib/drafts";
import { getComposerFiles, removeFile, restoreFiles } from "../../lib/composer-files";
import { toast } from "../../lib/toast";
import { AGENT_COMMANDS, Composer, type Outgoing } from "./Composer";
import { onPermissionPicker } from "../../lib/permissions-command";
import { t } from "../../i18n";
import { setAttachmentUpload } from "../../lib/attachment-limits";
import { setPublishedImageLimits } from "../../lib/image-limits";

// a picture is scaled on a canvas (lib/image-scale.ts), which jsdom has not: each read waits on a promise the test
// settles, with the picture as the message carries it or null for one the page cannot read
const reads: ((p: { mime: string; data: string } | null) => void)[] = [];
// a file upload (lib/composer-files.ts) waits on a promise the test settles too, with the path the machine stored it at
const uploads: ((path: string) => void)[] = [];
const failures: ((e: Error) => void)[] = [];
vi.mock("../../lib/image-scale", async (original) => ({
  ...(await original<typeof import("../../lib/image-scale")>()),
  pictureAttachment: async (file: File) => {
    if (file.name === "unloaded.png") throw new TypeError("Failed to fetch dynamically imported module");
    const image = await new Promise<{ mime: string; data: string } | null>((resolve) => reads.push(resolve));
    return image && { ...image, name: file.name, id: crypto.randomUUID(), url: URL.createObjectURL(file) };
  },
}));
/** Settles the `i`th read once it has started (the scaling module is imported first). */
const settle = async (i: number, p: { mime: string; data: string } | null = { mime: "image/png", data: btoa("png") }) => {
  await act(async () => vi.dynamicImportSettled());
  expect(reads[i]).toBeTypeOf("function");
  await act(async () => reads[i](p));
};
vi.mock("../../lib/file-ops", () => ({
  uploadAttachment: (_mid: string, file: File) =>
    new Promise((resolve, reject) => {
      uploads.push((path) => resolve({ path, name: path.split("/").pop(), size: file.size }));
      failures.push(reject);
    }),
}));

vi.mock("../../lib/toast", async (orig) => ({ ...(await orig<typeof import("../../lib/toast")>()), toast: vi.fn() }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let urls = 0;
const create = vi.fn(() => `blob:test/${++urls}`);
const revoke = vi.fn();
let host: HTMLDivElement;
let root: Root;

beforeAll(async () => {
  await Promise.all([loadPages(), import("../../lib/image-scale")]);
});

beforeEach(() => {
  urls = 0;
  reads.length = 0;
  uploads.length = 0;
  failures.length = 0;
  create.mockClear();
  revoke.mockClear();
  vi.mocked(toast).mockClear();
  URL.createObjectURL = create;
  URL.revokeObjectURL = revoke;
  localStorage.clear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  for (const key of ["a", "b"]) {
    for (const file of getComposerFiles(key)) removeFile(key, file.id);
  }
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const render = (draftKey: string, onSend: (m: Outgoing) => Promise<boolean> = async () => true) =>
  act(() => root.render(<Composer draftKey={draftKey} placeholder="" onSend={onSend} />));

// an edited picture from the chat: no canvas on this path
const putImage = (draftKey: string) =>
  act(() => {
    sendDraft(draftKey, { type: "image", image: { name: "a.png", mime: "image/png", data: btoa("png") } });
  });

const pickFile = (file: File) =>
  act(() => {
    const input = host.querySelector<HTMLInputElement>('input[type="file"]')!;
    Object.defineProperty(input, "files", { value: [file], configurable: true });
    input.dispatchEvent(new Event("change", { bubbles: true }));
  });

const box = () => host.querySelector("textarea")!;
const typeInto = (text: string) => act(() => {
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box(), text);
  box().dispatchEvent(new Event("input", { bubbles: true }));
});
const renderOn = (draftKey: string, onSend: (m: Outgoing) => Promise<boolean> = async () => true) =>
  act(() => root.render(<Composer draftKey={draftKey} machineId="m1" placeholder="" onSend={onSend} />));
const tiles = () => Array.from(host.querySelectorAll<HTMLElement>("[data-testid=composer-files] > span"));
const trayImages = () => host.querySelectorAll("img").length;

function pasteFiles(files: File[], items = files.map((file) => ({ kind: "file", type: file.type, getAsFile: vi.fn(() => file) }))) {
  const paste = new Event("paste", { bubbles: true, cancelable: true });
  Object.defineProperty(paste, "clipboardData", { value: { files, items } });
  act(() => host.querySelector("textarea")!.dispatchEvent(paste));
  expect(paste.defaultPrevented).toBe(true);
  return items;
}

function mockClipboardPixels(values: Map<File, number>) {
  let tone = 0;
  vi.stubGlobal("createImageBitmap", vi.fn(async (file: File) => ({ width: 2, height: 2, tone: values.get(file), close: () => {} })));
  const context = {
    drawImage(image: { tone: number }) { tone = image.tone; },
    getImageData: () => ({ data: new Uint8ClampedArray(Array.from({ length: 4 }, () => [tone, tone, tone, 255]).flat()) }),
  };
  return vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(context as unknown as CanvasRenderingContext2D);
}

describe("double Esc recalls the last message", () => {
  const recall = vi.fn();
  const mount = (props: Partial<React.ComponentProps<typeof Composer>> = {}) => act(() => root.render(
    <Composer draftKey="recall" placeholder="" onSend={async () => true} onEditLastMessage={recall} {...props} />,
  ));
  const key = (name = "Escape", extra: KeyboardEventInit = {}) => act(() => {
    host.querySelector("textarea")!.dispatchEvent(new KeyboardEvent("keydown", { key: name, bubbles: true, cancelable: true, ...extra }));
  });
  beforeEach(() => recall.mockClear());

  it("requires two presses within 500 ms and ignores held-key repeats", () => {
    let now = 0;
    const clock = vi.spyOn(performance, "now").mockImplementation(() => now);
    try {
      mount(); key();
      expect(recall).not.toHaveBeenCalled();
      now = 501; key();
      expect(recall).not.toHaveBeenCalled();
      now = 600; key();
      expect(recall).toHaveBeenCalledTimes(1);
      key("Escape", { repeat: true });
      expect(recall).toHaveBeenCalledTimes(1);
    } finally { clock.mockRestore(); }
  });

  it("keeps draft text, quotes and attachments", () => {
    mount();
    act(() => sendDraft("recall", { type: "replace", text: "Unsent draft" }));
    key(); key();
    expect(recall).not.toHaveBeenCalled();
    expect(host.querySelector("textarea")!.value).toBe("Unsent draft");
    act(() => sendDraft("recall", { type: "replace", text: "" }));
    act(() => addQuote("recall", { text: "Unsent quote" }));
    key(); key();
    expect(recall).not.toHaveBeenCalled();
    act(() => setQuotes("recall", []));
    putImage("recall"); key(); key();
    expect(recall).not.toHaveBeenCalled();
    expect(trayImages()).toBe(1);
  });

  it("does not count Escape used by IME, modifiers, menus or another key", () => {
    mount();
    for (const extra of [{ isComposing: true }, { ctrlKey: true }, { repeat: true }]) {
      key("Escape", extra); key();
      expect(recall).not.toHaveBeenCalled();
      key("ArrowLeft");
    }
    key(); key("ArrowLeft"); key();
    expect(recall).not.toHaveBeenCalled();
    act(() => sendDraft("recall", { type: "replace", text: "/" }));
    key();
    act(() => sendDraft("recall", { type: "replace", text: "" })); key();
    expect(recall).not.toHaveBeenCalled();
  });

  it("clears the first press when focus or the conversation changes", () => {
    mount(); key();
    act(() => { host.querySelector("textarea")!.focus(); host.querySelector("textarea")!.blur(); }); key();
    expect(recall).not.toHaveBeenCalled();
    mount({ draftKey: "another" }); key();
    expect(recall).not.toHaveBeenCalled();
  });

  it("leaves Escape to an open dialog or menu", () => {
    mount();
    for (const role of ["dialog", "menu"]) {
      const overlay = document.createElement("div");
      overlay.setAttribute("role", role);
      host.append(overlay);
      key(); key();
      expect(recall).not.toHaveBeenCalled();
      overlay.remove();
    }
  });

  it("receives the recalled draft while fetching but sends only after completion", async () => {
    const send = vi.fn(async () => true);
    mount({ loadingDraft: true, onSend: send });
    act(() => sendDraft("recall", { type: "replace", text: "Restored prompt" }));
    expect(host.querySelector("textarea")!.readOnly).toBe(true);
    expect(host.querySelector("[inert]")).not.toBeNull();
    expect(host.querySelector("textarea")!.value).toBe("Restored prompt");
    key("Enter");
    expect(send).not.toHaveBeenCalled();
    mount({ loadingDraft: false, onSend: send });
    expect(host.querySelector("[inert]")).toBeNull();
    await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
    expect(send).toHaveBeenCalledWith({ text: "Restored prompt", images: [] });
  });
});

describe("Composer image object URLs", () => {
  it("uses the send action for an image-only draft during a turn", async () => {
    const onStop = vi.fn();
    const onSend = vi.fn(async () => true);
    act(() => root.render(<Composer draftKey="a" placeholder="" machineId="m1" working onStop={onStop} onSend={onSend} />));
    expect(host.querySelector('[data-testid="composer-stop"]')).not.toBeNull();
    putImage("a");
    const send = host.querySelector<HTMLButtonElement>('[data-testid="composer-send"]');
    expect(send?.disabled).toBe(false);
    expect(host.querySelector('[data-testid="composer-stop"]')).toBeNull();
    await act(async () => send!.click());
    expect(onSend).toHaveBeenCalledWith({ text: "", images: [{ mime: "image/png", data: btoa("png") }] });
    expect(onStop).not.toHaveBeenCalled();
  });

  it("are freed, not put back into the other conversation, when a send fails after the switch", async () => {
    let finish!: (ok: boolean) => void;
    render("a", () => new Promise<boolean>((resolve) => (finish = resolve)));
    putImage("a");
    act(() => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
    render("b", async () => true);
    expect(revoke).not.toHaveBeenCalled(); // the picture is in flight, not in the box
    await act(async () => finish(false));
    expect(revoke).toHaveBeenCalledWith("blob:test/1");
    expect(trayImages()).toBe(0);
  });

  it("are freed for a picked file whose read finishes after the box unmounted", async () => {
    render("a");
    await pickFile(new File(["png"], "b.png", { type: "image/png" }));
    act(() => root.unmount());
    await settle(0);
    expect(revoke).toHaveBeenCalledWith("blob:test/1");
    root = createRoot(host);
  });
});

describe("pictures still being read", () => {
  const picture = (name: string) => new File([name], name, { type: "image/png" });
  const press = () => act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());

  it("hold the message back when it is sent right after a paste, and go with it once they show", async () => {
    const send = vi.fn(async (_: Outgoing) => true);
    render("a", send);
    typeInto("看这张图");
    pasteFiles([picture("shot.png")]);
    await press();
    expect(send).not.toHaveBeenCalled();
    expect(toast).toHaveBeenCalledExactlyOnceWith(t("chat-composer.files_uploading"));
    expect(box().value).toBe("看这张图");
    await settle(0);
    expect(trayImages()).toBe(1);
    await press();
    expect(send.mock.calls).toMatchObject([[{ text: "看这张图", images: [{ mime: "image/png", data: btoa("png") }] }]]);
  });

  it("wait in the draft they were pasted into when another chat is opened meanwhile", async () => {
    render("a");
    act(() => {
      const input = host.querySelector<HTMLInputElement>('input[type="file"]')!;
      Object.defineProperty(input, "files", { value: [picture("1.png"), picture("2.png"), picture("3.png")], configurable: true });
      input.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await settle(0);
    render("b");
    await settle(1); await settle(2);
    expect(trayImages()).toBe(0);
    render("a");
    expect(trayImages()).toBe(3);
  });

  it("come back with the words when a send is refused after another chat was opened", async () => {
    let finish!: (ok: boolean) => void;
    render("a", () => new Promise<boolean>((resolve) => { finish = resolve; }));
    putImage("a");
    typeInto("先看这个");
    await press();
    render("b");
    await act(async () => finish(false));
    expect(trayImages()).toBe(0);
    render("a");
    expect([box().value, trayImages()]).toEqual(["先看这个", 1]);
  });
});

// Files picked for a message are tiles above the input, never words in it (#8361): they upload for their own
// conversation, hold the message until they are there, and go with it as <persona-file> tags after the words.
describe("Composer files", () => {
  const pickNotes = async () => {
    pickFile(new File(["notes"], "notes.txt", { type: "text/plain" }));
    await act(async () => vi.dynamicImportSettled());
    expect(uploads).toHaveLength(1);
  };
  const sendButton = () => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]');

  it("refuses a PDF over the advertised limit before queuing it", async () => {
    setAttachmentUpload({ max_bytes: 50 << 20, chunk_bytes: 1 << 20 });
    try {
      renderOn("a");
      const pdf = new File(["%PDF-1.7"], "report.pdf", { type: "application/pdf" });
      Object.defineProperty(pdf, "size", { value: (50 << 20) + 1 });
      pickFile(pdf);
      await act(async () => vi.dynamicImportSettled());
      expect(tiles()).toEqual([]);
      expect(uploads).toHaveLength(0);
      expect(toast).toHaveBeenCalledWith(t("chat-composer.file_too_large", { max: "50.0 MB" }), "error");
    } finally {
      setAttachmentUpload(undefined);
    }
  });

  it("puts nothing in the words and sends the file as a tag after them", async () => {
    const send = vi.fn(async () => true);
    renderOn("a", send);
    act(() => void sendDraft("a", { type: "replace", text: "look at" }));
    await pickNotes();
    expect(tiles().map((t) => t.dataset.state)).toEqual(["uploading"]);
    expect(sendButton()?.disabled ?? true).toBe(true); // holds the message while it uploads
    await act(async () => uploads[0]("/home/me/.persona/uploads/2026-11-15/notes.txt"));
    expect(box().value).toBe("look at");
    expect(tiles().map((t) => t.dataset.state)).toEqual(["ready"]);
    await act(async () => sendButton()!.click());
    expect(send).toHaveBeenCalledWith({
      text: 'look at\n\n<persona-file kind="file" path="/home/me/.persona/uploads/2026-11-15/notes.txt" name="notes.txt" size="5"/>',
      images: [],
    });
    expect(tiles()).toEqual([]);
  });

  it("goes on uploading for its own conversation while the box shows another, and is there when it comes back", async () => {
    renderOn("a");
    await pickNotes();
    renderOn("b");
    expect(tiles()).toEqual([]);
    await act(async () => uploads[0]("/u/notes.txt"));
    expect(box().value).toBe("");
    renderOn("a");
    expect(tiles().map((t) => t.dataset.state)).toEqual(["ready"]);
    expect(box().value).toBe("");
  });

  it("keeps a failed one as a tile to try again", async () => {
    renderOn("a");
    await pickNotes();
    await act(async () => failures[0](new Error("no space left on device")));
    expect(tiles().map((t) => t.dataset.state)).toEqual(["failed"]);
    expect(toast).toHaveBeenCalled();
    await act(async () => tiles()[0].querySelector<HTMLButtonElement>("button")!.click());
    expect(uploads).toHaveLength(2);
    await act(async () => uploads[1]("/u/notes.txt"));
    expect(tiles().map((t) => t.dataset.state)).toEqual(["ready"]);
  });

  const fillDraft = () => {
    const files = Array.from({ length: 10 }, (_, i) => ({ kind: "file", name: `next-${i}.txt`, path: `/u/next-${i}.txt`, size: 6 }));
    act(() => { expect(restoreFiles("a", files)).toEqual([]); });
    expect(tiles().map((tile) => tile.dataset.state)).toEqual(Array(10).fill("ready"));
    return files.map((file) => file.path);
  };

  it("keeps the original attachment recoverable when a failed send overflows the next draft", async () => {
    let finish!: (ok: boolean) => void;
    const onSend = vi.fn(() => new Promise<boolean>((resolve) => { finish = resolve; }));
    renderOn("a", onSend);
    await pickNotes();
    await act(async () => uploads[0]("/u/notes.txt"));
    act(() => sendButton()!.click());
    expect(onSend).toHaveBeenCalledTimes(1);
    expect(tiles()).toHaveLength(0);
    const paths = fillDraft();
    await act(async () => finish(false));
    expect(tiles()).toHaveLength(10);
    expect(box().value).toContain("/u/notes.txt");
    expect(getComposerFiles("a").map((file) => file.file?.path)).toEqual(paths);
  });

  it("keeps an edited file tag when the draft is already full", () => {
    renderOn("a");
    fillDraft();
    const tag = '<persona-file kind="file" path="/u/original.txt" name="original.txt" size="5"/>';
    act(() => sendDraft("a", { type: "replace", text: `Edit this\n\n${tag}` }));
    expect(box().value).toContain(tag);
    expect(getComposerFiles("a")).toHaveLength(10);
  });

  it("puts the files back over the box when the send does not go", async () => {
    renderOn("a", async () => false);
    await pickNotes();
    await act(async () => uploads[0]("/u/notes.txt"));
    await act(async () => sendButton()!.click());
    expect(tiles().map((t) => t.dataset.state)).toEqual(["ready"]);
  });
});

// The pictures a message holds are the hub's (hello's image_limits, #12973): past them a picture goes as a file to the
// session's computer, with a word on which limit it was, and is turned away where there is no computer.
describe("Composer image limits", () => {
  const MiB = 1024 * 1024;
  const hub = (l: Partial<{ request_bytes: number; per_message: number }>) =>
    setPublishedImageLimits({ request_bytes: 32 * MiB, image_bytes: 3_750_000, max_side: 1568, per_message: 4, ...l });
  beforeEach(() => {
    hub({});
  });
  afterEach(() => {
    setPublishedImageLimits(undefined);
  });

  it("limits same-tick images before creating URLs and reports overflow without a computer", async () => {
    render("a");
    await act(async () => {
      for (let i = 0; i < 5; i++) putImage("a");
    });
    expect(create).toHaveBeenCalledTimes(4);
    expect(trayImages()).toBe(4);
    expect(toast).toHaveBeenCalledWith(t("chat-composer.too_many_images", { max: 4 }), "error");
  });

  it("sends a picture past the hub's count to the session's computer as a file", async () => {
    renderOn("a");
    await act(async () => {
      for (let i = 0; i < 6; i++) putImage("a");
    });
    expect(trayImages()).toBe(4);
    expect(uploads).toHaveLength(2);
    expect(tiles()).toHaveLength(2);
    expect(toast).toHaveBeenCalledTimes(1); // one word for the two of the same tick
    expect(toast).toHaveBeenCalledWith(t("chat-composer.images_as_files", { max: 4, count: 2 }));
  });

  it("holds 20 pictures with a hub that publishes none", () => {
    setPublishedImageLimits(undefined);
    render("a");
    act(() => { for (let i = 0; i < 21; i++) putImage("a"); });
    expect(trayImages()).toBe(20);
  });

  it("sends a picture past the body's room as a file", async () => {
    hub({ request_bytes: MiB + 10 }); // 10 characters of base64 left beside the words
    renderOn("a");
    await act(async () => {
      for (let i = 0; i < 3; i++) putImage("a"); // 4 characters each
    });
    expect(trayImages()).toBe(2);
    expect(uploads).toHaveLength(1);
    expect(toast).toHaveBeenCalledWith(t("chat-composer.images_bytes_as_files", { count: 1 }));
  });

  it("sends a picked picture the page cannot read as a file", async () => {
    renderOn("a");
    await pickFile(new File(["heic"], "IMG_0001.HEIC", { type: "image/heic" }));
    await settle(0, null);
    expect(uploads).toHaveLength(1);
    expect(trayImages()).toBe(0);
  });

  it("sends a picture as a file when the code that reads it does not load, and says so where files cannot go", async () => {
    const picture = new File(["png"], "unloaded.png", { type: "image/png" });
    renderOn("a");
    await pickFile(picture);
    await vi.waitFor(() => expect(uploads).toHaveLength(1));
    render("b");
    await pickFile(picture);
    await vi.waitFor(() => expect(toast).toHaveBeenCalledWith(t("chat-composer.image_unreadable", { name: "unloaded.png" }), "error"));
  });

  it("reads only the pictures that fit when several are picked", async () => {
    render("a");
    putImage("a");
    act(() => {
      const input = host.querySelector<HTMLInputElement>('input[type="file"]')!;
      const files = Array.from({ length: 5 }, (_, i) => new File(["x"], `p${i}.png`, { type: "image/png" }));
      Object.defineProperty(input, "files", { value: files, configurable: true });
      input.dispatchEvent(new Event("change", { bubbles: true }));
    });
    // one read at a time: settle each so the next starts
    for (let i = 0; i < 3; i++) await settle(i);
    await act(async () => {});
    expect(reads.length).toBe(3);
    expect(trayImages()).toBe(4);
  });

  it("counts pictures still being read when a second pick comes before they settle", async () => {
    render("a");
    putImage("a");
    putImage("a");
    putImage("a");
    await pickFile(new File(["x"], "p1.png", { type: "image/png" }));
    await pickFile(new File(["x"], "p2.png", { type: "image/png" }));
    await settle(0);
    expect(reads.length).toBe(1); // the second is turned away while the first is read
    expect(trayImages()).toBe(4);
  });

  it("uses the new conversation's image allowance while a previous pick is still being read", async () => {
    hub({ per_message: 1 });
    render("read-old");
    pickFile(new File(["first"], "first.png", { type: "image/png" }));
    await act(async () => vi.dynamicImportSettled());
    expect(reads).toHaveLength(1);

    render("read-new");
    pickFile(new File(["second"], "second.png", { type: "image/png" }));
    await settle(1);
    await settle(0);
    expect(trayImages()).toBe(1);
    expect(host.querySelector("img")?.getAttribute("src")).toBe("blob:test/1");
    expect(create).toHaveBeenCalledTimes(2);
    expect(revoke).toHaveBeenCalledExactlyOnceWith("blob:test/2");
  });
});

// Claude's suggestion as a pill over the box (iOS SuggestionPill): a tap fills it in, the arrow sends it.
describe("Composer suggestion", () => {
  const show = (o: { working?: boolean; needsYou?: boolean; onSend?: (m: Outgoing) => Promise<boolean> } = {}) =>
    act(() => root.render(<Composer draftKey="s" placeholder="" suggestion="跑一下测试" working={o.working} needsYou={o.needsYou} onSend={o.onSend ?? (async () => true)} />));
  const pill = () => host.querySelector('[data-testid="composer-suggestion"]');

  it("sends once while the send is on its way, and can come back after the agent has worked", async () => {
    const onSend = vi.fn(() => new Promise<boolean>(() => {}));
    show({ onSend });
    await act(async () => pill()!.querySelectorAll("button")[1].click());
    expect(pill()).toBeNull();
    expect(onSend).toHaveBeenCalledExactlyOnceWith({ text: "跑一下测试", images: [] });
    show({ onSend, working: true });
    show({ onSend });
    expect(pill()).not.toBeNull();
  });

  it("is spent by any message sent, until the agent has worked", async () => {
    show();
    act(() => pill()!.querySelector("button")!.click());
    expect(box().value).toBe("跑一下测试");
    expect(pill()).toBeNull();
    await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
    show();
    expect(pill()).toBeNull();
    show({ working: true });
    show();
    expect(pill()).not.toBeNull();
  });

  it("has no one-tap send when it is risky, and still fills in", () => {
    const onSend = vi.fn(async () => true);
    act(() => root.render(<Composer draftKey="s" placeholder="" suggestion="push to main" suggestionRisky onSend={onSend} />));
    expect(pill()!.querySelectorAll("button").length).toBe(1);
    act(() => pill()!.querySelector("button")!.click());
    expect(host.querySelector("textarea")!.value).toBe("push to main");
    expect(onSend).not.toHaveBeenCalled();
  });

  it("is not there while the agent works or something is in the box", () => {
    show({ working: true });
    expect(pill()).toBeNull();
    show({ needsYou: true }); // waiting on a card: the arrow must not send into it
    expect(pill()).toBeNull();
    show();
    putImage("s");
    expect(pill()).toBeNull();
  });
});

describe("Composer words of a send that fails after the box moved on", () => {
  const typeIn = (draftKey: string, text: string) =>
    act(() => {
      sendDraft(draftKey, { type: "replace", text });
    });
  const sendSlow = (draftKey: string) => {
    let finish!: (ok: boolean) => void;
    render(draftKey, () => new Promise<boolean>((resolve) => (finish = resolve)));
    return (ok: boolean) => act(async () => finish(ok));
  };

  it("go back to their own conversation's draft, not into the one the box shows now", async () => {
    const finish = sendSlow("a");
    typeIn("a", "hello a");
    act(() => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
    expect(box().value).toBe("");
    render("b", async () => true);
    await finish(false);
    expect(box().value).toBe("");
    render("a");
    expect(box().value).toBe("hello a");
  });

  it("are kept for the conversation when the box went away before the answer", async () => {
    const finish = sendSlow("a");
    typeIn("a", "hello a");
    act(() => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
    act(() => root.unmount());
    root = createRoot(host);
    await finish(false);
    expect(localStorage.getItem("draft:a")).toBe("hello a");
    render("a");
    expect(box().value).toBe("hello a");
  });

  it("go under what the conversation's open box has by then", async () => {
    const finish = sendSlow("a");
    typeIn("a", "hello a");
    act(() => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
    // the conversation opened again in a new box (a chat page mounts one per conversation) while the send was out
    act(() => root.unmount());
    root = createRoot(host);
    render("a");
    typeIn("a", "more");
    await finish(false);
    expect(box().value).toBe("hello a\nmore");
  });

  it("come back into the conversation's new box even while it cannot send", async () => {
    const finish = sendSlow("a");
    typeIn("a", "hello a");
    act(() => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
    act(() => root.unmount());
    root = createRoot(host);
    act(() => root.render(<Composer draftKey="a" placeholder="" onSend={async () => true} disabled />));
    await finish(false);
    expect(box().value).toBe("hello a");
  });
});

describe("Composer draft typed just before leaving (#4591)", () => {
  it("saves pending text, frees the image URL and detaches the visibility listener on unmount", () => {
    const listen = vi.spyOn(document, "addEventListener");
    const remove = vi.spyOn(document, "removeEventListener");
    render("a");
    typeInto("still typing");
    putImage("a");
    expect(create).toHaveBeenCalledTimes(1);
    expect(revoke).not.toHaveBeenCalled();
    const listener = listen.mock.calls.find(([event]) => event === "visibilitychange")![1];
    act(() => root.render(null));
    expect(localStorage.getItem("draft:a")).toBe("still typing");
    expect(revoke).toHaveBeenCalledExactlyOnceWith("blob:test/1");
    expect(remove).toHaveBeenCalledWith("visibilitychange", listener);
    const write = vi.spyOn(Storage.prototype, "setItem");
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    act(() => document.dispatchEvent(new Event("visibilitychange")));
    expect(write).not.toHaveBeenCalled();
  });

  it("is saved for its own conversation when the box moves to another", () => {
    render("a");
    typeInto("for a");
    putImage("a");
    render("b");
    expect(localStorage.getItem("draft:a")).toBe("for a");
    expect(localStorage.getItem("draft:b")).toBeNull();
    expect(host.querySelector("textarea")!.value).toBe("");
    expect(trayImages()).toBe(0);
    expect(revoke).toHaveBeenCalledExactlyOnceWith("blob:test/1");
  });

  it("flushes on hidden before the debounce and leaves saved drafts alone on later visibility changes", () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    const state = vi.spyOn(document, "visibilityState", "get");
    const visibility = (value: DocumentVisibilityState) => {
      state.mockReturnValue(value);
      act(() => document.dispatchEvent(new Event("visibilitychange")));
    };
    render("a");
    typeInto("pending");
    visibility("visible");
    expect(localStorage.getItem("draft:a")).toBeNull();
    visibility("hidden");
    expect(localStorage.getItem("draft:a")).toBe("pending");
    visibility("visible");
    typeInto("saved");
    act(() => vi.advanceTimersByTime(250));
    expect(localStorage.getItem("draft:a")).toBe("saved");
    const write = vi.spyOn(Storage.prototype, "setItem");
    const remove = vi.spyOn(Storage.prototype, "removeItem");
    visibility("hidden");
    visibility("visible");
    expect(write).not.toHaveBeenCalled();
    expect(remove).not.toHaveBeenCalled();
  });

  it("is saved on pagehide without a visibility event", () => {
    render("a");
    typeInto("closing the tab");
    act(() => {
      dispatchEvent(new Event("pagehide"));
    });
    expect(localStorage.getItem("draft:a")).toBe("closing the tab");
  });

  it("is not written back after a send emptied the box", async () => {
    render("a", () => new Promise<boolean>(() => {}));
    typeInto("send me");
    await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
    act(() => root.unmount());
    root = createRoot(host);
    expect(localStorage.getItem("draft:a")).toBeNull();
  });

  it("preserves both typed text and attached/pasted images across conversation unmount/remount switches", async () => {
    // Mount Agent conversation A (with key="conv-a" so switching unmounts Composer, matching ChatView in App.tsx).
    act(() => root.render(<Composer key="conv-a" draftKey="mac/conv-a" placeholder="" onSend={async () => true} />));
    typeInto("investigate this screenshot");
    await pickFile(new File(["png-a"], "screen-a.png", { type: "image/png" }));
    await settle(0, { mime: "image/png", data: btoa("screen-a-bytes") });
    putImage("mac/conv-a");
    expect(host.querySelector("textarea")!.value).toBe("investigate this screenshot");
    expect(trayImages()).toBe(2);

    // Immediately switch to Agent conversation B (unmounts A within the 250ms debounce window, mounts B).
    act(() => root.render(<Composer key="conv-b" draftKey="mac/conv-b" placeholder="" onSend={async () => true} />));
    expect(host.querySelector("textarea")!.value).toBe("");
    expect(trayImages()).toBe(0);
    typeInto("other agent note");

    // Switch back to Agent conversation A: both typed text AND both attached images are restored!
    act(() => root.render(<Composer key="conv-a" draftKey="mac/conv-a" placeholder="" onSend={async () => true} />));
    expect(host.querySelector("textarea")!.value).toBe("investigate this screenshot");
    expect(trayImages()).toBe(2);

    // Switch back to B: B's text is also intact without A's images.
    act(() => root.render(<Composer key="conv-b" draftKey="mac/conv-b" placeholder="" onSend={async () => true} />));
    expect(host.querySelector("textarea")!.value).toBe("other agent note");
    expect(trayImages()).toBe(0);
  });

  it("pastes each clipboard file once and restores the same two images after a cancelled send", async () => {
    const sent: Outgoing[] = [];
    render("clipboard", async (message) => {
      sent.push(message);
      return sent.length > 1;
    });
    const files = ["one", "two"].map((name) => new File([name], `${name}.png`, { type: "image/png" }));
    const items = pasteFiles(files);
    expect(items.every((item) => item.getAsFile.mock.calls.length === 0)).toBe(true);
    await settle(0, { mime: "image/png", data: btoa("one") });
    await settle(1, { mime: "image/png", data: btoa("two") });
    expect(trayImages()).toBe(2);
    const send = () => act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
    await send();
    expect(revoke).not.toHaveBeenCalled();
    expect(trayImages()).toBe(2);
    await send();
    expect(sent.map((message) => message.images.map((image) => image.data))).toEqual([[btoa("one"), btoa("two")], [btoa("one"), btoa("two")]]);
    expect(trayImages()).toBe(0);
  });

  it.each([
    ["files", "image.jpg"],
    ["items", "image.jpg"],
    ["files", "photo.jpg"],
  ])("attaches PNG once when %s contains the same picture as %s and image.png", async (source, jpegName) => {
    const sent: Outgoing[] = [];
    render("clipboard-representations", async (message) => { sent.push(message); return true; });
    const jpg = new File(["jpg"], jpegName, { type: "image/jpeg" });
    const png = new File(["png"], "image.png", { type: "image/png" });
    const canvas = mockClipboardPixels(new Map([[jpg, 101], [png, 100]]));
    try {
      const files = [jpg, png];
      const items = files.map((file) => ({ kind: "file", type: file.type, getAsFile: vi.fn(() => file) }));
      pasteFiles(source === "files" ? files : [], items);
      if (source === "files") expect(items.every((item) => item.getAsFile.mock.calls.length === 0)).toBe(true);
      await settle(0);
      expect(reads).toHaveLength(1);
      expect(trayImages()).toBe(1);
      await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
      expect(sent.map((message) => message.images)).toEqual([[{ mime: "image/png", data: btoa("png") }]]);
    } finally {
      canvas.mockRestore();
      vi.unstubAllGlobals();
    }
  });

  it("keeps distinct files even when they share a name and dimensions", async () => {
    render("clipboard-distinct");
    const jpg = new File(["one"], "image.jpg", { type: "image/jpeg" });
    const png = new File(["two"], "image.png", { type: "image/png" });
    const canvas = mockClipboardPixels(new Map([[jpg, 40], [png, 180]]));
    try {
      pasteFiles([jpg, png]);
      await settle(0, { mime: "image/jpeg", data: btoa("one") });
      await settle(1, { mime: "image/png", data: btoa("two") });
      expect(trayImages()).toBe(2);
    } finally {
      canvas.mockRestore();
      vi.unstubAllGlobals();
    }
  });

  it("never wipes typed text or attached images when autoFocus toggles within the 250ms debounce", () => {
    act(() => root.render(<Composer draftKey="mac/focus-race" autoFocus={false} placeholder="" onSend={async () => true} />));
    typeInto("typed before autoFocus flips");
    putImage("mac/focus-race");
    expect(localStorage.getItem("draft:mac/focus-race")).toBeNull(); // still inside the 250ms debounce
    expect(trayImages()).toBe(1);

    // Toggle autoFocus false -> true -> false before the 250ms debounce fires.
    act(() => root.render(<Composer draftKey="mac/focus-race" autoFocus={true} placeholder="" onSend={async () => true} />));
    expect(host.querySelector("textarea")!.value).toBe("typed before autoFocus flips");
    expect(trayImages()).toBe(1);

    act(() => root.render(<Composer draftKey="mac/focus-race" autoFocus={false} placeholder="" onSend={async () => true} />));
    expect(host.querySelector("textarea")!.value).toBe("typed before autoFocus flips");
    expect(trayImages()).toBe(1);
  });

  it("clears both text and stored draft images on send so switching away and back shows an empty box", async () => {
    const sent: Outgoing[] = [];
    act(() => root.render(
      <Composer
        key="send-a"
        draftKey="mac/send-a"
        placeholder=""
        onSend={async (m) => {
          sent.push(m);
          return true;
        }}
      />,
    ));
    typeInto("ship this fix");
    putImage("mac/send-a");
    expect(trayImages()).toBe(1);

    await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
    expect(sent).toHaveLength(1);
    expect(sent[0]).toEqual({ text: "ship this fix", images: [{ mime: "image/png", data: btoa("png") }] });
    expect(host.querySelector("textarea")!.value).toBe("");
    expect(trayImages()).toBe(0);

    // Switch to conversation B and back to conversation A: remains completely empty.
    act(() => root.render(<Composer key="send-b" draftKey="mac/send-b" placeholder="" onSend={async () => true} />));
    act(() => root.render(<Composer key="send-a" draftKey="mac/send-a" placeholder="" onSend={async () => true} />));
    expect(host.querySelector("textarea")!.value).toBe("");
    expect(trayImages()).toBe(0);
  });

  it("preserves typed drafts and attached images across switches when localStorage throws QuotaExceededError", () => {
    const quotaErr = Object.assign(new Error("QuotaExceededError"), { name: "QuotaExceededError" });
    const spy = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw quotaErr;
    });
    try {
      act(() => root.render(<Composer key="quota-a" draftKey="quota/a" placeholder="" onSend={async () => true} />));
      typeInto("draft under full localStorage");
      putImage("quota/a");

      // Switch to conversation B (unmounts A) and back to conversation A (remounts A).
      act(() => root.render(<Composer key="quota-b" draftKey="quota/b" placeholder="" onSend={async () => true} />));
      expect(host.querySelector("textarea")!.value).toBe("");
      expect(trayImages()).toBe(0);

      act(() => root.render(<Composer key="quota-a" draftKey="quota/a" placeholder="" onSend={async () => true} />));
      expect(host.querySelector("textarea")!.value).toBe("draft under full localStorage");
      expect(trayImages()).toBe(1);
    } finally {
      spy.mockRestore();
      storeDraft("quota/a", "");
      storeDraft("quota/b", "");
      storeDraftImages("quota/a", []);
    }
  });

  it("carries attached images along with typed text when carryDraft re-addresses a conversation", () => {
    act(() => root.render(<Composer draftKey="cached-hub/main" carryDraft placeholder="" onSend={async () => true} />));
    typeInto("assistant draft");
    putImage("cached-hub/main");
    expect(trayImages()).toBe(1);

    act(() => root.render(<Composer draftKey="hub/main" carryDraft placeholder="" onSend={async () => true} />));
    expect(host.querySelector("textarea")!.value).toBe("assistant draft");
    expect(trayImages()).toBe(1);
    expect(localStorage.getItem("draft:cached-hub/main")).toBeNull();

    // Unmounting and remounting under the new address keeps both text and image, while the old key is cleared.
    act(() => root.render(<Composer key="old" draftKey="cached-hub/main" placeholder="" onSend={async () => true} />));
    expect(host.querySelector("textarea")!.value).toBe("");
    expect(trayImages()).toBe(0);

    act(() => root.render(<Composer key="new" draftKey="hub/main" placeholder="" onSend={async () => true} />));
    expect(host.querySelector("textarea")!.value).toBe("assistant draft");
    expect(trayImages()).toBe(1);
  });
});

describe("Composer Edit over unsent words (#2450)", () => {
  const edit = (text: string) => act(() => void sendDraft("e", { type: "replace", text }));
  const undoToast = () => vi.mocked(toast).mock.calls.find(([text]) => text === t("chat-composer.replaced"));
  beforeEach(() => {
    vi.mocked(toast).mockClear();
    setQuotes("e", []);
  });

  it("replaces the draft without asking, and Undo brings back the words and the quotes", () => {
    const ask = vi.spyOn(window, "confirm");
    render("e");
    typeInto("half a thought");
    act(() => void addQuote("e", { text: "the quoted reply", from: "Claude" }, false));
    const quotes = getQuotes("e").list;
    edit("the sent message");
    expect(ask).not.toHaveBeenCalled();
    expect(box().value).toBe("the sent message");
    expect(getQuotes("e").list).toEqual([]);
    const [, tone, action] = undoToast()!;
    expect(tone).toBe("ok");
    expect(action?.label).toBe(t("chat-composer.undo"));
    act(() => action!.run());
    expect(box().value).toBe("half a thought");
    expect(getQuotes("e").list).toEqual(quotes);
  });

  it("says nothing when the box was empty or held the same words", () => {
    render("e");
    edit("the sent message");
    expect(box().value).toBe("the sent message");
    edit("the sent message ");
    expect(undoToast()).toBeUndefined();
  });

  it.each([
    ["a quote", { text: "the quoted reply", from: "Claude" }],
    ["a comment card", { text: "fetchAll", comment: { body: "rename fetchAll before merging" } }],
  ])("offers Undo for %s on the bar when the box is empty", (_, quote) => {
    render("e");
    act(() => void addQuote("e", quote, false));
    const quotes = getQuotes("e").list;
    edit("the sent message");
    expect(getQuotes("e").list).toEqual([]);
    act(() => undoToast()![2]!.run());
    expect(getQuotes("e").list).toEqual(quotes);
    expect(box().value).toBe("");
  });
});

// ChatView interrupts a working agent on an Escape that reaches the window: an Escape the box uses for itself
// (closing the / menu, cancelling an IME candidate) must stop there.
describe("Composer Escape the box uses itself", () => {
  const seen = vi.fn();
  const onWindow = (e: KeyboardEvent) => {
    if (e.key === "Escape") seen();
  };
  beforeEach(() => {
    seen.mockClear();
    addEventListener("keydown", onWindow);
  });
  afterEach(() => removeEventListener("keydown", onWindow));

  const escape = (init: KeyboardEventInit = {}) =>
    act(() => {
      box().dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true, ...init }));
    });
  const menuOpen = () => host.querySelector("[data-slash-palette]") !== null;

  it("closes the palette locally with or without matches", () => {
    render("a");
    typeInto("/");
    expect(menuOpen()).toBe(true);
    escape();
    expect(menuOpen()).toBe(false);
    expect(seen).not.toHaveBeenCalled();
    typeInto("/zzz");
    expect(menuOpen()).toBe(true);
    escape();
    expect(menuOpen()).toBe(false);
    expect(seen).not.toHaveBeenCalled();
  });

  it("does not reach the window while an IME composes", () => {
    render("a");
    typeInto("ni");
    escape({ isComposing: true });
    escape({ keyCode: 229 });
    expect(seen).not.toHaveBeenCalled();
  });

  it("still reaches the window from an empty box", () => {
    render("a");
    escape();
    expect(seen).toHaveBeenCalledTimes(1);
  });
});

describe("sending while another send is in flight", () => {
  const sendButton = () => host.querySelector<HTMLButtonElement>('button[data-testid="composer-send"]')!;
  const type = (key: string, text: string) => act(() => void sendDraft(key, { type: "replace", text }));
  const click = (el: Element) => act(() => el.dispatchEvent(new MouseEvent("click", { bubbles: true })));

  it("takes the next message and keeps Stop while the first is on its way", async () => {
    const onSend = vi.fn(() => new Promise<boolean>(() => {}));
    const onStop = vi.fn();
    act(() => root.render(<Composer draftKey="busy" placeholder="" working onStop={onStop} onSend={onSend} />));
    type("busy", "one");
    await act(async () => click(sendButton()));
    expect(onSend).toHaveBeenCalledTimes(1);
    expect(host.querySelector(`button[aria-label="${t("chat-composer.interrupt")}"]`)).not.toBeNull();
    type("busy", "two");
    expect(sendButton().disabled).toBe(false);
    await act(async () => click(sendButton()));
    expect(onSend).toHaveBeenCalledTimes(2);
  });

  it("restores two declined sends without repeating either and keeps the words typed meanwhile", async () => {
    const complete: ((ok: boolean) => void)[] = [];
    const onSend = vi.fn((_message: Outgoing) => new Promise<boolean>((resolve) => complete.push(resolve)));
    render("concurrent-failures", onSend);
    type("concurrent-failures", "first");
    click(sendButton());
    type("concurrent-failures", "second");
    click(sendButton());
    type("concurrent-failures", "third");

    await act(async () => {
      complete[1](false);
      complete[0](false);
    });
    expect(onSend.mock.calls.map(([m]) => m.text)).toEqual(["first", "second"]);
    expect(host.querySelector("textarea")!.value).toBe("first\nsecond\nthird");
  });

  describe("focus after a send", () => {
    let fine = true;
    beforeEach(() => {
      vi.stubGlobal("matchMedia", (q: string) => ({ get matches() { return q.includes("fine") && fine; }, addEventListener() {}, removeEventListener() {} }));
    });
    afterEach(() => vi.unstubAllGlobals());

    const send = async () => {
      localStorage.setItem("draft:focus", "hello"); // not a draft event: that one focuses the box itself
      act(() => root.render(<Composer draftKey="focus" placeholder="" onSend={async () => true} />));
      await act(async () => click(sendButton()));
    };

    it("asks once while Enter is held down in a blocked box", () => {
      fine = true;
      const onNudge = vi.fn();
      act(() => root.render(<Composer draftKey="held" placeholder="" blocked={{ label: "x", onNudge }} onSend={async () => true} />));
      const press = (repeat: boolean) => act(() => host.querySelector("textarea")!.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, repeat })));
      press(false);
      press(true);
      press(true);
      expect(onNudge).toHaveBeenCalledTimes(1);
    });

    it("returns to the box with a precise pointer, from the send button", async () => {
      fine = true;
      await send();
      expect(document.activeElement).toBe(host.querySelector("textarea"));
    });

    it("stays away on a touch screen", async () => {
      fine = false;
      await send();
      expect(document.activeElement).not.toBe(host.querySelector("textarea"));
    });

    it("does not take the focus from somewhere else", async () => {
      fine = true;
      const other = document.body.appendChild(document.createElement("button"));
      localStorage.setItem("draft:focus", "hello");
      act(() => root.render(<Composer draftKey="focus" placeholder="" onSend={async () => true} />));
      other.focus();
      await act(async () => click(sendButton()));
      expect(document.activeElement).toBe(other);
      other.remove();
    });
  });
});

describe("the box, and the row under it", () => {
  it("has + and Send inside at any length, and the row outside", () => {
    act(() => root.render(
      <Composer
        draftKey="anchored-toolbar"
        placeholder=""
        onSend={async () => true}
        voice={{ mode: "explain", label: "voice", onClick: () => {} }}
        bar={<span data-pill />}
      />,
    ));
    const assertAnchored = () => {
      const box = host.querySelector("[data-composer-box]")!;
      const toolbar = box.querySelector("[data-composer-toolbar]")!;
      expect(toolbar.querySelector("textarea[data-composer-input]")).not.toBeNull();
      expect(toolbar.querySelector("[data-testid=composer-voice]")).not.toBeNull();
      const plus = toolbar.querySelector("[data-composer-plus]")!;
      const send = toolbar.querySelector("[data-testid=composer-send]")!;
      expect(plus).not.toBeNull();
      expect(send).not.toBeNull();
      expect(box.querySelector("[data-pill]")).toBeNull();
      // right under it, and its widths follow the box's
      expect(box.nextElementSibling).toBe(host.querySelector("[data-pill]"));
      expect(host.querySelector("[data-pill]")!.closest("[class*='@container/composer']")).not.toBeNull();
    };
    assertAnchored();
    typeInto("short");
    assertAnchored();
    typeInto("line 1\nline 2\nline 3");
    assertAnchored();
  });

  it("has nothing under it where its words run on nothing of their own", () => {
    render("p");
    expect(host.querySelector("[data-composer-box]")!.nextElementSibling).toBeNull();
  });
});

// #5325: the "/" palette (cindy's): ranked rows, the keys staying in the box, "No matching commands", and where it is offered
describe("the / palette", () => {
  const key = (name: string) =>
    act(() => {
      box().dispatchEvent(new KeyboardEvent("keydown", { key: name, bubbles: true, cancelable: true }));
    });
  const renderCommandFixture = () => act(() => root.render(<Composer draftKey="p" placeholder="" commands={[
    ...AGENT_COMMANDS,
    { word: "/compact", text: "/compact", desc: "Summarize" },
    { word: "/context", text: "/context", desc: "Inspect context" },
  ]} />));
  const palette = () => host.querySelector("[data-slash-palette]");
  const rows = () => [...host.querySelectorAll("[role=option]")].map((o) => o.textContent);
  const focused = () => host.querySelector("[role=option][aria-selected=true]")?.textContent;
  beforeEach(() => {
    vi.stubGlobal("matchMedia", (q: string) => ({ matches: q.includes("fine"), addEventListener() {}, removeEventListener() {} }));
  });
  afterEach(() => vi.unstubAllGlobals());

  it("filters the palette, wraps arrow navigation and completes the focused command", () => {
    renderCommandFixture();
    typeInto("/");
    expect(rows()).toHaveLength(AGENT_COMMANDS.length + 2);
    expect(palette()!.textContent).not.toContain("Esc");
    typeInto("/co");
    expect(rows()).toEqual(["compact", "context"]);
    expect(focused()).toBe("compact");
    key("ArrowUp");
    expect(focused()).toBe("context");
    key("ArrowDown");
    expect(focused()).toBe("compact");
    key("Enter");
    expect(box().value).toBe("/compact");
    expect(palette()).toBeNull();
  });

  it("Tab picks too, and a text command puts its words in the box", async () => {
    render("p");
    typeInto(t("chat-composer.cmd_continue_word"));
    expect(focused()).toBe(t("chat-composer.cmd_continue_word").slice(1));
    key("Tab");
    expect(box().value).toBe(t("chat-composer.cmd_continue_text"));
  });

  it("says No matching commands, and Enter then sends the words as they are", async () => {
    const onSend = vi.fn(async () => true);
    render("p", onSend);
    typeInto("/review");
    expect(palette()!.textContent).toBe(t("chat-slashpalette.no_match"));
    await act(async () => {
      box().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    });
    expect(onSend).toHaveBeenCalledWith(expect.objectContaining({ text: "/review" }));
  });

  it("closes on a press outside the composer and opens again on typing", async () => {
    render("p");
    typeInto("/");
    expect(palette()).not.toBeNull();
    act(() => box().dispatchEvent(new Event("pointerdown", { bubbles: true })));
    expect(palette()).not.toBeNull();
    act(() => document.body.dispatchEvent(new Event("pointerdown", { bubbles: true })));
    expect(palette()).toBeNull();
    typeInto("/c");
    expect(palette()).not.toBeNull();
  });

  // #6476: /permissions opens the conversation's permission menu, picked in the palette or typed and sent; with no
  // picker to open (an agent without modes), the words go as they are
  it("opens the permission menu for /permissions instead of sending it", async () => {
    const onSend = vi.fn(async () => true);
    const opened = vi.fn();
    const off = onPermissionPicker("perm", opened);
    render("perm", onSend);
    typeInto("/perm");
    expect(rows()).toEqual(["permissions"]);
    key("Enter");
    expect(opened).toHaveBeenCalledTimes(1);
    expect(box().value).toBe("");
    expect(palette()).toBeNull();
    typeInto("/permissions");
    key("Escape");
    await act(async () => {
      box().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    });
    expect(opened).toHaveBeenCalledTimes(2);
    expect(onSend).not.toHaveBeenCalled();
    off();
    typeInto("/permissions");
    key("Escape");
    await act(async () => {
      box().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    });
    expect(onSend).toHaveBeenCalledWith(expect.objectContaining({ text: "/permissions" }));
  });

  it("is not offered where there are no commands", async () => {
    act(() => root.render(<Composer draftKey="none" placeholder="" onSend={async () => true} commands={[]} />));
    typeInto("/");
    await act(async () => vi.dynamicImportSettled());
    expect(palette()).toBeNull();
  });

  it("keeps bare / off the skill chunk and keeps command rows usable while the keyword skill chunk is pending and after it fails", async () => {
    const chunk = { calls: 0, fail: (_error: Error) => {} };
    const held = new Promise<void>((_, reject) => { chunk.fail = reject; });
    let begin!: () => void;
    const requested = new Promise<void>((resolve) => { begin = resolve; });
    void held.catch(() => {}); // every consumer still receives the rejection
    vi.resetModules();
    vi.doMock("./SlashSkillView", async () => {
      chunk.calls++;
      begin();
      await held;
      return vi.importActual<typeof import("./SlashSkillView")>("./SlashSkillView");
    });
    try {
      const { initI18n } = await import("../../i18n");
      await initI18n("zh-Hans");
      const { Composer: DeferredComposer } = await import("./Composer");
      await act(async () => {
        root.render(<DeferredComposer
          draftKey="assistant-chunk"
          placeholder=""
          mention={{ files: () => [], skills: { manager: "assistant", environment: "test" } }}
          machineId="computer"
          commands={[{ word: "/alpha", desc: "First", text: "/alpha" }, { word: "/beta", desc: "Second", text: "/beta" }]}
          onSend={async () => true}
        />);
      });
      await act(async () => {
        typeInto("/");
        await vi.dynamicImportSettled();
      });
      expect(rows()).toEqual(["alpha", "beta"]);
      expect(chunk.calls).toBe(0);

      await act(async () => typeInto("/a"));
      await requested;
      expect(chunk.calls).toBe(1);
      expect(rows()).toEqual(["alpha", "beta"]);
      key("ArrowDown");
      expect(focused()).toBe("beta");
      await act(async () => key("Enter"));
      expect(box().value).toBe("/beta");
      expect(palette()).toBeNull();

      await act(async () => typeInto("/a"));
      expect(rows()).toEqual(["alpha", "beta"]);
      await act(async () => {
        chunk.fail(new Error("stale assistant chunk"));
        await vi.dynamicImportSettled();
      });
      expect(rows()).toEqual(["alpha", "beta"]);
      key("ArrowDown");
      expect(focused()).toBe("beta");
      await act(async () => key("Enter"));
      expect(box().value).toBe("/beta");
      expect(palette()).toBeNull();
    } finally {
      vi.doUnmock("./SlashSkillView");
    }
  });
});

describe("Composer suggestion chunk", () => {
  it("appears and fills the box after its chunk resolves", async () => {
    let begin!: () => void;
    let open!: () => void;
    const requested = new Promise<void>((resolve) => { begin = resolve; });
    const held = new Promise<void>((resolve) => { open = resolve; });
    vi.resetModules();
    vi.doMock("./ComposerOverlays", async () => {
      const overlay = await vi.importActual<typeof import("./ComposerOverlays")>("./ComposerOverlays");
      begin();
      await held;
      return overlay;
    });
    try {
      const { initI18n } = await import("../../i18n");
      await initI18n("zh-Hans");
      const { Composer: DeferredComposer } = await import("./Composer");
      await act(async () => {
        root.render(<DeferredComposer draftKey="deferred-pill" placeholder="" suggestion="late suggestion" onSend={async () => true} />);
      });
      const pill = () => host.querySelector('[data-testid="composer-suggestion"]');
      expect(pill()).toBeNull();
      await requested;
      await act(async () => {
        open();
        await vi.dynamicImportSettled();
      });
      expect(pill()).not.toBeNull();
      act(() => pill()!.querySelector("button")!.click());
      expect(host.querySelector("textarea")!.value).toBe("late suggestion");
      expect(pill()).toBeNull();
    } finally {
      vi.doUnmock("./ComposerOverlays");
    }
  });
});
