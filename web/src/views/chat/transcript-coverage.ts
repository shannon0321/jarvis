interface Span {
  from: number;
  through: number;
}

/** Track continuous sequence coverage separately from item identity and the opaque upsert cursor. */
export function transcriptCoverage() {
  let covered = 0;
  let blocked = false;
  let gaps: Span[] = [];
  let continuation: number | undefined;
  function advance(from: number, through: number) {
    if (through <= covered) return;
    if (from > covered) {
      gaps.push({ from, through });
      return;
    }
    covered = through;
    if (!gaps.length) return;
    gaps.sort((a, b) => a.from - b.from);
    gaps = gaps.filter((span) => {
      if (span.from > covered) return true;
      covered = Math.max(covered, span.through);
      return false;
    });
  }
  return {
    cursor: () => covered,
    blocked: () => blocked,
    block() { blocked = true; },
    incomplete: () => blocked || gaps.length > 0 || continuation !== undefined,
    observe(from: number, through: number, more: boolean, confirmsEnd = false) {
      if (blocked) return;
      if (more && through >= covered) continuation = Math.max(through, continuation ?? 0);
      else if (continuation !== undefined && (through > continuation || confirmsEnd && through === continuation)) continuation = undefined;
      advance(from, through);
    },
    snapshot(through: number) {
      blocked = false;
      advance(0, through);
      if (continuation !== undefined && covered >= continuation) continuation = undefined;
    },
    clear() {
      blocked = false;
      covered = 0;
      gaps = [];
      continuation = undefined;
    },
  };
}
