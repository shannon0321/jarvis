import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { IMAGE_LIMIT_CODE, parseRetryAPIError } from "../../lib/api-errors";
import { BASE } from "../../lib/base";
import { canResendFailedTurn, compactResendSupport, failedTurnToResend, isImageLimitError } from "../../lib/compact-resend";
import { COMPACT_FEATURE } from "../../lib/compaction";
import { openPickerCommand } from "../../lib/composer-commands";
import { sessionCan, uuid } from "../../lib/format";
import { FALLBACK_UNAVAILABLE, recoveryExhausted } from "../../lib/model-fallback";
import { getSession, hubHas, useStore } from "../../lib/store";
import { openRecap } from "../../lib/chat-lines";
import { isRoundLine, type ChatLine, type Segment } from "../../lib/timeline-types";
import type { Item, Session } from "../../lib/types";
import { usageLimitLabel } from "../../lib/usage-limit";
import { toast, useNow } from "../../ui/atoms";
import { closedRecap, closeRecap, dismissedError, dismissError, ErrorBanner, errorKey } from "./Lines";
import { useAssistantTurnFix } from "./conversation-model";
import type { useChatDelivery } from "./use-chat-delivery";
import type { useChatTurn } from "./use-chat-turn";

type APIErrorLine = Extract<ChatLine, { kind: "apiError" }>;

function isLocalCommandSegment(seg: Segment): boolean {
  if (seg.answer || seg.thoughts > 0 || !seg.user || seg.user.images.length > 0 || (seg.user.files?.length ?? 0) > 0) {
    return false;
  }
  const cmd = seg.user.text.trim();
  if (cmd.startsWith("/")) return seg.steps.every((s) => s.kind === "notice");
  if (cmd.startsWith("!")) return seg.steps.every((s) => s.kind === "notice" || (s.kind === "tool" && s.use.tool_name === "Bash"));
  return false;
}

function normalizeErrorText(text?: string): string {
  const raw = (text ?? "").trim();
  const stripped = raw.startsWith("API Error:") ? raw.slice("API Error:".length)
    : raw.startsWith("API 错误：") ? raw.slice("API 错误：".length) // i18n-ignore: legacy Hub wire text
    : raw;
  return stripped.trim().replace(/\s+/g, " ").toLowerCase();
}

function errorTextMatches(shown: string | undefined, rawError: string): boolean {
  const a = normalizeErrorText(shown);
  const b = normalizeErrorText(rawError);
  if (!a || !b) return false;
  if (a === b) return true;
  return Math.min(a.length, b.length) >= 8 && (a.includes(b) || b.includes(a));
}

/** Whether the chat already displays the current failed turn's error — including before trailing local commands
 *  (/model, /usage, ! cmd) or as a plain-text Claude usage-limit reply. */
function turnErrorAlreadyShown(lines: readonly ChatLine[], rawError: string): boolean {
  for (let i = lines.length - 1; i >= 0; i--) {
    const line = lines[i];
    if (line.kind === "apiError") return true;
    if (line.kind === "compact" || line.kind === "recaps") continue;
    if (line.kind === "notice") {
      if (errorTextMatches(line.item.text, rawError)) return true;
      continue;
    }
    if (line.kind === "segment") {
      if (errorTextMatches(line.seg.answer?.text, rawError)) return true;
      if (line.seg.steps.some((s) => s.kind === "notice" && errorTextMatches(s.item.text, rawError))) return true;
      if (isLocalCommandSegment(line.seg)) continue;
      return false;
    }
    return false;
  }
  return false;
}

/** Stable identity of the last real turn preceding a tail error (never using state_since, which resets on read/restart). */
function turnErrorAnchor(lines: readonly ChatLine[]): string {
  for (let i = lines.length - 1; i >= 0; i--) {
    const line = lines[i];
    if (line.kind === "segment" && !isLocalCommandSegment(line.seg)) return line.id;
    if (isRoundLine(line)) return line.id;
  }
  return "start";
}

function withTurnErrorKind(line: APIErrorLine, kind?: string): APIErrorLine {
  if (kind === "user" && line.info.transient !== false) {
    return { ...line, info: { ...line.info, transient: false } };
  }
  if (kind === "transient" && line.info.transient === undefined) {
    return { ...line, info: { ...line.info, transient: true } };
  }
  return line;
}

