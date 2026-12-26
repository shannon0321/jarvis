import type { ReactNode } from "react";
import type { RowIcon } from "../../../lib/extension-ui-appearance";
import type { UIAction, UIItem, UIMore, UISection, UITone } from "../../../lib/extension-ui-model";
import type { IconName } from "../../../ui/icons";
import { NEW_ICON_GLYPH } from "../icon-map";
import type { NativeLocal } from "../native-state";
import type { V6Handlers } from "../ViewBody6";

export const TEXT: Record<UITone, string> = { neutral: "text-ink", positive: "text-green", caution: "text-orange", danger: "text-red" };
export const BAR: Record<UITone, string> = { neutral: "bg-accent", positive: "bg-green", caution: "bg-orange", danger: "bg-red" };

export const inputClass =
  "h-8 w-full rounded-control bg-field px-2.5 text-[12.5px] text-ink shadow-inset-field outline-none placeholder:text-ink-3 focus:shadow-[inset_0_0_0_1px_var(--accent)] disabled:opacity-60";

/** A row's icon from the fixed vocabulary, as one of the web's icons. */
export const ROW_ICON: Record<RowIcon, IconName> = {
  extension: "extension", plugin: "extension", chart: "chart", gauge: "gauge", list: "list", bell: "bell", doc: "read", calendar: "calendar",
  money: "money", person: "person", chat: "chat", mail: "mail", link: "link", folder: "folder", star: "star", check: "check",
  warning: "warning", clock: "clock", tag: "tag", search: "search", settings: "gear", branch: "branch", commit: "commit", code: "code",
  pull_request: "pullRequest", merge: "merge", file: "read",
  ...NEW_ICON_GLYPH,
};

/** What every item of a view is drawn with: the fields' values, what is busy, and what a press does. */
export interface ViewHandlers extends V6Handlers {
  values: Record<string, string>;
  setValue: (name: string, v: string) => void;
  /** The id of the action under way ("" none). */
  busy: string;
  onPress: (a: UIAction, destructive?: boolean) => void;
  onChoose: (item: UIItem, value: string) => void;
  /** A section's "Load more" (by scrolling to it or pressing it). */
  onMore?: (more: UIMore) => void;
  /** Opt-in observation deduplication across native stream remounts; explicit presses still use onMore. */
  onObserveMore?: (more: UIMore) => boolean;
  /** Whether an action may be pressed now (all of them when absent). */
  canPress?: (a: UIAction) => boolean;
  /** The id of the action answered: marked, the others stay as they are. */
  chosen?: string;
  /** The fields cannot be changed (an answered card: what was sent shows). */
  locked?: boolean;
  /** UI version 4: an action sent with values of the component's own (a file's path, a line, a comment typed); resolves
   *  to whether it was done when the page can tell (CodeViews.tsx, CodeHandlers.act). */
  onAct?: (a: UIAction, values?: Record<string, string>) => void | Promise<boolean>;
  onNativeAct?: (a: UIAction, values?: Record<string, string>) => Promise<boolean>;
  /** Opt-in native stream binding: callbacks and controlled drafts belong to the stable node, not an action ID. */
  nodeHandlers?: (key: string) => ViewHandlers;
  draft?: { value: string; setValue: (value: string) => void };
  nativeAvailable?: () => boolean;
  nativeFetch?: (a: UIAction, values?: Record<string, string>) => Promise<import("../../../lib/extension-ui").UIActionResult | null>;
  local?: NativeLocal;
  /** Native-only vocabulary supplement; undefined delegates to the unchanged legacy drawing. */
  renderItem?: (item: UIItem, handlers: ViewHandlers) => ReactNode | undefined;
  /** An assistant card's html component (#4215): drawn only by a caller that runs it; extensions never pass this. */
  renderHtml?: (item: UIItem) => ReactNode;
  /** UI version 8 (ViewBody8.tsx): a section's title with its icon and link, or undefined for the plain one. */
  head?: (at: SectionHeadAt, handlers: ViewHandlers) => ReactNode;
}

/** Where a section's title is drawn: the section, the kind of place it is in, and whether it heads several cards. */
export type SectionHeadAt = { section: UISection; card?: boolean; compact?: boolean; embedded?: boolean; bare?: boolean; runs: number };

export interface SectionProps extends ViewHandlers {
  section: UISection;
  embedded?: boolean;
  compact?: boolean;
  dense?: boolean;
  /** In a split view's side pane: no card of its own (the pane is one). */
  bare?: boolean;
  /** UI version 8: in a card of a columns view (ViewBody8.tsx draws the card and the title): no card of its own. */
  card?: boolean;
  /** A file was picked in the side pane. */
  onPicked?: () => void;
}
