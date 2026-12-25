// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { GitStatus } from "../../lib/git-files";
import { StashesView, useGitWrite } from "./GitWrite";
import { t } from "../../i18n";
import { toast } from "../../ui/atoms";

vi.mock("../../ui/atoms", async (original) => ({
  ...(await original<typeof import("../../ui/atoms")>()),
  toast: vi.fn(),
}));

(
  globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;
vi.hoisted(() => {
  window.matchMedia = ((media: string) => ({
    matches: false,
    media,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});
const status: GitStatus = {
  is_repo: true,
  root: "/projects/demo",
  branch: "main",
  ahead: 0,
  behind: 0,
  commits: [],
  files: [],
  stashes: 1,
};
const A = {
  index: 0,
  oid: "a".repeat(40),
  message: "On main: selected stash A",
  date: "2026-01-01T00:00:00Z",
};
const B = {
  index: 0,
  oid: "b".repeat(40),
  message: "On main: external stash B",
  date: "2026-01-02T00:00:00Z",
};
type Entry = Omit<typeof A, "oid"> & { oid?: string };
let server: Entry[],
  requests: Record<string, unknown>[],
  fail: string | undefined;
let root: Root, host: HTMLDivElement;
const onStatus = vi.fn();
const onRefused = vi.fn();
const json = (x: unknown, code = 200) =>
  new Response(JSON.stringify(x), {
    status: code,
    headers: { "Content-Type": "application/json" },
  });
function Harness() {
  const writer = useGitWrite(
    "/machines/computer/git",
    "/projects/demo",
    undefined,
    onStatus,
    onRefused,
  );
  return <StashesView s={status} writer={writer} onBack={() => {}} />;
}
async function click(text: string, scope: ParentNode = host) {
  const button = [...scope.querySelectorAll<HTMLButtonElement>("button")].find(
    (x) =>
      x.textContent?.trim() === text || x.getAttribute("aria-label") === text,
  );
  expect(button, text).toBeTruthy();
  await act(async () => button!.click());
}
beforeEach(async () => {
  server = [{ ...A }];
  requests = [];
  fail = undefined;
  onStatus.mockClear();
  onRefused.mockClear();
  vi.mocked(toast).mockClear();
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, init: RequestInit = {}) => {
      const body = JSON.parse(String(init.body));
      requests.push(body);
      if (["drop", "pop", "apply"].includes(body.op)) {
        if (fail)
          return json(
            {
              code: fail,
              error: "Synthetic refusal",
              ...(fail === "git_stash_conflicted" ? { files: ["app.txt"] } : {}),
            },
            409,
          );
        if (server[body.index]?.oid !== body.oid)
          return json(
            { code: "git_stash_stale", error: "Refresh and reselect" },
            409,
          );
        if (body.op !== "apply") server.splice(body.index, 1);
      }
      return json({
        status: body.op === "list" ? null : status,
        stashes: server.map((x, index) => ({ ...x, index })),
      });
    }),
  );
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () => root.render(<Harness />));
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  vi.unstubAllGlobals();
});

it("carries the confirmed object ID and refreshes a moved selection without deleting the new top", async () => {
  await click(t("session-gitwrite.stash_drop"));
  const dialog = document.querySelector<HTMLElement>("[role=dialog]")!;
  expect(dialog.textContent).toContain(A.message);
  server = [{ ...B }, { ...A, index: 1 }];
  await click(t("session-gitwrite.stash_drop"), dialog);
  expect(requests.find((x) => x.op === "drop")).toEqual({
    cwd: "/projects/demo",
    op: "drop",
    index: 0,
    oid: A.oid,
  });
  expect(server.map((x) => x.oid)).toEqual([B.oid, A.oid]);
  expect(requests.at(-1)?.op).toBe("list");
  expect(host.textContent).toContain(B.message);
  expect(document.body.textContent).toContain(
    t("session-gitwrite.refused_git_stash_stale"),
  );
  expect(toast).not.toHaveBeenCalled();
  await click(t("session-gitwrite.ok"), document);
  // Explicitly reselect A at its refreshed position; do not retry the old position.
  const row = [...host.querySelectorAll("div.flex.items-center")].find(
    (x) =>
      x.textContent?.includes(A.message) &&
      x.querySelector("button[aria-label]"),
  )!;
  await click(t("session-gitwrite.stash_drop"), row);
  await click(
    t("session-gitwrite.stash_drop"),
    document.querySelector("[role=dialog]")!,
  );
  expect(requests.filter((x) => x.op === "drop").at(-1)).toMatchObject({
    index: 1,
    oid: A.oid,
  });
  expect(server.map((x) => x.oid)).toEqual([B.oid]);
  expect(toast).toHaveBeenCalledWith(t("session-gitwrite.dropped"), "ok");
});

