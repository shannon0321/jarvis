import { Terminal } from "@xterm/xterm";
import { expect, it } from "vitest";
import { plainRow } from "../../../lib/terminal-cells";
import { readTerminalLines, readTerminalScreen } from "./xterm-buffer";

it("projects xterm rows, painted blanks and DEC cursor visibility", async () => {
  const term = new Terminal({ allowProposedApi: true, cols: 12, rows: 5 });
  const write = (bytes: string) => new Promise<void>((done) => term.write(bytes, done));
  try {
    await write("prompt\x1b[2;1H\x1b[44m \x1b[0m\x1b[4;3H");
    const visible = readTerminalScreen(term);
    expect(visible.cursor).toEqual({ row: 3, col: 2 });
    expect(visible.rows.map(plainRow)).toEqual(["prompt", "", "", ""]);
    expect(visible.rows[1].runs[0].style.bg).toBeDefined();
    expect(readTerminalLines(term)).toEqual(["prompt", " ", "", "", ""]);

    await write("\x1b[?25l");
    const hidden = readTerminalScreen(term);
    expect(hidden.cursor).toBeNull();
    expect(hidden.rows.map(plainRow)).toEqual(["prompt", ""]);
    await write("\x1b[?25h");
    expect(readTerminalScreen(term).cursor).toEqual({ row: 3, col: 2 });
  } finally {
    term.dispose();
  }
});
