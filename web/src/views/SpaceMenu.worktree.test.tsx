// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { credentialOwner, setToken } from "../lib/api";
import { chooseManager, resetManagerChoice, setRosterDefault } from "../lib/manager-choice";
import type { SpaceLike } from "../lib/agent-filter";
import type { WorkspaceCatalogSnapshot } from "../lib/workspace-catalog";
import type { MenuItem } from "../ui/menu-model";
import { initI18n, t } from "../i18n";
import { getToasts } from "../lib/toast";

const fake = vi.hoisted(() => ({
  state: {} as ReturnType<typeof import("../lib/store").getState>,
  initial: {} as ReturnType<typeof import("../lib/store").getState>,
  catalog: {} as WorkspaceCatalogSnapshot,
  items: [] as MenuItem[], node: undefined as { workspaceId?: string } | undefined, openChild: vi.fn(), refreshCatalog: vi.fn(),
}));
vi.mock("../lib/store", async (original) => {
  const real = await original<typeof import("../lib/store")>();
  fake.initial = real.getState();
  return { ...real, getState: () => fake.state, useStore: <T,>(select: (state: typeof fake.state) => T) => select(fake.state) };
});
vi.mock("../lib/workspace-catalog", async (original) => ({
  ...await original<typeof import("../lib/workspace-catalog")>(), useWorkspaceCatalog: () => fake.catalog, refreshWorkspaceCatalog: fake.refreshCatalog,
}));
vi.mock("../lib/worktree-creation", () => ({ openChildWorktree: fake.openChild }));
vi.mock("./NodeMenu", () => ({ NodeMenu: ({ before, node }: { before: MenuItem[]; node: { workspaceId?: string } }) => { fake.items = before; fake.node = node; return null; } }));
const { SpaceMenu } = await import("./SpaceMenu");
let space: SpaceLike;
const item = () => fake.items.find((item) => item.key === "new-worktree")!;
const render = () => renderToStaticMarkup(<SpaceMenu sp={space} anchor={document.body} onClose={() => {}} onRename={() => {}} onMarkSeen={() => {}} />);
beforeEach(async () => {
  await initI18n("en"); resetManagerChoice(); setRosterDefault("manager"); setToken("synthetic-space-menu");
  fake.openChild.mockClear(); fake.refreshCatalog.mockClear();
  fake.state = { ...fake.initial, machines: [{ id: "computer", name: "Computer", online: true, manager: "manager" }] };
  fake.catalog = { owner: credentialOwner(), manager: "manager", workspaces: [{ id: "native-row", machine_id: "computer", source: "herdr", source_id: "native-workspace", cwd: "/repo/sample", title: "Sample" }] };
  space = { key: "runtime-folder", machineId: "computer", name: "Sample", sessions: [{ machine_id: "computer", session_id: "agy-session", title: "Runtime Agent", status: "idle", source_kind: "runtime", space_kind: "agy", space_id: "/repo/sample", cwd: "/repo/sample" }] };
});

it("opens the existing composer with the actual native source from a runtime space menu", async () => {
  render(); expect(item().label).toBe("New child worktree…"); expect(item().disabled).toBe(false);
  expect(fake.openChild).not.toHaveBeenCalled();
  await item().onSelect();
  expect(fake.openChild).toHaveBeenCalledWith({ machineId: "computer", host: "herdr", workspaceId: "native-workspace", cwd: "/repo/sample", label: "Sample", owner: fake.catalog.owner, manager: "manager" }, expect.any(Object));
});
it("asks which native source to use when the runtime folder has several matches", async () => {
  fake.catalog.workspaces.push({ ...fake.catalog.workspaces[0], id: "second-row", source_id: "other-workspace", title: "Other source" });
  render(); await item().onSelect(); expect(fake.openChild).not.toHaveBeenCalled();
  const children = item().children as MenuItem[];
  expect(children).toHaveLength(2); await children[1].onSelect();
  expect(fake.openChild.mock.calls[0][0]).toMatchObject({ host: "herdr", workspaceId: "other-workspace" });
});
it("keeps the entry visible with guidance while its native source is unavailable", () => {
  fake.catalog.workspaces = []; render();
  expect(item().disabled).toBe(true); expect(item().detail).toContain("Open this repository");
  expect(fake.openChild).not.toHaveBeenCalled();
});
it("rechecks machine and owner changes before opening a source", async () => {
  render(); fake.state.machines[0].online = false;
  await item().onSelect(); expect(fake.openChild).not.toHaveBeenCalled();
  fake.state.machines[0].online = true; chooseManager("other");
  await item().onSelect(); expect(fake.openChild).not.toHaveBeenCalled();
  expect(getToasts().map((toast) => toast.text)).toEqual([t("worktree.owner_changed")]); // the menu is gone by then; a repeat is folded
});
it("offers Rename space on a herdr space, and on no runtime's", () => {
  render(); expect(fake.items.some((i) => i.key === "rename")).toBe(false);
  space = { ...space, sessions: [{ machine_id: "computer", session_id: "herdr-session", title: "Agent", status: "idle", space_kind: "herdr", space_id: "w1", workspace_id: "w1", cwd: "/repo/sample" }] };
  render(); expect(fake.items.some((i) => i.key === "rename")).toBe(true);
});
it("gives a runtime's space no terminal host's ID to copy, and a herdr space its workspace's", () => {
  render(); expect(fake.node?.workspaceId).toBeUndefined();
  space = { ...space, sessions: [{ machine_id: "computer", session_id: "herdr-session", title: "Agent", status: "idle", space_kind: "herdr", space_id: "w1", workspace_id: "w1", cwd: "/repo/sample" }] };
  render(); expect(fake.node?.workspaceId).toBe("w1");
});
