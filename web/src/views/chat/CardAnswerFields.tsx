import { useContext, type Ref } from "react";
import { useComposition } from "../../lib/ime";
import { useFieldInView } from "../../lib/viewport";
import { Button, cx, Kbd } from "../../ui/atoms";
import { DigitHint, KeyMark } from "./Choice";
import { TrayCard } from "./interaction-card-context";

/** The one way a question's answer goes: choosing an option or writing one only sets it. In the tray it comes with the answer it sends. */
export function SendButton({ ready, onClick, label, busy, kbd }: { ready: boolean; onClick: () => void; label: string; busy?: boolean; /** While the card has keyboard focus: the Enter that runs this. */ kbd?: boolean }) {
  const inTray = useContext(TrayCard) !== null;
  if (inTray && !ready) return null;
  return (
    <Button size="sm" tone="primary" aria-label={label} busy={busy} disabled={!ready || busy} onClick={onClick}>
      {label}
      {kbd && <Kbd>Enter</Kbd>}
    </Button>
  );
}

/**
 * A question's own answer, written in: the last of its option rows on every question card (an agent's question, a
 * terminal's "Type something", a multi-select's free text), in the options' column. The card's button sends it, and so
 * does Enter in it.
 */
export function WriteIn({ value, onChange, onEnter, placeholder, label, disabled, hint, numbered, inputRef, onSelect }: {
  value: string;
  onChange: (value: string) => void;
  onEnter: () => void;
  placeholder: string;
  label: string;
  disabled?: boolean;
  /** The digit that focuses it, while the card has keyboard focus. */
  hint?: number;
  /** The options over it have their digit for a mark: so has this one. */
  numbered?: boolean;
  inputRef?: Ref<HTMLInputElement>;
  onSelect?: React.ReactEventHandler<HTMLInputElement>;
}) {
  const ime = useComposition();
  const inView = useFieldInView();
  const written = Boolean(value.trim());
  // laid out as the option rows over it (Choice): mark and words stand where theirs do, and the field fills the row, so the
  // whole row takes a finger. Off, it dims as they do, unless it holds the answer that is on its way.
  return (
    <label data-written={written || undefined} className={cx("-mx-2 flex min-h-8 items-start gap-2 rounded-control px-2 py-1.5 pointer-coarse:min-h-11 pointer-coarse:py-3 transition-colors focus-within:bg-hover hover:bg-hover", !written && "has-[:disabled]:pointer-events-none has-[:disabled]:opacity-40")}>
      {hint !== undefined && numbered ? <KeyMark n={hint} on={written} tick /> : <>
        {hint !== undefined && <DigitHint n={hint} />}
        <span aria-hidden className="size-3.5 shrink-0" />
      </>}
      <input
        ref={inputRef}
        onSelect={onSelect}
        onFocus={inView.onFocus}
        onBlur={inView.onBlur}
        value={value}
        disabled={disabled}
        onChange={(e) => onChange(e.target.value)}
        {...ime.handlers}
        onKeyDown={(e) => e.key === "Enter" && !ime.busy(e.nativeEvent) && onEnter()}
        placeholder={placeholder}
        aria-label={label}
        data-own-answer
        // focused in a box that scrolls, it lands clear of the card's sticky answer row below and of a sticky title
        // above (the assistant's Pending tray), rather than under either; also as the keyboard comes up (useFieldInView)
        // A finger's screen sets 16 px in a field (styles.css): the words that only say what it is stay as small as the options'
        className="-my-1.5 min-w-0 flex-1 scroll-my-14 bg-transparent py-1.5 text-meta leading-snug text-ink outline-none placeholder:text-meta placeholder:text-ink-3 pointer-coarse:-my-3 pointer-coarse:pt-2.5 pointer-coarse:pb-3.5 pointer-coarse:leading-5"
      />
    </label>
  );
}
