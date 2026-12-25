import { READ_TIMEOUT_MS } from "../../lib/api";
import { opens, replayedReply, unlandedLive, unlandedThinking } from "../../lib/live-text";
import { isTransparentAnswer } from "../../lib/turn-upcast";
import { pendingID } from "../../lib/timeline-inputs";
import type { Item, LiveAnchor, LiveTextPhase } from "../../lib/types";
import { createTextThrottle } from "../../ui/stream/throttle";
import { createLiveTextSource, type LiveTextSource } from "./live-preview";

type TurnPosition = Pick<LiveAnchor, "turn" | "inputSeq" | "clientMessageID">;

/** Native turn numbers restart when the logical conversation changes segment. */
function compareTranscriptTurns(left: TurnPosition, right: TurnPosition): number {
  if (left.inputSeq !== undefined && right.inputSeq !== undefined && left.inputSeq !== right.inputSeq) {
    return left.inputSeq - right.inputSeq;
  }
  return left.turn - right.turn;
}

export interface LiveStatus {
  /** Only the preview row subscribes to steady text appends. */
  preview: LiveTextSource | null;
  previewInput?: string;
  streamEnded?: boolean;
  foregroundEnded?: boolean;
}

/** Track the active runtime segment against the committed tail of this history. */
export function transcriptLive(
  publish: (change: Partial<LiveStatus>) => void, latest: () => Item[], covered: () => number,
) {
  let source: ReturnType<typeof createLiveTextSource> | null = null;
  let phase: LiveTextPhase | undefined;
  let raw = "";
  let shown = "";
  let handoffTimer: number | undefined;
  let replacing = false;
  let pendingDelta: [string, LiveAnchor?, LiveTextPhase?] | undefined;
  let pendingEnd: [LiveAnchor?] | undefined;
  let finished: TurnPosition | undefined;
  const updateReceipt = () => {
    const input = finished && latest().findLast(opens);
    const foregroundEnded = Boolean(finished && input && (
      finished.clientMessageID && input.client_msg_id
        ? finished.clientMessageID === input.client_msg_id
        : (finished.inputSeq ?? finished.turn) === input.seq));
    publish({ foregroundEnded });
  };
  const finish = (value: TurnPosition | undefined) => {
    finished = value;
    updateReceipt();
  };
  const stagePreview = (text: string) => {
    if (!text && !source || source?.getSnapshot() === text && source.phase === phase) return;
    source = text ? createLiveTextSource(text, phase) : null;
    publish({ preview: source });
  };
  const deltas = createTextThrottle((text) => {
    if (source && text && source.phase === phase) source.publish(text);
    else stagePreview(text);
  });
  let ended = false;
  let newestTurn: TurnPosition | undefined;
  let startedInput: TurnPosition | undefined;
  // A number-only end can refer to an earlier history even if this page never saw its start.
  let historyReplaced = false;
  const advanceTurn = (position: TurnPosition) => {
    if (newestTurn && compareTranscriptTurns(position, newestTurn) <= 0) return;
    newestTurn = position;
    if (finished && compareTranscriptTurns(finished, position) < 0) finish(undefined);
  };
  const resetTurn = () => {
    historyReplaced = true;
    newestTurn = undefined;
    startedInput = undefined;
    finish(undefined);
  };
  const markEnded = (next: boolean) => {
    if (ended === next) return;
    ended = next;
    publish({ streamEnded: next });
  };
  // A row's persisted words and its preview change in the same React commit. Keep the old source readable
  // until then so a subscriber cannot render an empty preview or a truncated prefix against the old rows.
  const commitPreview = (text: string) => {
    deltas.cancel();
    stagePreview(text);
  };
  const matchesInput = (value: TurnPosition & { nativeInputID?: string }, input: Item) => value.inputSeq !== undefined
    ? input.seq === value.inputSeq
    : ((!value.nativeInputID && input.seq === value.turn) ||
      Boolean(value.nativeInputID && input.id.startsWith(value.nativeInputID + "#")) ||
      Boolean(value.clientMessageID && input.client_msg_id === value.clientMessageID));
  const findInput = (value: TurnPosition & { nativeInputID?: string }) => latest().findLastIndex((item) => opens(item) && matchesInput(value, item));
  const positionOf = <T extends TurnPosition & { nativeInputID?: string }>(value: T): T => {
    if (value.inputSeq !== undefined) return value;
    if (value.nativeInputID || value.clientMessageID) {
      const input = latest()[findInput(value)];
      if (input) return { ...value, inputSeq: input.seq };
    }
    if (startedInput?.turn === value.turn && startedInput.inputSeq !== undefined &&
        (!value.clientMessageID || value.clientMessageID === startedInput.clientMessageID)) {
      return { ...value, inputSeq: startedInput.inputSeq };
    }
    return value;
  };
  const exchangeItems = (input: number) => {
    const page = latest();
    const following = page.findIndex((item, index) => index > input && opens(item));
    return page.slice(Math.max(0, input), following < 0 ? undefined : following);
  };
  const reply = (item: Item) => item.role === "assistant" && item.kind === "text" && Boolean(item.text?.trim()) && !isTransparentAnswer(item);
  const staleInput = (value: LiveAnchor, newest: number) => {
    const page = latest();
    if (newest < 0 || matchesInput(value, page[newest])) return false;
    // A follow-up can be saved before the previous reply. Only its own exchange can retire an explicit replay.
    if (value.inputSeq !== undefined) {
      if (value.inputSeq > page[newest].seq) return false;
      const input = findInput(value);
      return input < 0 || exchangeItems(input).some(reply);
    }
    return !value.nativeInputID && value.turn < page[newest].seq || findInput(value) >= 0;
  };
  // An input can land before the final text upsert of the previous exchange.
  let owner: string | undefined;
  let nextDelta: [string, LiveAnchor, LiveTextPhase?] | undefined;
  let nextEnded: LiveAnchor | undefined;
  // The replies its exchange held when the live segment joined it. Once its runtime ended the segment, a reply that is
  // not among them is the segment's own item: it takes over by identity, however the transcript wrote the words (a
  // local file link made a path, a long text cut for the page), which the comparison of words cannot recognise.
  let liveFloor: ReadonlySet<string> | undefined;
  const endLive = () => {
    clearTimeout(handoffTimer);
    handoffTimer = undefined;
    liveFloor = undefined;
    raw = shown = "";
    phase = undefined;
    owner = undefined;
    publish({ previewInput: undefined });
    commitPreview("");
    markEnded(false);
    const queued = nextDelta, closing = nextEnded;
    nextDelta = nextEnded = undefined;
    if (queued) onDelta(...queued);
    if (closing) onDelta("", closing);
  };
  const showLive = (committingItems = false, resumed = false) => {
    const page = latest();
    const newest = page.findLastIndex(opens);
    if (!raw) return;
    const input = owner !== undefined ? page.findIndex((item) => item.id === owner)
      : anchor ? findInput(anchor) : newest;
    const seq = anchor?.inputSeq;
    const client = anchor?.clientMessageID ?? (startedInput?.inputSeq === seq ? startedInput?.clientMessageID : undefined);
    if (anchor && input < 0) {
      if (!client || seq === undefined || owner !== undefined) return;
      publish({ previewInput: pendingID(client) });
    }
    if (anchor && owner === undefined && staleInput(anchor, newest)) return endLive();
    if (!anchor && liveThrough && page[newest]?.seq > liveThrough) return endLive();
    // A legacy snapshot has no input identity. Check for already saved words whenever it would acquire a new owner.
    if (!phase && !anchor && owner === undefined && input > 0 &&
        replayedReply(raw, page.slice(0, input))) return endLive();
    if (input >= 0 && owner === undefined) {
      owner = page[input].id;
      publish({ previewInput: owner });
    }
    const exchange = input < 0 && seq !== undefined
      ? page.filter((item) => item.seq > seq)
      : exchangeItems(input);
    if (!liveFloor) liveFloor = new Set(exchange.filter(reply).map((item) => item.id));
    else if (ended && phase !== "thinking" && exchange.some((item) => reply(item) && !liveFloor!.has(item.id))) return endLive();
    // A message that came in mid-turn ends the exchange before the reply's row does: a new reply below this input that
    // holds exactly the live words is their row all the same (a report while Main answers drew it twice for 45 s).
    // A long one comes cut (full_size): then it holds them when they begin like it and are no longer than it.
    const holds = (item: Item) => item.full_size ? !unlandedLive(raw, [item]) : item.text!.trim() === raw.trim();
    if (anchor && input >= 0 && phase !== "thinking" &&
        page.slice(input + 1).some((item) => reply(item) && !liveFloor!.has(item.id) && holds(item))) return endLive();
    const want = phase === "thinking"
      ? unlandedThinking(raw, exchange)
      : unlandedLive(raw, anchor ? exchange.filter((item) => !isTransparentAnswer(item)) : exchange);
    if (!want && raw) return endLive();
    if (want === shown) return;
    shown = want;
    if (committingItems || resumed) commitPreview(want);
    else deltas.push(want);
  };
  let liveThrough = 0;
  let anchor: LiveAnchor | undefined;
  const onDelta = (text: string, next?: LiveAnchor, nextPhase?: LiveTextPhase) => {
    if (replacing) {
      const buffered = pendingDelta?.[1];
      if (next && buffered) {
        const order = compareTranscriptTurns(next, buffered);
        if (order < 0 || order === 0 && next.rev <= buffered.rev) return;
      }
      if (text) pendingDelta = [text, next, nextPhase];
      pendingEnd = text ? undefined : [next];
      return;
    }
    if (next) next = positionOf(next);
    if (next && nextDelta && compareTranscriptTurns(next, nextDelta[1]) < 0) return;
    const order = next && anchor ? compareTranscriptTurns(next, anchor) : undefined;
    if (next && anchor && order !== undefined && (order < 0 || order === 0 && next.rev <= anchor.rev)) return;
    if (next && order !== 0 && (newestTurn && compareTranscriptTurns(next, newestTurn) < 0 ||
        staleInput(next, latest().findLastIndex(opens)))) return;
    if (!next && text && anchor) return;
    if (next && text) advanceTurn(next);
    if (next && order !== 0 && raw) {
      if (anchor && owner !== undefined) {
        if (text) nextDelta = [text, next, nextPhase];
        else nextEnded = next;
        if (handoffTimer === undefined) {
          markEnded(true);
          commitPreview(shown);
          handoffTimer = window.setTimeout(endLive, READ_TIMEOUT_MS);
          showLive(); // its item may have come first
        }
        return;
      }
      endLive();
    }
    if (next) anchor = next;
    if (!text) {
      if (phase === "thinking") return endLive();
      if (!raw || handoffTimer !== undefined) return;
      // The end marker and saved words travel separately. If a run ended without an item, release its preview.
      markEnded(true);
      commitPreview(shown);
      handoffTimer = window.setTimeout(endLive, READ_TIMEOUT_MS);
      showLive(); // its item may have come first
      return;
    }
    if (raw && phase !== nextPhase) endLive();
    phase = nextPhase;
    clearTimeout(handoffTimer);
    handoffTimer = undefined;
    const resumed = ended;
    if (resumed) liveFloor = undefined; // a new segment after the ended one
    markEnded(false);
    liveThrough = covered();
    raw = text;
    showLive(false, resumed);
  };

  const onTurn = (started: boolean, turn: number, input?: Omit<TurnPosition, "turn">) => {
    if (replacing) return;
    const position = positionOf({ turn, ...input });
    const order = newestTurn ? compareTranscriptTurns(position, newestTurn) : 1;
    if (order < 0) return;
    if (!started && newestTurn?.inputSeq !== undefined && position.inputSeq === undefined &&
        !position.clientMessageID && turn !== newestTurn.turn) return;
    if (started) {
      advanceTurn(position);
      startedInput = position;
      if (raw && !anchor) endLive();
      return;
    }
    // The watch can join between start and end. A number-only end cannot identify an input after a rewrite.
    const start = startedInput && compareTranscriptTurns(startedInput, position) === 0 ? startedInput : undefined;
    const client = input?.clientMessageID;
    if (client && start?.clientMessageID && client !== start.clientMessageID) return;
    if (historyReplaced && (!client || !start && client !== latest().findLast(opens)?.client_msg_id)) return;
    const receipt = { turn, inputSeq: start?.inputSeq ?? position.inputSeq, clientMessageID: start?.clientMessageID ?? client };
    advanceTurn(receipt);
    finish(receipt);
  };

  const clear = () => {
    anchor = undefined;
    nextDelta = nextEnded = undefined;
    endLive();
  };
  return {
    onDelta, onTurn,
    latestChanged() {
      if (finished) updateReceipt();
      showLive(true);
    },
    hasText: () => Boolean(raw),
    beginReplacement() {
      replacing = true;
      pendingDelta = pendingEnd = undefined;
      deltas.cancel();
      resetTurn();
      clearTimeout(handoffTimer);
      handoffTimer = undefined;
    },
    finishReplacement() {
      if (!replacing) resetTurn();
      replacing = false;
      clear();
      if (pendingDelta) onDelta(...pendingDelta);
      if (pendingEnd) onDelta("", ...pendingEnd);
      pendingDelta = pendingEnd = undefined;
    },
    dispose() {
      clearTimeout(handoffTimer);
      deltas.cancel();
    },
  };
}
