// The Files panel's changes (#4883, the interface of #4858): the requests each one sends, an upload's progress, abort
// and the hub's codes, what a name may be, and the words a failure is told in.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import connection from "../../../spec/fixtures/wire/connection.json";
import { setAttachmentUpload } from "./attachment-limits";
import { t } from "../i18n";
import { ApiError } from "./api";
import { isNameTaken, moveEntries, nameProblem, opErrorText, parentOf, renameEntry, restoreEntries, trashEntries, uploadAttachment, uploadToDir, within } from "./file-ops";

/** A stand-in for XMLHttpRequest: what was sent, and the test answers it. */
class FakeXHR {
  static last: FakeXHR;
  method = "";
  url = "";
  headers: Record<string, string> = {};
  body: unknown;
  status = 0;
  responseText = "";
  upload: { onprogress?: (e: { loaded: number; total: number; lengthComputable: boolean }) => void } = {};
  onload?: () => void;
  onerror?: () => void;
  onabort?: () => void;
  aborted = false;
  constructor() {
    FakeXHR.last = this;
  }
  open(method: string, url: string) {
    this.method = method;
    this.url = url;
  }
  setRequestHeader(k: string, v: string) {
    this.headers[k] = v;
  }
  getResponseHeader() {
    return null;
  }
  send(body: unknown) {
    this.body = body;
  }
  abort() {
    this.aborted = true;
    this.onabort?.();
  }
  answer(status: number, body: unknown) {
    this.status = status;
    this.responseText = JSON.stringify(body);
    this.onload?.();
  }
}

const file = (name: string, size = 10) => new File([new Uint8Array(size)], name);

beforeEach(() => {
  vi.stubGlobal("localStorage", { getItem: (key: string) => key === "persona.token" ? "synthetic" : null });
});
afterEach(() => vi.unstubAllGlobals());

describe("chat attachments", () => {
  afterEach(() => setAttachmentUpload(undefined));

  it("sends a large PDF in hub-sized parts and waits for the final receipt", async () => {
    const limits = connection.find((c) => c.name === "hello_features")!.input.attachment_upload!;
    setAttachmentUpload(limits);
    const pdf = file("report.pdf", (12 << 20) + 23);
    let received = 0, next = "";
    const seen: number[] = [];
    const fetcher = vi.fn(async (url: string, init: RequestInit) => {
      const body = init.body as Blob;
      expect(url).toBe("/api/v1/machines/m/files?dest=attachment_part" + (next ? "" : `&name=report.pdf&size=${pdf.size}`));
      expect(new Headers(init.headers).get("Upload-Token")).toBe(next || null);
      expect(body.size).toBeLessThanOrEqual(limits.chunk_bytes);
      expect(seen.at(-1) ?? 0).toBe(received);
      received += body.size;
      next = "continue-" + received;
      return Response.json(received < pdf.size ? { received, next } : { path: "/u/report.pdf", name: pdf.name, size: received });
    });
    vi.stubGlobal("fetch", fetcher);
    const out = await uploadAttachment("m", pdf, { dest: "attachment", onProgress: (n) => seen.push(n) });
    expect(out).toEqual({ path: "/u/report.pdf", name: pdf.name, size: pdf.size });
    expect(fetcher).toHaveBeenCalledTimes(13);
    expect(seen.at(-1)).toBe(12 << 20);
  });

  it("cancels between parts without sending the rest of the file", async () => {
    setAttachmentUpload({ max_bytes: 32, chunk_bytes: 4 });
    const controller = new AbortController();
    const post = vi.fn().mockResolvedValueOnce(Response.json({ received: 4, next: "cancel-this" })).mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", post);
    await expect(uploadAttachment("m", file("report.pdf"), { dest: "attachment", signal: controller.signal, onProgress: () => controller.abort() }))
      .rejects.toMatchObject({ name: "AbortError" });
    expect(post).toHaveBeenCalledTimes(2);
    expect(post.mock.calls[1][1].body).toBeNull();
    expect(post.mock.calls[1][1].headers.get("Upload-Token")).toBe("cancel-this");
  });

  it.each([
    [413, "Request Entity Too Large", "chat-composer.upload_size_refused"],
    [502, "<html>Bad gateway</html>", "chat-composer.upload_unconfirmed"],
    [200, "<html>Login</html>", "chat-composer.upload_unconfirmed"],
    [200, JSON.stringify({ name: "report.pdf", path: "/partial", size: 4 }), "chat-composer.upload_unconfirmed"],
  ] as const)("does not expose a raw %s response after the last progress event", async (status, responseText, key) => {
    vi.stubGlobal("window", new EventTarget());
    vi.stubGlobal("XMLHttpRequest", FakeXHR);
    const pending = uploadAttachment("m", file("report.pdf"), { dest: "attachment" });
    const x = FakeXHR.last;
    x.upload.onprogress?.({ loaded: 10, total: 10, lengthComputable: true });
    Object.assign(x, { status, responseText });
    x.onload?.();
    await expect(pending).rejects.toThrow(t(key));
  });
});

