// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { beforeEach, expect, it, vi } from "vitest";
import type { Interaction } from "../../lib/types";
import { t } from "../../i18n";
import { PermissionCard } from "./PermissionCard";

// A gate is a rule or the fence asking before a call runs (hook_route). What only the owner answers is allowed by its
// button alone, no gate can be left to the computer (that refuses the call), and both say what the call would do.
const resolve = vi.hoisted(() => vi.fn(async (_ix: Interaction, _body: Record<string, unknown>) => true));
vi.mock("./interaction-actions", () => ({ resolve }));
vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
beforeEach(() => resolve.mockClear());

const why = "This turn includes input from an untrusted source.";
const fence = { id: "ix_fence", machine_id: "m", session_id: "s", kind: "permission", agent: "claude", tool_name: "mcp__linear__create_issue",
  hook_route: "ask_owner", always_honored: false, summary: why, tool_input: { team: "Demo", title: "Example issue" } } as Interaction;
const command = { ...fence, id: "ix_command", tool_name: "Bash", tool_input: { command: "git push --force origin example" } } as Interaction;
const input = JSON.stringify(fence.tool_input, null, 2);

/** A card drawn with the keyboard on it, as the focus-card shortcut leaves it; `use` reads it, then it is taken down. */
async function withCard(ix: Interaction, use: (card: {
  pre: () => (string | null)[];
  button: (key: string) => HTMLButtonElement | undefined;
  hint: () => string | null | undefined;
  enter: () => Promise<unknown>;
  host: HTMLElement;
}) => Promise<void> | void) {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  try {
    await act(async () => root.render(<PermissionCard ix={ix} />));
    const card = host.querySelector<HTMLElement>("[data-card-keys]")!;
    await act(async () => card.focus());
    await use({
      host,
      pre: () => Array.from(host.querySelectorAll("pre"), (el) => el.textContent),
      button: (key) => Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.replace("Enter", "") === t(key)),
      hint: () => host.querySelector("kbd")?.textContent,
      enter: () => act(async () => void card.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }))),
    });
  } finally {
    act(() => root.unmount());
    host.remove();
  }
}

it("allows what only the owner answers through its button alone, with no leaving it to the computer and no Always", async () => {
  for (const ix of [fence, command]) {
    resolve.mockClear();
    await withCard(ix, async ({ button, hint, enter }) => {
      expect(hint()).toBeUndefined();
      await enter();
      expect(resolve).not.toHaveBeenCalled();
      expect(button("chat-interactions.hand_back")).toBeUndefined();
      expect(button("chat-interactions.always_allow")).toBeUndefined();
      await act(async () => button("chat-interactions.allow")!.click());
      expect(resolve.mock.calls).toEqual([[ix, { allow: true }]]);
    });
  }
});

it("says a gate's reason as a sentence and what the call would do from the start", async () => {
  await withCard(fence, ({ host, pre, button }) => {
    expect(Array.from(host.querySelectorAll("p"), (p) => p.textContent)).toContain(why);
    expect(pre()).toEqual([input]);
    expect(button("chat-interactions.hide_input")).toBeDefined();
  });
  // a command is said by its own field: the raw input stays a press away
  await withCard(command, ({ host, pre, button }) => {
    expect(host.textContent).toContain(why);
    expect(pre()).toEqual(["git push --force origin example"]);
    expect(button("chat-interactions.show_input")).toBeDefined();
  });
});

it("keeps a change a gate lays out under its reason as it was, said once, with the raw input a press away", async () => {
  const change = "set assistant.notes\nPrefers short replies.";
  await withCard({ ...fence, tool_name: "persona_settings", summary: `${why}\n\n${change}`, tool_input: { action: "set" } }, ({ host, pre, button }) => {
    expect(Array.from(host.querySelectorAll("p"), (p) => p.textContent)).toContain(why);
    expect(pre()).toEqual([change]);
    expect(button("chat-interactions.show_input")).toBeDefined();
  });
});

it("keeps Enter on a supervisor's gate, which still cannot be left to the computer", async () => {
  await withCard({ ...fence, hook_route: "ask_supervisor" }, async ({ pre, button, hint, enter }) => {
    expect(button("chat-interactions.hand_back")).toBeUndefined();
    expect(button("chat-interactions.always_allow")).toBeUndefined();
    expect(pre()).toEqual([input]);
    expect(hint()).toBe("Enter");
    await enter();
    expect(resolve.mock.calls.map(([, body]) => body)).toEqual([{ allow: true }]);
  });
});

it("keeps an Agent's own routed prompt as it was, but for the Enter of one only the owner answers", async () => {
  for (const [route, allowed] of [["ask_owner", 0], ["ask_supervisor", 1]] as const) {
    resolve.mockClear();
    await withCard({ ...fence, agent_prompt: true, hook_route: route }, async ({ pre, button, enter }) => {
      expect(button("chat-interactions.hand_back")).toBeDefined();
      expect(button("chat-interactions.always_allow")).toBeUndefined();
      expect(pre()).toEqual([why]);
      expect(button("chat-interactions.show_input")).toBeDefined();
      await enter();
      expect(resolve).toHaveBeenCalledTimes(allowed);
    });
  }
});

it("leaves a plain permission card as it was", async () => {
  const plain = { ...fence, id: "ix_plain", hook_route: undefined, always_honored: undefined } as Interaction;
  await withCard(plain, async ({ pre, button, hint, enter }) => {
    expect(button("chat-interactions.hand_back")).toBeDefined();
    expect(button("chat-interactions.always_allow")).toBeDefined();
    expect(pre()).toEqual([why]);
    expect(button("chat-interactions.show_input")).toBeDefined();
    expect(hint()).toBe("Enter");
    await enter();
    expect(resolve.mock.calls.map(([, body]) => body)).toEqual([{ allow: true }]);
  });
});
