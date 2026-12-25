import { useState } from "react";

export function useMenu() {
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  return {
    anchor,
    open: (e: React.MouseEvent<HTMLElement>) => {
      const target = e.currentTarget;
      setAnchor((a) => (a ? null : target));
    },
    close: () => setAnchor(null),
    /** Opens it at an element of the caller's choosing (another menu's anchor, once that menu has closed). */
    openAt: (el: HTMLElement | null) => setAnchor(el),
  };
}
