import { useEffect, useId, useMemo, useRef, useState, type AriaAttributes, type KeyboardEvent, type Ref } from "react";
import { createPortal } from "react-dom";
import { useLightLayer } from "../lib/back-close";
import { composing } from "../lib/send-history";
import { cx } from "./atoms/cx";
import { MenuPanel } from "./atoms/MenuPanel";
import { Icon } from "./icons";
import { Chevron } from "./icons/IconTurn";
import { NARROW_QUERY, useEscapeClose, useMedia } from "./overlay";
import { useClamped } from "./use-clamped";

export interface SelectOption {
  value: string;
  label: string;
  description?: string;
  group?: string;
  disabled?: boolean;
  lang?: string;
}

interface SelectProps extends AriaAttributes {
  id?: string;
  ref?: Ref<HTMLButtonElement>;
  className?: string;
  size?: "sm";
  disabled?: boolean;
  value: string;
  options: readonly SelectOption[];
  onChange: (value: string) => void;
}

/** Focus stays on the labelled button, including inside a modal. Only committing a choice changes the field. */
export function Select({ id, className, size, disabled, value, options, onChange, ...props }: SelectProps) {
  const uid = useId();
  const list = uid + "-list";
  const selected = options.findIndex((o) => o.value === value);
  const current = options[selected];
  // An extension can refresh its choices while keeping the draft. Show exactly what the form will submit.
  const label = current?.label ?? value;
  const { ref, cut } = useClamped<HTMLSpanElement>(false, "x", label);
  const [popup, setPopup] = useState<{ anchor: HTMLButtonElement; value: string } | null>(null);
  // The panel measures the rows again when a changed label wraps, even if the order stays the same.
  const rows = useMemo<(HTMLElement | null)[]>(() => [], [options]);
  const keyed = useRef(false);
  const search = useRef({ text: "", time: 0 });
  // A catalog can refresh while open. Keep the highlighted choice by value and cancel if it disappears.
  const first = options.findIndex((o) => !o.disabled);
  const initial = current && !current.disabled ? selected : first;
  const active = popup ? options.findIndex((o) => o.value === popup.value && !o.disabled) : -1;
  const open = active >= 0 && !disabled;
  if (popup && !open) setPopup(null);
  const close = () => {
    search.current.text = "";
    setPopup(null);
  };
  useEscapeClose(open, close);
  useLightLayer(open, close, useMedia(NARROW_QUERY));
  const anchor = popup?.anchor;
  useEffect(() => {
    if (!anchor) return;
    const outside = (e: PointerEvent) => {
      if (e.target instanceof Node && !anchor.contains(e.target) && !document.getElementById(list)?.contains(e.target)) close();
    };
    document.addEventListener("pointerdown", outside, true);
    return () => document.removeEventListener("pointerdown", outside, true);
  }, [anchor, list]);

  const move = (button: HTMLButtonElement, index: number, keyboard = true) => {
    keyed.current = keyboard;
    setPopup({ anchor: button, value: options[index].value });
  };
  const choose = (index: number) => {
    const option = options[index];
    if (!option || option.disabled) return;
    close();
    if (option.value !== value) onChange(option.value);
  };
  const keyDown = (e: KeyboardEvent<HTMLButtonElement>) => {
    if (composing(e.nativeEvent) || e.ctrlKey || e.metaKey) return;
    const key = e.key;
    const button = e.currentTarget;
    if (key === "Enter" || key === " ") {
      if (!e.repeat) {
        if (open) choose(active);
        else move(button, initial);
      }
    } else if (key === "Home" || key === "End") {
      move(button, key === "Home" ? first : options.findLastIndex((o) => !o.disabled));
    } else if (key === "ArrowUp" || key === "ArrowDown") {
      const step = key === "ArrowUp" ? -1 : 1;
      let next = open ? active + step : initial;
      while (options[next]?.disabled) next += step;
      if (options[next]) move(button, next);
    } else if (key.length === 1 && !e.altKey) {
      const now = performance.now();
      const prefix = open && now - search.current.time < 600 ? search.current.text : "";
      const letter = key.toLocaleLowerCase();
      const text = prefix === letter ? letter : prefix + letter;
      search.current.text = "";
      const start = (open ? active : selected) + (text === letter ? 1 : 0);
      for (let i = 0; i < options.length; i++) {
        const index = (start + i) % options.length;
        const option = options[index];
        if (!option.disabled && option.label.toLocaleLowerCase().startsWith(text)) {
          search.current = { text, time: now };
          move(button, index);
          break;
        }
      }
    } else return;
    e.preventDefault();
    e.stopPropagation();
  };

  const renderOption = (option: SelectOption, index: number) => (
    <div key={option.value} id={list + index} role="option" data-value={option.value} lang={option.lang}
      aria-selected={index === selected} aria-disabled={option.disabled}
      ref={(el) => { rows[index] = el; }}
      onPointerMove={(e) => {
        if (anchor && !option.disabled && index !== active && e.pointerType === "mouse") move(anchor, index, false);
      }}
      onClick={() => choose(index)}
      className={cx("relative flex min-h-9 items-center gap-3 rounded-control px-2.5 py-1.5 text-meta text-ink pointer-coarse:min-h-11",
        option.disabled ? "cursor-not-allowed opacity-50" : "cursor-pointer active:bg-hover-2")}>
      <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
        {option.label}
        {option.description && <span className="block text-label text-ink-3">{option.description}</span>}
      </span>
      {index === selected && <Icon name="check" size={15} className="shrink-0" />}
    </div>
  );

  return <>
    <button {...props} id={id ?? uid} type="button" role="combobox" disabled={disabled || first < 0} value={value}
      aria-expanded={open} aria-controls={open ? list : undefined} aria-activedescendant={open ? list + active : undefined}
      onKeyDown={keyDown} onBlur={open ? close : undefined}
      onClick={(e) => {
        e.currentTarget.focus({ preventScroll: true });
        if (open) close();
        else move(e.currentTarget, initial);
      }}
      className={cx(
        "touch-hit inline-flex min-w-0 max-w-full items-center justify-between gap-2 rounded-control border border-line-strong bg-surface text-left text-ink",
        "transition-colors duration-(--dur-touch) enabled:cursor-pointer enabled:hover:bg-hover aria-expanded:bg-hover aria-invalid:border-red [--focus-ring-width:1px]",
        "disabled:cursor-not-allowed disabled:opacity-50 pointer-coarse:min-h-11 pointer-coarse:min-w-11",
        size === "sm" ? "h-7 px-2 text-label" : "h-8 px-2.5 text-meta", className)}>
      <span ref={ref} lang={current?.lang} title={cut ? label : undefined} className="truncate leading-snug">{label}</span>
      <Chevron from="down" size={14} open={open} className="text-ink-3" />
    </button>
    {anchor && createPortal(
      <MenuPanel id={list} listboxLabelledBy={id ?? uid} rowCount={options.length} active={active} rows={rows} keyed={keyed}
        place={{ anchor, width: 208, align: "left", side: "bottom" }} maxHeight={360}>
        {options.map((option, i) => {
          if (!option.group) return renderOption(option, i);
          if (option.group === options[i - 1]?.group) return null;
          let end = i + 1;
          while (options[end]?.group === option.group) end++;
          return <div key={list + i} role="group" aria-label={option.group}>
            <div aria-hidden className="px-2.5 pt-2 pb-1 text-label font-medium text-ink-3">{option.group}</div>
            {options.slice(i, end).map((item, j) => renderOption(item, i + j))}
          </div>;
        })}
      </MenuPanel>, document.body)}
  </>;
}
