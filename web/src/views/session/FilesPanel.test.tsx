// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { setToken } from "../../lib/api";
import { getState } from "../../lib/store";
import { t } from "../../i18n";
import { FilesPanel } from "./FilesPanel";
import { isolateBlock, patched } from "../../test-support/shared-suite";

vi.mock("../../lib/use-fs-live", () => ({ useFsLive: () => {} }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
window.matchMedia = ((media: string) => ({ matches: media.includes("max-width"), media, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
HTMLElement.prototype.scrollTo ??= () => {};

describe("nav", () => {
  isolateBlock();

  let host: HTMLDivElement, root: Root, asked: string[];

  const original = { features: getState().features, machines: getState().machines };

  const flush = async () => { for (let i = 0; i < 10; i++) await act(async () => { await Promise.resolve(); }); };

  const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label || b.getAttribute("aria-label") === label);

  async function click(label: string) { const found = button(label); expect(found, label).toBeTruthy(); await act(async () => found!.click()); await flush(); }

  const current = () => document.querySelector('[aria-current="location"]')?.getAttribute("title");

  const LISTINGS: Record<string, unknown[]> = {
    "/home/me/app": [
      { name: "src", dir: true, size: 0 },
      { name: "shared", dir: true, size: 0, symlink: true, link_target: "../shared" },
      { name: "old.json", dir: false, size: 0, symlink: true, link_target: "../legacy/old.json", link_broken: true },
      { name: "notes.txt", dir: false, size: 5 },
    ],
    "/home/me/app/src": [{ name: "main.ts", dir: false, size: 9 }],
    "/home/me": [{ name: "app", dir: true, size: 0 }],
    "/home": [{ name: "me", dir: true, size: 0 }],
  };

  beforeEach(async () => {
    localStorage.clear(); setToken("synthetic-A"); asked = [];
    Object.assign(getState(), { features: ["file_edit", "file_info"], machines: [{ id: "m1", name: "Work computer", online: true, home: "/home/me", os: "linux" }] });
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const u = new URL(String(input), "http://local.invalid");
      asked.push(u.pathname + u.search);
      if (u.pathname.endsWith("/git/status")) return Response.json({ is_repo: false, files: [], commits: [] });
      if (u.pathname.endsWith("/fs")) {
        const p = u.searchParams.get("path")!;
        const path = p === "~" ? "/home/me" : p;
        return Response.json({ path, entries: LISTINGS[path] ?? [], truncated: false });
      }
      if (u.pathname.endsWith("/fs/find")) return Response.json({ cwd: u.searchParams.get("cwd"), files: ["src/main.ts", "notes.txt", "src/config/app.ts"], truncated: false });
      if (u.pathname.endsWith("/stat")) {
        const p = u.searchParams.get("path")!;
        if (p.endsWith("old.json")) return Response.json({ stats: [{ path: p, kind: "link", symlink: true, link_target: "../legacy/old.json", link_broken: true, mode: 511, mtime: "2026-11-10T10:00:00Z" }] });
        return Response.json({ stats: [{ path: p, kind: "file", size: 5, mode: 0o644, owner: "me", group: "staff", mtime: "2026-11-10T10:00:00Z", birthtime: "2026-11-01T10:00:00Z" }] });
      }
      return Response.json({});
    }));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
    await act(async () => root.render(<FilesPanel mid="m1" sid="s1" cwd="/home/me/app" />)); await flush();
  });

  afterEach(() => { act(() => root.unmount()); host.remove(); document.body.innerHTML = ""; Object.assign(getState(), original); setToken(""); vi.unstubAllGlobals(); });

  describe("FilesPanel navigation (#5827)", () => {
    it("goes in, back, forward, up above the session folder and home", async () => {
      // in the Agent's own folder the header has said it: the bar comes with the way elsewhere
      expect(current()).toBeUndefined();
      const src = host.querySelector<HTMLButtonElement>('button[title="/home/me/app/src"]')!;
      await act(async () => src.click()); await flush();
      expect(current()).toBe("/home/me/app/src");
      expect(document.body.textContent).toContain(t("files-nav.session"));
      await click(t("files-nav.back"));
      expect(current()).toBeUndefined();
      await click(t("session-filespanel.more"));
      await click(t("session-filespanel.up"));
      expect(current()).toBe("/home/me");
      await click(t("files-nav.back"));
      await click(t("session-filespanel.more"));
      await click(t("session-filespanel.up"));
      await click(t("session-filespanel.up"));
      expect(current()).toBe("/home");
      expect(document.body.textContent).toContain(t("files-nav.read_only")); // outside the home
      await click(t("files-nav.forward")); // nothing ahead after going up: disabled
      expect(current()).toBe("/home");
    });

    it("offers an upload in one place, under +", async () => {
      expect(button(t("files-ops.upload"))).toBeFalsy();
      await click(t("session-filespanel.more"));
      expect(button(t("files-ops.upload"))).toBeFalsy();
      await click(t("files-new.new"));
      expect([...document.querySelectorAll("[role=menuitem]")].filter((item) => item.textContent === t("files-ops.upload"))).toHaveLength(1);
    });

    it("opens the home from the house in the path bar", async () => {
      await act(async () => host.querySelector<HTMLButtonElement>('button[title="/home/me/app/src"]')!.click()); await flush();
      await click(t("files-nav.home"));
      expect(current()).toBe("/home/me");
      expect(asked.some((a) => a.includes("/fs?path=%2Fhome%2Fme&"))).toBe(true);
    });

    it("marks links, and a broken one opens Info instead", async () => {
      expect(document.body.textContent).toContain(t("files-nav.link_to", { target: "../shared" }));
      expect(document.body.textContent).toContain(t("files-nav.link_broken", { target: "../legacy/old.json" }));
      const broken = host.querySelector<HTMLButtonElement>('button[title="/home/me/app/old.json"]')!;
      await act(async () => broken.click()); await flush();
      const dialog = document.querySelector('[data-testid="file-info"]')!;
      expect(dialog.textContent).toContain(t("files-info.link_missing"));
      expect(dialog.textContent).toContain("../legacy/old.json");
      expect(asked.some((a) => a.includes("/stat?") && a.includes("detail=1"))).toBe(true);
    });

    it("shows details and permissions in words", async () => {
      await click(t("session-filespanel.more"));
      await click(t("files-info.info"));
      const dialog = document.querySelector('[data-testid="file-info"]')!;
      expect(dialog.textContent).toContain("rw-r--r-- · 644");
      expect(dialog.textContent).toContain(t("files-info.owner_group", { owner: "me", group: "staff" }));
      expect(dialog.textContent).toContain(t("files-info.words_short", { owner: t("files-info.access_6"), others: t("files-info.access_4") }));
    });

    it("finds names under the folder shown, folders included", async () => {
      const input = document.querySelector<HTMLInputElement>(`input[aria-label="${t("files-nav.find_in", { name: "app" })}"]`)!;
      expect(input).toBeTruthy();
      await act(async () => {
        const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
        set.call(input, "config");
        input.dispatchEvent(new Event("input", { bubbles: true }));
      });
      await flush();
      const found = document.querySelector('[data-testid="files-find"]')!;
      const titles = [...found.querySelectorAll("button")].map((b) => b.getAttribute("title"));
      expect(titles).toEqual(["src/config"]);
      expect(asked.some((a) => a.includes("/fs/find?cwd=%2Fhome%2Fme%2Fapp"))).toBe(true);
      await act(async () => (found.querySelector("button") as HTMLButtonElement).click()); await flush();
      expect(current()).toBe("/home/me/app/src/config");
    });
  });
});

describe("new", () => {
  isolateBlock();

  beforeAll(() => patched(HTMLElement.prototype, "scrollIntoView", () => {
    HTMLElement.prototype.scrollIntoView ??= () => {};
  }));

  let host: HTMLDivElement, root: Root, sent: { path: string; body: Record<string, unknown> }[], clicked: string[];

  const original = { features: getState().features, machines: getState().machines, sessions: getState().sessions };

  const flush = async () => { for (let i = 0; i < 10; i++) await act(async () => { await Promise.resolve(); }); };

  const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label || b.getAttribute("aria-label") === label);

  async function click(label: string) { const found = button(label); expect(found, label).toBeTruthy(); await act(async () => found!.click()); await flush(); }

  const item = (label: string) => [...document.querySelectorAll('[role="menuitem"]')].find((b) => b.textContent?.includes(label)) as HTMLElement | undefined;

  beforeEach(async () => {
    localStorage.clear(); setToken("synthetic-A"); sent = []; clicked = [];
    Object.assign(getState(), { features: ["file_edit", "upload_dir", "file_mkdir", "file_write", "file_zip", "file_copy", "pane_cwd"], machines: [{ id: "m1", name: "Work computer", online: true, home: "/home/me", os: "linux" }] });
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) { clicked.push(this.getAttribute("href") ?? ""); });
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const u = new URL(String(input), "http://local.invalid");
      if (u.pathname.endsWith("/git/status")) return Response.json({ is_repo: false, files: [], commits: [] });
      if (u.pathname.endsWith("/fs")) return Response.json({ path: "/home/me/app", entries: [{ name: "src", dir: true, size: 0 }, { name: "a.txt", dir: false, size: 1 }], truncated: false });
      if (u.pathname.endsWith("/file")) return Response.json({ path: "/home/me/app/Untitled.txt", name: "Untitled.txt", size: 0, text: "", truncated: false, is_dir: false });
      const body = init?.body ? JSON.parse(String(init.body)) : {};
      sent.push({ path: u.pathname, body });
      if (u.pathname.endsWith("/files/mkdir")) return Response.json({ path: "/home/me/app/" + body.name });
      if (u.pathname.endsWith("/files/write")) return Response.json({ path: body.path, size: 0, revision: "r1" });
      if (u.pathname.endsWith("/files/zip")) return Response.json({ path: (body.dir ?? "/tmp/persona-zips/z-1") + "/" + body.name, name: body.name, size: 10, files: 2 });
      if (u.pathname.endsWith("/panes")) return Response.json({ pane: "w1:p9", terminal: "pane:w1:p9", tab_id: "w1:t9" });
      if (u.pathname.endsWith("/files/copy")) return Response.json({ copied: body.paths.map((p: string) => ({ from: p, to: p + " 2" })) });
      return Response.json({});
    }));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
    await act(async () => root.render(<FilesPanel mid="m1" sid="s1" cwd="/home/me/app" />)); await flush();
  });

  afterEach(() => { act(() => root.unmount()); host.remove(); document.body.innerHTML = ""; Object.assign(getState(), original); setToken(""); vi.restoreAllMocks(); vi.unstubAllGlobals(); });

  describe("FilesPanel New and zip (#5828)", () => {
    it("makes a folder in the folder shown", async () => {
      await click(t("files-new.new"));
      await act(async () => item(t("files-new.new_folder"))!.click()); await flush();
      await click(t("files-new.create"));
      expect(sent).toEqual([{ path: "/api/v1/machines/m1/files/mkdir", body: { dir: "/home/me/app", cwd: "/home/me/app", name: t("files-new.untitled_folder") } }]);
    });

    it("makes an empty text file and opens it", async () => {
      await click(t("files-new.new"));
      await act(async () => item(t("files-new.new_text"))!.click()); await flush();
      await click(t("files-new.create"));
      expect(sent[0]).toEqual({ path: "/api/v1/machines/m1/files/write", body: { path: "/home/me/app/" + t("files-new.untitled_text"), cwd: "/home/me/app", text: "", create: true } });
    });

    it("downloads a folder and a file together as one zip", async () => {
      await click(t("session-filespanel.more"));
      await click(t("files-ops.select"));
      for (const name of ["src", "a.txt"]) {
        const box = document.querySelector<HTMLInputElement>(`input[aria-label="${t("files-ops.select_row", { name })}"]`)!;
        await act(async () => box.click()); await flush();
      }
      const bar = document.querySelector('[role="toolbar"]')!;
      await act(async () => bar.querySelector<HTMLButtonElement>(`button[aria-label="${t("files-ops.download")}"]`)!.click()); await flush();
      expect(sent[0].path).toBe("/api/v1/machines/m1/files/zip");
      expect(sent[0].body).toEqual({ paths: ["/home/me/app/src", "/home/me/app/a.txt"], cwd: "/home/me/app", name: t("files-ops.archive_name") });
      expect(clicked.some((h) => h.includes("file/download") && h.includes(encodeURIComponent("/tmp/persona-zips/z-1/")))).toBe(true);
    });

    it("duplicates and compresses from a row's menu, and copies to a folder (#5830)", async () => {
      const menuOf = async (name: string) => {
        const row = host.querySelector<HTMLButtonElement>(`button[title="/home/me/app/${name}"]`)!;
        await act(async () => row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 10, clientY: 10 }))); await flush();
      };
      await menuOf("a.txt");
      await act(async () => item(t("files-ops.duplicate"))!.click()); await flush();
      expect(sent.at(-1)).toEqual({ path: "/api/v1/machines/m1/files/copy", body: { paths: ["/home/me/app/a.txt"], cwd: "/home/me/app", dir: "/home/me/app", conflict: "keep", operation_id: expect.any(String) } });
      await menuOf("src");
      await act(async () => item(t("files-ops.compress"))!.click()); await flush();
      expect(sent.at(-1)).toEqual({ path: "/api/v1/machines/m1/files/zip", body: { paths: ["/home/me/app/src"], cwd: "/home/me/app", name: "src.zip", dir: "/home/me/app", operation_id: expect.any(String) } });
      expect(document.body.textContent).toContain(t("files-ops.compressed", { name: "src.zip" }));
      await menuOf("a.txt");
      await act(async () => item(t("files-ops.copy_to"))!.click()); await flush();
      expect(document.body.textContent).toContain(t("files-ops.copy_one_title", { name: "a.txt" }));
      await click(t("files-ops.copy_here"));
      expect(sent.at(-1)).toEqual({ path: "/api/v1/machines/m1/files/copy", body: { paths: ["/home/me/app/a.txt"], cwd: "/home/me/app", dir: "/home/me/app", operation_id: expect.any(String) } });
    });

    it("opens a terminal in the folder shown (#5832)", async () => {
      await click(t("session-filespanel.more"));
      await act(async () => item(t("files-nav.open_terminal"))!.click()); await flush();
      expect(sent.at(-1)).toEqual({ path: "/api/v1/machines/m1/panes", body: { cwd: "/home/me/app" } });
      expect(location.pathname).toContain("pane");
    });

    // The session's workspace goes with the folder: the node opens the tab in herdr's workspace that holds the folder, not
    // in the computer's first one (#8135).
    it.each([
      ["a terminal Agent's", { workspace_id: "w2", host: "herdr", capabilities: { read: true, send: true, terminal: true } }],
    ])("opens a terminal in %s workspace", async (_, row) => {
      Object.assign(getState(), { sessions: { m1: [{ machine_id: "m1", session_id: "s1", cwd: "/home/me/app", status: "idle", ...row }] } });
      await act(async () => root.render(<FilesPanel key="agent" mid="m1" sid="s1" cwd="/home/me/app" />)); await flush();
      await click(t("session-filespanel.more"));
      await act(async () => item(t("files-nav.open_terminal"))!.click()); await flush();
      expect(sent.at(-1)).toEqual({ path: "/api/v1/machines/m1/panes", body: { cwd: "/home/me/app", workspace_id: row.workspace_id } });
    });
  });
});

