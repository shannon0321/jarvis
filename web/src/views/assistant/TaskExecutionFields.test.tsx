// @vitest-environment jsdom
import { selectOptions } from "../../test-support/select";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TaskExecutionFields } from "./TaskExecutionFields";
import { blankTask, type Task } from "../../lib/routines";
import { getState } from "../../lib/store";
import { chooseManager, MANAGER_HEADER, resetManagerChoice, setRosterDefault } from "../../lib/manager-choice";
import { t } from "../../i18n";
import { isolateBlock } from "../../test-support/shared-suite";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("catalog", () => {
  isolateBlock();

  let host: HTMLDivElement, root: Root;

  const pending: { path: string; resolve: (response: Response) => void }[] = [];

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status });

  const flush = async () => { for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); }); };

  beforeEach(() => {
    resetManagerChoice(); setRosterDefault("assistant");
    pending.length = 0;
    Object.assign(getState(), { machines: [{ id: "first", name: "First", online: true }, { id: "second", name: "Second", online: true }] });
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input);
      if (path.includes("/purposes/assistant")) return json({ purpose: { machine_id: "first", effective: { provider: "launcher.first" } } });
      if (path.includes("/launchers")) return json({ launchers: [{ name: "first", agent: "claude" }, { name: "second", agent: "codex" }, { name: "third", agent: "codex" }] });
      if (path.includes("/models")) return new Promise<Response>((resolve) => pending.push({ path, resolve }));
      throw new Error(`unexpected request ${path}`);
    }));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  });

  afterEach(async () => { await act(async () => root.unmount()); host.remove(); resetManagerChoice(); vi.unstubAllGlobals(); });

  it.each(["computer", "launcher"])("does not expose another %s's catalog during loading, failure, or a late response", async (kind) => {
    let draft: Task = { ...blankTask(), id: "job", execution_machine_id: "first", launcher: "first" };
    const changed = vi.fn();
    const render = async () => { await act(async () => root.render(<TaskExecutionFields draft={draft} disabled={false} onChange={changed} />)); await flush(); };
    const picker = () => host.querySelector<HTMLButtonElement>('button[aria-expanded]:not([role=combobox])')!;
    const options = () => [...host.querySelectorAll('[role="option"]')].map((el) => el.textContent);
    const reply = async (index: number, model: string) => { await act(async () => pending[index].resolve(json({ agent: "codex", supports_start_effort: true, models: [{ id: model, name: model, efforts: ["high"] }] }))); await flush(); };
    await render();
    await act(async () => { const details = host.querySelector("details")!; details.open = true; details.dispatchEvent(new Event("toggle")); });
    await flush();
    await reply(0, "first-model");
    await act(async () => picker().click());
    expect(options()).toContain("first-model");

    draft = kind === "computer" ? { ...draft, execution_machine_id: "second" } : { ...draft, launcher: "second" };
    await render();
    expect(pending).toHaveLength(2);
    expect(picker().closest("fieldset")?.disabled).toBe(true);
    expect(options()).not.toContain("first-model");
    draft = { ...draft, launcher: "third" };
    await render();
    expect(pending).toHaveLength(3);
    // A transport that ignores cancellation must not publish a former context's successful response.
    if (kind === "computer") {
      await reply(1, "stale-model");
      expect(picker().closest("fieldset")?.disabled).toBe(true);
      expect(options()).not.toContain("stale-model");
    }
    await act(async () => pending[2].resolve(json({ error: "Current catalog unavailable" }, 503)));
    await flush();
    if (kind === "launcher") await reply(1, "stale-model");
    await act(async () => picker().click());
    expect(options()).not.toContain("first-model");
    expect(options()).not.toContain("stale-model");
    expect(host.textContent).toContain("Current catalog unavailable");
    expect(changed).not.toHaveBeenCalled();
    // A failed model read must not disable the saved-launcher inheritance recovery control.
    const agent = [...host.querySelectorAll("label")].find((el) => el.textContent?.startsWith(t("assistant-taskeditor.execution_agent")))!.querySelector<HTMLButtonElement>("[role=combobox]")!;
    expect(agent.disabled).toBe(false);
    expect(selectOptions(agent)[0].value).toBe("");
  });

  it("previews the selected computer's inherited provider and its own model defaults", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input);
      if (path.includes("/purposes/assistant")) return json({ purpose: { machine_id: "first", effective: { provider: "launcher.main-local", model: "main-only", effort: "max" } } });
      if (path.includes("/launchers")) return json({ launchers: [{ name: "remote-agent", agent: "codex" }], default: { provider: "remote-agent" } });
      if (path.includes("/models")) {
        expect(path).toContain("launcher.remote-agent");
        expect(path).toContain("machine=second");
        return json({ agent: "codex", supports_start_effort: true, models: [{ id: "remote-default", default: true, efforts: ["low"], default_effort: "low" }] });
      }
      throw new Error(`unexpected request ${path}`);
    }));
    await act(async () => root.render(<TaskExecutionFields draft={{ ...blankTask(), execution_machine_id: "second" }} disabled={false} onChange={() => {}} />));
    await flush();
    const details = host.querySelector("details")!;
    expect(details.querySelector("summary")!.textContent).toContain("remote-agent · codex");
    expect(details.querySelector("summary")!.textContent).not.toContain("main-only");
    await act(async () => { details.open = true; details.dispatchEvent(new Event("toggle")); });
    await flush();
    expect(details.querySelector("summary")!.textContent).toContain("remote-agent · codex · remote-default · low");
  });

  it("uses a folded saved alias's advertised default effort without changing the choice", async () => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input);
      if (path.includes("/purposes/assistant")) return json({ purpose: { machine_id: "first", effective: { provider: "launcher.first" } } });
      if (path.includes("/launchers")) return json({ launchers: [{ name: "second", agent: "codex" }] });
      if (path.includes("/models")) return json({ agent: "codex", supports_start_effort: true, models: [{ id: "test-model", aliases: ["test-alias"], efforts: ["low"], default_effort: "low" }] });
      throw new Error(`unexpected request ${path}`);
    }));
    const changed = vi.fn();
    const draft = { ...blankTask(), execution_machine_id: "first", launcher: "second", model: "test-alias" };
    await act(async () => root.render(<TaskExecutionFields draft={draft} disabled={false} onChange={changed} />));
    await flush();
    const details = host.querySelector("details")!;
    await act(async () => { details.open = true; details.dispatchEvent(new Event("toggle")); });
    await flush();
    expect(details.querySelector("summary")!.textContent).toContain("second · codex · test-alias · low");
    const effort = [...host.querySelectorAll("label")].find((el) => el.textContent?.startsWith(t("settings-modelconfiguration.effort")))!.querySelector<HTMLButtonElement>("[role=combobox]")!;
    expect(selectOptions(effort).map((option) => option.value)).toEqual(["", "low"]);
    expect(selectOptions(effort)[0].textContent).toContain("low");
    expect(changed).not.toHaveBeenCalled();
  });

  it.each([true, false])("keeps a saved level that the model does not list, chosen and marked (list read: %s)", async (listed) => {
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input);
      if (path.includes("/purposes/assistant")) return json({ purpose: { machine_id: "first", effective: { provider: "launcher.first" } } });
      if (path.includes("/launchers")) return json({ launchers: [{ name: "second", agent: "codex" }] });
      if (path.includes("/models")) return listed ? json({ agent: "codex", supports_start_effort: true, models: [{ id: "test-model", default: true, efforts: ["low"] }] }) : json({ error: "away" }, 503);
      throw new Error(`unexpected request ${path}`);
    }));
    const changed = vi.fn();
    await act(async () => root.render(<TaskExecutionFields draft={{ ...blankTask(), execution_machine_id: "first", launcher: "second", effort: "ultra" }} disabled={false} onChange={changed} />));
    await flush();
    const details = host.querySelector("details")!;
    await act(async () => { details.open = true; details.dispatchEvent(new Event("toggle")); });
    await flush();
    const effort = [...host.querySelectorAll("label")].find((el) => el.textContent?.startsWith(t("settings-modelconfiguration.effort")))!.querySelector<HTMLButtonElement>("[role=combobox]")!;
    expect(effort.value).toBe("ultra");
    expect(effort.textContent).toBe(listed ? t("lib-launcher-models.effort_not_offered", { effort: "ultra" }) : "ultra");
    expect(changed).not.toHaveBeenCalled();
  });
});

