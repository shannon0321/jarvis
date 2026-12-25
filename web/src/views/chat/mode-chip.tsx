// The permission mode in the row under a message box (ComposerBar.tsx): of a conversation, a first message and a new Agent alike.
import type { ComponentProps } from "react";
import { BYPASS_MODE, BYPASS_WARNING } from "../../lib/session-actions";
import { Icon, type IconName } from "../../ui/icons";
import { BarValue } from "./ComposerBar";

/** A listed session's own approval (#8261): the plain shield, not Claude Code's raised hand of "asks first". */
export const LISTED_DEFAULT_ICON: IconName = "shield";

const TONES: Record<string, string> = { [BYPASS_MODE]: "text-red", auto: "text-mode-acts", plan: "text-mode-plans" };

/** The mode as its symbol alone, at every width (the owner, 2026-12-25): the one its row has in the menu it opens. Its name is there, in
 *  `label` and in the tip, with what it does. Full access in red, the modes that act or plan by themselves in their own colour. */
export function ModeValue({ mode, icon, words, tip, ...value }: { mode: string | undefined; icon: IconName; words: string; tip?: string } & Omit<ComponentProps<typeof BarValue>, "title" | "tone" | "shrinks" | "arrow" | "children">) {
  return (
    // the warning of Full access has its name in it
    <BarValue {...value} title={[tip !== BYPASS_WARNING && words, tip].filter(Boolean).join("\n")} data-mode={mode || undefined} tone={mode ? TONES[mode] : undefined} arrow={false}>
      <Icon name={icon} size={16} />
    </BarValue>
  );
}
