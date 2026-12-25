// @vitest-environment jsdom
import { act, StrictMode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { handleUnauthorized, setToken } from "../../../lib/api";
import { pair } from "../../../lib/auth";
import { getState } from "../../../lib/store";
import { type FileOps, type OpTarget, useFileOps } from "./FileOps";
import { t } from "../../../i18n";
import { useCloseOnBack } from "../../../lib/back-close";
import { chooseManager, resetManagerChoice, setRosterDefault } from "../../../lib/manager-choice";
import { shortPath } from "../../../lib/format";
import { isolateBlock } from "../../../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../../../test-support/shared-suite")).installMediaStub());
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;

// Exercise the mounted hook and real uploadToDir together: mocking the helper hides its token lookup.
describe("credentials", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = ((media: string) => ({ matches: false, media, addEventListener() {}, removeEventListener() {} }));
    return () => { mediaStub.use = mediaStub.none; };
  });

  class UploadXHR {
    static requests: UploadXHR[] = [];
    url = "";
    headers: Record<string, string> = {};
    file?: File;
    status = 0;
    responseText = "";
    aborted = false;
    ignoreAbort = false;
    upload: { onprogress?: (e: { loaded: number; total: number; lengthComputable: boolean }) => void } = {};
    onload?: () => void;
    onerror?: () => void;
    onabort?: () => void;
    open(_method: string, url: string) { this.url = url; }
    setRequestHeader(key: string, value: string) { this.headers[key] = value; }
    getResponseHeader() { return null; }
    send(file: File) { this.file = file; UploadXHR.requests.push(this); }
    abort() { this.aborted = true; if (!this.ignoreAbort) this.onabort?.(); }
    progress(sent: number) { this.upload.onprogress?.({ loaded: sent, total: this.file!.size, lengthComputable: true }); }
    answer(status = 200) {
      this.status = status;
      this.responseText = JSON.stringify(status === 409 ? { code: "exists", error: "exists", name: this.file!.name } : { path: `/work/${this.file!.name}`, name: this.file!.name, size: this.file!.size });
      this.onload?.();
    }
  }

  let host: HTMLDivElement, root: Root, ops: FileOps;

  const changed = vi.fn();

  const file = (name: string) => new File(["synthetic file contents"], name);

  const requests = () => UploadXHR.requests;

  const flush = async () => { for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); }); };

  const dialog = () => document.querySelector('[role="dialog"]');

  const tray = () => host.querySelector("section");

  function Harness() {
    ops = useFileOps({ mid: "demo-machine", cwd: "/work", onChanged: changed });
    return <div data-same-panel>{ops.ui}</div>;
  }

  async function select(...files: File[]) { await act(async () => ops.upload(files, "/work")); await flush(); }

  async function replace(token = "example-credential-B", storage = true) {
    await act(async () => {
      if (storage) {
        const oldValue = localStorage.getItem("persona.token");
        localStorage.setItem("persona.token", token);
        window.dispatchEvent(new StorageEvent("storage", { key: "persona.token", oldValue, newValue: token, storageArea: localStorage }));
      } else setToken(token);
    });
    await flush();
  }

  async function click(text: string) {
    const button = [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === text || b.getAttribute("aria-label") === text);
    expect(button, text).toBeTruthy();
    await act(async () => button!.click());
    await flush();
  }

  beforeEach(async () => {
    setToken("example-credential-A");
    Object.assign(getState(), { features: ["upload_dir", "file_edit"] });
    UploadXHR.requests = [];
    vi.stubGlobal("XMLHttpRequest", UploadXHR);
    changed.mockClear();
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    await act(async () => root.render(<StrictMode><Harness /></StrictMode>));
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    document.body.innerHTML = "";
    setToken("");
    vi.unstubAllGlobals();
  });

  describe("file upload credential ownership", () => {
    it.each(["success", "error", "conflict", "abort"])("retires a two-file queue on real storage replacement despite late %s", async (late) => {
      const first = file("first-A.txt"), second = file("queued-A.txt");
      await select(first, second);
      expect(requests()).toHaveLength(1);
      const old = requests()[0];
      expect(old.file).toBe(first);
      expect(old.headers.Authorization).toBe("Bearer example-credential-A");
      old.ignoreAbort = true;
      const panel = host.querySelector("[data-same-panel]");
      await replace();
      expect(host.querySelector("[data-same-panel]")).toBe(panel);
      expect(old.aborted).toBe(true);
      expect(tray()).toBeNull();
      expect(dialog()).toBeNull();
      const fresh = file("fresh-B.txt");
      await select(fresh);
      expect(requests()).toHaveLength(2);
      const current = requests()[1];
      expect(current.file).toBe(fresh);
      expect(current.headers.Authorization).toBe("Bearer example-credential-B");
      await act(async () => {
        old.progress(20);
        if (late === "error") old.onerror?.();
        else if (late === "abort") old.onabort?.();
        else old.answer(late === "conflict" ? 409 : 200);
      });
      await flush();
      expect(requests()).toHaveLength(2);
      expect(changed).not.toHaveBeenCalled();
      expect(host.textContent).not.toContain("A.txt");
      expect(dialog()).toBeNull();
      await act(async () => current.answer());
      await flush();
      expect(changed).toHaveBeenCalledExactlyOnceWith(["/work"]);
      expect(host.innerHTML).not.toContain("example-credential");
    });

    it.each([409, 500])("retires actionable conflict/failure after HTTP %s and rejects saved old controls", async (status) => {
      await select(file("retired-A.txt"));
      await act(async () => requests()[0].answer(status));
      await flush();
      expect(status === 409 ? dialog() : tray()).not.toBeNull();
      const saved = [...document.querySelectorAll("button")].find((b) => status === 409 ? b.textContent === t("files-ops.replace") : b.getAttribute("aria-label") === t("files-ops.upload_retry", { name: "retired-A.txt" }));
      expect(saved).toBeTruthy();
      await replace();
      expect(dialog()).toBeNull();
      expect(tray()).toBeNull();
      await act(async () => saved!.click());
      await flush();
      expect(requests()).toHaveLength(1);
      await select(file("fresh-B.txt"));
      expect(requests()).toHaveLength(2);
      expect(requests()[1].headers.Authorization).toBe("Bearer example-credential-B");
    });

    it("retires same-document work on sign-out and on replacement, even when the original token returns", async () => {
      await select(file("first-A.txt"), file("queued-A.txt"));
      const staleUpload = ops.upload;
      await replace("", false);
      expect(requests()[0].aborted).toBe(true);
      expect(tray()).toBeNull();
      await select(file("signed-out.txt"));
      expect(requests()).toHaveLength(1);
      await replace("example-credential-A", false);
      await act(async () => staleUpload([file("stale-handler.txt")], "/work"));
      await flush();
      expect(requests()).toHaveLength(1);
      await select(file("new-selection.txt"));
      expect(requests()).toHaveLength(2);
      await replace("example-credential-B", false);
      expect(requests()[1].aborted).toBe(true);
      expect(tray()).toBeNull();
    });

    it("retires an upload queue on a successful same-token pair and accepts a fresh upload", async () => {
      await replace("jd_synthetic-upload", false);
      vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ machines: [] })));
      await select(file("in-flight.txt"), file("queued.txt"));
      const old = requests()[0];
      old.ignoreAbort = true;
      await act(async () => pair("jd_synthetic-upload"));
      await flush();
      expect(old.aborted).toBe(true);
      expect(tray()).toBeNull();
      expect(requests()).toHaveLength(1);
      const fresh = file("fresh.txt");
      await select(fresh);
      expect(requests()).toHaveLength(2);
      expect(requests()[1].file).toBe(fresh);
      expect(requests()[1].headers.Authorization).toBe("Bearer jd_synthetic-upload");
      await act(async () => { old.progress(4); old.answer(); });
      await flush();
      expect(changed).not.toHaveBeenCalled();
      expect(requests()).toHaveLength(2);
      await act(async () => requests()[1].answer());
      await flush();
      expect(changed).toHaveBeenCalledExactlyOnceWith(["/work"]);
    });

    it("binds a native chooser to the owner that opened it", async () => {
      await act(async () => ops.choose("/work"));
      await replace();
      const input = host.querySelector<HTMLInputElement>("input[type=file]")!;
      Object.defineProperty(input, "files", { configurable: true, value: [file("stale-picker-A.txt")] });
      await act(async () => input.dispatchEvent(new Event("change", { bubbles: true })));
      await flush();
      expect(requests()).toHaveLength(0);
      await act(async () => ops.choose("/work"));
      const fresh = file("fresh-picker-B.txt");
      Object.defineProperty(input, "files", { configurable: true, value: [fresh] });
      await act(async () => input.dispatchEvent(new Event("change", { bubbles: true })));
      await flush();
      expect(requests()).toHaveLength(1);
      expect(requests()[0].file).toBe(fresh);
      expect(requests()[0].headers.Authorization).toBe("Bearer example-credential-B");
    });

    it("does not dispatch admission batched with an owner change", async () => {
      await act(async () => {
        ops.upload([file("batched-A.txt")], "/work");
        setToken("example-credential-B");
      });
      await flush();
      expect(requests()).toHaveLength(0);
      expect(tray()).toBeNull();
      await select(file("fresh-B.txt"));
      expect(requests()).toHaveLength(1);
      expect(requests()[0].headers.Authorization).toBe("Bearer example-credential-B");
    });

    it("retires conflicted, failed, sending and queued files together", async () => {
      await select(file("conflict-A.txt"), file("failed-A.txt"), file("sending-A.txt"), file("queued-A.txt"));
      await act(async () => requests()[0].answer(409));
      await flush();
      await act(async () => requests()[1].answer(500));
      await flush();
      expect(requests()).toHaveLength(3);
      expect(dialog()?.textContent).toContain("conflict-A.txt");
      expect(tray()?.textContent).toContain("failed-A.txt");
      await replace();
      expect(requests()[2].aborted).toBe(true);
      expect(dialog()).toBeNull();
      expect(tray()).toBeNull();
      await select(file("fresh-B.txt"));
      expect(requests()).toHaveLength(4);
      expect(requests()[3].file?.name).toBe("fresh-B.txt");
      expect(requests()[3].headers.Authorization).toBe("Bearer example-credential-B");
    });

    it("clears a finished upload on time while the next one is still reporting progress", async () => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      try {
        await select(file("done.txt"), file("long.txt"));
        await act(async () => requests()[0].answer());
        await flush();
        expect(tray()!.textContent).toContain("done.txt");
        for (let sent = 1; sent <= 5; sent++) {
          await act(async () => requests()[1].progress(sent));
          await act(async () => vi.advanceTimersByTime(400));
        }
        expect(tray()!.textContent).not.toContain("done.txt");
        expect(tray()!.textContent).toContain("long.txt");
      } finally {
        vi.useRealTimers();
      }
    });

    it("preserves same-owner progress, serial files, per-file cancel and failure/retry", async () => {
      const first = file("first.txt"), cancelled = file("cancelled.txt"), failed = file("retry.txt");
      await select(first, cancelled, failed);
      await act(async () => requests()[0].progress(11));
      expect(host.querySelector('[aria-label="first.txt"][role="progressbar"]')?.getAttribute("aria-valuenow")).toBe(String(Math.round(11 / first.size * 100)));
      await replace("example-credential-A", false);
      expect(requests()[0].aborted).toBe(false);
      await click(t("files-ops.upload_cancel", { name: "cancelled.txt" }));
      await act(async () => requests()[0].answer());
      await flush();
      expect(requests()).toHaveLength(2);
      expect(requests()[1].file).toBe(failed);
      await act(async () => requests()[1].answer(500));
      await flush();
      await click(t("files-ops.upload_retry", { name: "retry.txt" }));
      expect(requests()).toHaveLength(3);
      expect(requests()[2].file).toBe(failed);
      await click(t("files-ops.upload_cancel", { name: "retry.txt" }));
      expect(requests()[2].aborted).toBe(true);
      expect(changed).toHaveBeenCalledTimes(1);
      expect(requests().every((x) => x.headers.Authorization === "Bearer example-credential-A")).toBe(true);
    });

    it.each([["replace", "replace"], ["keep_both", "keep"]])("preserves same-owner %s conflict handling without duplicate dispatch", async (label, conflict) => {
      const selected = file("exists.txt");
      await select(selected);
      await act(async () => requests()[0].answer(409));
      await flush();
      await click(t(`files-ops.${label}`));
      expect(requests()).toHaveLength(2);
      expect(requests()[1].file).toBe(selected);
      expect(requests()[1].url).toContain(`&conflict=${conflict}`);
      expect(requests()[1].headers.Authorization).toBe("Bearer example-credential-A");
      await act(async () => requests()[1].answer());
      await flush();
      expect(changed).toHaveBeenCalledExactlyOnceWith(["/work"]);
      expect(dialog()).toBeNull();
    });
  });
});

