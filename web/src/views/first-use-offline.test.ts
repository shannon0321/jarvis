// @vitest-environment jsdom
// What a menu or a button loads on its first use may not arrive (offline, a page older than its hub): the press says so.
import { beforeEach, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { getState } from "../lib/store";
import { getToasts, removeToast } from "../lib/toast";
import type { Session } from "../lib/types";
import { grouped } from "../ui/menu-model";

const gone = vi.hoisted(() => () => { throw new TypeError("Failed to fetch dynamically imported module"); });
vi.mock("../lib/attach-live", gone);
import { voiceCalls } from "../lib/voice/calls";
import { agentMenuGroups } from "./AgentMenus";

const said = () => getToasts().map((toast) => [toast.text, toast.tone]);
beforeEach(() => { Object.assign(getState(), { conn: "online" }); for (const { id } of getToasts()) removeToast(id); });

it("a live link", async () => {
  const s = { machine_id: "m", session_id: "s", title: "Worker", cwd: "/w", status: "idle", source_kind: "external", capabilities: { attach: true } } as Session;
  void grouped(...agentMenuGroups(s, { pinned: false, muted: false, hasDispatch: false, features: [], onDetails: () => {} })).find((item) => item.key === "attach")!.onSelect();
  await vi.waitFor(() => expect(said()).toEqual([[expect.any(String), "error"]]));
});

it("a voice call", async () => {
  expect(await voiceCalls.start({ mid: "m", sid: "s", owner: {}, deps: {}, ui: () => Promise.reject(new TypeError("Failed to fetch")) } as unknown as Parameters<typeof voiceCalls.start>[0])).toBeNull();
  expect(said()).toEqual([[t("lib-api.cant_reach_hub"), "error"]]);
});
