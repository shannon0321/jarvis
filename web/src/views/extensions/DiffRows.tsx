import { Fragment, memo, useMemo, useRef, type ReactNode } from "react";
import { overlay, type Span, type Spot } from "../../lib/code-review";
import type { DiffRow, Token } from "../../lib/code-view";
import { t } from "../../i18n";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { projectRows, rowSpots } from "./diff-projection";
import type { LinePick, Picker } from "./use-diff-selection";

const ROW_BG: Record<DiffRow["kind"], string> = { add: "bg-diff-add-bg", del: "bg-diff-del-bg", context: "", note: "" };
const GUTTER_BG: Record<DiffRow["kind"], string> = { add: "bg-diff-add-bg", del: "bg-diff-del-bg", context: "bg-surface", note: "bg-surface" };
const WORD_BG: Record<DiffRow["kind"], string> = { add: "bg-diff-add-word", del: "bg-diff-del-word", context: "", note: "" };
const SIGN: Record<DiffRow["kind"], string> = { add: "+", del: "−", context: " ", note: "" };

/** A line's text: its highlighting, the words that changed marked. */
function Pieces({ tokens, text, spans, kind }: { tokens?: Token[] | null; text: string; spans?: Span[]; kind: DiffRow["kind"] }) {
  if (!text) return <> </>;
  const pieces = overlay(tokens, text, spans);
  return (
    <>
      {pieces.map((p, i) =>
        p.changed ? (
          <span key={i} className={cx("rounded-[2px]", WORD_BG[kind], p.cls)}>
            {p.text}
          </span>
        ) : p.cls ? (
          <span key={i} className={p.cls}>
            {p.text}
          </span>
        ) : (
          <Fragment key={i}>{p.text}</Fragment>
        ),
      )}
    </>
  );
}

type Side = Spot["side"];

const inPick = (p: LinePick | null, side: Side, n?: number) => !!p && n !== undefined && p.side === side && n >= (p.start_line ?? p.line) && n <= p.line;

/** A number in the gutter; pressing it picks its line for a comment, dragging over the others picks a range. */
function LineNo({ n, side, kind, width, picker, selectable = true, picked }: { n?: number; side: Side; kind: DiffRow["kind"]; width: string; picker: Picker; selectable?: boolean; picked: boolean }) {
  const pressed = useRef(false);
  const cls = cx("group/ln shrink-0 pr-2 text-right tabular-nums select-none", picked ? "bg-accent-tint text-accent-ink" : cx(GUTTER_BG[kind], "text-ink-3"));
  if (n === undefined) return <span className={cls} style={{ width }} />;
  if (!picker.can || !selectable)
    return (
      <span className={cls} style={{ width }}>
        {n}
      </span>
    );
  return (
    <button
      type="button"
      data-ln={side}
      data-n={n}
      onMouseDown={(e) => {
        if (e.button !== 0) return;
        e.preventDefault();
        pressed.current = true;
        picker.down({ side, line: n }, e.shiftKey);
      }}
      onMouseEnter={() => picker.over({ side, line: n })}
      onClick={(e) => {
        // pressed with the mouse: the mouseup opened the box; with a key (or a screen reader): open it now
        if (pressed.current) return void (pressed.current = false);
        picker.down({ side, line: n }, e.shiftKey);
        picker.up();
      }}
      aria-label={t("extensions-codeviews.comment_on", { n })}
      className={cx(cls, "relative cursor-pointer hover:text-accent-ink focus-ring-inset focus-visible:z-10")}
      style={{ width }}
    >
      <span className="absolute top-1/2 left-1 flex size-4 -translate-y-1/2 items-center justify-center rounded-[4px] bg-accent text-white opacity-0 transition-opacity group-hover/ln:opacity-100">
        <Icon name="plus" size={10} />
      </span>
      {n}
    </button>
  );
}

export const signCls = (k: DiffRow["kind"]) => cx("w-[2ch] shrink-0 text-center select-none", k === "add" ? "text-green" : k === "del" ? "text-red" : "text-ink-3");

