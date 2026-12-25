// @vitest-environment jsdom
// "Ask Persona" that only writes: the words wait in the main conversation's box (or the box that starts one), the page
// opens there, and nothing is sent.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("./store", () => {
  const state = {
    outbox: {} as Record<string, unknown[]>,
    assistant: null as null | { machine_id: string; main?: string; main_machine_id?: string; conversations: unknown[] },
    features: [] as string[],
  };
  return {
    getState: () => state,
    getSession: () => undefined,
    setOutbox: () => {},
    refreshAssistant: vi.fn(async () => {}),
    isOpen: () => true,
    onHubEvent: () => () => {},
  };
});
vi.mock("./router", () => ({ navigate: vi.fn() }));

import { newMainDraft } from "./assistant-chat";
import { onDraftEvent, storeDraft, storedDraft, type DraftEvent } from "./drafts";
import { chooseManager } from "./manager-choice";
import { prefillPersona } from "./outbox";
import { navigate } from "./router";
import { getState, refreshAssistant } from "./store";

const ASK = "Please find out why the main chat's model isn't working.";
let fetcher: ReturnType<typeof vi.fn>;

beforeEach(() => {
  localStorage.clear();
  fetcher = vi.fn(async () => new Response("{}", { status: 200 }));
  vi.stubGlobal("fetch", fetcher);
  Object.assign(getState(), { assistant: null });
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

describe("prefilling the main conversation", () => {
  it("puts the words in its box and opens it, without sending them", async () => {
    Object.assign(getState(), { assistant: { machine_id: "hub", main: "main1", main_machine_id: "mac", conversations: [] } });
    await prefillPersona(ASK);
    expect(storedDraft("mac/main1")).toBe(ASK);
    expect(navigate).toHaveBeenCalledWith({ name: "persona" });
    expect(fetcher).not.toHaveBeenCalled();
    expect(getState().outbox).toEqual({});
  });

  it("keeps what the box held, puts the words under it, and does not add them twice", async () => {
    Object.assign(getState(), { assistant: { machine_id: "hub", main: "main1", conversations: [] } });
    storeDraft("hub/main1", "half a thought");
    await prefillPersona(ASK);
    await prefillPersona(ASK);
    expect(storedDraft("hub/main1")).toBe(`half a thought\n${ASK}`);
  });

  it("hands the words to the box when it is on screen", async () => {
    Object.assign(getState(), { assistant: { machine_id: "hub", main: "main1", conversations: [] } });
    const events: DraftEvent[] = [];
    const off = onDraftEvent("hub/main1", (e) => events.push(e));
    await prefillPersona(ASK);
    off();
    expect(events).toEqual([{ type: "append", text: ASK }]);
    expect(fetcher).not.toHaveBeenCalled();
  });

  it("with no main conversation yet, waits in the box that starts one", async () => {
    await prefillPersona(ASK);
    expect(refreshAssistant).toHaveBeenCalledTimes(1);
    expect(storedDraft("persona-new")).toBe(ASK);
    expect(navigate).toHaveBeenCalledWith({ name: "persona" });
    expect(fetcher).not.toHaveBeenCalled();
  });

  it("each assistant's box that starts one keeps its own words", async () => {
    chooseManager("b");
    try {
      await prefillPersona(ASK);
      expect(storedDraft(newMainDraft())).toBe(ASK);
    } finally {
      chooseManager(null);
    }
    expect(newMainDraft()).toBe("persona-new");
    expect(storedDraft("persona-new")).toBe("");
  });
});
