// The pill over the page once the socket has dropped (after the app's ConnectionTitle): which phase ("No network" /
// "Connecting…" / "Hub is updating…" / "Can't reach the hub, retrying…"), or why when the page could tell (a timeout, an
// expired sign-in, a failed real-time connection), with "Reconnect now" beside it; on a click the details (why, the next
// try, since when) with the same button. The page that never reached the hub has its own empty state (App.tsx Offline).
import { useEffect, useRef, useState } from "react";
import { t } from "../i18n";
import { BREATHING, connFacts, connPhase, phaseExplanation, phaseTitle, phaseTone, type ConnLink, type ConnPhase } from "../lib/connection";
import { reconnectNow, useStore } from "../lib/store";
import type { Conn } from "../lib/store";
import { Button, cx, EASE, useNow } from "../ui/atoms";
import { RefreshMark } from "../ui/icons/IconTurn";
import { useEscapeClose } from "../ui/overlay";

/** The dot's color and whether it breathes: still trying vs given up for now. */
function Dot({ phase }: { phase: ConnPhase }) {
  const tone = phaseTone(phase);
  return <span aria-hidden className={cx("size-1.5 shrink-0 rounded-full", tone.color)} style={tone.breathing ? BREATHING : undefined} />;
}

/** "Reconnect now": tries at once and shows that it is trying for a moment (the socket answers within that, or the next
 *  try's line says when); pressed again meanwhile it does nothing, so taps do not stack attempts. Only a reload gets back
 *  from an expired sign-in, so there it is "Reload page". */
function useReconnect(cause: ConnLink["cause"]): [trying: boolean, reconnect: () => void, label: string] {
  const [trying, setTrying] = useState(false);
  useEffect(() => {
    if (!trying) return;
    const id = setTimeout(() => setTrying(false), 900);
    return () => clearTimeout(id);
  }, [trying]);
  if (cause === "signin") return [false, () => location.reload(), t("lib-connection.reload")];
  return [trying, () => { setTrying(true); reconnectNow(); }, t("lib-connection.retry_now")];
}

function connNoticeTone(phase: ConnPhase): "info" | "attention" | "danger" {
  return phase === "unreachable" || phase === "paused" ? "danger" : phase === "online" ? "info" : "attention";
}

export function ConnectionPill() {
  const conn = useStore((s) => s.conn);
  const link = useStore((s) => s.link);
  const phase = connPhase(conn, link);
  const noticeTone = connNoticeTone(phase);
  const [open, setOpen] = useState(false);
  const [trying, reconnect, action] = useReconnect(link.cause);
  const ref = useRef<HTMLDivElement>(null);

  useEscapeClose(open, () => setOpen(false));
  useEffect(() => {
    if (!open) return;
    const down = (e: PointerEvent) => {
      if (!ref.current?.contains(e.target as Node)) setOpen(false);
    };
    addEventListener("pointerdown", down, true);
    return () => {
      removeEventListener("pointerdown", down, true);
    };
  }, [open]);

  const title = phaseTitle(phase, link.cause);
  return (
    <div ref={ref} data-notice-tone={noticeTone} className="pointer-events-auto relative flex max-w-full flex-col items-center">
      <div className="flex max-w-full items-center rounded-full bg-tooltip-bg text-label whitespace-nowrap text-tooltip-fg">
        <button
          type="button"
          onClick={() => setOpen((o) => !o)}
          aria-haspopup="dialog"
          aria-expanded={open}
          aria-label={t("lib-connection.show_details", { state: title })}
          data-connection-pill
          className="flex min-w-0 items-center gap-2 rounded-full px-3 py-1.5 transition-[opacity,transform] duration-150 hover:opacity-90 active:scale-[0.97]"
        >
          <Dot phase={phase} />
          <span aria-live="polite" className="truncate">{title}</span>
        </button>
        {phase !== "online" && (
          <>
            <span aria-hidden className="h-3.5 w-px shrink-0 bg-tooltip-fg/25" />
            <button
              type="button"
              onClick={reconnect}
              disabled={trying}
              aria-busy={trying || undefined}
              data-connection-reconnect
              className="touch-hit flex shrink-0 items-center gap-1.5 rounded-full px-3 py-1.5 font-medium transition-[opacity,transform] duration-150 enabled:hover:opacity-90 enabled:active:scale-[0.97] disabled:opacity-60"
            >
              <RefreshMark busy={trying} size={12} />
              {action}
            </button>
          </>
        )}
      </div>
      {open && <ConnectionDetails conn={conn} link={link} />}
    </div>
  );
}

/** Why the pill says what it says, the next try and since when, and "Reconnect now". `now` fixed: tests and screenshots. */
export function ConnectionDetails({ conn, link, now: fixed }: { conn: Conn; link: ConnLink; now?: number }) {
  const tick = useNow(1000, fixed === undefined);
  const now = fixed ?? tick;
  const phase = connPhase(conn, link);
  const facts = connFacts(phase, link, now);
  const title = phaseTitle(phase, link.cause);
  const [trying, reconnect, action] = useReconnect(link.cause);
  return (
    <div
      role="dialog"
      aria-label={title}
      data-connection-details
      data-notice-tone={connNoticeTone(phase)}
      className="absolute top-full z-20 mt-2 w-[300px] max-w-[calc(100vw-32px)] rounded-card border border-line bg-surface p-4 text-left shadow-overlay"
      style={{ animation: `pop-in 160ms ${EASE} both`, transformOrigin: "top center" }}
    >
      <div className="flex flex-col gap-3">
        <div className="flex items-center gap-2">
          <Dot phase={phase} />
          <span className="min-w-0 truncate text-meta font-medium text-ink">{title}</span>
        </div>
        <p className="text-label leading-relaxed text-ink-2">{phaseExplanation(phase, link.cause)}</p>
        {facts.length > 0 && (
          <ul className="flex flex-col gap-1 text-submeta text-ink-3 tabular-nums">
            {facts.map((f) => <li key={f}>{f}</li>)}
          </ul>
        )}
        {phase !== "online" && (
          <Button tone="primary" icon="retry" busy={trying} onClick={reconnect} className="w-full">
            {action}
          </Button>
        )}
      </div>
    </div>
  );
}