describe("manager", () => {
  isolateBlock();

  type Read = { path: string; manager: string | null; resolve: (response: Response) => void };

  let host: HTMLDivElement, root: Root;

  const reads: Read[] = [];

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status });

  const flush = async () => { for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); }); };

  const purpose = (model: string) => ({ purpose: { machine_id: "box", effective: { provider: "launcher.shared", model } } });

  const launchers = { launchers: [{ name: "shared", agent: "codex" }], default: null };

  const models = (model: string) => ({ agent: "codex", models: [{ id: model, name: model }] });

  const reply = async (read: Read, body: unknown, status = 200) => { await act(async () => read.resolve(json(body, status))); await flush(); };

  const read = (manager: string, kind: string) => {
    const found = reads.find((r) => r.manager === manager && r.path.includes(kind));
    expect(found, `${manager} ${kind}`).toBeTruthy();
    return found!;
  };

  const render = async () => {
    await act(async () => root.render(<TaskExecutionFields draft={blankTask()} disabled={false} onChange={() => {}} />));
    await act(async () => { const el = host.querySelector("details")!; el.open = true; el.dispatchEvent(new Event("toggle")); });
    await flush();
  };

  beforeEach(() => {
    reads.length = 0;
    resetManagerChoice();
    Object.assign(getState(), { machines: [
      { id: "box", name: "First computer", manager: "first", online: true },
      { id: "box", name: "Second computer", manager: "second", online: true },
    ] });
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input).endsWith("/assistant") && !String(input).includes("/purposes/")) return Promise.resolve(json({}));
      return new Promise<Response>((resolve) => {
        reads.push({ path: String(input), manager: new Headers(init?.headers).get(MANAGER_HEADER), resolve });
      });
    }));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount()); host.remove(); resetManagerChoice(); vi.unstubAllGlobals();
  });

  it("waits for a known default and refreshes its inherited computer when that default changes", async () => {
    await render();
    expect(reads).toEqual([]);
    await act(async () => setRosterDefault("first")); await flush();
    await reply(read("first", "/purposes/assistant"), purpose("first-model"));
    await reply(read("first", "/launchers?"), launchers);
    await reply(read("first", "/models?"), models("first-model"));
    expect(host.querySelector("summary")!.textContent).toContain("first-model");
    await act(async () => setRosterDefault("second")); await flush();
    expect(host.textContent).not.toContain("first-model");
    expect(host.textContent).not.toContain("First computer");
    await reply(read("second", "/purposes/assistant"), { purpose: null });
    expect(reads.filter((r) => r.manager === "second").map((r) => r.path)).toEqual([read("second", "/purposes/assistant").path]);
    expect(host.textContent).not.toContain("first-model");
  });

  it.each(["/purposes/assistant", "/launchers?", "/models?"])("retires a late %s response when another assistant is selected", async (held) => {
    chooseManager("first");
    await render();
    const firstPurpose = read("first", "/purposes/assistant");
    if (held !== "/purposes/assistant") await reply(firstPurpose, purpose("first-model"));
    if (held === "/models?") await reply(read("first", "/launchers?"), launchers);
    const stale = read("first", held);
    await act(async () => chooseManager("second")); await flush();
    expect(host.textContent).not.toContain("first-model");
    expect(host.textContent).not.toContain("First computer");
    await reply(read("second", "/purposes/assistant"), purpose("second-model"));
    await reply(read("second", "/launchers?"), launchers);
    const picker = () => host.querySelector<HTMLButtonElement>("button[aria-expanded]:not([role=combobox])")!;
    expect(picker().closest("fieldset")?.disabled).toBe(true);
    // The old transport deliberately ignores AbortSignal, including after the current read fails.
    await reply(read("second", "/models?"), { error: "Second catalog unavailable" }, 503);
    await reply(stale, held === "/purposes/assistant" ? purpose("stale-model") : held === "/launchers?" ? {
      launchers: [{ name: "stale-launcher" }], default: { provider: "stale-launcher", model: "stale-model" },
    } : models("stale-model"));
    expect(host.textContent).toContain("Second catalog unavailable");
    expect(host.textContent).toContain("second-model");
    expect(host.textContent).not.toContain("stale-model");
    expect(host.textContent).not.toContain("stale-launcher");
    expect(reads.every((r) => r.manager === "first" || r.manager === "second")).toBe(true);
    for (const r of reads.filter((r) => r.path.includes("/launchers?"))) expect(r.path).toContain("purpose=task");
  });

  it("does not reuse a former assistant's defaults after the current purpose read fails", async () => {
    chooseManager("first"); await render();
    await reply(read("first", "/purposes/assistant"), purpose("first-model"));
    await reply(read("first", "/launchers?"), launchers);
    await reply(read("first", "/models?"), models("first-model"));
    await act(async () => chooseManager("second")); await flush();
    await reply(read("second", "/purposes/assistant"), { error: "Second defaults unavailable" }, 503);
    expect(host.textContent).toContain("Second defaults unavailable");
    expect(host.textContent).not.toContain("first-model");
    expect(reads.filter((r) => r.manager === "second").map((r) => r.path)).toEqual([read("second", "/purposes/assistant").path]);
  });
});
