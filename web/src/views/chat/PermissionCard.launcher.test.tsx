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
