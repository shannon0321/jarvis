import { createContext, use, useId, useState, type ButtonHTMLAttributes, type ReactNode } from "react";
import { Collapse } from "./atoms";

const Fold = createContext({ open: false, panel: "", toggle: () => {} });

/** A trigger and the panel it folds, in either order. Give `open` to keep the state yourself. */
export function Disclosure({ open: held, onOpenChange, className, children }: { open?: boolean; onOpenChange?: (open: boolean) => void; className?: string; children: ReactNode }) {
  const [own, setOwn] = useState(false);
  const panel = useId();
  const open = held ?? own;
  const toggle = () => {
    setOwn(!open);
    onOpenChange?.(!open);
  };
  return <Fold value={{ open, panel, toggle }}><div className={className}>{children}</div></Fold>;
}

export function DisclosureTrigger(props: ButtonHTMLAttributes<HTMLButtonElement>) {
  const { open, panel, toggle } = use(Fold);
  return <button type="button" {...props} aria-expanded={open} aria-controls={panel} onClick={toggle} />;
}

/** Holds no content while closed, unless `keepMounted`. */
export function DisclosurePanel({ className, keepMounted, children }: { className?: string; keepMounted?: boolean; children: ReactNode }) {
  const { open, panel } = use(Fold);
  return <div id={panel} className={className}><Collapse open={open} lazy={!keepMounted}>{children}</Collapse></div>;
}
