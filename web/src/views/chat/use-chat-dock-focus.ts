import { useCallback, useEffect, useRef, useState } from "react";
import { COMPOSER_INPUT, lostWith } from "../../lib/dock-focus";
import type { SessionView } from "../../lib/router";
import { SHORT, useMedia } from "../../lib/viewport";

/** In this chat's own waiting cards (not the Assistant tray's): one of them, and its text fields (styles.css lets the
 *  dock grow for those while the keyboard is up). */
const OWN_CARD = "[data-chat-cards] [data-pending-card]";
const inOwnCard = (el: EventTarget | null) => el instanceof Element && Boolean(el.closest(OWN_CARD));
const isCardField = (el: EventTarget | null) => el instanceof Element && el.matches(`${OWN_CARD} :is(input, textarea)`);
export function useChatDockFocus(view: SessionView, fine: boolean, narrow: boolean, panelDock: boolean) {
  const compactDock = narrow || panelDock;
  const short = useMedia(SHORT);
  const [typing, setTyping] = useState(false);
  const keyboard = typing && !fine;
  const composerBox = useRef<HTMLDivElement>(null);
  // after a switch the keyboard goes to what is now shown (not on a touch screen: that would raise the keyboard)
  const termLayer = useRef<HTMLDivElement>(null);
  const shown = useRef(view);
  useEffect(() => {
    if (shown.current === view) return;
    shown.current = view;
    if (!fine) return;
    const frame = requestAnimationFrame(() => {
      const field = view === "term" ? termLayer.current?.querySelector("textarea") : composerBox.current?.querySelector<HTMLTextAreaElement>(COMPOSER_INPUT);
      field?.focus({ preventScroll: true });
    });
    return () => cancelAnimationFrame(frame);
  }, [view, fine]);
  // A card answered above the composer takes the focused button with it: the keyboard goes back to the composer.
  // Not on a touch screen alone (that would raise the keyboard), nor when something else took the focus.
  const dockFocus = useRef<Element | null>(null);
  // A card's own field being typed into: a page made short by Android's keyboard must not fold that card away,
  // until the focus leaves the card (its send arrow or options take it on the tap: folded then, the tap is lost)
  const [cardField, setCardField] = useState(false);
  const onDockFocus = (e: React.FocusEvent) => {
    dockFocus.current = composerBox.current?.contains(e.target) ? null : e.target;
    if (isCardField(e.target)) setCardField(true);
    else if (!inOwnCard(e.target)) setCardField(false);
  };
  const onDockBlur = (e: React.FocusEvent) => {
    if (!inOwnCard(e.relatedTarget)) setCardField(false);
  };
  // Checked after each render only while a control above the composer holds the focus (nothing to do otherwise)
  useEffect(() => {
    if (!dockFocus.current || !lostWith(dockFocus.current, document.activeElement, document.body)) return;
    dockFocus.current = null;
    setCardField(false);
    if (fine) composerBox.current?.querySelector<HTMLTextAreaElement>(COMPOSER_INPUT)?.focus({ preventScroll: true });
  });
  const focusComposer = useCallback(() => {
    if (fine) composerBox.current?.querySelector<HTMLTextAreaElement>(COMPOSER_INPUT)?.focus({ preventScroll: true });
  }, [fine]);
  const dismissKeyboard = () => composerBox.current?.querySelector<HTMLTextAreaElement>(COMPOSER_INPUT)?.blur();
  return { composerBox, termLayer, compactDock, short, keyboard, cardField, setTyping,
    onDockFocus, onDockBlur, focusComposer, dismissKeyboard };
}
