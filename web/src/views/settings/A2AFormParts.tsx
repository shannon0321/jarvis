// The form pieces both Add Agent dialogs of the external collaboration view draw (A2AAddStandardDialog,
// A2AAddLeaseDialog): a labelled field with its hint, and the input style (16 px text, so a phone does not zoom in).
import type { ReactNode } from "react";

const fieldClass = "w-full min-w-0 rounded-control bg-field px-3 text-base text-ink shadow-inset-field focus-ring";
export const A2A_INPUT = `min-h-11 ${fieldClass}`;
export const A2A_TEXT_INPUT = `h-8 pointer-coarse:min-h-11 ${fieldClass}`;

export function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <label className="block space-y-1 text-meta text-ink-2">
      <span className="font-medium text-ink">{label}</span>
      {children}
      {hint && <span className="block text-submeta text-ink-3">{hint}</span>}
    </label>
  );
}
