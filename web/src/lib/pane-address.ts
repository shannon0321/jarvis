// What tells a pane's address from a session id.

/** A terminal id as the address carries it ("pane:w1:p2" holds colons: encoded). */
export function isPaneAddress(id: string): boolean {
  return id.startsWith("pane:");
}
