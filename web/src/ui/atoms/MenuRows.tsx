import { useId, useState } from "react";
import { composing } from "../../lib/send-history";
import { STATE_LABEL } from "../../lib/state-labels";
import { cx } from "./cx";
import { Icon } from "../icons";
import { Spinner } from "./Loading";
import { accelLabel, renameCommit, rowLabel, type MenuItem } from "../menu-model";
import { StatePill } from "./StatePill";
import { StatusMark } from "../StatusMark";

export function MenuRow({ item: it, asking, working, refCb, onHover, onChoose }: { item: MenuItem; asking: boolean; working: boolean; refCb: (el: HTMLElement | null) => void; onHover: () => void; onChoose: () => void }) {
  const accel = accelLabel(it);
  const detailId = `${useId()}-detail`;
  const label = rowLabel(it, asking ? it.key : null);
  const detail = asking && it.confirmDetail ? it.confirmDetail : it.detail;
  const hint = !working && it.hint && <span className="max-w-3/4 shrink-0 truncate text-[11px] text-ink-3">{it.hint}</span>;
  const tag = it.tag && <span className="ml-1.5 inline-block rounded-[5px] bg-ai-tint px-1.5 align-[1px] text-[10.5px] leading-[1.5] font-medium whitespace-nowrap text-ai">{it.tag}</span>;
  return (
    <button
      ref={refCb}
      role={it.radio ? "menuitemradio" : "menuitem"}
      type="button"
      title={it.state ? `${it.label} · ${STATE_LABEL[it.state]}` : it.tip}
      disabled={it.disabled}
      aria-haspopup={it.children ? "menu" : undefined}
      aria-keyshortcuts={it.accel}
      aria-checked={it.radio ? Boolean(it.checked) : undefined}
      aria-describedby={detail ? detailId : undefined}
      onMouseEnter={onHover}
      onClick={onChoose}
      className={cx(
        "relative z-10 flex w-full items-center gap-2 rounded-[8px] px-2.5 pointer-coarse:min-h-11 text-left text-[13px] transition-colors disabled:opacity-40",
        it.wrap || detail ? "min-h-8 py-1.5" : "h-8 pointer-coarse:h-auto pointer-coarse:py-1.5",
        it.danger ? "text-red" : "text-ink",
        asking && "bg-red-tint font-medium",
        it.dim && "opacity-55",
      )}
    >
      {it.state && <StatusMark state={it.state} />}
      {it.lead}
      {it.icon && <Icon name={it.icon} size={14} className={it.danger ? "" : "text-ink-3"} />}
      {detail ? (
        // label over its explanation, both wrapping unless the row keeps to one line each: the explanation never pushes the label (or the
        // check) off the row, and has its whole width under a note at the row's end
        <span className="min-w-0 flex-1">
          <span className="flex items-baseline gap-2"><span className={cx("min-w-0 flex-1", it.oneLine ? "truncate" : "break-words")}>{label}{tag}</span>{hint}</span>
          <span id={detailId} className={cx("mt-0.5 block text-submeta leading-snug text-ink-3", it.oneLine ? "truncate" : "break-words whitespace-pre-line")}>{detail}</span>
        </span>
      ) : (
        <span className={cx("min-w-0 flex-1", it.wrap ? "break-all" : it.oneLine ? "truncate" : "truncate pointer-coarse:whitespace-normal pointer-coarse:break-words", it.mono && "font-mono")}>{label}{tag}</span>
      )}
      {it.state && <StatePill state={it.state} dot={false} />}
      {!working && it.waiting && <span data-menu-waiting role="img" aria-label={it.waiting} title={it.waiting} className="size-2 shrink-0 rounded-full bg-amber" />}
      {working ? <Spinner size={12} /> : !detail && hint}
      {it.checked !== undefined && <Icon name="check" size={13} className={cx("shrink-0", it.checked ? "text-ink" : "invisible")} />}
      {accel && !working && <span aria-hidden className={cx("w-3.5 shrink-0 text-center text-[11px] pointer-coarse:hidden", it.danger ? "" : "text-ink-3")}>{accel}</span>}
      {(it.submenu || it.children) && <Icon name="chevron" size={12} className="-rotate-90 text-ink-3" />}
    </button>
  );
}