describe("history", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = ((media: string) => ({ matches: media.includes("max-width"), media, addEventListener() {}, removeEventListener() {} }));
    return () => { mediaStub.use = mediaStub.none; };
  });

  let root: Root, host: HTMLDivElement, ops: FileOps;

  const panelClosed = vi.fn(), changed = vi.fn();

  const oldFeatures = getState().features;

  const target = { path: "/work/from/example.txt", name: "example.txt", dir: false };

  const flush = async () => { for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); }); };

  const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label || b.getAttribute("aria-label") === label);

  async function click(label: string) { const b = button(label); expect(b, label).toBeTruthy(); await act(async () => b!.click()); await flush(); }

  function Panel() {
    useCloseOnBack(true, panelClosed, true);
    ops = useFileOps({ mid: "synthetic-machine", cwd: "/work", onChanged: changed });
    return <div data-panel>{ops.ui}</div>;
  }

  beforeEach(async () => {
    setToken("synthetic-credential"); Object.assign(getState(), { features: ["file_edit"] });
    panelClosed.mockClear(); changed.mockClear();
    let moves = 0;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const path = new URL(String(input), "http://local.invalid").pathname;
      if (path.endsWith("/fs")) return Response.json({ entries: [] });
      if (path.endsWith("/move") && moves++ === 0) return Response.json({ error: "exists", code: "exists", name: target.name }, { status: 409 });
      return Response.json({ moved: [{ from: target.path, to: "/work/example.txt" }] });
    }));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
    await act(async () => root.render(<Panel />)); await flush();
  });

  afterEach(() => {
    act(() => root.unmount()); host.remove(); document.body.innerHTML = "";
    Object.assign(getState(), { features: oldFeatures }); setToken(""); vi.unstubAllGlobals();
  });

  it("keeps the narrow parent panel open after a fast conflict replacement", async () => {
    const parentEntry = history.state?.personaOverlay;
    expect(parentEntry).toBeTruthy();
    await act(async () => ops.move([target])); await flush();
    await click(t("files-ops.up")); await click(t("files-ops.move_here"));
    expect(button(t("files-ops.replace"))).toBeTruthy();
    expect(document.querySelectorAll('[role="dialog"]')).toHaveLength(1);
    await click(t("files-ops.replace"));
    await act(async () => { await vi.waitFor(() => expect(history.state?.personaOverlay).toBe(parentEntry)); });
    expect(panelClosed).not.toHaveBeenCalled();
    expect(changed).toHaveBeenCalledExactlyOnceWith(["/work/from", "/work"]);
    expect(host.querySelector("[data-panel]")).toBeTruthy();
  });
});

