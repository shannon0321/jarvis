import type { Terminal } from "@xterm/xterm";
import { gridRow, plainRow, type CellRow } from "../../../lib/terminal-cells";
import type { ScreenRows } from "./feed-view";

export function terminalScreenElement(terminal: Terminal | null) {
  return terminal?.element?.querySelector<HTMLElement>(".xterm-screen");
}

// xterm 6 exposes cursor coordinates publicly, but keeps DEC mode 25 in its core service.
function cursorIsVisible(terminal: Terminal): boolean {
  if (!("_core" in terminal)) return false;
  const core = terminal._core;
  if (typeof core !== "object" || core === null || !("coreService" in core)) return false;
  const service = core.coreService;
  return typeof service === "object" && service !== null && "isCursorHidden" in service && service.isCursorHidden === false;
}

export function readTerminalScreen(terminal: Terminal): ScreenRows {
  const buffer = terminal.buffer.active;
  const rows: CellRow[] = [];
  for (let y = 0; y < terminal.rows; y++) {
    const line = buffer.getLine(buffer.viewportY + y);
    rows.push(line ? gridRow(terminal.cols, (x) => line.getCell(x)) : { runs: [] });
  }
  const cursor = cursorIsVisible(terminal) ? { row: buffer.cursorY, col: buffer.cursorX } : null;
  // Keep the cursor and rows with a painted background, including under an otherwise empty prompt.
  let end = rows.length;
  while (end > 0 && end - 1 > (cursor?.row ?? -1) && !plainRow(rows[end - 1]) && !rows[end - 1].runs.some((r) => r.style.bg !== undefined)) end--;
  return { rows: rows.slice(0, end), cursor };
}

export function readTerminalLines(terminal: Terminal): string[] {
  const buffer = terminal.buffer.active;
  const lines: string[] = [];
  for (let y = 0; y < terminal.rows; y++) lines.push(buffer.getLine(buffer.viewportY + y)?.translateToString(true) ?? "");
  return lines;
}
