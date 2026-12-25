// The phone shell's views (#1996), rendered statically: the drawer's page grid, the pane tabs, the ⋯ of a sidebar row and
// the search's key hints.
import { describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import type { Session } from "../lib/types";
import { grouped } from "../ui/menu-model";
import { agentMenuGroups } from "./AgentMenus";
import { Palette } from "./Palette";

// the sidebar's modules read the colour scheme and this browser's settings when they load
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  const kept = new Map<string, string>();
  g.localStorage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v), removeItem: (k: string) => void kept.delete(k) };
});

vi.mock("react-dom", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react-dom")>()),
  createPortal: (children: React.ReactNode) => children,
}));

const session = (o: Partial<Session> = {}): Session => ({ machine_id: "mac", session_id: "s1", title: "整理文档", cwd: "/code", status: "idle", state: "idle", ...o });

describe("the menu of an Agent's row", () => {
  const all = (s: Session, over: { features?: string[]; hasDispatch?: boolean } = {}) => grouped(...agentMenuGroups(s, { pinned: false, muted: false, hasDispatch: false, features: [], onRename: () => {}, onDelete: () => {}, onDetails: () => {}, ...over }));
  const items = (s: Session) => all(s).map((i) => i.key), keys = items;
  it("has seven rows in three groups, as its title's has: what it is for elsewhere, how it stands in the list, what becomes of it", () => {
    const rows = all(session(), { features: ["agent_session_archives"], hasDispatch: true });
    expect(rows.map((i) => (i.divider ? "| " : "") + i.key)).toEqual(["refer", "jump-dispatch", "| pin", "mute", "| rename", "archive", "details"]);
    expect(new Set(rows.map((i) => i.icon)).size).toBe(rows.length);
  });

  it("offers Delete on idle chats and keeps live attach independent (#3405, #7125)", () => {
    expect(keys(session())).toContain("delete");
    expect(keys(session())).not.toContain("close");
    expect(keys(session({ state: "offline", status: "offline" }))).toContain("delete");
    expect(keys(session({ assistant: true } as Partial<Session>))).not.toContain("delete");
    const live = { source_kind: "codex_app_server", capabilities: { attach: true } } as Partial<Session>;
    expect(keys(session(live))).toEqual(expect.arrayContaining(["attach", "delete"]));
    expect(keys(session({ ...live, attached: true }))).not.toContain("attach");
    expect(keys(session())).not.toContain("attach");
  });
  it("keeps runtime Rename opt-in and allows deletion without close support (#6294)", () => {
    const runtime = { source_kind: "runtime", agent: "claude" } as Partial<Session>;
    const allowed = keys(session({ ...runtime, capabilities: { read: true, send: true, close: true, rename: true } }));
    expect(allowed).toEqual(expect.arrayContaining(["rename", "delete"]));
    expect(allowed).not.toContain("close");
    for (const capabilities of [{ read: true, send: true, close: false, rename: false }, { read: true, send: true }]) {
      const actions = keys(session({ ...runtime, capabilities }));
      expect(actions).not.toContain("rename");
      expect(actions).toContain("delete");
    }
  });
  it("offers 删除对话 on a finished or seen desktop thread, which has no terminal to close it from", () => {
    const thread = { source_kind: "codex_app_server", capabilities: { read: true, send: true } } as Partial<Session>;
    for (const status of ["done", "unknown", "interrupted"]) {
      expect(items(session({ ...thread, status, state: status === "done" ? "unread" : "unknown" } as Partial<Session>))).toContain("delete");
      expect(items(session({ status, state: "idle" } as Partial<Session>))).toContain("delete");
    }
    expect(items(session({ ...thread, status: "idle", state: "idle" } as Partial<Session>))).toContain("delete");
    expect(items(session({ status: "working", state: "working" }))).not.toContain("delete");
  });
});

describe("the search on a touch screen", () => {
  it("hides the key hints (↑↓ ↵ Esc) under a coarse pointer", () => {
    vi.stubGlobal("document", { body: {} }); // the portal's target (createPortal is mocked)
    const html = renderToStaticMarkup(<Palette open onClose={() => {}} onNewAgent={() => {}} />);
    vi.unstubAllGlobals();
    const esc = html.indexOf(">Esc<");
    expect(esc).toBeGreaterThan(0);
    expect(html.lastIndexOf("[@media(pointer:coarse)]:hidden", esc)).toBeGreaterThan(html.lastIndexOf("<input", esc));
    expect(html).toMatch(/\[@media\(pointer:coarse\)\]:hidden">(?:(?!<\/div>).)*↵/);
  });
});