/** One row of the one-column view. */
const UnifiedLine = memo(function UnifiedLine({ r, tokens, spans, width, picker, picked, change }: { r: DiffRow; tokens?: Token[] | null; spans?: Span[]; width: string; picker: Picker; picked: boolean; change: boolean }) {
  return (
    <div className={cx("flex", picked ? "bg-accent-tint/60" : ROW_BG[r.kind])} data-change={change ? "" : undefined}>
      <LineNo n={r.old} side="old" kind={r.kind} width={width} picker={picker} selectable={r.kind === "del"} picked={picked && r.kind === "del"} />
      <LineNo n={r.new} side="new" kind={r.kind} width={width} picker={picker} picked={picked && r.kind !== "del"} />
      <span className={signCls(r.kind)}>{SIGN[r.kind]}</span>
      <span className="pr-6 whitespace-pre text-ink">
        <Pieces tokens={tokens} text={r.text} spans={spans} kind={r.kind} />
      </span>
    </div>
  );
});

/** One row of the side by side view: the old line at the start, the new at the end. */
const SplitLine = memo(function SplitLine({ old, nw, tokOld, tokNew, spanOld, spanNew, width, picker, pickedOld, pickedNew, change }: {
  old?: DiffRow; nw?: DiffRow; tokOld?: Token[] | null; tokNew?: Token[] | null; spanOld?: Span[]; spanNew?: Span[]; width: string; picker: Picker; pickedOld: boolean; pickedNew: boolean; change: boolean;
}) {
  const half = (row: DiffRow | undefined, side: Side, picked: boolean, tok?: Token[] | null, spans?: Span[]) => {
    const n = side === "old" ? row?.old : row?.new;
    const kind = row ? row.kind : "context";
    // an unchanged line is commented on as the new one
    const canSide = !!row && (row.kind !== "context" || side === "new");
    return (
      <div className={cx("flex min-w-0", picked ? "bg-accent-tint/60" : row ? ROW_BG[kind] : "bg-hover/60", side === "new" && "border-l border-line")}>
        <LineNo n={n} side={side} kind={kind} width={width} picker={picker} selectable={canSide} picked={picked} />
        <span className={signCls(kind)}>{row ? SIGN[kind] : ""}</span>
        <span className="min-w-0 flex-1 overflow-hidden pr-4 whitespace-pre text-ink">{row && <Pieces tokens={tok} text={row.text} spans={spans} kind={kind} />}</span>
      </div>
    );
  };
  return (
    <div className="grid grid-cols-2" data-change={change ? "" : undefined}>
      {half(old, "old", pickedOld, tokOld, spanOld)}
      {half(nw, "new", pickedNew, tokNew, spanNew)}
    </div>
  );
});

export type LineSyntax = Record<Side, Token[][] | null>;

interface DiffRowsProps {
  rows: readonly DiffRow[];
  split: boolean;
  width: string;
  picker: Picker;
  pick: LinePick | null;
  spans?: ReadonlyMap<number, Span[]>;
  syntax?: LineSyntax;
  annotations?: (spots: Spot[]) => ReactNode;
}

export function DiffRows({ rows, split, width, picker, pick, spans, syntax, annotations }: DiffRowsProps) {
  const projected = useMemo(() => projectRows(rows, split), [rows, split]);
  const tokens = (row: DiffRow, index: number, side: Side) =>
    syntax?.[side]?.[(side === "old" ? row.oldAt : row.newAt) ?? index];

  return projected.map((row, i) => {
    if (row.kind === "note") return <div key={i} className="px-3 text-[11.5px] text-ink-3 italic">{row.text}</div>;
    const notes = annotations?.(rowSpots(row));
    if (row.kind === "unified") {
      const { row: line, index } = row.line;
      const side = line.kind === "del" ? "old" : "new";
      return (
        <Fragment key={i}>
          <UnifiedLine r={line} tokens={tokens(line, index, side)} spans={spans?.get(index)} width={width} picker={picker} picked={inPick(pick, side, line[side])} change={row.change} />
          {notes}
        </Fragment>
      );
    }
    const { old, new: current } = row;
    return (
      <Fragment key={i}>
        <SplitLine
          old={old?.row}
          nw={current?.row}
          tokOld={old && tokens(old.row, old.index, "old")}
          tokNew={current && tokens(current.row, current.index, "new")}
          spanOld={old && spans?.get(old.index)}
          spanNew={current && spans?.get(current.index)}
          width={width}
          picker={picker}
          pickedOld={old?.row.kind !== "context" && inPick(pick, "old", old?.row.old)}
          pickedNew={inPick(pick, "new", current?.row.new)}
          change={row.change}
        />
        {notes}
      </Fragment>
    );
  });
}
