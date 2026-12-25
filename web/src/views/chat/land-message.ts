// Search hits, links to an Agent's reply and forwarded originals leave the newest page only when someone asks to open one.
import { t } from "../../i18n";
import { fullItem } from "../../lib/api";
import { leadingContexts } from "../../lib/message-source";
import { insideFold } from "../../lib/transcript-items";
import type { Item } from "../../lib/types";
import { toast } from "../../ui/atoms";
import { openFoldRange } from "./expanded";
import type { Transcript } from "./useTranscript";

const LANDING_WAIT_MS = 5000;
const nextFrame = () => new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));

function deliveredInputId(item: Item): string | undefined {
  if (item.role !== "user" || item.kind !== "text") return undefined;
  const id = item.client_msg_id || item.source?.turn_id;
  if (id) return id;
  for (const { attrs, text } of leadingContexts(item.text ?? "")) {
    if (!/\bkind="message-source"/.test(attrs)) continue;
    try {
      const meta = JSON.parse(text);
      return meta?.author !== "user" && typeof meta?.turn_id === "string" ? meta.turn_id : undefined;
    } catch { return undefined; }
  }
}

interface Landing {
  target: string;
  mid: string;
  sid: string;
  scope: string;
  fromLink: boolean;
  current: () => boolean;
  transcript: () => Transcript;
  seek: (item: string, quiet?: boolean) => Promise<void> | undefined;
  /** Opens the chat around a message that is not loaded; false where the hub cannot. */
  openAround: (item: Item) => Promise<boolean>;
  loadEarlier: (stop: () => boolean) => Promise<unknown>;
}

export async function landMessage({ target: item, mid, sid, scope, fromLink, current, transcript, seek, openAround, loadEarlier }: Landing) {
  if (!current()) return;
  const inputId = item.startsWith("input:") ? item.slice("input:".length) : "";
  const target = () => inputId
    ? transcript().items.find((i) => deliveredInputId(i) === inputId)?.id
    : transcript().items.find((i) => i.id === item)?.id;
  const open = async (quiet = false) => {
    await nextFrame();
    if (current()) await seek(target() ?? item, quiet);
  };
  const holds = () => Boolean(target());
  if (inputId && !holds()) {
    // A send acknowledgement can get to the card before the native transcript reports the input.
    const until = performance.now() + LANDING_WAIT_MS;
    while (current() && !holds() && performance.now() < until) await nextFrame();
    if (!current()) return;
  }
  if (holds()) return open(true);
  if (!inputId) {
    try {
      // Its computer knows its place in the conversation.
      const whole = await fullItem(mid, sid, item);
      if (!current()) return;
      if (await openAround(whole)) return open();
      // A folded one is not on screen. Open the fold that holds it.
      const fold = transcript().items.find((f) => insideFold(whole, f));
      if (fold) {
        openFoldRange(scope, fold.seq, fold.fold!.through_seq);
        await transcript().expandFold(fold);
        return open();
      }
    } catch {
      // It is gone, or its computer cannot be asked. The pages above may have it.
    }
    if (!current()) return;
    if (!transcript().hasMore && fromLink) toast(t("chat-chatview.message_not_found"));
  }
  if (!transcript().hasMore) return;
  // Older pages may already be loading to fill the viewport. Wait, then give the target a bounded search back.
  try {
    for (let page = 0, until = performance.now() + LANDING_WAIT_MS; page < 3 && current() && !holds(); page++) {
      while ((transcript().loading || transcript().loadingEarlier) && performance.now() < until && current()) await nextFrame();
      if (current()) await loadEarlier(() => !current() || holds());
    }
    if (!current()) return;
    if (holds()) await open();
    else toast(t(transcript().hasMore ? "chat-chatview.message_further_up" : "chat-chatview.message_not_found"));
  } catch {
    // the search back failed: nothing more to show than the message not being there
  }
}