describe("undo owner", () => {
  isolateBlock();

  let host: HTMLDivElement, root: Root, sent: { path: string; body: unknown; auth: string | null }[], exists: boolean;

  const originalFeatures = getState().features;

  const flush = async () => { for (let i = 0; i < 10; i++) await act(async () => { await Promise.resolve(); }); };

  const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label || b.getAttribute("aria-label") === label);

  async function click(label: string) { const found = button(label); expect(found, label).toBeTruthy(); await act(async () => found!.click()); await flush(); }

  async function trash() {
    await click(t("session-filespanel.more")); await click(t("files-ops.select"));
    const input = document.querySelector<HTMLInputElement>(`input[aria-label="${t("files-ops.select_row", { name: "sample.txt" })}"]`)!;
    expect(input).toBeTruthy(); await act(async () => input.click()); await flush();
    const toolbar = document.querySelector('[role="toolbar"]')!;
    const trashButton = toolbar.querySelector<HTMLButtonElement>(`button[aria-label="${t("files-ops.trash")}"]`)!;
    expect(trashButton).toBeTruthy(); await act(async () => trashButton.click()); await flush();
    const confirmation = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find((b) => b.textContent?.trim() === t("files-ops.trash"))!;
    expect(confirmation).toBeTruthy(); await act(async () => confirmation.click()); await flush();
    expect(sent.filter((call) => call.path.endsWith("/files/trash"))).toHaveLength(1);
    expect(button(t("files-ops.undo"))).toBeTruthy();
  }

  beforeEach(async () => {
    localStorage.clear(); setToken("synthetic-A"); Object.assign(getState(), { features: ["file_edit"] }); sent = []; exists = true;
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const u = new URL(String(input), "http://local.invalid");
      if (u.pathname.endsWith("/git/status")) return Response.json({ is_repo: false, files: [], commits: [] });
      if (u.pathname.endsWith("/fs")) {
        const path = u.searchParams.get("path");
        const entries = path === "/work" ? [...(exists ? [{ name: "sample.txt", dir: false, size: 1 }] : []), { name: "next", dir: true, size: 0 }] : [];
        return Response.json({ path, entries, truncated: false });
      }
      sent.push({ path: u.pathname, body: init?.body ? JSON.parse(String(init.body)) : undefined, auth: new Headers(init?.headers).get("Authorization") });
      if (u.pathname.endsWith("/files/trash")) { exists = false; return Response.json({ trashed: [{ path: "/work/sample.txt", trash_id: "synthetic-trash" }] }); }
      if (u.pathname.endsWith("/files/restore")) { exists = true; return Response.json({ restored: [{ path: "/work/sample.txt" }] }); }
      return Response.json({});
    }));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
    await act(async () => root.render(<FilesPanel mid="synthetic-machine" sid="synthetic-session" cwd="/work" />)); await flush();
  });

  afterEach(() => { act(() => root.unmount()); host.remove(); document.body.innerHTML = ""; Object.assign(getState(), { features: originalFeatures }); setToken(""); vi.unstubAllGlobals(); });

  describe("FilesPanel narrow-screen trash Undo", () => {
    it("keeps same-owner Undo available when entering another folder", async () => {
      await trash();
      const next = host.querySelector<HTMLButtonElement>('button[title="/work/next"]')!; expect(next).toBeTruthy();
      await act(async () => next.click()); await flush();
      expect(button(t("files-ops.undo"))).toBeTruthy();
      await click(t("files-ops.undo"));
      expect(sent.find((call) => call.path.endsWith("/files/restore"))).toEqual(expect.objectContaining({ auth: "Bearer synthetic-A", body: { trash_ids: ["synthetic-trash"] } }));
    });
    it("keeps same-owner Undo working in the original folder", async () => {
      await trash(); await click(t("files-ops.undo"));
      expect(sent.find((call) => call.path.endsWith("/files/restore"))).toEqual(expect.objectContaining({ auth: "Bearer synthetic-A", body: { trash_ids: ["synthetic-trash"] } }));
    });
  });
});
