// What the page's own header needs to know of the rail beside it: whether it stands, and how to fold it or open it.
import { createContext, useContext } from "react";
import type { SessionStep as AgentRef } from "../../lib/entry";
import type { InteractiveTerminalWait } from "../../lib/interactive-terminals";

/** The Agent whose conversation has the middle of the page. */
export type { AgentRef };

export interface RailControls {
  /** There is a column to show here. */
  shown: boolean;
  /** It stands beside the page; else it is folded, to its strip, or `floating` over it. */
  stands: boolean;
  floating: boolean;
  /** None beside a page that is no Agent's. */
  agent?: AgentRef;
  /** Folds it, or opens it. */
  toggle: () => void;
  /** Has it come over the page. */
  show: () => void;
  /** Opens the window to type into a terminal that waits for the owner. */
  openTerminal: (terminal: InteractiveTerminalWait) => void;
}

export const RailContext = createContext<RailControls>({ shown: false, stands: false, floating: false, toggle: () => {}, show: () => {}, openTerminal: () => {} });
export const useRailControls = () => useContext(RailContext);
