// @vitest-environment jsdom
// A line typed into a call that is reconnecting was not said: its words stay in the field until they can be.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";

vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../../../i18n";
import { VoiceConversation, type VoiceDeps } from "../../../lib/voice/conversation";
import { VoiceBar } from "./VoiceBar";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

it("keeps a line typed while the call is not connected, and closes once it went", async () => {
  const call = new VoiceConversation({ mid: "m", sid: "s", extensionID: "voice", recent: [], deps: { now: () => 0, voice: () => "soft" } as unknown as VoiceDeps });
  const said = vi.spyOn(call, "say");
  const host = document.body.appendChild(document.createElement("div"));
  const root = createRoot(host);
  const field = () => document.querySelector<HTMLInputElement>('[data-testid="voice-type-input"]');
  const named = (label: string) => [...document.querySelectorAll<HTMLElement>("button, [role^=menuitem]")].find((b) => b.textContent?.trim() === label || b.getAttribute("aria-label") === label)!;
  await act(async () => root.render(<VoiceBar call={call} session={undefined} cards={[]} label="Persona" persona="Persona" onStopAgent={() => {}} />));
  await act(async () => named(t("voice.more")).click());
  await act(async () => named(t("voice.type_line")).click());
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field()!, "run the tests");
    field()!.dispatchEvent(new Event("input", { bubbles: true }));
  });
  const enter = () => act(async () => { field()!.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true })); });
  await enter();
  expect(said).toHaveReturnedWith(false);
  expect(field()?.value).toBe("run the tests");
  said.mockReturnValue(true);
  await enter();
  await vi.waitFor(() => expect(field()).toBeNull());
  act(() => root.unmount());
  host.remove();
});