// The mounted hook, file operations and REST client share a synthetic transport; no file is touched.
describe("mutations", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = ((media: string) => ({ matches: false, media, addEventListener() {}, removeEventListener() {} }));
    return () => { mediaStub.use = mediaStub.none; };
  });

  type Call = {
    path: string;
    token: string | null;
    body: Record<string, unknown>;
    answer: (body: unknown, status?: number) => void;
  };

  type FolderRead = { dir: string | null; signal: AbortSignal | null | undefined; answer: Call["answer"] };

  let host: HTMLDivElement, root: Root, ops: FileOps, calls: Call[];

  let props: { mid: string; cwd: string; path: string };

  let folderReads: FolderRead[] | undefined;

  const changed = vi.fn();

  const unauthorized = vi.fn();

  const target: OpTarget = { path: "/work/from/sample.txt", name: "sample.txt", dir: false };

  const originalFeatures = getState().features;

  const flush = async () => { for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); }); };

  const byRoute = (route: string) => calls.filter((call) => call.path.endsWith(`/files/${route}`));

  const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label || b.getAttribute("aria-label") === label);

  async function click(label: string) {
    const found = button(label);
    expect(found, label).toBeTruthy();
    await act(async () => found!.click());
    await flush();
  }

  async function answer(call: Call, body: unknown, status = 200) { await act(async () => call.answer(body, status)); await flush(); }

  async function switchTo(token: string) { await act(async () => setToken(token)); await flush(); }

  async function render() { await act(async () => root.render(<StrictMode><Harness {...props} /></StrictMode>)); await flush(); }

  async function startMove() {
    await act(async () => ops.move([target])); await flush();
    await click(t("files-ops.up"));
    await click(t("files-ops.move_here"));
  }

  function Harness(p: typeof props) {
    ops = useFileOps({ ...p, onChanged: changed });
    return <div data-same-panel>{ops.ui}</div>;
  }

  beforeEach(async () => {
    calls = [];
    folderReads = undefined;
    changed.mockReset(); unauthorized.mockReset();
    resetManagerChoice(); setRosterDefault("manager-a");
    setToken("jd_synthetic-a");
    handleUnauthorized(unauthorized);
    Object.assign(getState(), { features: ["file_edit"] });
    props = { mid: "machine-a", cwd: "/work", path: "/work/from" };
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), "http://local.invalid");
      if (url.pathname.endsWith("/fs")) {
        const reads = folderReads;
        if (!reads) return Promise.resolve(Response.json({ entries: [] }));
        return new Promise<Response>((resolve) => reads.push({
          dir: url.searchParams.get("path"),
          signal: init?.signal,
          answer: (value, status = 200) => resolve(Response.json(value, { status })),
        }));
      }
      if (url.pathname === "/api/v1/machines") return Promise.resolve(Response.json({ machines: [] }));
      return new Promise<Response>((resolve) => calls.push({
        path: url.pathname,
        token: new Headers(init?.headers).get("Authorization"),
        body: init?.body ? JSON.parse(String(init.body)) : {},
        answer: (value, status = 200) => resolve(Response.json(value, { status })),
      }));
    }));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
    await render();
  });

  afterEach(() => {
    act(() => root.unmount()); host.remove(); document.body.innerHTML = "";
    Object.assign(getState(), { features: originalFeatures });
    handleUnauthorized(() => {}); setToken(""); resetManagerChoice(); vi.unstubAllGlobals();
  });

  describe("file mutation ownership", () => {
    it.each(["B", "B then A", "same-token pair"])("retires A's confirmation after %s", async (transition) => {
      await act(async () => ops.trash([target])); await flush();
      const samePanel = host.querySelector("[data-same-panel]");
      const oldConfirm = button(t("files-ops.trash"))!;
      expect(oldConfirm).toBeTruthy();
      if (transition === "same-token pair") await act(async () => pair("jd_synthetic-a"));
      else {
        await switchTo("jd_synthetic-b");
        if (transition === "B then A") await switchTo("jd_synthetic-a");
      }
      await act(async () => oldConfirm.click()); await flush();
      expect(host.querySelector("[data-same-panel]")).toBe(samePanel);
      expect(button(t("files-ops.trash"))).toBeUndefined();
      expect(byRoute("trash")).toHaveLength(0);
    });

    it("checks ownership synchronously between a credential change and React's next render", async () => {
      await act(async () => ops.trash([target])); await flush();
      const oldConfirm = button(t("files-ops.trash"))!;
      const oldTrash = ops.trash;
      await act(async () => { setToken("jd_synthetic-b"); oldConfirm.click(); oldTrash([target]); });
      await flush();
      expect(byRoute("trash")).toHaveLength(0);
      expect(button(t("files-ops.trash"))).toBeUndefined();
    });

    it("retires A's undo and its saved callback on B login", async () => {
      await act(async () => ops.trash([target])); await click(t("files-ops.trash"));
      expect(byRoute("trash")[0].token).toBe("Bearer jd_synthetic-a");
      await answer(byRoute("trash")[0], { trashed: [{ path: target.path, trash_id: "synthetic-trash-a" }] });
      const undo = button(t("files-ops.undo"))!; expect(undo).toBeTruthy();
      await switchTo("jd_synthetic-b");
      await act(async () => undo.click()); await flush();
      expect(button(t("files-ops.undo"))).toBeUndefined();
      expect(byRoute("restore")).toHaveLength(0);
    });

    it.each(["success", "error"])("ignores A's late trash %s while B has a pending confirmation", async (outcome) => {
      await act(async () => ops.trash([target])); await click(t("files-ops.trash"));
      const old = byRoute("trash")[0];
      await switchTo("jd_synthetic-b"); changed.mockClear();
      await act(async () => ops.trash([{ ...target, name: "new.txt", path: "/work/from/new.txt" }])); await flush();
      await answer(old, outcome === "success" ? { trashed: [{ path: target.path, trash_id: "synthetic-trash-a" }] } : { error: "old failure" }, outcome === "success" ? 200 : 500);
      expect(changed).not.toHaveBeenCalled();
      expect(button(t("files-ops.undo"))).toBeUndefined();
      expect(document.querySelector('[role="dialog"]')?.textContent).toContain("new.txt");
      await click(t("files-ops.trash"));
      expect(byRoute("trash")[1].token).toBe("Bearer jd_synthetic-b");
    });

    it.each(["manager", "manager round trip", "node", "cwd", "path"])("retires dialogs and old admissions on a %s change", async (change) => {
      await act(async () => ops.trash([target])); await flush();
      const oldConfirm = button(t("files-ops.trash"))!;
      const oldMove = ops.move;
      if (change.startsWith("manager")) {
        await act(async () => { chooseManager("manager-b"); if (change === "manager round trip") chooseManager("manager-a"); });
        await flush();
      } else {
        if (change === "node") props = { ...props, mid: "machine-b" };
        if (change === "cwd") props = { ...props, cwd: "/other" };
        if (change === "path") props = { ...props, path: "/work/other" };
        await render();
      }
      await act(async () => { oldConfirm.click(); oldMove([target]); }); await flush();
      expect(byRoute("trash")).toHaveLength(0);
      expect(button(t("files-ops.trash"))).toBeUndefined();
      expect(button(t("files-ops.move_here"))).toBeUndefined();
    });

    it("retires a conflict replace and does not borrow the next credential", async () => {
      await startMove();
      const first = byRoute("move")[0]; expect(first.token).toBe("Bearer jd_synthetic-a");
      await answer(first, { error: "exists", code: "exists", name: target.name }, 409);
      const replace = button(t("files-ops.replace"))!; expect(replace).toBeTruthy();
      await switchTo("jd_synthetic-b");
      await act(async () => replace.click()); await flush();
      expect(byRoute("move")).toHaveLength(1);
      expect(button(t("files-ops.replace"))).toBeUndefined();
    });

    it("keeps current-owner conflict, failed replace, retry and duplicate protection", async () => {
      await startMove();
      await answer(byRoute("move")[0], { error: "exists", code: "exists", name: target.name }, 409);
      const replace = button(t("files-ops.replace"))!;
      await act(async () => { replace.click(); replace.click(); }); await flush();
      expect(byRoute("move")).toHaveLength(2);
      expect(byRoute("move")[1].body.conflict).toBe("replace");
      await answer(byRoute("move")[1], { error: "synthetic failure" }, 500);
      expect(document.querySelector('[role="alert"]')?.textContent).toContain("synthetic failure");
      await click(t("files-ops.move_here"));
      expect(byRoute("move")).toHaveLength(3);
      await answer(byRoute("move")[2], { moved: [{ from: target.path, to: "/work/sample.txt" }] });
      expect(changed).toHaveBeenCalledExactlyOnceWith(["/work/from", "/work"]);
    });

    it("admits a move only from the loaded folder and ignores an aborted directory read", async () => {
      folderReads = [];
      await act(async () => ops.move([target]));
      const initial = folderReads.at(-1)!;
      expect(initial.dir).toBe("/work/from");
      await click(t("files-ops.up"));
      expect(initial.signal?.aborted).toBe(true);
      expect(button(t("files-ops.move_here"))?.disabled).toBe(true);

      const parent = folderReads.at(-1)!;
      expect(parent.dir).toBe("/work");
      await act(async () => parent.answer({
        entries: [
          { dir: true, name: "destination" },
          { dir: true, name: ".hidden" },
          { dir: false, name: "readme.txt" },
        ],
      }));
      await flush();
      expect(button(".hidden")).toBeUndefined();
      expect(button("readme.txt")).toBeUndefined();
      await click("destination");

      await act(async () => initial.answer({ entries: [{ dir: true, name: "stale folder" }] }));
      await flush();
      expect(button("stale folder")).toBeUndefined();
      expect(button(t("files-ops.move_here"))?.disabled).toBe(true);
      expect(byRoute("move")).toHaveLength(0);

      const destination = folderReads.at(-1)!;
      expect(destination.dir).toBe("/work/destination");
      await act(async () => destination.answer({ entries: [] }));
      await flush();
      await click(t("files-ops.move_here"));
      const [moved] = byRoute("move");
      expect(moved.body).toMatchObject({ paths: [target.path], dir: "/work/destination", cwd: "/work" });
      await answer(moved, { moved: [{ from: target.path, to: "/work/destination/sample.txt" }] });
      expect(changed).toHaveBeenCalledExactlyOnceWith(["/work/from", "/work/destination"]);
    });

    it("binds rename at menu admission and fences its late success and failure", async () => {
      const old = ops.rowItems(target, () => {}).find((item) => item.key === "rename")!.rename!.commit;
      const pending = Promise.resolve(old("renamed.txt")).catch((error: unknown) => error);
      expect(byRoute("rename")[0].token).toBe("Bearer jd_synthetic-a");
      await switchTo("jd_synthetic-b"); changed.mockClear();
      await answer(byRoute("rename")[0], { path: "/work/from/renamed.txt" });
      expect(await pending).toMatchObject({ name: "AbortError" });
      await expect(old("another.txt")).rejects.toMatchObject({ name: "AbortError" });
      expect(byRoute("rename")).toHaveLength(1);
      expect(changed).not.toHaveBeenCalled();
      const fresh = ops.rowItems(target, () => {}).find((item) => item.key === "rename")!.rename!.commit("fresh.txt");
      expect(byRoute("rename")[1].token).toBe("Bearer jd_synthetic-b");
      await answer(byRoute("rename")[1], { path: "/work/from/fresh.txt" });
      await fresh;
      expect(changed).toHaveBeenCalledExactlyOnceWith(["/work/from"]);
    });

    it("keeps trash retry and undo, admitting each request once", async () => {
      await act(async () => ops.trash([target])); await flush();
      const confirm = button(t("files-ops.trash"))!;
      await act(async () => { confirm.click(); confirm.click(); }); await flush();
      expect(byRoute("trash")).toHaveLength(1);
      await answer(byRoute("trash")[0], { error: "synthetic failure" }, 500);
      await click(t("files-ops.trash"));
      await answer(byRoute("trash")[1], { trashed: [{ path: target.path, trash_id: "synthetic-trash" }] });
      const undo = button(t("files-ops.undo"))!;
      await act(async () => { undo.click(); undo.click(); }); await flush();
      expect(byRoute("restore")).toHaveLength(1);
      expect(byRoute("restore")[0].token).toBe("Bearer jd_synthetic-a");
      await answer(byRoute("restore")[0], { restored: [{ path: target.path }] });
      expect(changed).toHaveBeenCalledTimes(2);
    });

    it.each(["restore success", "restore failure"])("ignores a late %s after replacement", async (result) => {
      await act(async () => ops.trash([target])); await click(t("files-ops.trash"));
      await answer(byRoute("trash")[0], { trashed: [{ path: target.path, trash_id: "synthetic-trash" }] });
      await click(t("files-ops.undo"));
      await switchTo("jd_synthetic-b"); changed.mockClear();
      await answer(byRoute("restore")[0], result === "restore success" ? { restored: [{ path: target.path }] } : { error: "old failure" }, result === "restore success" ? 200 : 500);
      expect(changed).not.toHaveBeenCalled();
      expect(host.textContent).not.toContain("old failure");
      expect(button(t("files-ops.undo"))).toBeUndefined();
    });

    it("keeps current-owner 401 recovery but rejects a retired response", async () => {
      await act(async () => ops.trash([target])); await click(t("files-ops.trash"));
      await switchTo("jd_synthetic-b");
      await answer(byRoute("trash")[0], { error: "invalid token" }, 401);
      expect(unauthorized).not.toHaveBeenCalled();
      await act(async () => ops.trash([target])); await click(t("files-ops.trash"));
      await answer(byRoute("trash")[1], { error: "invalid token" }, 401);
      expect(unauthorized).toHaveBeenCalledOnce();
    });

    it.each(["manager", "node", "path"])("does not sign out for a late 401 after the %s context changes", async (change) => {
      await act(async () => ops.trash([target])); await click(t("files-ops.trash"));
      if (change === "manager") await act(async () => chooseManager("manager-b"));
      else { props = change === "node" ? { ...props, mid: "machine-b" } : { ...props, path: "/work/other" }; await render(); }
      await answer(byRoute("trash")[0], { error: "invalid token" }, 401);
      expect(unauthorized).not.toHaveBeenCalled();
      expect(changed).not.toHaveBeenCalled();
    });
  });
});

