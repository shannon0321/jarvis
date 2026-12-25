import type { Terminal as XTerm } from "@xterm/xterm";
import { UnicodeGraphemesAddon } from "@xterm/addon-unicode-graphemes";

/**
 * Configures `term` with Unicode 15 grapheme-cluster cell widths instead of xterm's default Unicode 6 table, so modern
 * emoji and grapheme sequences (ZWJ families, flags, variation selectors) occupy two cells consistently with host
 * terminals. Needs `allowProposedApi`.
 */
export function matchTerminalWidths(term: XTerm) {
  term.loadAddon(new UnicodeGraphemesAddon()); // makes "15-graphemes" the active table itself
}