describe("uploadToDir", () => {
  beforeEach(() => {
    vi.stubGlobal("window", new EventTarget());
    vi.stubGlobal("XMLHttpRequest", FakeXHR);
  });

  it("sends the file into the folder, reporting progress", async () => {
    const seen: number[] = [];
    const p = uploadToDir("m 1", file("a b.txt"), { dir: "~/Downloads", cwd: "/home/me/x", onProgress: (sent) => seen.push(sent) });
    const x = FakeXHR.last;
    expect(x.method).toBe("POST");
    expect(x.url).toBe("/api/v1/machines/m%201/files?name=a%20b.txt&dest=dir&dir=~%2FDownloads&cwd=%2Fhome%2Fme%2Fx");
    expect(x.headers.Authorization).toBe("Bearer synthetic");
    x.upload.onprogress?.({ loaded: 4, total: 10, lengthComputable: true });
    x.answer(200, { path: "~/Downloads/a b.txt", name: "a b.txt", size: 10 });
    await expect(p).resolves.toEqual({ path: "~/Downloads/a b.txt", name: "a b.txt", size: 10 });
    expect(seen).toEqual([4]);
  });

  it("rejects a successful HTTP response without an upload receipt", async () => {
    const pending = uploadToDir("m", file("a.txt"), { dir: "/d" });
    FakeXHR.last.answer(200, { size: 10 });
    await expect(pending).rejects.toThrow(t("chat-composer.upload_unconfirmed"));
  });

  it("reports a name conflict and sends a resolution only on explicit retry", async () => {
    const upload = file("a.txt");
    const pending = uploadToDir("m", upload, { dir: "/d" });
    expect(FakeXHR.last.url).not.toContain("conflict");
    FakeXHR.last.answer(409, { error: "exists", code: "exists", name: "a.txt" });
    const error = await pending.catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ApiError);
    expect(isNameTaken(error)).toBe(true);
    expect(opErrorText(error)).toContain("a.txt");

    const retry = uploadToDir("m", upload, { dir: "/d", conflict: "keep" });
    expect(FakeXHR.last.url).toContain("&conflict=keep");
    const receipt = { path: "/d/a (1).txt", name: "a (1).txt", size: 10 };
    FakeXHR.last.answer(200, receipt);
    await expect(retry).resolves.toEqual(receipt);
  });

  it("aborts with the caller's signal, as an AbortError", async () => {
    const ac = new AbortController();
    const p = uploadToDir("m", file("a"), { dir: "/d", signal: ac.signal });
    ac.abort();
    expect(FakeXHR.last.aborted).toBe(true);
    await expect(p).rejects.toMatchObject({ name: "AbortError" });
  });
});

describe("rename, move, trash, restore", () => {
  const answering = (body: unknown) => {
    const f = vi.fn(async (_url: string, _init?: RequestInit) => new Response(JSON.stringify(body), { status: 200 }));
    vi.stubGlobal("fetch", f);
    return f;
  };
  const sent = (f: ReturnType<typeof answering>) => ({ url: f.mock.calls[0][0], body: JSON.parse(String(f.mock.calls[0][1]?.body)) });

  it("posts each to its endpoint with #4858's fields", async () => {
    let f = answering({ path: "/d/b" });
    await expect(renameEntry("m", "/d/a", "/d", "b")).resolves.toBe("/d/b");
    expect(sent(f)).toEqual({ url: "/api/v1/machines/m/files/rename", body: { path: "/d/a", cwd: "/d", name: "b" } });

    f = answering({ moved: [{ from: "/d/a", to: "/e/a" }] });
    await expect(moveEntries("m", ["/d/a"], "/d", "/e")).resolves.toEqual([{ from: "/d/a", to: "/e/a" }]);
    expect(sent(f).body).toEqual({ paths: ["/d/a"], cwd: "/d", dir: "/e" });

    f = answering({ trashed: [{ path: "/d/a", trash_id: "t1" }] });
    await expect(trashEntries("m", ["/d/a"], "/d")).resolves.toEqual([{ path: "/d/a", trash_id: "t1" }]);
    expect(sent(f)).toEqual({ url: "/api/v1/machines/m/files/trash", body: { paths: ["/d/a"], cwd: "/d" } });

    f = answering({ restored: [{ path: "/d/a" }] });
    await expect(restoreEntries("m", ["t1"])).resolves.toEqual(["/d/a"]);
    expect(sent(f)).toEqual({ url: "/api/v1/machines/m/files/restore", body: { trash_ids: ["t1"] } });
  });
});

describe("names and paths", () => {
  it("refuses what can't be a name", () => {
    expect(nameProblem("ok.txt")).toBeNull();
    for (const bad of ["", "  ", ".", "..", "a/b", "a\\b"]) expect(nameProblem(bad)).not.toBeNull();
  });

  it("finds the parent and what is inside", () => {
    expect(parentOf("/home/me/a.txt")).toBe("/home/me");
    expect(parentOf("/a")).toBe("/");
    expect(parentOf("/home/me/dir/")).toBe("/home/me");
    expect(within("/home/me/dir", "/home/me/dir/sub")).toBe(true);
    expect(within("/home/me/dir", "/home/me/dir")).toBe(true);
    expect(within("/home/me/dir", "/home/me/dir2")).toBe(false);
  });
});

describe("opErrorText", () => {
  it("says the hub's codes in the user's words", () => {
    const e = (status: number, code?: string) => new ApiError(status, "raw", code ? { code } : {});
    expect(opErrorText(e(409, "read_only"))).not.toBe("raw");
    expect(opErrorText(e(409, "node_outdated"))).not.toBe("raw");
    expect(opErrorText(e(404))).not.toBe("raw"); // a hub without the endpoint
    expect(opErrorText(e(502, "internal"))).toBe("raw"); // the node's own words
  });
});
