// The answers that have just left the tray over the message box, at the end of Main: each send is one receipt, which says that it is on its way
// and then that the hub has it. How it comes here from the tray, and goes back there if it is refused, is carry.ts.
import { useEffect, useRef } from "react";
import { dropEcho, useEchoes, type Echo } from "../../lib/decision-echo";
import { DecisionReceipt } from "../chat/DecisionReceipt";

/** A confirmed one that the hub shows nothing of stands at least this long. After that the next thing Main says takes its place at the end. */
const STANDS_MS = 4000;

/** `tail`: the last thing in the conversation. */
export function DecisionEchoes({ tail }: { tail?: number }) {
  return useEchoes().map((echo) => <OnItsWay key={echo.key} echo={echo} tail={tail} />);
}

function OnItsWay({ echo: { key, decisions, state }, tail }: { echo: Echo; tail?: number }) {
  const confirmed = useRef<{ tail?: number; at: number }>(undefined);
  useEffect(() => {
    if (state !== "sent") return;
    confirmed.current ??= { tail, at: Date.now() };
    if (tail === confirmed.current.tail) return;
    const timer = setTimeout(() => dropEcho(key), Math.max(0, STANDS_MS - (Date.now() - confirmed.current.at)));
    return () => clearTimeout(timer);
  }, [state, tail, key]);
  return <DecisionReceipt decisions={decisions} echo={state} />;
}
