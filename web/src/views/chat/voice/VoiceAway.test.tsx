// @vitest-environment jsdom
// A call outlives the page it was started on: over an Agent's page its bar stays with the way back, and the conversation
// takes it back as it was. It ends only by being ended.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, onTestFinished, vi } from "vitest";

vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../../../i18n";
import { voiceCalls } from "../../../lib/voice/calls";
import type { VoiceAudio, VoiceDeps, VoiceSocket } from "../../../lib/voice/conversation";
import { getState, reset } from "../../../lib/store";
import { useChatVoice } from "../use-chat-voice";
import { VoiceAway } from "./VoiceParts";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const items = { current: [] };
let page: ReturnType<typeof useChatVoice>;
/** What a conversation's page has of a call. `embedded`: the same chat drawn inside another page. */
function Chat({ embedded }: { embedded?: boolean }) {
  page = useChatVoice("m", "main", undefined, { isMain: true, embedded, items });
  return <p data-chat>{page.voiceState}</p>;
}

it("goes on over another page with its bar and the way back, and its conversation takes it back", async () => {
  Object.assign(getState(), { assistant: { machine_id: "m", main: "main", conversations: [] } });
  const stopped = vi.fn(), closed = vi.fn();
  const audio = { start: async () => {}, setInputRate() {}, setMuted() {}, play() {}, clear() {}, cue() {}, levels: () => ({ input: 0, output: 0 }), cancelsEcho: true, stop: stopped } as VoiceAudio;
  const socket = { binaryType: "", readyState: 0, bufferedAmount: 0, onopen: null, onmessage: null, onclose: null, send() {}, close: closed } as VoiceSocket;
  const deps = { socketURL: () => "ws://127.0.0.1/voice", openSocket: () => socket, audio: () => audio, probe: async () => null, resolveModel: async () => ({ ok: true }),
    voice: () => undefined, session: () => undefined, now: () => 0, setTimer: () => 0, clearTimer() {} } as unknown as VoiceDeps;
  const host = document.body.appendChild(document.createElement("div"));
  const root = createRoot(host);
  onTestFinished(() => { act(() => { voiceCalls.end(); root.unmount(); }); host.remove(); reset(); });
  const show = async (node: React.ReactNode) => {
    await act(async () => root.render(<><VoiceAway />{node}</>));
    // Only the committed page change starts loading the away bar.
    await act(async () => { await vi.dynamicImportSettled(); });
  };
  const away = () => host.querySelector("[data-voice-away]");

  await show(<Chat key="main" />);
  await act(async () => { await voiceCalls.start({ ...page.voiceOwner, extensionID: "voice", recent: [], deps }); });
  const call = page.voiceCall;
  expect([page.voiceState, away()]).toEqual(["live", null]);

  await show(<p>An Agent's page</p>);
  expect(away()?.querySelector("[data-testid=voice-bar]")).toBeTruthy();
  expect(away()!.textContent).toContain(t("voice.away", { name: page.personaName }));
  // the same chat inside another page draws no second bar and takes nothing
  await show(<Chat key="inside" embedded />);
  expect([page.voiceState, away() !== null]).toEqual([null, true]);
  expect([stopped.mock.calls.length, closed.mock.calls.length, voiceCalls.current?.over]).toEqual([0, 0, false]);

  history.replaceState(null, "", "/s/m/other");
  act(() => away()!.querySelector("button")!.click());
  expect(location.pathname).toBe("/");
  await show(<Chat key="back" />);
  expect([page.voiceCall === call, page.voiceState, away()]).toEqual([true, "live", null]);

  await show(<p>An Agent's page</p>);
  expect(away()?.querySelector("[data-testid=voice-end]")).toBeTruthy();
  await act(async () => away()!.querySelector<HTMLButtonElement>("[data-testid=voice-end]")!.click());
  expect([away(), voiceCalls.current, stopped.mock.calls.length]).toEqual([null, null, 1]);

  // signed out, nothing is left to draw a call or to end it: it hangs up
  await show(<Chat key="again" />);
  await act(async () => { await voiceCalls.start({ ...page.voiceOwner, extensionID: "voice", recent: [], deps }); });
  await act(async () => root.render(null));
  expect([voiceCalls.current, stopped.mock.calls.length]).toEqual([null, 2]);
});
