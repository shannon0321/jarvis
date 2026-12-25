import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { isCardActionText } from "../../lib/card-action-input";
import { echoed, taggedSeen } from "../../lib/echo";
import { observeMessageItems, settleMessageEcho, useMessageFeedback } from "../../lib/message-send";
import { acknowledgeLaunch } from "../../lib/new-agent";
import { forgetOutgoing, outboxKey, outboxMessage, registerOutboxRecheck, restoreOutbox, SENT_GRACE_MS, settleOutbox, type OutboxEntry } from "../../lib/outbox";
import { getState, listenSession, useStore } from "../../lib/store";
import type { Segment } from "../../lib/timeline-types";
import { parseUserText } from "../../lib/turn-input";
import { type UserMessage } from "../../lib/timeline-types";
import { pendingID, type LocalInput } from "../../lib/timeline-inputs";
import type { AgentState, Item, LiveAnchor } from "../../lib/types";
import type { Outgoing } from "./Composer";
import type { Transcript } from "./useTranscript";

export interface Pending {
  /** The client_msg_id it went with. */
  id: string;
  msg: UserMessage;
  afterSeq?: number;
  logicalInputSeq?: number;
  at: number;
  acceptedAt?: number;
  /** Synthetic card/action send: wakes the turn without drawing a right-aligned user bubble. */
  silent?: boolean;
  /** Its POST has not been answered yet (it may be behind earlier ones): the bubble does not time out. */
  posting?: boolean;
}
const NO_OUTBOX: OutboxEntry[] = [];

function pendingMessage(id: string, out: Outgoing): UserMessage {
  return {
    id: pendingID(id),
    ...parseUserText(out.text),
    images: out.images.map((image, i) => ({ id: `pending:${id}#${i}`, seq: 0, role: "user", kind: "image", image })),
  };
}

export function useChatMessages(mid: string, sid: string, tail: { current: Item[] }) {
  const [pending, setPending] = useState<Pending[]>(() => {
    const launch = Object.values(getState().launches).find((l) => l.phase === "ready" && l.machineId === mid && l.session?.session_id === sid);
    const out = launch?.outgoing;
    if (!launch || !out || (!out.text && !out.images.length)) return [];
    const id = launch.messageId;
    const acceptedAt = Date.now();
    return [{ id, afterSeq: 0, at: launch.promptSentAt ?? acceptedAt, acceptedAt, msg: pendingMessage(id, out) }];
  });
  const outbox = useStore((s) => s.outbox[outboxKey(mid, sid)] ?? NO_OUTBOX);
  const sendFeedback = useMessageFeedback(mid, sid);
  const { inputs, failures } = useMemo(() => {
    const inputs: LocalInput[] = [];
    const failures: OutboxEntry[] = [];
    for (const p of pending) {
      if (p.silent) continue;
      inputs.push({ clientMessageID: p.id, localOrder: p.at, afterSeq: p.afterSeq, logicalInputSeq: p.logicalInputSeq,
        delivery: p.acceptedAt === undefined ? "sending" : "sent", msg: { ...p.msg, ts: new Date(p.at).toISOString() } });
    }
    for (const e of outbox) {
      if (e.state === "failed") failures.push(e);
      else if (!isCardActionText(e.text) && !pending.some((p) => p.id === e.id)) {
        inputs.push({ clientMessageID: e.id, localOrder: e.at,
          delivery: e.state, msg: { ...outboxMessage(e), ts: new Date(e.at).toISOString() } });
      }
    }
    return { inputs, failures };
  }, [pending, outbox]);
  const outgoing = pending.length + outbox.length - failures.length;

  useEffect(() => {
    const anchor = (position?: Pick<LiveAnchor, "inputSeq" | "clientMessageID">) => {
      if (!position?.clientMessageID || position.inputSeq === undefined) return;
      setPending((list) => {
        const entry = list.find((p) => p.id === position.clientMessageID);
        if (!entry || entry.logicalInputSeq === position.inputSeq) return list;
        return list.map((p) => p === entry ? { ...p, logicalInputSeq: position.inputSeq } : p);
      });
    };
    return listenSession(mid, sid, {
      turn: (started, _turn, input) => { if (started) anchor(input); },
      delta: (_text, input) => anchor(input),
    });
  }, [mid, sid]);

  const add = useCallback((id: string, at: number, out: Outgoing) => {
    const last = tail.current.at(-1);
    const message: Pending = {
      afterSeq: last?.fold?.through_seq ?? last?.seq ?? 0,
      id, at, posting: true, silent: isCardActionText(out.text),
      msg: pendingMessage(id, out),
    };
    setPending((messages) => {
      const existing = messages.find((entry) => entry.id === id);
      if (existing) return messages;
      // An earlier outstanding send owns the current tail until this input starts.
      return [...messages, messages.length ? { ...message, afterSeq: undefined } : message];
    });
  }, [tail]);
  const accept = useCallback((id: string, acceptedAt: number) => {
    setPending((messages) => messages.map((entry) => entry.id === id ? { ...entry, posting: false, acceptedAt } : entry));
  }, []);
  const retire = useCallback((id: string) => {
    setPending((messages) => messages.filter((entry) => entry.id !== id));
  }, []);
  return { pending, outbox, outgoing, inputs, failures, sendFeedback, add, accept, retire, setPending };
}