// Remote copy / zip progress through the mounted Files hook and a controllable transport; no real file is touched.
describe("remote", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = ((media: string) => ({ matches: false, media, addEventListener() {}, removeEventListener() {} }));
    return () => { mediaStub.use = mediaStub.none; };
  });

  type Call = { path: string; body: Record<string, unknown>; signal?: AbortSignal | null; answer: (body: unknown, status?: number) => void };

  let host: HTMLDivElement, root: Root, ops: FileOps, calls: Call[];

  let pendingRemote = false;

  let operationAvailable = true;

  let remoteBytes = { done: 32, total: 100 };

  const changed = vi.fn();

  const target: OpTarget = { path: "/work/from/sample.txt", name: "sample.txt", dir: false };

  const originalFeatures = getState().features;

  const flush = async () => { for (let i = 0; i < 10; i++) await act(async () => { await Promise.resolve(); }); };

  const byRoute = (route: string) => calls.filter((call) => call.path.endsWith(`/files/${route}`));

  const operationReads = () => calls.filter((call) => call.path.includes("/files/operations/"));

  const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label || b.getAttribute("aria-label") === label);

  async function click(label: string) {
    const found = button(label);
    expect(found, label).toBeTruthy();
    await act(async () => found!.click());
    await flush();
  }

  async function answer(call: Call, body: unknown, status = 200) { await act(async () => call.answer(body, status)); await flush(); }

  function Harness({ cwd = "/work", path = "/work/from" }: { cwd?: string; path?: string }) {
    ops = useFileOps({ mid: "machine-a", cwd, path, onChanged: changed });
    return <div>{ops.ui}</div>;
  }

  beforeEach(async () => {
    calls = [];
    pendingRemote = false;
    operationAvailable = true;
    remoteBytes = { done: 32, total: 100 };
    changed.mockReset();
    resetManagerChoice(); setRosterDefault("manager-a"); chooseManager("manager-a");
    setToken("jd_synthetic-a");
    handleUnauthorized(() => {});
    Object.assign(getState(), { features: ["file_edit", "file_copy", "file_zip"] });
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), "http://local.invalid");
      if (url.pathname.endsWith("/fs")) return Promise.resolve(Response.json({ entries: [] }));
      if (url.pathname === "/api/v1/machines") return Promise.resolve(Response.json({ machines: [] }));
      if (url.pathname.includes("/files/operations/")) {
        calls.push({ path: url.pathname, body: {}, signal: init?.signal, answer: () => {} });
        if (!operationAvailable) return Promise.resolve(Response.json({ error: "not found" }, { status: 404 }));
        return Promise.resolve(Response.json({ id: "synthetic-operation", kind: "copy", state: "running", files_done: 1, files_total: 2, bytes_done: remoteBytes.done, bytes_total: remoteBytes.total }));
      }
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      const result = url.pathname.endsWith("/files/zip")
        ? { path: "/work/from/sample.zip", name: "sample.zip", size: 10, files: 1 }
        : { copied: [{ from: target.path, to: "/work/from/sample 2.txt" }] };
      if (!pendingRemote) {
        calls.push({ path: url.pathname, body, signal: init?.signal, answer: () => {} });
        return Promise.resolve(Response.json(result));
      }
      return new Promise<Response>((resolve, reject) => {
        const call: Call = { path: url.pathname, body, signal: init?.signal, answer: (value, status = 200) => resolve(Response.json(value, { status })) };
        calls.push(call);
        init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")), { once: true });
      });
    }));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
    await act(async () => root.render(<Harness />)); await flush();
  });

  afterEach(() => {
    act(() => root.unmount()); host.remove(); document.body.innerHTML = "";
    Object.assign(getState(), { features: originalFeatures });
    handleUnauthorized(() => {}); setToken(""); resetManagerChoice(); vi.unstubAllGlobals(); vi.useRealTimers();
  });

  describe("remote file operations", () => {
    it("adds operation ids without polling quick Duplicate and Compress", async () => {
      await act(async () => ops.duplicate([target])); await flush();
      await act(async () => ops.compress([target])); await flush();
      const copyID = byRoute("copy")[0].body.operation_id;
      const zipID = byRoute("zip")[0].body.operation_id;
      expect(copyID).toEqual(expect.any(String));
      expect(zipID).toEqual(expect.any(String));
      expect(copyID).not.toBe(zipID);
      expect(operationReads()).toHaveLength(0);
      expect(host.querySelector('[role="progressbar"]')).toBeNull();
      expect(changed).toHaveBeenCalledTimes(2);
    });

    it("shows polled progress after one second and Cancel aborts the original POST", async () => {
      vi.useFakeTimers();
      pendingRemote = true;
      await act(async () => ops.duplicate([target])); await flush();
      expect(host.querySelector('[role="progressbar"]')).toBeNull();
      expect(operationReads()).toHaveLength(0);
      await act(async () => { await vi.advanceTimersByTimeAsync(1100); }); await flush();
      const progress = host.querySelector<HTMLElement>('[role="progressbar"][aria-label="sample.txt"]');
      expect(progress?.getAttribute("aria-valuenow")).toBe("32");
      expect(progress?.getAttribute("aria-valuetext")).toContain("32");
      expect(host.textContent).toContain("1 / 2 · 32 B / 100 B");
      expect(operationReads().length).toBeGreaterThan(0);
      await click(t("files-ops.copy_cancel", { name: target.name }));
      expect(byRoute("copy")[0].signal?.aborted).toBe(true);
      expect(host.querySelector('[role="progressbar"]')).toBeNull();
      await answer(byRoute("copy")[0], { copied: [{ from: target.path, to: "/work/from/late.txt" }] });
      expect(changed).not.toHaveBeenCalled();
    });

    it("cancels one of two concurrent operations without retiring the other", async () => {
      vi.useFakeTimers();
      pendingRemote = true;
      await act(async () => {
        ops.duplicate([target]);
        ops.compress([target]);
      });
      await act(async () => { await vi.advanceTimersByTimeAsync(1100); });
      await flush();
      expect(host.querySelectorAll('[role="progressbar"]')).toHaveLength(2);
      const copy = byRoute("copy")[0];
      const zip = byRoute("zip")[0];
      expect(operationReads().map((read) => read.path.split("/").at(-1))).toEqual([copy.body.operation_id, zip.body.operation_id]);

      await click(t("files-ops.compress_cancel", { name: "sample.zip" }));
      expect(zip.signal?.aborted).toBe(true);
      expect(copy.signal?.aborted).toBe(false);
      await answer(copy, { copied: [{ from: target.path, to: "/work/from/sample 2.txt" }] });
      expect(changed).toHaveBeenCalledExactlyOnceWith(["/work/from"]);
    });

    it("does not offer a false Cancel when operation lookup is unsupported", async () => {
      vi.useFakeTimers();
      pendingRemote = true;
      operationAvailable = false;
      await act(async () => ops.duplicate([target])); await flush();
      await act(async () => { await vi.advanceTimersByTimeAsync(1100); }); await flush();
      expect(operationReads().length).toBeGreaterThan(0);
      expect(host.querySelector('[role="progressbar"]')).toBeNull();
      await answer(byRoute("copy")[0], { copied: [{ from: target.path, to: "/work/from/sample 2.txt" }] });
      expect(changed).toHaveBeenCalledExactlyOnceWith(["/work/from"]);
    });

    it("uses file progress when an operation has no source bytes", async () => {
      vi.useFakeTimers();
      pendingRemote = true;
      remoteBytes = { done: 0, total: 0 };
      await act(async () => ops.duplicate([target])); await flush();
      await act(async () => { await vi.advanceTimersByTimeAsync(1100); }); await flush();
      const progress = host.querySelector<HTMLElement>('[role="progressbar"][aria-label="sample.txt"]');
      expect(progress?.getAttribute("aria-valuenow")).toBe("50");
      expect(progress?.getAttribute("aria-valuetext")).toContain("1 / 2");
      expect(progress?.getAttribute("aria-valuetext")).not.toContain(t("files-ops.operation_preparing"));
      await click(t("files-ops.copy_cancel", { name: target.name }));
    });

    it("does not abort the authoritative POST when the panel unmounts", async () => {
      vi.useFakeTimers();
      pendingRemote = true;
      await act(async () => ops.duplicate([target])); await flush();
      await act(async () => { await vi.advanceTimersByTimeAsync(1100); }); await flush();
      expect(host.querySelector('[role="progressbar"]')).not.toBeNull();
      await act(async () => root.render(<div />)); await flush();
      expect(host.querySelector('[role="progressbar"]')).toBeNull();
      expect(byRoute("copy")[0].signal?.aborted).toBe(false);
      await answer(byRoute("copy")[0], { copied: [{ from: target.path, to: "/work/from/sample 2.txt" }] });
      expect(changed).not.toHaveBeenCalled();
    });

    it("retires an unmounted authoritative POST when credentials change", async () => {
      vi.useFakeTimers();
      pendingRemote = true;
      await act(async () => ops.duplicate([target])); await flush();
      const request = byRoute("copy")[0];
      await act(async () => root.render(<div />)); await flush();
      expect(request.signal?.aborted).toBe(false);
      await act(async () => setToken("jd_synthetic-b")); await flush();
      expect(request.signal?.aborted).toBe(true);
    });

    it("does not abort the authoritative POST when the workspace changes", async () => {
      vi.useFakeTimers();
      pendingRemote = true;
      await act(async () => ops.duplicate([target])); await flush();
      await act(async () => { await vi.advanceTimersByTimeAsync(1100); }); await flush();
      await act(async () => root.render(<Harness cwd="/elsewhere" />)); await flush();
      expect(host.querySelector('[role="progressbar"]')).toBeNull();
      expect(byRoute("copy")[0].signal?.aborted).toBe(false);
      await answer(byRoute("copy")[0], { copied: [{ from: target.path, to: "/work/from/sample 2.txt" }] });
      expect(changed).not.toHaveBeenCalled();
    });

    it("restores a running operation and Cancel after leaving and returning", async () => {
      vi.useFakeTimers();
      pendingRemote = true;
      await act(async () => ops.duplicate([target])); await flush();
      await act(async () => { await vi.advanceTimersByTimeAsync(1100); }); await flush();
      expect(host.querySelector('[role="progressbar"]')).not.toBeNull();
      const before = operationReads().length;
      await act(async () => root.render(<Harness path="/work/elsewhere" />)); await flush();
      expect(host.querySelector('[role="progressbar"]')).toBeNull();
      expect(byRoute("copy")[0].signal?.aborted).toBe(false);
      await act(async () => { await vi.advanceTimersByTimeAsync(1000); }); await flush();
      expect(operationReads()).toHaveLength(before);
      await act(async () => root.render(<Harness path="/work/from" />)); await flush();
      await act(async () => { await vi.advanceTimersByTimeAsync(300); }); await flush();
      expect(operationReads().length).toBeGreaterThan(before);
      expect(host.querySelector('[role="progressbar"][aria-label="sample.txt"]')).not.toBeNull();
      await click(t("files-ops.copy_cancel", { name: target.name }));
      expect(byRoute("copy")[0].signal?.aborted).toBe(true);
    });

    it("keeps workspace completion feedback when the operation finishes away and the user returns", async () => {
      vi.useFakeTimers();
      pendingRemote = true;
      await act(async () => ops.duplicate([target])); await flush();
      await act(async () => { await vi.advanceTimersByTimeAsync(1100); }); await flush();
      await act(async () => root.render(<Harness path="/work/elsewhere" />)); await flush();
      await answer(byRoute("copy")[0], { copied: [{ from: target.path, to: "/work/from/sample 2.txt" }] });
      const completed = t("files-ops.duplicated", { count: 1, dir: shortPath("/work/from") });
      expect(changed).toHaveBeenCalledExactlyOnceWith(["/work/from"]);
      expect(host.textContent).toContain(completed);
      await act(async () => root.render(<Harness path="/work/from" />)); await flush();
      expect(host.textContent).toContain(completed);
    });

    it("keeps workspace failure feedback when the operation fails away and the user returns", async () => {
      vi.useFakeTimers();
      pendingRemote = true;
      await act(async () => ops.duplicate([target])); await flush();
      await act(async () => { await vi.advanceTimersByTimeAsync(1100); }); await flush();
      await act(async () => root.render(<Harness path="/work/elsewhere" />)); await flush();
      await answer(byRoute("copy")[0], { error: "synthetic copy failed" }, 500);
      expect(changed).not.toHaveBeenCalled();
      expect(host.textContent).toContain("synthetic copy failed");
      await act(async () => root.render(<Harness path="/work/from" />)); await flush();
      expect(host.textContent).toContain("synthetic copy failed");
    });

    it("closes Copy To on start and retries a conflict with a fresh operation", async () => {
      pendingRemote = true;
      await act(async () => ops.copy([target])); await flush();
      await click(t("files-ops.up"));
      await click(t("files-ops.copy_here"));
      expect(button(t("files-ops.copy_here"))).toBeUndefined();
      const first = byRoute("copy")[0];
      const firstID = first.body.operation_id;
      expect(firstID).toEqual(expect.any(String));
      await answer(first, { error: "taken", code: "exists", name: target.name }, 409);
      const keep = button(t("files-ops.keep_both"))!;
      await act(async () => { keep.click(); keep.click(); });
      await flush();
      expect(byRoute("copy")).toHaveLength(2);
      const second = byRoute("copy")[1];
      expect(second.body.conflict).toBe("keep");
      expect(second.body.operation_id).toEqual(expect.any(String));
      expect(second.body.operation_id).not.toBe(firstID);
      await answer(second, { copied: [{ from: target.path, to: "/work/sample.txt" }] });
      expect(changed).toHaveBeenCalledExactlyOnceWith(["/work"]);
    });
  });
});
