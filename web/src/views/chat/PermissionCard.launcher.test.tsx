// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import type { Interaction } from "../../lib/types";
import { t } from "../../i18n";
import { PermissionCard } from "./PermissionCard";

const resolve = vi.hoisted(() => vi.fn(async (_ix: Interaction, _body: Record<string, unknown>) => true));
vi.mock("./interaction-actions", () => ({ resolve }));
vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

it("keeps launcher credentials out of generic approvals, drafts and denial", async () => {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const ix = { id: "card", machine_id: "m", session_id: "s", kind: "permission", tool_name: "launcher_approval",
    summary: "https://example.com", fields: [{ key: "api_key", secret: true, label: "API key" }] } as Interaction;
  const button = (label: string) => Array.from(host.querySelectorAll("button")).find((b) => b.textContent === t(label))!;
  try {
    await act(async () => root.render(<PermissionCard ix={ix} />));
    expect(host.textContent).toContain(ix.summary);
    expect(host.querySelectorAll("button")).toHaveLength(2);
    const input = host.querySelector<HTMLInputElement>('input[type="password"]')!;
    const allow = button("chat-interactions.allow");
    expect(allow.disabled).toBe(true);
    const fill = () => act(() => {
      input.value = "example-value";
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    fill();
    expect(host.innerHTML).not.toContain("example-value");
    expect(allow.disabled).toBe(false);
    await act(async () => allow.click());
    expect(resolve).toHaveBeenCalledWith(ix, { allow: true, values: { api_key: "example-value" } });
    expect(input.value).toBe("");
    fill();
    await act(async () => button("chat-interactions.deny").click());
    expect(resolve.mock.calls.at(-1)?.[1]).not.toHaveProperty("values");
    expect(input.value).toBe("");
    await act(async () => root.render(<PermissionCard ix={{ ...ix, fields: [] }} />));
    expect(host.querySelector("input")).toBeNull();
    await act(async () => button("chat-interactions.allow").click());
    expect(resolve.mock.calls.at(-1)?.[1]).toEqual({ allow: true });
  } finally {
    act(() => root.unmount());
    host.remove();
  }
});

it("asks for every protected value of a launcher card and sends them only together", async () => {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const ix = { id: "card-fields", machine_id: "m", session_id: "s", kind: "permission", tool_name: "launcher_approval", summary: "https://example.com",
    fields: [{ key: "header:X-Team", secret: true, label: "Value of request header X-Team" }, { key: "machine_key:box", secret: true, label: "API key for computer box" }] } as Interaction;
  const allow = () => Array.from(host.querySelectorAll("button")).find((b) => b.textContent === t("chat-interactions.allow"))!;
  try {
    await act(async () => root.render(<PermissionCard ix={ix} />));
    const inputs = Array.from(host.querySelectorAll<HTMLInputElement>('input[type="password"]'));
    expect(inputs).toHaveLength(2);
    expect(host.textContent).toContain("Value of request header X-Team");
    expect(host.textContent).toContain("API key for computer box");
    const fill = (input: HTMLInputElement, value: string) => act(() => {
      input.value = value;
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    fill(inputs[0]!, "example-header");
    expect(allow().disabled).toBe(true);
    fill(inputs[1]!, "example-key");
    expect(allow().disabled).toBe(false);
    expect(host.innerHTML).not.toContain("example-");
    await act(async () => allow().click());
    expect(resolve.mock.calls.at(-1)).toEqual([ix, { allow: true, values: { "header:X-Team": "example-header", "machine_key:box": "example-key" } }]);
    expect(inputs.map((input) => input.value)).toEqual(["", ""]);
    expect(allow().disabled).toBe(true);
  } finally {
    act(() => root.unmount());
    host.remove();
  }
});

/** A launcher card drawn into the page; `use` reads it, then it is taken down. */
async function withCard(ix: Interaction, use: (host: HTMLElement) => Promise<void> | void) {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  try {
    await act(async () => root.render(<PermissionCard ix={ix} />));
    await use(host);
  } finally {
    act(() => root.unmount());
    host.remove();
  }
}

it("confirms a change block by block, with the secrets to type above the raw input", async () => {
  const ix = { id: "mcp", machine_id: "m", session_id: "s", kind: "permission", tool_name: "launcher_approval", tool_title: "MCP 来源变更",
    summary: 'MCP 来源 demo\nStreamable HTTP 网址：https://example.com/mcp\n只读工具：get-item\n\nMCP 来源 other\n命令："/bin/demo"', tool_input: { changes: [] },
    fields: [{ key: "demo.header.Authorization", secret: true, label: "demo · Authorization" }] } as Interaction;
  await withCard(ix, (host) => {
    expect(host.querySelector("[data-card-frame-title]")?.textContent).toBe("确认 MCP 来源变更？");
    const texts = (selector: string) => Array.from(host.querySelectorAll(selector), (el) => el.textContent);
    expect(texts("p.text-meta.text-ink")).toEqual(["MCP 来源 demo", "MCP 来源 other"]);
    expect(texts("p.text-label.text-ink-2")).toEqual(["Streamable HTTP 网址：https://example.com/mcp\n只读工具：get-item", '命令："/bin/demo"']);
    const raw = Array.from(host.querySelectorAll("button")).find((b) => b.textContent === t("chat-interactions.show_input"))!;
    expect(host.querySelector("input")!.compareDocumentPosition(raw) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(host.textContent!.split("助手看不到这些值。")).toHaveLength(2);
    // the manager opens them to call the source, so the card never says Persona does not see them
    expect(host.textContent).not.toContain(t("chat-interactions.secret_handoff_note"));
  });
});

it("takes a reference in plain text only once its switch says so, starting the field over", async () => {
  const ix = { id: "ref", machine_id: "m", session_id: "s", kind: "permission", tool_name: "launcher_approval", summary: "MCP source demo",
    fields: [{ key: "demo.header.Authorization", secret: true, label: "demo · Authorization" }] } as Interaction;
  await withCard(ix, async (host) => {
    const input = () => host.querySelector("input")!;
    const toggle = () => host.querySelector<HTMLButtonElement>('[role="switch"]')!;
    const allow = () => Array.from(host.querySelectorAll("button")).find((b) => b.textContent === t("chat-interactions.allow"))!;
    const fill = (value: string) => act(() => {
      input().value = value;
      input().dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(toggle().getAttribute("aria-label")).toBe(t("settings-providerfields.use_reference"));
    expect(document.getElementById(toggle().getAttribute("aria-describedby")!)?.textContent).toBe("demo · Authorization");
    // what was typed never picks the kind of field
    fill("op://vault/item/field");
    expect([input().type, input().hasAttribute("data-1p-ignore"), allow().disabled]).toEqual(["password", true, false]);
    const masked = input();
    await act(async () => toggle().click());
    expect([input().type, input().placeholder, input().value, masked.value, allow().disabled]).toEqual(["text", "op://...", "", "", true]);
    fill("op://vault/item/field");
    await act(async () => allow().click());
    expect(resolve.mock.calls.at(-1)).toEqual([ix, { allow: true, values: { "demo.header.Authorization": "op://vault/item/field" } }]);
    expect(input().value).toBe("");
    fill("op://vault/item/other");
    await act(async () => toggle().click());
    expect([input().type, input().value, allow().disabled]).toEqual(["password", "", true]);
  });
});

it("says the assistant never sees the values under a source's fields only", async () => {
  const card = (key: string) => ({ id: key, machine_id: "m", session_id: "s", kind: "permission", tool_name: "launcher_approval", summary: "demo",
    fields: [{ key, secret: true, label: key }] }) as Interaction;
  await withCard(card("demo.env.DEMO_TOKEN"), (host) => expect(host.textContent).toContain("助手看不到这些值。"));
  await withCard(card("api_key"), (host) => expect(host.textContent).not.toContain("助手看不到这些值。"));
});

it("offers a reference only in the fields the manager reads one from", async () => {
  const keys = ["api_key", "header:X-Team", "env:DEMO_MODE", "machine_key:box", "demo.env.DEMO_TOKEN", "demo.header.Authorization", "api_key_reference", "machine_key_reference:box"];
  const ix = { id: "kinds", machine_id: "m", session_id: "s", kind: "permission", tool_name: "launcher_approval", summary: "demo",
    fields: keys.map((key) => ({ key, secret: true, label: key })) } as Interaction;
  await withCard(ix, (host) => {
    const offered = Array.from(host.querySelectorAll('[role="switch"]'), (el) => document.getElementById(el.getAttribute("aria-describedby")!)?.textContent);
    expect(offered).toEqual(["demo.env.DEMO_TOKEN", "demo.header.Authorization", "api_key_reference", "machine_key_reference:box"]);
  });
});

it("renders secret fields as compact single-line inputs using design-system tokens", async () => {
  const ix = {
    id: "card-style",
    machine_id: "m",
    session_id: "s",
    kind: "permission",
    tool_name: "launcher_approval",
    tool_title: "Persona’s launcher",
    summary: "Add managed launcher example-gw (Example Gateway)\nhttps://gateway.example.com/v1\ncodex · responses · demo-model\nEnter a new API key below.",
    fields: [{ key: "api_key", secret: true, label: "API key" }],
  } as Interaction;
  await withCard(ix, (host) => {
    const input = host.querySelector<HTMLInputElement>('input[type="password"]');
    expect(input).not.toBeNull();
    expect(host.querySelector("textarea")).toBeNull();
    const tokens = input!.className.split(/\s+/);
    expect(tokens).toContain("h-9");
    expect(tokens).toContain("text-meta");
    expect(tokens).toContain("rounded-control");
    expect(tokens).toContain("bg-surface");
    expect(tokens).toContain("shadow-inset-field");
    expect(tokens).toContain("focus-ring");
    expect(tokens).toContain("focus-visible:shadow-inset-field");
    expect(tokens).not.toContain("h-11");
    expect(tokens).not.toContain("text-base");
    expect(input!.parentElement?.parentElement?.className.split(/\s+/)).toContain("pb-ring");
  });
});
