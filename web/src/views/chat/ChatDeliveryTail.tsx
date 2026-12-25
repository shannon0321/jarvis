import { Suspense } from "react";
import { t } from "../../i18n";
import { lazyPage } from "../../lib/lazy-page";
import type { OutboxEntry } from "../../lib/outbox";
import { keptBubble, shownUndelivered } from "../../lib/undelivered";
import { Button, Dialog } from "../../ui/atoms";
import { PageBoundary } from "../PageBoundary";
import { OutboxBubbles } from "./OutboxBubbles";
import { UserBubble } from "./SegmentView";
import type { useChatDelivery } from "./use-chat-delivery";

// A message the assistant keeps after it could not go in is rare: its status line, Retry and Delete load only in
// a conversation that holds one. Until they are in it shows as the owner's bubble alone, so it never blinks out.
const UndeliveredBubble = lazyPage(() => import("./UndeliveredBubbles").then((m) => m.UndeliveredBubble));
export function ChatDeliveryTail({ mid, sid, rest, keptUndelivered, canRetry }: {
  mid: string;
  sid: string;
  rest: OutboxEntry[];
  keptUndelivered: ReturnType<typeof shownUndelivered>;
  canRetry: boolean;
}) {
  const messages = [
    ...rest.map((entry) => ({
      at: entry.at,
      element: <OutboxBubbles key={`outbox:${entry.id}`} mid={mid} sid={sid} entries={[entry]} canRetry={canRetry} />,
    })),
    ...keptUndelivered.map((message) => ({
      at: Date.parse(message.at) || 0,
      element: <PageBoundary key={`undelivered:${message.id}`} page="undelivered">
        <Suspense fallback={<UserBubble msg={keptBubble(message)} mid={mid} sid={sid} sendState={message.state} />}>
          <UndeliveredBubble mid={mid} sid={sid} m={message} />
        </Suspense>
      </PageBoundary>,
    })),
  ];
  return messages.sort((a, b) => a.at - b.at).map(({ element }) => element);
}

export function DraftRefusalDialog({ refusal, onClose, onClear }: {
  refusal: ReturnType<typeof useChatDelivery>["draftRefusal"];
  onClose: () => void;
  onClear: () => void;
}) {
  return (
    <Dialog
      open={Boolean(refusal)}
      onClose={onClose}
      title={t("chat-chatview.draft_title")}
      footer={
        <>
          <Button tone="quiet" onClick={onClose}>{t("chat-chatview.not_now")}</Button>
          {refusal?.clearable !== undefined && <Button tone="primary" onClick={onClear}>{t("chat-chatview.clear_and_send")}</Button>}
        </>
      }
    >
      <p className="text-[13px] leading-relaxed text-ink-2">{t("chat-chatview.draft_detail")}{refusal?.clearable === undefined && t("chat-chatview.draft_multiline")}</p>
      {refusal?.draft && <pre className="mt-2.5 max-h-40 overflow-auto rounded-[8px] bg-inset px-2.5 py-2 font-mono text-[12px] whitespace-pre-wrap text-ink">{refusal.draft}</pre>}
    </Dialog>
  );
}