export function useChatMessageReconciliation(mid: string, sid: string, tr: Pick<Transcript, "reload" | "authoritative" | "items">, segs: Segment[],
  { pending, outbox, setPending }: Pick<ReturnType<typeof useChatMessages>, "pending" | "outbox" | "setPending">,
  state: AgentState | "unknown", refusedNoRow: boolean) {
  const recheckTranscript = useCallback(() => tr.reload(), [tr.reload]);
  useEffect(() => registerOutboxRecheck(mid, sid, recheckTranscript), [mid, sid, recheckTranscript]);
  // a sent message stays as a "sending" bubble until the transcript has it (lib/echo.ts): an item the hub tied to it
  // (any kind, a notice too), or else a latest user message with its words; one that answered one answers no other
  const claimed = useRef(new Set<string>());
  useEffect(() => {
    // Restore only against a verified window of the addressed conversation.
    if (!tr.authoritative || refusedNoRow) return;
    restoreOutbox(mid, sid, pending.map((p) => p.id));
    observeMessageItems(mid, sid, tr.items);
    const users = [...segs.slice(-4).flatMap((seg) => (seg.user && !seg.user.injected ? [seg.user] : [])), ...taggedSeen(tr.items)];
    users.forEach((user) => acknowledgeLaunch(mid, sid, user));
    settleOutbox(mid, sid, users);
    if (!pending.length) return;
    const shown = echoed(pending, users, (p) => ({ id: p.id, text: p.msg.text, images: p.msg.images, at: p.at }), claimed.current);
    if (!shown.size) return;
    const drop = new Set<string>();
    for (const { id } of shown) {
      drop.add(id);
      forgetOutgoing(outboxKey(mid, sid), id);
      settleMessageEcho(mid, sid, id);
    }
    setPending((ps) => ps.filter((p) => !drop.has(p.id)));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mid, sid, segs, tr.items, tr.authoritative, refusedNoRow]);

  // A quiet transcript must not leave accepted bubbles forever. Reloads use the same stored deadline; local
  // composer bubbles retain their existing grace while the agent works. Never expire a POST still in flight.
  useEffect(() => {
    if (!tr.authoritative) return;
    const expiring = state === "working" ? [] : pending.filter((p) => !p.posting);
    const deadlines = [...expiring, ...outbox.filter((e) => e.state === "sent")].map((e) => (e.acceptedAt ?? e.at) + SENT_GRACE_MS);
    if (!deadlines.length) return;
    const timer = setTimeout(() => {
      settleOutbox(mid, sid, []);
      const expired = new Set(expiring.filter((p) => Date.now() - (p.acceptedAt ?? p.at) >= SENT_GRACE_MS).map((p) => p.id));
      for (const id of expired) forgetOutgoing(outboxKey(mid, sid), id);
      if (expired.size) setPending((ps) => ps.filter((p) => !expired.has(p.id)));
    }, Math.max(0, deadlines.reduce((first, at) => Math.min(first, at)) - Date.now()));
    return () => clearTimeout(timer);
  }, [mid, sid, pending, outbox, state, tr.authoritative]);
}
