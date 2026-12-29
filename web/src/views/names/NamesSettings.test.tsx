// @vitest-environment jsdom
// Settings › Names through the real store and components, on a made-up hub: what is typed, what is sent, what a refusal says, and what a
// colleague reads.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

interface Refusal { status: number; code?: string }
const hub = vi.hoisted(() => ({
  calls: [] as { method: string; path: string; json?: Record<string, unknown> }[],
  owner: {} as Record<string, unknown>,
  name: "Friday",
  unnamed: false,
  look: "persona",
  savedFor: "",
  manager: "assistant",
  rosterPending: false,
  refuse: {} as Record<string, Refusal>,
  held: [] as (() => void)[],
  hold: false,
}));
vi.mock("../../lib/api", async (original) => {
  const real = await original<typeof import("../../lib/api")>();
  return {
    ...real,
    api: async (path: string, init?: { method?: string; json?: Record<string, unknown>; headers?: HeadersInit }) => {
      const method = init?.method ?? "GET";
      hub.calls.push({ method, path, json: init?.json });
      if (hub.hold && method !== "GET") await new Promise<void>((done) => hub.held.push(done));
      const refusal = hub.refuse[`${method} ${path}`];
      if (refusal) throw new real.ApiError(refusal.status, "refused", { code: refusal.code });
      if (path === "/assistant") return { manager: hub.manager, machine_id: "box", conversations: [], owner: { ...hub.owner } };
      if (path === "/assistant/owner") {
        hub.savedFor = new Headers(init?.headers).get(MANAGER_HEADER) ?? "";
        Object.assign(hub.owner, init!.json, init!.json && "name" in init!.json ? { chosen: true } : {});
        return { ...hub.owner };
      }
      if (path === "/managers" && hub.rosterPending) return new Promise(() => {});
      if (path === "/managers") return { default: "assistant", managers: [{ id: "assistant", name: hub.name, online: true, default: true, ...(hub.unnamed && { unnamed: true }) }] };
      if (path === "/managers/assistant") {
        hub.name = String(init!.json!.name);
        hub.unnamed = false;
        return { manager: { id: "assistant", name: hub.name, online: true } };
      }
      if (path === "/looks/current") return { id: (hub.look = String(init!.json!.id)), effective: hub.look };
      if (path === "/looks") return { looks: ["persona", "persona-bob", "persona-cap", "persona-mochi"].map((id) => ({ id, source: "builtin", name: id, app_icon: "persona" })), current: { id: hub.look, effective: hub.look } };
      return {};
    },
  };
});

import { t } from "../../i18n";
import { ApiError, errorText } from "../../lib/api";
import { loadPages } from "../../lib/lazy-page";
import { chooseManager, MANAGER_HEADER, resetManagerChoice } from "../../lib/manager-choice";
import { loadRoster, resetRoster } from "../../lib/managers";
import { patchAssistant, refreshAssistant, reset } from "../../lib/store";
import { choosePersona } from "../assistant/Persona";
import { photoFrom } from "./photo";
import { NamesSettings } from "./NamesSettings";

vi.mock("./photo", () => ({ photoFrom: vi.fn() }));

