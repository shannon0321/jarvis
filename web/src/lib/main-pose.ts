// How the assistant's look stands (ui/butler): what Main is doing, in one of a look's five states. The head of the left column and the
// assistant's own page ask here, so both show him alike.
import { useEffect, useRef } from "react";
import { connPhase } from "./connection";
import { isMainSession } from "./conversation-role";
import { stateOf } from "./format";
import { opens } from "./live-text";
import { useShownManager } from "./manager-choice";
import { managerOf, useRoster } from "./managers";
import { useMissionPart } from "./mission-store";
import type { PersonaState } from "./persona";
import { notify, state, subscribe, useStore, type State } from "./store-state";
import type { Item, Session } from "./types";

const mainOf = (assistant: State["assistant"]) => assistant?.conversations.find((c) => isMainSession(assistant, c.session_id));

/** Whether Main's turn has called a tool. The look thinks until the first call and works from there to the turn's end: most calls are over
 *  within a second and a row comes once in one or two, so a row that tells of no call is no sign that Main only thinks again. */
let called = false;
/** Main's row as `called` last heard of it. */
let row: Session | undefined;

function atWork(main: Session | undefined): "idle" | "thinking" | "working" {
  const runs = main !== undefined && stateOf(main) === "working";
  if (main !== row) {
    const phase = main?.facets?.turn_phase;
    const calls = phase === "executing" || Boolean(main?.activity?.trim());
    // a turn that only begins has called none, though its row can still name the call the one before was stopped in
    const begins = phase === "starting" || phase === "submitting";
    called = runs && !begins && (calls || (called && main.session_id === row?.session_id));
    row = main;
  }
  if (!runs) return "idle";
  return called ? "working" : "thinking";
}
// followed whatever is drawn: a column unfolded in the middle of a turn knows what the rows before said
subscribe(() => void atWork(mainOf(state.assistant)));

/** Main's open chat has every call at once, however short. `items`: what it holds while a turn of Main's runs, else nothing. */
export function useShownTurn(items: readonly Item[] | undefined) {
  const opening = useRef<string>(undefined);
  useEffect(() => {
    if (!items) return;
    const from = items.findLastIndex(opens);
    const input = items[from]?.id;
    const another = opening.current !== undefined && opening.current !== input;
    opening.current = input;
    const calls = items.slice(from + 1).some((it) => it.kind === "tool_use" || Boolean(it.fold?.tools)) || (called && !another);
    if (calls === called) return;
    called = calls;
    notify();
  }, [items]);
}

/** Out of reach goes before everything, and what waits for the owner before what Main does. */
export function useMainPose(): PersonaState {
  const record = managerOf(useRoster(), useShownManager());
  const away = Boolean(record && !record.online && !record.installing);
  const needs = useMissionPart((mission) => mission.needs.length > 0);
  return useStore((s) => {
    const phase = connPhase(s.conn, s.link);
    if (away || phase === "unreachable" || phase === "paused" || phase === "no_network") return "offline";
    return needs ? "needs_you" : atWork(mainOf(s.assistant));
  });
}
