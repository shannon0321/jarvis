// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../../i18n";
import enWiring from "../../../i18n/locales/en/wiring.json";
import zhWiring from "../../../i18n/locales/zh-Hans/wiring.json";
import { prefillPersona } from "../../../lib/outbox";
import type { WiringDryRun } from "../../../lib/types";
import { preflightWiringImport, WIRING_DRY_RUN_MAX_BYTES } from "../../../lib/wiring";
import { ImportDialog } from "./ImportDialog";

vi.mock("../../../lib/wiring", () => ({
  WIRING_DRY_RUN_MAX_BYTES: 8 * 1024,
  preflightWiringImport: vi.fn(),
}));
vi.mock("../../../lib/outbox", () => ({ prefillPersona: vi.fn(async () => {}) }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
const onClose = vi.fn();

beforeEach(() => {
  vi.mocked(preflightWiringImport).mockReset();
  vi.mocked(prefillPersona).mockClear();
  onClose.mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  document.body.querySelectorAll("[role=dialog]").forEach((el) => el.parentElement?.remove());
});

const mount = async (open = true) => {
  await act(async () => root.render(<ImportDialog open={open} onClose={onClose} />));
};
const dialog = () => document.body.querySelector<HTMLElement>('[role="dialog"]')!;
const textarea = () => dialog().querySelector<HTMLTextAreaElement>("textarea")!;
const button = (text: string) => [...dialog().querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === text);
const click = async (el: HTMLElement | undefined) => {
  expect(el).toBeTruthy();
  await act(async () => el!.click());
};
const setText = async (value: string) => {
  await act(async () => {
    const el = textarea();
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
};

describe("ImportDialog", () => {
  it("preflights mcpServers JSON, displays redacted secrets and loopback transport, and hands only sanitized config to Main", async () => {
    const secretEnvValue = "omitted-env-value-never-echo";
    const secretHeaderValue = "Bearer omitted-header-never-echo";
    const rawInput = JSON.stringify({
      mcpServers: {
        "Demo-Local": {
          command: "/usr/bin/demo",
          args: ["--stdio"],
          env: { API_TOKEN: secretEnvValue, REGION: "test" },
        },
        "Demo-Remote": {
          url: "http://127.0.0.1:9999/mcp",
          headers: { Authorization: secretHeaderValue },
        },
      },
    });
    const preflightReply: WiringDryRun = {
      event: "",
      plane: "manager",
      matches: [],
      evaluated: 0,
      invalid: [],
      all_hooks_paused: false,
      unobserved: [],
      executed: false,
      validation: { key: "mcp_sources", valid: true, issues: [] },
      preview: {
        dry_run: true,
        requires_approval: true,
        changes: [
          {
            id: "demolocal",
            after: {
              id: "demolocal",
              transport: "stdio",
              command: ["/usr/bin/demo", "--stdio"],
              env: { REGION: "test" },
              secret_env: ["API_TOKEN"],
              read_only_tools: [],
            },
          },
          {
            id: "demoremote",
            after: {
              id: "demoremote",
              transport: "streamable-http",
              machine_id: "m_desk",
              url: "http://127.0.0.1:9999/mcp",
              secret_headers: ["Authorization"],
              read_only_tools: [],
            },
          },
        ],
        roles_on_discovery: { demolocal: ["main"], demoremote: ["main", "worker"] },
        notices: [
          { path: '$.mcpServers[0].env["API_TOKEN"]', issue: "secret field moved to owner approval; plaintext stripped" },
          { path: '$.mcpServers[1].headers["Authorization"]', issue: "secret field moved to owner approval; plaintext stripped" },
        ],
      },
    };
    vi.mocked(preflightWiringImport).mockResolvedValue(preflightReply);

    await mount();
    expect(button(t("wiring.import_check"))!.disabled).toBe(true);
    await setText(rawInput);
    expect(button(t("wiring.import_check"))!.disabled).toBe(false);

    await click(button(t("wiring.import_check")));
    expect(preflightWiringImport).toHaveBeenCalledWith({ mcp_import: JSON.parse(rawInput) }, expect.any(AbortSignal));

    const preview = dialog().querySelector<HTMLElement>("[data-import-preview]")!;
    expect(preview).toBeTruthy();
    expect(preview.textContent).toContain(t("wiring.import_valid"));
    expect(preview.textContent).toContain(t("wiring.import_secrets_stripped", { count: 2 }));
    expect(preview.textContent).toContain("API_TOKEN");
    expect(preview.textContent).toContain("Authorization");
    expect(preview.textContent).toContain(t("wiring.transport_loopback"));
    expect(preview.textContent).toContain(t("wiring.import_needs_approval"));
    // Plaintext secret values must never appear in the preview DOM.
    expect(preview.textContent).not.toContain(secretEnvValue);
    expect(preview.textContent).not.toContain(secretHeaderValue);

    await click(button(t("wiring.import_send_main")));
    expect(onClose).toHaveBeenCalledOnce();
    expect(prefillPersona).toHaveBeenCalledOnce();
    const sent = vi.mocked(prefillPersona).mock.calls[0][0];
    expect(sent).toContain('"secret_env"');
    expect(sent).toContain('"API_TOKEN"');
    expect(sent).not.toContain(secretEnvValue);
    expect(sent).not.toContain(secretHeaderValue);
  });

  it("auto-detects lego_bundle JSON, shows warnings and parts, and replaces raw mcp_sources with sanitized definitions on handoff", async () => {
    const rawSecret = "tok-bundle-plaintext-secret";
    const bundleInput = {
      mcp_sources: { mcpServers: { demo: { url: "https://demo.example/mcp", headers: { Authorization: rawSecret } } } },
      tool_policy: { version: 1, roles: { main: { lazy: ["source:demo"] } } },
      hooks: { version: 1, hooks: [{ id: "guard-demo", event: "PreToolCall" }] },
    };
    vi.mocked(preflightWiringImport).mockResolvedValue({
      event: "",
      plane: "manager",
      matches: [],
      evaluated: 0,
      invalid: [],
      all_hooks_paused: false,
      unobserved: [],
      executed: false,
      validation: { key: "lego_bundle", valid: true, issues: [] },
      preview: {
        key: "lego_bundle",
        dry_run: true,
        valid: true,
        requires_approval: true,
        mcp_sources: {
          dry_run: true,
          requires_approval: true,
          changes: [
            {
              id: "demo",
              after: { id: "demo", transport: "streamable-http", url: "https://demo.example/mcp", secret_headers: ["Authorization"], read_only_tools: [] },
            },
          ],
          notices: [{ path: '$.mcpServers[0].headers["Authorization"]', issue: "secret field moved to owner approval; plaintext stripped" }],
        },
        tool_policy: { unchanged: false },
        hooks: { key: "hooks", saved: ["guard-demo"], removed: [] },
        warnings: [{ path: "$.tool_policy.roles.main.eager", issue: "1 up-front tool would wait behind persona_call" }],
      },
    });

    await mount();
    await setText(JSON.stringify(bundleInput));
    // Verify Cmd/Ctrl+Enter triggers check from the textarea.
    await act(async () => {
      textarea().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true }));
    });
    expect(preflightWiringImport).toHaveBeenCalledWith({ lego_bundle: bundleInput }, expect.any(AbortSignal));

    const preview = dialog().querySelector<HTMLElement>("[data-import-preview]")!;
    expect(preview.textContent).toContain(t("wiring.import_policy_changed"));
    expect(preview.textContent).toContain(t("wiring.import_hooks_saved", { count: 1 }));
    expect(dialog().querySelector("[data-import-warnings]")!.textContent).toContain(t("wiring.import_warnings", { count: 1 }));
    expect(preview.textContent).not.toContain(rawSecret);

    await click(button(t("wiring.import_send_main")));
    const sent = vi.mocked(prefillPersona).mock.calls[0][0];
    expect(sent).toContain('"tool_policy"');
    expect(sent).toContain('"hooks"');
    expect(sent).toContain('"secret_headers"');
    expect(sent).not.toContain(rawSecret);
  });

  it("renders structured validation issues cleanly and withholds the Send to Main chat action", async () => {
    vi.mocked(preflightWiringImport).mockResolvedValue({
      event: "",
      plane: "manager",
      matches: [],
      evaluated: 0,
      invalid: [],
      all_hooks_paused: false,
      unobserved: [],
      executed: false,
      validation: {
        key: "mcp_sources",
        valid: false,
        issues: [
          { path: "$.mcpServers[0].command", issue: "command must be an absolute path", expected: "absolute path", example: "/usr/bin/demo" },
          { path: "$.mcpServers[1].url", issue: "URL must not carry query credentials" },
        ],
      },
    });

    await mount();
    await setText('{"mcpServers":{"bad":{"command":"demo"}}}');
    await click(button(t("wiring.import_check")));

    const faults = dialog().querySelector<HTMLElement>("[data-import-issues]")!;
    expect(faults).toBeTruthy();
    expect(faults.textContent).toContain(t("wiring.import_invalid", { count: 2 }));
    expect(faults.textContent).toContain("$.mcpServers[0].command");
    expect(faults.textContent).toContain("command must be an absolute path");
    expect(faults.textContent).toContain(t("wiring.import_expected", { expected: "absolute path" }));
    expect(faults.textContent).toContain("/usr/bin/demo");
    expect(button(t("wiring.import_send_main"))).toBeUndefined();
    expect(button(t("wiring.import_check"))).toBeTruthy();

    // Editing text clears the previous fault block cleanly.
    await setText('{"mcpServers":{}}');
    expect(dialog().querySelector("[data-import-issues]")).toBeNull();
  });

  it("blocks invalid JSON locally and enforces the 8 KiB UTF-8 body cap before hitting the server", async () => {
    await mount();
    await setText("not json at all");
    await click(button(t("wiring.import_check")));
    expect(preflightWiringImport).not.toHaveBeenCalled();
    expect(dialog().querySelector("[data-import-error]")!.textContent).toContain(t("wiring.import_parse_error"));

    // Multibyte UTF-8 text: 3000 CJK chars is 9000 UTF-8 bytes (> 8192) despite length < 8192.
    const multibyte = JSON.stringify({ mcpServers: { demo: { command: "/usr/bin/demo", args: ["测".repeat(3000)] } } });
    expect(multibyte.length).toBeLessThan(WIRING_DRY_RUN_MAX_BYTES);
    await setText(multibyte);
    expect(dialog().querySelector("[data-import-oversize]")!.textContent).toContain(t("wiring.import_oversize"));
    expect(button(t("wiring.import_check"))).toBeUndefined();

    // Clicking Ask Main chat on oversize never dumps the raw pasted text into Main.
    await click(button(t("wiring.import_ask_main")));
    expect(preflightWiringImport).not.toHaveBeenCalled();
    expect(prefillPersona).toHaveBeenCalledWith(t("wiring.import_oversize_chat_text"));
    expect(onClose).toHaveBeenCalledOnce();

    // Boundary check: raw text <= 8192 bytes whose {"mcp_import":...} wrapper exceeds 8192 bytes.
    await mount();
    const pad = WIRING_DRY_RUN_MAX_BYTES - '{"mcpServers":{"a":{"url":"https://e.co/","x":""}}}'.length - 2;
    const edgeDoc = `{"mcpServers":{"a":{"url":"https://e.co/","x":"${"a".repeat(pad)}"}}}`;
    expect(new TextEncoder().encode(edgeDoc).length).toBeLessThanOrEqual(WIRING_DRY_RUN_MAX_BYTES);
    expect(new TextEncoder().encode(JSON.stringify({ mcp_import: JSON.parse(edgeDoc) })).length).toBeGreaterThan(WIRING_DRY_RUN_MAX_BYTES);
    await setText(edgeDoc);
    await click(button(t("wiring.import_check")));
    expect(preflightWiringImport).not.toHaveBeenCalled();
    expect(dialog().querySelector("[data-import-oversize]")).toBeTruthy();

    // Bilingual copy sanity check.
    expect(enWiring.import_menu).toBe("Import JSON…");
    expect(zhWiring.import_menu).toBe("导入 JSON…");
    expect(enWiring.reload_source).toBe("Reload");
    expect(zhWiring.reload_source).toBe("重新加载");
    expect(enWiring.connect_source).toBe("Connect in Main chat");
    expect(zhWiring.connect_source).toBe("在主对话接入");
  });
});
