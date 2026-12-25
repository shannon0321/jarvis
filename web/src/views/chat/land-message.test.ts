// Opening a chat at one message: straight there when its computer knows the place, page by page where the hub cannot.
import { beforeEach, expect, it, vi } from "vitest";
import type { Item } from "../../lib/types";

const { fullItem, toast } = vi.hoisted(() => ({ fullItem: vi.fn(), toast: vi.fn() }));
vi.mock("../../lib/api", async (original) => ({ ...await original<typeof import("../../lib/api")>(), fullItem }));
vi.mock("../../ui/atoms", async (original) => ({ ...await original<typeof import("../../ui/atoms")>(), toast }));
import { t } from "../../i18n";
import { ApiError } from "../../lib/api";
import { landMessage } from "./land-message";
import type { Transcript } from "./useTranscript";

const say = (id: string, seq: number): Item => ({ id, seq, role: "assistant", kind: "text", text: id });
let items: Item[];
let hasMore: boolean;
const seek = vi.fn(async () => {});
const openAround = vi.fn<(item: Item) => Promise<boolean>>();
const loadEarlier = vi.fn<(stop: () => boolean) => Promise<unknown>>();
const expandFold = vi.fn(async () => true);

const land = (target: string, patch: { fromLink?: boolean; current?: () => boolean } = {}) => landMessage({
  target, mid: "box", sid: "agent-1", scope: "box/agent-1:", fromLink: true, current: () => true, seek, openAround, loadEarlier,
  transcript: () => ({ items, hasMore, loading: false, loadingEarlier: false, expandFold }) as unknown as Transcript, ...patch,
});

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal("requestAnimationFrame", (run: FrameRequestCallback) => { run(0); return 0; });
  items = [say("near", 900)];
  hasMore = true;
  fullItem.mockImplementation(async (_mid: string, _sid: string, id: string) => say(id, 40));
  openAround.mockResolvedValue(true);
});

it("shows a message that is loaded without asking anyone", async () => {
  await land("near");
  expect(seek).toHaveBeenCalledExactlyOnceWith("near", true);
  expect(fullItem).not.toHaveBeenCalled();
});

it("opens the chat around one far up in one step, and reads no page on the way", async () => {
  openAround.mockImplementation(async (item) => { items = [item]; return true; });
  await land("far");
  expect(openAround).toHaveBeenCalledExactlyOnceWith(say("far", 40));
  expect(seek).toHaveBeenCalledExactlyOnceWith("far", false);
  expect(loadEarlier).not.toHaveBeenCalled();
});

it.each([["the hub cannot open a window", () => openAround.mockResolvedValue(false)], ["the place is not known", () => fullItem.mockRejectedValue(new ApiError(404, "not found", {}))]])("pages back to it when %s", async (_, arrange) => {
  arrange();
  loadEarlier.mockImplementation(async () => { items = [say("far", 40), ...items]; });
  await land("far");
  expect(loadEarlier).toHaveBeenCalledOnce();
  expect(seek).toHaveBeenCalledExactlyOnceWith("far", false);
  expect(toast).not.toHaveBeenCalled();
});

it("opens the fold that holds it", async () => {
  hasMore = false;
  openAround.mockResolvedValue(false);
  items = [{ id: "fold", seq: 30, role: "assistant", kind: "fold", fold: { items: 20, tools: 10, thoughts: 0, errors: 0, tool_names: [], through_seq: 50 } } as unknown as Item, ...items];
  await land("inside");
  expect(expandFold).toHaveBeenCalledOnce();
  expect(seek).toHaveBeenCalledExactlyOnceWith("inside", false);
});

it("says so when a link's message is gone, and nothing when a forward's is", async () => {
  hasMore = false;
  fullItem.mockRejectedValue(new ApiError(502, "no item gone", {}));
  await land("gone", { fromLink: false });
  expect(toast).not.toHaveBeenCalled();
  await land("gone");
  expect(toast).toHaveBeenCalledExactlyOnceWith(t("chat-chatview.message_not_found"));
  expect(seek).not.toHaveBeenCalled();
});

it.each([[true, "message_further_up"], [false, "message_not_found"]])("says how far it looked: with older pages left (%s), %s", async (left, words) => {
  fullItem.mockRejectedValue(new ApiError(502, "no item gone", {}));
  loadEarlier.mockImplementation(async () => { hasMore = left; });
  await land("gone");
  expect(toast).toHaveBeenCalledExactlyOnceWith(t(`chat-chatview.${words}`));
});

it("stops when the reader went elsewhere meanwhile", async () => {
  let here = true;
  fullItem.mockImplementation(async (_mid: string, _sid: string, id: string) => { here = false; return say(id, 40); });
  await land("far", { current: () => here });
  expect(openAround).not.toHaveBeenCalled();
  expect(seek).not.toHaveBeenCalled();
});
