import { createContext } from "react";
import type { AnswerFailure } from "../../lib/card-answer";

/** The card stands in the tray over Main's message box (views/cockpit/DecisionDock.tsx), which says that it waits. What sends its answer: the
 *  `click` on it, where it is the only question; the tray's `foot`, beside others, where a click only chooses; or the `card`'s own buttons. `onChosen`:
 *  its answer is whole, by a choice. */
export const TrayCard = createContext<{ sends: "click" | "foot" | "card"; onChosen?: () => void } | null>(null);

// A compact dock owns the only scroller. In the wide dock a tall card can scroll internally.
export const DockedCard = createContext<"none" | "capped" | "flow">("none");

export const CardPresentation = createContext<{ asked: boolean; sending: string; from: string; about: string; failure?: AnswerFailure }>({ asked: false, sending: "", from: "", about: "" });

/** The pending stack's ear for which of its cards are cut off below its box (PendingCards' "N pending"). */
export const CutReport = createContext<((key: string, cut: boolean) => void) | null>(null);
/** On the stack's first card while cards are cut off below: how many the stack holds ("N pending", 0 for none). */
export const StackCount = createContext(0);
/** On the stack's first card while others wait behind it (PendingCards): folded, where it stands in the run ("2 / 6"),
 *  which opens them all; opened, "Show first only" in the same place, which folds them back. */
export const QueueSlot = createContext<{ position: number; total: number; open: boolean; onToggle: () => void } | null>(null);