it.each(["apply", "pop"] as const)(
  "%s binds the object and recovers if an external drop removes the selection",
  async (op) => {
    server = [];
    await click(t(`session-gitwrite.stash_${op}`));
    expect(requests.find((x) => x.op === op)).toMatchObject({
      index: 0,
      oid: A.oid,
    });
    expect(requests.at(-1)?.op).toBe("list");
    expect(host.textContent).toContain(t("session-gitwrite.no_stashes"));
    expect(document.body.textContent).toContain(
      t("session-gitwrite.refused_git_stash_stale"),
    );
  },
);

it("cancels a drop without writing, then applies and pops the same entry", async () => {
  await click(t("session-gitwrite.stash_drop"));
  await click(t("common.cancel"), document.querySelector("[role=dialog]")!);
  expect(requests).toHaveLength(1);
  await click(t("session-gitwrite.stash_apply"));
  expect(requests.at(-1)).toMatchObject({ op: "apply", index: 0, oid: A.oid });
  expect(server).toHaveLength(1);
  expect(onStatus).toHaveBeenCalledExactlyOnceWith(status);
  await click(t("session-gitwrite.stash_pop"));
  expect(requests.at(-1)).toMatchObject({ op: "pop", index: 0, oid: A.oid });
  expect(server).toHaveLength(0);
  expect(onStatus).toHaveBeenCalledTimes(2);
  expect(onStatus).toHaveBeenLastCalledWith(status);
});

it("disables writes only for rows without valid identities and recovers on refresh", async () => {
  server = [{ ...A }, { ...A, oid: undefined }, { ...A, oid: "" }, { ...A, oid: "short" }, { ...A, oid: "--all" }];
  await click(t("session-gitwrite.stash_refresh"));
  expect(host.textContent).toContain(t("session-gitwrite.stash_old_node"));
  const controls = (key: string) => {
    const label = t(`session-gitwrite.${key}`);
    return [...host.querySelectorAll("button")].filter((button) =>
      button.textContent?.trim() === label || button.getAttribute("aria-label") === label);
  };
  for (const key of ["stash_apply", "stash_pop", "stash_drop"]) {
    const actions = controls(key);
    expect(actions.map((button) => button.disabled), key).toEqual([false, true, true, true, true]);
    act(() => actions.slice(1).forEach((button) => button.click()));
  }
  expect(document.querySelector("[role=dialog]")).toBeNull();
  expect(requests.map((request) => request.op)).toEqual(["list", "list"]);
  expect(onStatus).not.toHaveBeenCalled();
  server = [{ ...A }];
  await click(t("session-gitwrite.stash_refresh"));
  expect(host.textContent).not.toContain(t("session-gitwrite.stash_old_node"));
  await click(t("session-gitwrite.stash_drop"));
  await click(t("session-gitwrite.stash_drop"), document.querySelector("[role=dialog]")!);
  expect(requests.at(-1)).toMatchObject({ op: "drop", index: 0, oid: A.oid });
  expect(server).toHaveLength(0);
  expect(onStatus).toHaveBeenCalledExactlyOnceWith(status);
});

it.each(["git_conflict", "git_busy", "git_stash_unsupported"])(
  "retains errors and refresh/reselect after %s",
  async (code) => {
    fail = code;
    await click(t("session-gitwrite.stash_pop"));
    expect(requests.at(-1)?.op).toBe("list");
    expect(server).toHaveLength(1);
    expect(document.body.textContent).toContain(
      t(`session-gitwrite.refused_${code}`),
    );
    expect(toast).not.toHaveBeenCalled();
    await click(t("session-gitwrite.ok"), document);
    fail = undefined;
    await click(t("session-gitwrite.stash_pop"));
    expect(server).toHaveLength(0);
  },
);

it.each(["apply", "pop"] as const)(
  "a %s that stopped on conflicts says so, lists the files and has the status read again (#1885)",
  async (op) => {
    fail = "git_stash_conflicted";
    await click(t(`session-gitwrite.stash_${op}`));
    const dialog = document.querySelector<HTMLElement>("[role=dialog]")!;
    expect(dialog.textContent).toContain(
      t("session-gitwrite.refused_git_stash_conflicted"),
    );
    expect(dialog.textContent).not.toContain(
      t("session-gitwrite.refused_git_conflict"),
    );
    expect(dialog.textContent).toContain("app.txt");
    expect(onRefused).toHaveBeenCalledTimes(1);
    expect(server).toHaveLength(1); // the entry is kept
    expect(toast).not.toHaveBeenCalled();
  },
);
