// @vitest-environment jsdom
import { ProjectedFeed } from "./projected-feed.test.support";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import { focusPlanInChat } from "../../lib/entity-reference-live";
import { resetCachedDecisions } from "../../lib/decisions";
import { resetManagerChoice } from "../../lib/manager-choice";
import { reset } from "../../lib/store";
import type { ExternalDecision } from "../../lib/types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = "2026-12-17T08:00:00Z";
const pendingDecision: ExternalDecision = {
  id: "odc_a1b2c3d4e5f6",
  source: "example.radar",
  dedupe_key: "release/1",
  state_hash: "v1",
  state: "pending",
  resume_policy: "auto",
  created_at: at,
  updated_at: at,
  card: {
    title: "Confirm canary rollout",
    actions: [{ id: "go", label: "Roll out", on_pick: "relay_main" }],
  },
};

let host: HTMLDivElement;
let root: Root;

beforeEach(async () => {
  await initI18n("zh-Hans");
  reset();
  resetManagerChoice();
  resetCachedDecisions();
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  vi.stubGlobal("fetch", async (url: string) => {
    const path = new URL(url, location.href).pathname;
    if (path.endsWith("/decisions")) return Response.json({ decisions: [pendingDecision] });
    if (path.endsWith("/assistant")) return Response.json({ main: "main", conversations: [] });
    return Response.json({});
  });
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  reset();
  resetManagerChoice();
  resetCachedDecisions();
});

describe("Tasks.tsx entity reference hooks", () => {

  it("stamps data-plan-id on FeedLineView plan cards so focusPlanInChat locates them", async () => {
    const planItem = {
      id: "feed-plan-1",
      conversation: "main",
      at,
      kind: "plan" as const,
      ref: "plan_010203040506",
      body: {
        plan: {
          id: "plan_010203040506",
          conversation: "main",
          state: "started",
          tasks: [{ title: "Run checks", prompt: "go", machine: "box-a", cwd: "/repo" }],
        },
      },
    };
    await act(async () => {
      root.render(<ProjectedFeed item={planItem} />);
      await vi.dynamicImportSettled();
    });
    const el = host.querySelector<HTMLElement>('[data-plan-id="plan_010203040506"]');
    expect(el).not.toBeNull();
    expect(focusPlanInChat("plan_010203040506")).toBe(true);
    expect(focusPlanInChat("plan_ffffffffffff")).toBe(false);
  });
});