/** A line to read (#4054): the label wraps at word breaks, the hint (a number, a unit) stays whole at its end. */
export function NoteRow({ item: it, refCb }: { item: MenuItem; refCb: (el: HTMLElement | null) => void }) {
  return (
    <div ref={refCb} data-menu-note className={cx("relative z-10 flex items-baseline gap-2 px-2 py-1.5 leading-relaxed", it.dim ? "text-label text-ink-3" : "text-[12.5px] text-ink")}>
      <span className="min-w-0 flex-1 break-words">{it.label}</span>
      {it.hint && <span className="shrink-0 text-[11px] whitespace-nowrap text-ink-3 tabular-nums">{it.hint}</span>}
    </div>
  );
}

/** A row that is an input: Enter commits a changed, non-empty name, Esc (or Enter on the same name) puts the row back. */
export function RenameRow({ label, rename, busy, onCommit, onCancel, refCb }: {
  label: string;
  rename: NonNullable<MenuItem["rename"]>;
  busy: boolean;
  onCommit: (name: string) => void;
  onCancel: () => void;
  refCb: (el: HTMLElement | null) => void;
}) {
  const [text, setText] = useState(rename.value);
  const hintId = useId();
  // what is wrong with it as typed (rename.validate), said under the input; Enter waits for a good one
  const problem = text.trim() ? (rename.validate?.(text) ?? "") : "";
  const below = problem || (rename.validate ? rename.hint : "");
  const input = (
    <input
      autoFocus
      value={text}
      disabled={busy}
      aria-label={label.replace(/…$/, "")}
      aria-invalid={problem ? true : undefined}
      aria-describedby={below ? hintId : undefined}
      placeholder={rename.placeholder}
      spellCheck={rename.validate ? false : undefined}
      autoComplete={rename.validate ? "off" : undefined}
      onChange={(e) => setText(e.target.value)}
      onFocus={(e) => e.currentTarget.select()}
      onKeyDown={(e) => {
        if (composing(e.nativeEvent)) return;
        if (e.key === "Enter") {
          e.preventDefault();
          e.stopPropagation();
          if (problem) return;
          const name = renameCommit(rename.value, text);
          if (name === null) onCancel();
          else onCommit(name);
        } else if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          onCancel();
        } else e.stopPropagation();
      }}
      className={cx(
        "h-7 min-w-0 flex-1 rounded-[8px] bg-inset px-2 text-[12.5px] text-ink outline-none placeholder:text-ink-3 pointer-coarse:h-9",
        rename.validate && "font-mono placeholder:font-sans",
        // one ring or the other: both set the same shadow, and the hairline would win
        problem ? "shadow-[0_0_0_1px_var(--red)]" : "shadow-hairline",
      )}
    />
  );
  if (!rename.validate)
    return (
      <div ref={refCb} className="relative z-10 flex h-8 items-center gap-2 px-1 pointer-coarse:min-h-11">
        {input}
        {busy && <Spinner size={12} />}
      </div>
    );
  return (
    <div ref={refCb} className="relative z-10 flex flex-col gap-1 px-1 py-0.5">
      <div className="flex h-8 items-center gap-2 pointer-coarse:min-h-11">
        {input}
        {busy && <Spinner size={12} />}
      </div>
      {below && (
        <p id={hintId} role={problem ? "alert" : undefined} className={cx("px-0.5 pb-0.5 text-submeta leading-snug break-words", problem ? "text-red" : "text-ink-3")}>
          {below}
        </p>
      )}
    </div>
  );
}
