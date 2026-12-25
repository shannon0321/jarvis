import { useRef, useState } from "react";
import { cardKeyAction, focusComposer } from "../../lib/card-keys";

/**
 * A card's own keys while it holds keyboard focus (lib/card-keys.ts decides whose a key is): digits pick options,
 * Enter runs `enter` (the card's main action; an Enter on a focused control stays that control's), Esc hands focus back
 * to the composer and never answers. `focused` is when — and only when — the card's key hints (option digits, the Enter
 * badge) are drawn: a card at rest looks exactly as before. Spread `root` on the card's root element (Card does).
 */
export function useCardKeys({ enter, digit }: { enter?: () => boolean | void; digit?: (n: number) => boolean } = {}) {
  const ref = useRef<HTMLDivElement | null>(null);
  const [focused, setFocused] = useState(false);
  const at = useRef({ enter, digit });
  at.current = { enter, digit };
  // a card this page cannot answer (a disabled fieldset, which stops its buttons but not a plain div's focus) shows no
  // hints: cardKeyAction already leaves its keys alone
  const answerable = () => !ref.current?.closest("fieldset[disabled]");
  const onKeyDown = (e: React.KeyboardEvent) => {
    const act = cardKeyAction(e.nativeEvent, ref.current);
    if (!act) return;
    if (act.kind === "esc") {
      // always this card's: the window's own Esc (ChatView's interrupt of a working agent) must not take it. The
      // composer is where focus goes when there is one to type into; without one (read-only) focus stays put
      e.preventDefault();
      e.stopPropagation();
      focusComposer();
    } else if (act.kind === "digit") {
      if (at.current.digit?.(act.digit)) e.preventDefault();
    } else if (at.current.enter?.() !== false) e.preventDefault();
  };
  return {
    focused,
    root: {
      ref,
      tabIndex: -1,
      "data-card-keys": true,
      onFocus: (e: React.FocusEvent<HTMLDivElement>) => setFocused(e.target === ref.current && answerable()),
      onBlur: (e: React.FocusEvent<HTMLDivElement>) => {
        if (!ref.current?.contains(e.relatedTarget)) setFocused(false);
      },
      onKeyDown,
    },
  };
}

export type CardKeys = ReturnType<typeof useCardKeys>;