let host: HTMLDivElement;
let root: Root;
const flush = async () => { for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve(); }); };
async function open() {
  await act(async () => { await refreshAssistant(); if (!hub.rosterPending) await loadRoster(); });
  root = createRoot(host);
  await act(async () => root.render(<NamesSettings />));
  await act(async () => loadPages());
  await flush();
}
const field = (which: "you" | "team" | "assistant") => host.querySelector<HTMLInputElement>(`input[data-name="${which}"]`)!;
const note = (which: "you" | "team" | "assistant") => document.getElementById(field(which).getAttribute("aria-describedby")!)!.textContent;
const save = () => host.querySelector<HTMLButtonElement>('[data-testid="names-save"]')!;
/** The row with Save is folded away until something changes. */
const offered = () => save().closest<HTMLElement>(".grid")!.style.gridTemplateRows === "1fr";
const writes = () => hub.calls.filter((c) => c.method !== "GET").map((c) => [c.method, c.path, c.json]);
async function type(which: "you" | "team" | "assistant", text: string) {
  const input = field(which);
  const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  await act(async () => {
    set.call(input, text);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
const preview = () => [...host.querySelectorAll("[data-as-seen] span.truncate")].map((el) => el.textContent);
const press = async (el: HTMLElement) => { await act(async () => el.click()); await flush(); };

beforeEach(() => {
  localStorage.clear();
  reset();
  resetRoster();
  resetManagerChoice();
  choosePersona("persona");
  Object.assign(hub, { calls: [], manager: "assistant", savedFor: "", rosterPending: false, owner: { name: "Alice", hue: "orange", chosen: true }, name: "Friday", unnamed: false, look: "persona", refuse: {}, held: [], hold: false });
  host = document.createElement("div");
  document.body.append(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("Settings › Names", () => {
  it("shows what is in force, with no Save until something changes", async () => {
    await open();
    expect([field("you").value, field("assistant").value]).toEqual(["Alice", "Friday"]);
    expect(host.querySelector('[data-column="assistant"] [data-photo-file]')).toBeNull();
    expect(offered()).toBe(false);
    await type("you", "Bob");
    expect(offered()).toBe(true);
    expect(save().disabled).toBe(false);
    await type("you", "Alice ");
    // back to what it was: nothing to save
    expect(offered()).toBe(false);
  });

  it("keeps the optional team, only where the manager sends one, and says a refusal under it", async () => {
    await open();
    // a manager from before teams sends none: there is no field
    expect(field("team")).toBeNull();
    await act(async () => root.unmount());
    hub.owner.team = "";
    await open();
    expect([field("team").value, note("team"), offered()]).toEqual(["", t("names.team_hint"), false]);
    await type("team", "x".repeat(41));
    expect([note("team"), save().disabled]).toEqual([t("names.team_long"), true]);
    await type("team", "  Billing ");
    hub.refuse["PUT /assistant/owner"] = { status: 400, code: "bad_team" };
    await press(save());
    expect([note("team"), field("team").value, save().disabled]).toEqual([t("names.bad_team"), "  Billing ", true]);
    hub.refuse = {};
    await type("team", "Billing");
    await press(save());
    expect(writes().at(-1)).toEqual(["PUT", "/assistant/owner", { team: "Billing" }]);
    expect(offered()).toBe(false);
    // "" takes it away
    await type("team", "");
    await press(save());
    expect(writes().at(-1)).toEqual(["PUT", "/assistant/owner", { team: "" }]);
  });

  it("sends only what changed, each part to its own place", async () => {
    await open();
    await type("assistant", "  Kira ");
    await press(host.querySelector<HTMLElement>('[data-look-id="persona-cap"]')!);
    await press(save());
    expect(writes()).toEqual([["PUT", "/looks/current", { id: "persona-cap" }], ["PATCH", "/managers/assistant", { name: "Kira" }]]);
    // the roster read after the rename has it, so there is nothing left to save
    expect(field("assistant").value).toBe("Kira");
    expect(offered()).toBe(false);
  });

  it("says what is wrong while typing, and cannot save it", async () => {
    await open();
    expect(note("assistant")).toBe(t("names.assistant_name_hint"));
    await type("assistant", "");
    expect(note("assistant")).toBe(t("names.empty_assistant"));
    expect(save().disabled).toBe(true);
    await type("assistant", "  PERSONA ");
    expect(note("assistant")).toBe(t("names.reserved_assistant", { name: "PERSONA" }));
    await type("assistant", "Alice");
    expect(note("assistant")).toBe(t("names.same"));
    await type("assistant", "Kira");
    expect(note("assistant")).toBe(t("names.assistant_name_hint"));
    expect(save().disabled).toBe(false);
    expect(writes()).toEqual([]);
  });

  it("repeats the refused name under its field until it is edited, and keeps what was typed", async () => {
    await open();
    hub.refuse["PATCH /managers/assistant"] = { status: 400, code: "reserved_name" };
    await type("assistant", "Kira");
    await press(save());
    expect(note("assistant")).toBe(t("names.reserved_assistant", { name: "Kira" }));
    expect(field("assistant").value).toBe("Kira");
    expect(save().disabled).toBe(true);
    await type("assistant", "Otto");
    expect(note("assistant")).toBe(t("names.assistant_name_hint"));
    expect(save().disabled).toBe(false);
  });

  it("says which part did not save, keeps it, and leaves the parts that went through saved", async () => {
    await open();
    hub.refuse["PUT /assistant/owner"] = { status: 503, code: "assistant_offline" };
    await type("you", "Bob");
    await type("assistant", "Kira");
    await press(save());
    const why = errorText(new ApiError(503, "refused", { code: "assistant_offline" }));
    expect(host.querySelector("[data-save-failures]")!.textContent).toBe(t("names.save_failed_name", { error: why }));
    expect([field("you").value, field("assistant").value]).toEqual(["Bob", "Kira"]);
    delete hub.refuse["PUT /assistant/owner"];
    hub.calls.length = 0;
    await press(save());
    // the assistant was renamed the first time: only the owner's name goes again
    expect(writes()).toEqual([["PUT", "/assistant/owner", { name: "Bob" }]]);
    expect(host.querySelector("[data-save-failures]")).toBeNull();
    expect(offered()).toBe(false);
  });

  it("sends once when Save is pressed again while it is on its way", async () => {
    await open();
    await type("you", "Bob");
    hub.hold = true;
    await act(async () => { save().click(); save().click(); });
    await act(async () => { field("you").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true })); });
    expect(writes()).toEqual([["PUT", "/assistant/owner", { name: "Bob" }]]);
    hub.hold = false;
    await act(async () => hub.held.splice(0).forEach((done) => done()));
    await flush();
    expect(offered()).toBe(false);
  });

  it("saves on Return, but not on the Return that ends a composition", async () => {
    await open();
    await type("you", "王小明");
    const enter = (isComposing: boolean) => act(async () => { field("you").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, isComposing })); });
    await enter(true);
    expect(writes()).toEqual([]);
    await enter(false);
    await flush();
    expect(writes()).toEqual([["PUT", "/assistant/owner", { name: "王小明" }]]);
  });

  it("keeps the last names that worked in the lines a colleague reads, which always say whose the assistant is", async () => {
    await open();
    expect(preview()).toEqual(["Alice", "Friday", t("sidebar.owner_assistant", { person: "Alice" })]);
    await type("you", "Bob");
    await type("assistant", "");
    expect(preview()).toEqual(["Bob", "Friday", t("sidebar.owner_assistant", { person: "Bob" })]);
    await type("assistant", "Kira");
    await type("you", "  ");
    expect(preview()).toEqual(["Bob", "Kira", t("sidebar.owner_assistant", { person: "Bob" })]);
  });

  it("previews, saves, replaces and clears the assistant photo without changing the owner's", async () => {
    const mine = "data:image/jpeg;base64,AQ==";
    Object.assign(hub.owner, { photo: mine, assistant_photo: "" });
    await open();
    const column = host.querySelector('[data-column="assistant"]')!;
    const file = column.querySelector<HTMLInputElement>("[data-photo-file]")!;
    const button = column.querySelector<HTMLButtonElement>('[data-testid="names-assistant-photo"]')!;
    expect(button.textContent).toContain(t("names.use_photo"));
    Object.defineProperty(file, "files", { value: [new File(["picture"], "avatar.jpg")] });
    for (const url of ["data:image/jpeg;base64,Ag==", "data:image/jpeg;base64,Aw=="]) {
      vi.mocked(photoFrom).mockResolvedValueOnce(url);
      await act(async () => { file.dispatchEvent(new Event("change", { bubbles: true })); });
      expect(vi.mocked(photoFrom)).toHaveBeenCalledWith(file.files![0]);
      expect([...host.querySelectorAll<HTMLImageElement>("[data-assistant-photo]")].map((img) => img.src)).toEqual([url, url]);
      expect(column.querySelector('[aria-checked="true"]')).toBeNull();
      expect(button.textContent).toContain(t("names.replace_photo"));
      await press(save());
      expect(writes().at(-1)).toEqual(["PUT", "/assistant/owner", { assistant_photo: url }]);
      expect(offered()).toBe(false);
    }
    await press([...column.querySelectorAll("button")].find((item) => item.textContent === t("names.remove_photo"))!);
    expect(host.querySelector("[data-assistant-photo]")).toBeNull();
    expect(host.querySelector("[data-as-seen] [data-face]")?.getAttribute("data-face")).toBe("persona");
    await press(save());
    expect(hub.owner).toMatchObject({ photo: mine, assistant_photo: "" });
  });

  it("leaves an unchanged avatar to the next profile pushed from another device", async () => {
    Object.assign(hub.owner, { team: "", assistant_photo: "" });
    await open();
    await press(host.querySelector<HTMLElement>('[data-look-id="persona"]')!);
    const photo = "data:image/jpeg;base64,AQ==";
    act(() => patchAssistant({ owner: { name: "Alice", hue: "orange", chosen: true, team: "", assistant_photo: photo } }));
    expect(host.querySelector("[data-as-seen] [data-assistant-photo]")?.getAttribute("src")).toBe(photo);
    await type("team", "Billing");
    await press(save());
    expect(writes()).toEqual([["PUT", "/assistant/owner", { team: "Billing" }]]);
  });

  it("saves to the manager that supplied the profile even before the roster arrives", async () => {
    hub.manager = "m-1";
    hub.rosterPending = true;
    await open();
    await type("you", "Bob");
    await press(save());
    expect(hub.savedFor).toBe("m-1");
    expect(field("you").value).toBe("Bob");
    expect(offered()).toBe(false);
  });

  it("keeps both writes on the original assistant if the user switches during Save", async () => {
    hub.owner.assistant_photo = "data:image/jpeg;base64,AQ==";
    await open();
    await press(host.querySelector<HTMLElement>('[data-look-id="persona-cap"]')!);
    hub.hold = true;
    await press(save());
    act(() => chooseManager("m-2"));
    hub.hold = false;
    await act(async () => hub.held.splice(0).forEach((done) => done()));
    expect(writes().at(-1)).toEqual(["PUT", "/assistant/owner", { assistant_photo: "" }]);
    expect(hub.savedFor).toBe("assistant");
  });

  it("cannot clear a photo by selecting a stand-in while the looks are unavailable", async () => {
    hub.owner.assistant_photo = "data:image/jpeg;base64,AQ==";
    hub.refuse["GET /looks"] = { status: 503 };
    await open();
    await press(host.querySelector<HTMLElement>('[data-look-id="persona"]')!);
    expect(offered()).toBe(false);
    expect(host.querySelector("[data-as-seen] [data-assistant-photo]")).not.toBeNull();
  });

  it("keeps the saved photo if choosing a preset fails and clears it only after the preset sticks", async () => {
    const picture = "data:image/jpeg;base64,BA==";
    hub.owner.assistant_photo = picture;
    await open();
    await press(host.querySelector<HTMLElement>('[data-look-id="persona-cap"]')!);
    expect(host.querySelector('[data-as-seen] [data-face="persona-cap"]')).not.toBeNull();
    hub.refuse["PUT /looks/current"] = { status: 503 };
    await press(save());
    expect(hub.owner.assistant_photo).toBe(picture);
    expect(offered()).toBe(true);
    delete hub.refuse["PUT /looks/current"];
    await press(save());
    expect(hub.look).toBe("persona-cap");
    expect(hub.owner.assistant_photo).toBe("");
    expect(offered()).toBe(false);
  });

  it("shows the butler to colleagues for what is not one of the eight faces, and says so", async () => {
    await open();
    const shown = () => host.querySelector("[data-as-seen] [data-face]")!.getAttribute("data-face");
    expect(shown()).toBe("persona");
    expect(host.querySelector("[data-stand-in]")).toBeNull();
    await press(host.querySelector<HTMLElement>('[data-look-id="persona-bob"]')!);
    expect(shown()).toBe("persona-bob");
    await press(host.querySelector<HTMLElement>('[data-look-id="persona-mochi"]')!);
    expect(shown()).toBe("persona");
    expect(host.querySelector("[data-stand-in]")!.textContent).toBe(t("names.preview_butler"));
    // the large face still shows what the assistant wears here
    expect(host.querySelector('[data-column="assistant"] > svg')).not.toBeNull();
  });

  it("calls them You and Your assistant while neither has a name", async () => {
    Object.assign(hub, { name: "助手", unnamed: true });
    hub.owner.name = "";
    await open();
    expect(preview()).toEqual([t("names.you"), t("names.your_assistant")]);
  });

  it("starts an assistant that was never named with an empty field, which nothing saves by accident", async () => {
    hub.name = "助手";
    hub.unnamed = true;
    await open();
    expect(field("assistant").value).toBe("");
    expect(field("assistant").placeholder).toBe(t("names.assistant_placeholder"));
    // whose it is says it all until there is a name
    expect(preview()).toEqual(["Alice", t("sidebar.owner_assistant", { person: "Alice" })]);
    await type("you", "Bob");
    await press(save());
    expect(writes()).toEqual([["PUT", "/assistant/owner", { name: "Bob" }]]);
  });
});
