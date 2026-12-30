// The owner's side of a shared chat: their assistant's conversation for it, read as any conversation, with what the owner
// writes there on its way through the outbox. It draws nothing; it reports what the chat's lines show of it.
import { useEffect, useMemo } from "react";
import { taggedSeen } from "../../lib/echo";
import { observeMessageItems } from "../../lib/message-send";
import { outboxKey, outboxMessage, restoreOutbox, settleOutbox, type OutboxEntry } from "../../lib/outbox";
import { presentChat } from "../../lib/chat-lines";
import { getSession, useStore } from "../../lib/store";
import { projectInputs, type LocalInput } from "../../lib/timeline-inputs";
import type { ChatLine } from "../../lib/timeline-types";
import { isOwnMessage } from "../../lib/turn-input";
import { useTranscript, type Transcript } from "../chat/useTranscript";
import { privateBlocks, type Block } from "./timeline";

export interface PrivateChat {
  mid: string;
  sid: string;
  blocks: Block[];
  more: boolean;
  older: () => void;
  expandFold: Transcript["expandFold"];
}

const NO_OUTBOX: OutboxEntry[] = [];
/** The user messages of the newest lines: what a sent message is matched with. */
const seen = (lines: readonly ChatLine[]) => lines.slice(-4).flatMap((line) => line.kind === "segment" && line.seg.user && isOwnMessage(line.seg.user) ? [line.seg.user] : []);

export function PrivateFeed({ mid, sid, report }: { mid: string; sid: string; report: (chat: PrivateChat) => void }) {
  const row = useStore(() => getSession(mid, sid));
  const tr = useTranscript(mid, sid, { rev: row?.rev });
  const outbox = useStore((s) => s.outbox[outboxKey(mid, sid)] ?? NO_OUTBOX);
  const answered = useStore((s) => Object.values(s.answered).filter(({ ix }) => ix.machine_id === mid && ix.session_id === sid));
  const working = row?.state === "working";
  const lines = useMemo(() => {
    const inputs: LocalInput[] = outbox.flatMap((entry) => entry.state === "failed" ? [] : [{ clientMessageID: entry.id, localOrder: entry.at, delivery: entry.state, msg: { ...outboxMessage(entry), ts: new Date(entry.at).toISOString() } }]);
    return presentChat(projectInputs(tr.items, inputs), { live: working, role: "assistant" }).lines;
  }, [tr.items, outbox, working]);
  // a sent message is on its way until the conversation has it
  useEffect(() => {
    if (!tr.authoritative) return;
    restoreOutbox(mid, sid);
    observeMessageItems(mid, sid, tr.items);
    settleOutbox(mid, sid, [...seen(lines), ...taggedSeen(tr.items)]);
  }, [mid, sid, tr.items, tr.authoritative, lines]);
  const chat = useMemo((): PrivateChat => ({
    mid, sid,
    blocks: [
      ...privateBlocks(lines),
      ...outbox.flatMap((entry): Block[] => entry.state === "failed" ? [{ kind: "unsent", id: entry.id, ts: new Date(entry.at).toISOString(), entry }] : []),
      ...answered.map((card): Block => ({ kind: "answered", id: card.ix.id, ts: card.ix.created_at, card })),
    ],
    more: tr.hasMore, older: () => void tr.loadEarlier(), expandFold: tr.expandFold,
  }), [mid, sid, lines, outbox, answered, tr.hasMore, tr.loadEarlier, tr.expandFold]);
  useEffect(() => report(chat), [chat, report]);
  return null;
}