type RecoveryOptions = {
  mid: string;
  sid: string;
  session?: Session;
  isMain: boolean;
  lines: ChatLine[];
  items: React.RefObject<Item[]>;
  transcriptItems: Item[];
  historyLoaded?: boolean;
  focusComposer: () => void;
  onEditLastMessage?: () => void;
  turn: Pick<ReturnType<typeof useChatTurn>, "state" | "working">;
  delivery: Pick<ReturnType<typeof useChatDelivery>, "deliver" | "sendCurrent" | "deliveredPayloads" | "internalCompactIds">;
  composerAccess: { canCompose: boolean; disabled: boolean; stopped: boolean; offline: boolean; blocked: boolean };
  outgoing: number;
};

export function useChatRecovery({ mid, sid, session, isMain, lines, items, transcriptItems, historyLoaded = true, focusComposer,
  onEditLastMessage, turn: { state, working }, delivery: { deliver, sendCurrent, deliveredPayloads, internalCompactIds },
  composerAccess: { canCompose, disabled: composerDisabled, stopped: stoppedLine, offline, blocked }, outgoing }: RecoveryOptions) {
  const draftKey = `${mid}/${sid}`;
  const lastLine = lines.at(-1);
  const linesNow = useRef(lines);
  linesNow.current = lines;
  // the hub's word on the last turn's model error, for its card (5.2 turn_error_code)
  const turnFix = useAssistantTurnFix(session, isMain);
  // A subscription usage limit: its error card says when it resumes. The clock drops the wait once the grace is past.
  useNow(30_000, session?.turn_error_kind === "usage_limit");
  const limitLine = session ? usageLimitLabel(session) : undefined;
  // "Retry" on the error banner: sends "continue" alone, not what is in the box. Whether it went:
  // deliver can refuse without leaving a bubble (the setup gate, a row that cannot send, a refused launcher switch)
  const retry = useCallback(() => deliver({ text: t("chat-chatview.continue_text"), images: [] }, uuid()), [deliver]);
  // When the first history page has loaded and the transcript does not already show this failed turn's error
  // (e.g. a Codex UnretriedError before rollout flush or an early start failure), surface session.turn_error through
  // the same ErrorBanner keyed stably on the last real turn until the transcript notice lands.
  const sessionTailError = useMemo((): APIErrorLine | undefined => {
    if (!historyLoaded) return undefined;
    const raw = session?.turn_error?.trim();
    if (!raw || session?.turn_error_kind === "no_output" || session?.turn_error_kind === "stopped") return undefined;
    if (turnErrorAlreadyShown(lines, raw)) return undefined;
    const parsed = parseRetryAPIError(raw);
    if (!parsed) return undefined;
    const id = `turn-error:${turnErrorAnchor(lines)}`;
    return withTurnErrorKind({
      kind: "apiError",
      id,
      item: { id, seq: 0, role: "system", kind: "notice", text: raw, ts: session?.state_since },
      info: parsed,
      count: 1,
    }, session?.turn_error_kind);
  }, [historyLoaded, lines, session?.turn_error, session?.turn_error_kind, session?.state_since]);
  const landedTailError = useMemo(
    () => (lastLine?.kind === "apiError" ? withTurnErrorKind(lastLine, session?.turn_error_kind) : undefined),
    [lastLine, session?.turn_error_kind],
  );
  const tailError = landedTailError ?? sessionTailError;
  // a turn that failed on the refusal fallback's missing model: "Continue" would send it to the same model; the
  // main conversation's setup gate would only open its missing step, as it does for every send while it holds (`deliver`)
  const canRetry =
    Boolean(tailError) && state !== "working" && !outgoing && sessionCan(session, "send") &&
    session?.turn_error_code !== FALLBACK_UNAVAILABLE && session?.turn_error_code !== "compaction_sealed" &&
    session?.turn_error_code !== IMAGE_LIMIT_CODE &&
    session?.turn_error_kind !== "unrecoverable" && !blocked;
  // An exhausted recovery chain: the last error card names the cause and reset time, and Retry stays offered
  // even for a safeguards-class error the parser calls non-transient. The marker is session-level, so only the last
  // API error line carries it; whether Retry is enabled at all still follows canRetry (idle and able to send).
  const exhausted = tailError ? recoveryExhausted(session) : null;
  // The model error the chat stopped on (cindy's ErrorBanner, #5313): its last line, over the composer with Retry and ✕,
  // and left out of the chat meanwhile. Not once it is dismissed (remembered in this browser), Retry was pressed on it
  // (gone at once, before "continue" reaches the transcript), something is on its way or being worked on, or the host's
  // failure note already says why the turn stopped; then, and once anything comes after it, it is a card in the chat.
  const errorChat = `${BASE}/${mid}/${sid}`;
  const [errorClosed, setErrorClosed] = useState(() => dismissedError(errorChat));
  const [errorRetried, setErrorRetried] = useState<string>();
  // When the fallback banner was dismissed and the real transcript notice later lands for the same turn, carry
  // dismissal over so the dismissed banner never comes back.
  const landedFallbackKey = useMemo(
    () => (landedTailError && landedTailError.count === 1 ? `turn-error:${turnErrorAnchor(lines.slice(0, -1))}#1` : undefined),
    [landedTailError, lines],
  );
  useEffect(() => {
    if (!landedTailError || !landedFallbackKey || errorClosed !== landedFallbackKey) return;
    const canonical = errorKey(landedTailError);
    dismissError(errorChat, canonical);
    setErrorClosed(canonical);
  }, [errorChat, errorClosed, landedFallbackKey, landedTailError]);
  const isDismissed = Boolean(
    tailError && (errorKey(tailError) === errorClosed || (landedFallbackKey !== undefined && errorClosed === landedFallbackKey)),
  );
  const tailKey = tailError ? `${errorChat}|${errorKey(tailError)}` : "";
  const bannerError =
    tailError && !working && canCompose && !stoppedLine && !isDismissed && tailKey !== errorRetried ? tailError : undefined;

  // gone at once; a retry that did not go brings it back, as nothing else on the page could retry then
  const retryError = () => {
    const key = tailKey;
    if (key) setErrorRetried(key);
    focusComposer();
    return retry().then((went) => {
      if (!went && key) setErrorRetried((k) => (k === key ? undefined : k));
      return went;
    });
  };
  const dismissBanner = () => {
    if (!tailError) return;
    dismissError(errorChat, errorKey(tailError));
    setErrorClosed(errorKey(tailError));
    focusComposer();
  };
  // A new banner is brought into view in the box over the composer, which scrolls from its top when what is in it is
  // taller than the dock may be (a short phone, the main conversation's setup card and action bar above it): the chat no
  // longer shows the error. Once per error, so a reader scrolling that box is left alone; the chat itself never moves.
  const dockAbove = useRef<HTMLDivElement>(null);
  const bannerKey = bannerError ? errorKey(bannerError) : "";
  useLayoutEffect(() => {
    const box = dockAbove.current;
    const el = bannerKey ? box?.querySelector("[data-error-banner]") : null;
    if (!box || !el) return;
    const b = box.getBoundingClientRect();
    const r = el.getBoundingClientRect();
    const up = r.top - b.top;
    const down = r.bottom - b.bottom;
    if (up < 0) box.scrollTop += up;
    else if (down > 0) box.scrollTop += Math.min(down, up);
  }, [bannerKey]);
  const limitOn = limitLine ? (sessionTailError?.id ?? lines.findLast((line) => line.kind === "apiError")?.id) : undefined;
  const compactResendCtl = useRef<AbortController | null>(null);
  const [compactingToResend, setCompactingToResend] = useState(false);
  const itemsListeners = useRef(new Set<() => void>());
  useEffect(() => {
    itemsListeners.current.forEach((fn) => fn());
  }, [transcriptItems]);
  const cancelCompactResend = useCallback(() => {
    if (!compactResendCtl.current) return;
    compactResendCtl.current.abort();
    compactResendCtl.current = null;
    setCompactingToResend(false);
  }, []);
  useLayoutEffect(() => () => compactResendCtl.current?.abort(), []);
  const hubSupportsAssistantCompact = useStore((s) => hubHas(s.features, COMPACT_FEATURE));
  const compactResend = compactResendSupport(session, {
    assistant: isMain,
    hubSupportsAssistantCompact,
    blocked,
    offline,
    composerDisabled,
    working,
    outgoing: outgoing > 0,
    stopped: Boolean(stoppedLine),
  });
  const isBannerImageLimit = Boolean(bannerError && isImageLimitError(bannerError.info.code, session?.turn_error_code));
  const failedTurnCandidate = useMemo(
    () =>
      isBannerImageLimit && bannerError
        ? failedTurnToResend(lines, bannerError.id, {
            internalCompactIds: internalCompactIds.current,
            captured: deliveredPayloads.current,
          })
        : null,
    [isBannerImageLimit, bannerError, lines],
  );
  const canOfferCompactResend = Boolean(
    isBannerImageLimit && compactResend.supported && canResendFailedTurn(failedTurnCandidate),
  );
  const compactAndResend = useCallback(async () => {
    if (!bannerError || !session || !compactResend.supported || !compactResend.mode || compactResendCtl.current) return;
    const candidate = failedTurnToResend(linesNow.current, bannerError.id, {
      internalCompactIds: internalCompactIds.current,
      captured: deliveredPayloads.current,
    });
    if (!canResendFailedTurn(candidate)) return;
    const key = tailKey;
    const ctl = new AbortController();
    compactResendCtl.current = ctl;
    setCompactingToResend(true);
    try {
      const recovery = await import("../../lib/compact-recovery").catch((error) => {
        if (!ctl.signal.aborted) toast(errorText(error), "error");
      });
      if (!recovery || ctl.signal.aborted) return;
      const { resolveFailedTurnPayload, snapshotTerminalCompaction, waitForAssistantCompaction, watchTerminalCompaction } = recovery;
      const resolved = await resolveFailedTurnPayload(candidate, mid, sid, undefined, ctl.signal);
      if (ctl.signal.aborted) return;
      if (!resolved.ok) {
        toast(t("chat-lines.compact_resend_unrecoverable"), "error");
        return;
      }
      if (compactResend.mode === "assistant") {
        const before = getSession(mid, sid)?.compaction;
        try {
          await recovery.compactAssistant(mid, sid);
        } catch (e) {
          if (!ctl.signal.aborted) toast(t("assistant-assistantchat.compact_start_failed", { error: errorText(e) }), "error");
          return;
        }
        const outcome = await waitForAssistantCompaction(mid, sid, before, ctl.signal);
        if (ctl.signal.aborted || outcome !== "done") return;
      } else {
        const compactId = uuid();
        internalCompactIds.current.add(compactId);
        const snapshot = snapshotTerminalCompaction(items.current, compactId);
        const watcher = watchTerminalCompaction(
          mid,
          sid,
          snapshot,
          () => items.current,
          (fn) => {
            itemsListeners.current.add(fn);
            return () => itemsListeners.current.delete(fn);
          },
          ctl.signal,
        );
        const sent = await deliver({ text: "/compact", images: [] }, compactId);
        if (!sent || ctl.signal.aborted) {
          watcher.cancel();
          return;
        }
        watcher.markDelivered();
        const outcome = await watcher.promise;
        if (ctl.signal.aborted || outcome !== "done") return;
      }
      // Local composer picker commands (/model, /permissions) open their picker without marking errorRetried or posting.
      if (openPickerCommand(draftKey, resolved.payload.text, resolved.payload.images.length)) {
        focusComposer();
        return;
      }
      if (key) setErrorRetried(key);
      focusComposer();
      const went = await sendCurrent(resolved.payload);
      if (!went && key && !ctl.signal.aborted) setErrorRetried((k) => (k === key ? undefined : k));
    } finally {
      if (compactResendCtl.current === ctl && !ctl.signal.aborted) {
        compactResendCtl.current = null;
        setCompactingToResend(false);
      }
    }
  }, [bannerError, session, compactResend.supported, compactResend.mode, tailKey, mid, sid, draftKey, deliver, focusComposer, sendCurrent, deliveredPayloads, internalCompactIds, items]);
  const banner = bannerError && (
    <ErrorBanner
      key={errorKey(bannerError)}
      line={bannerError}
      isMain={isMain}
      limit={bannerError.id === limitOn ? limitLine : undefined}
      launcher={session?.launcher}
      exhausted={exhausted}
      fix={turnFix}
      turnErrorCode={session?.turn_error_code}
      onRetry={canRetry ? () => void retryError() : undefined}
      onEditLastMessage={onEditLastMessage}
      onCompactAndResend={canOfferCompactResend ? () => void compactAndResend() : undefined}
      compactingToResend={compactingToResend || Boolean((isMain || session?.assistant) && session?.compaction?.state === "running")}
      onDismiss={dismissBanner}
    />
  );

  return { banner, bannerError, dockAbove, limitOn, limitLine, exhausted, turnFix, cancelCompactResend };
}

/** The newest "while you were away" recap stays open until dismissed or the owner starts typing. */
export function useChatRecap(mid: string, sid: string, isMain: boolean, lines: ChatLine[]) {
  const lastLine = lines.at(-1);
  const recapKey = `${mid}/${sid}`;
  const [recapClosed, setRecapClosed] = useState(() => closedRecap(recapKey));
  const newestRecap = !isMain && lastLine?.kind === "recaps" ? lastLine.items[lastLine.items.length - 1] : undefined;
  const pendingRecap = newestRecap && recapClosed !== newestRecap.id ? newestRecap : undefined;
  const open = useMemo(() => openRecap(lines, pendingRecap), [lines, pendingRecap]);
  const dismissRecap = () => {
    if (!pendingRecap) return;
    closeRecap(recapKey, pendingRecap.id);
    setRecapClosed(pendingRecap.id);
  };
  return { open, onClose: dismissRecap, onDockInput: pendingRecap ? dismissRecap : undefined };
}
