// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { sessionShellCwd } from "../../lib/session-view";
import type { Session } from "../../lib/types";
import { useSessionShell } from "./use-session-shell";

const api = vi.hoisted(() => vi.fn());
vi.mock("../../lib/api", async (load) => ({ ...(await load<typeof import("../../lib/api")>()), api }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

it.each([
  ["linux", "agy", false],
  ["mac", "codex", false],
  ["linux", "claude", false],
  ["mac", "agy", true],
] as const)("remembers the shell for %s %s (main=%s)", async (mid, agent, main) => {
  localStorage.clear();
  api.mockReset();
  const session = { machine_id: mid, session_id: "fixture", agent, source_kind: "runtime", cwd: "/work/fixture" } as Session;
  const cwd = sessionShellCwd(session, main);
  expect(cwd).toBe(session.cwd);
  api.mockResolvedValueOnce({ terminal: "pane:fixture" });
  api.mockResolvedValueOnce({ hosts: [{ kind: "herdr", panes: [{ terminal: "pane:fixture" }] }] });
  const host = document.createElement("div");
  let root = createRoot(host);
  let shell: ReturnType<typeof useSessionShell>;
  function Probe() {
    shell = useSessionShell(mid, session.session_id, cwd, "space-fixture");
    return null;
  }
  await act(async () => root.render(<Probe />));
  await act(async () => shell.toggle());
  expect(api).toHaveBeenNthCalledWith(1, `/machines/${mid}/panes`, { method: "POST", json: { kind: "herdr", cwd, workspace_id: "space-fixture" } });
  expect(shell!.terminal).toBe("pane:fixture");
  await act(async () => root.unmount());
  root = createRoot(host);
  await act(async () => root.render(<Probe />));
  await act(async () => shell.toggle());
  expect(api).toHaveBeenNthCalledWith(2, `/machines/${mid}/panes`);
  expect(shell!.open).toBe(true);
  expect(shell!.terminal).toBe("pane:fixture");
  await act(async () => root.unmount());
});
