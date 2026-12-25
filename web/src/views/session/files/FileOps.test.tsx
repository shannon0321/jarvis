// @vitest-environment jsdom
// The Files panel's actions (#4883): a delete is asked first and then offers Undo, which puts it back; an upload whose
// name is taken asks and goes again as answered; downloads use the server archive for folders and multiple selections.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((media: string) => ({ matches: false, media, addEventListener() {}, removeEventListener() {} })) as typeof window.matchMedia;
});
vi.mock("../../../lib/file-ops", async (original) => {
  const real = await original<typeof import("../../../lib/file-ops")>();
  return { ...real, uploadToDir: vi.fn(), trashEntries: vi.fn(), restoreEntries: vi.fn(), zipEntries: vi.fn() };
});
import { ApiError, setToken } from "../../../lib/api";
import { restoreEntries, trashEntries, uploadToDir, zipEntries } from "../../../lib/file-ops";
import { t } from "../../../i18n";
import { useFileOps, type FileOps } from "./FileOps";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let host: HTMLDivElement, root: Root;
let ops: FileOps;
const changed = vi.fn();
const flush = async () => {
  for (let i = 0; i < 8; i++) await act(async () => await Promise.resolve());
};
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]');
const click = async (label: string) => {
  const button = [...dialog()!.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
  expect(button, label).toBeTruthy();
  await act(async () => button!.click());
  await flush();
};

function Harness() {
  ops = useFileOps({ mid: "m", cwd: "/home/me/x", onChanged: changed });
  return <>{ops.ui}</>;
}

beforeEach(async () => {
  setToken("example-file-ops-credential");
  vi.mocked(uploadToDir).mockReset();
  vi.mocked(trashEntries).mockReset();
  vi.mocked(restoreEntries).mockReset();
  vi.mocked(zipEntries).mockReset();
  changed.mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root.render(<Harness />));
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  setToken("");
  vi.restoreAllMocks();
});

describe("useFileOps", () => {
  it("asks before a delete, then offers 撤销, which puts it back", async () => {
    vi.mocked(trashEntries).mockResolvedValue([{ path: "/home/me/x/a.txt", trash_id: "t1" }]);
    vi.mocked(restoreEntries).mockResolvedValue(["/home/me/x/a.txt"]);
    await act(async () => ops.trash([{ path: "/home/me/x/a.txt", name: "a.txt", dir: false }]));
    expect(dialog()?.textContent).toContain("a.txt");
    expect(trashEntries).not.toHaveBeenCalled(); // asked first
    await click("移到废纸篓");
    expect(trashEntries).toHaveBeenCalledWith("m", ["/home/me/x/a.txt"], "/home/me/x", expect.objectContaining({ owner: expect.any(String), token: "example-file-ops-credential" }));
    expect(changed).toHaveBeenCalledWith(["/home/me/x"]);
    // said in the panel, not in the page's toasts over the chat box
    const status = host.querySelector<HTMLElement>('[role="status"]')!;
    expect(status.textContent).toContain("「a.txt」已移到废纸篓");
    const undo = [...status.querySelectorAll("button")].find((b) => b.textContent?.trim() === "撤销");
    await act(async () => undo!.click());
    await flush();
    expect(restoreEntries).toHaveBeenCalledWith("m", ["t1"], expect.objectContaining({ owner: expect.any(String), token: "example-file-ops-credential" }));
    expect(status.textContent).toContain("放回原处");
  });

  it("asks about a name already there, and sends it again as answered", async () => {
    vi.mocked(uploadToDir)
      .mockRejectedValueOnce(new ApiError(409, "exists", { code: "exists", name: "a.txt" }))
      .mockResolvedValueOnce({ path: "/home/me/x/a 2.txt", name: "a 2.txt", size: 1 });
    await act(async () => ops.upload([new File(["x"], "a.txt")], "/home/me/x"));
    await flush();
    expect(dialog()?.textContent).toContain("a.txt");
    await click("保留两者");
    expect(vi.mocked(uploadToDir).mock.calls[1][2]).toMatchObject({ dir: "/home/me/x", conflict: "keep" });
    expect(changed).toHaveBeenCalledWith(["/home/me/x"]);
  });

  it("skips an upload the user does not want to replace", async () => {
    vi.mocked(uploadToDir).mockRejectedValueOnce(new ApiError(409, "exists", { code: "exists", name: "a.txt" }));
    await act(async () => ops.upload([new File(["x"], "a.txt")], "/home/me/x"));
    await flush();
    await click("不传");
    expect(uploadToDir).toHaveBeenCalledTimes(1);
    expect(dialog()).toBeNull();
  });

  it("keeps folder upload and file mutations in the row menu", () => {
    const x = { path: "/home/me/x/a.txt", name: "a.txt", dir: false };
    const items = (dir: boolean) => ops.rowItems({ ...x, dir }, () => {}).map((i) => i.key);
    expect(items(false)).toEqual(["open", "download", "rename", "move", "copy_to", "duplicate", "compress", "copy", "trash"]);
    expect(items(true)).toContain("upload");
  });

  it("downloads one file directly and uses the returned zip for several targets", async () => {
    const links: { name: string; path: string | null }[] = [];
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      links.push({ name: this.download, path: new URL(this.href).searchParams.get("path") });
    });
    const items = [
      { path: "/home/me/x/a.txt", name: "a.txt", dir: false },
      { path: "/home/me/x/folder", name: "folder", dir: true },
    ];
    ops.download([items[0]]);
    expect(zipEntries).not.toHaveBeenCalled();
    expect(links).toEqual([{ name: "a.txt", path: items[0].path }]);

    const archive = "/tmp/synthetic.zip";
    const name = t("files-ops.archive_name");
    vi.mocked(zipEntries).mockResolvedValue({ path: archive, name, size: 42, files: 2 });
    await act(async () => ops.download(items));
    expect(zipEntries).toHaveBeenCalledExactlyOnceWith("m", items.map((item) => item.path), "/home/me/x", name);
    expect(links.at(-1)).toEqual({ name, path: archive });
  });
});
