import type { Comment, Hunk, Thread, TreeEntry } from "./code-view";
import type { UIGraphNode } from "./extension-ui-graph";
import type { UIImageSource, UIRowAction, UIRowControl, UISpark, UITile } from "./extension-ui-v6";

export type UITone = "neutral" | "positive" | "caution" | "danger";

export interface UIAction {
  id: string;
  /** Words to confirm with first; empty: no confirmation. */
  confirm?: string;
  /** Send every field's value along. */
  submit?: boolean;
  /** UI version 3: open another page of the extension on top of this one, without asking the extension first. */
  push?: UIPush;
  /** UI version 4: values the action carries, sent with the fields' and the component's (these win on a name). */
  values?: Record<string, string>;
}

/** A page pushed on the navigation stack: drawn with this state, by this ui (the same one
 *  when empty); the title shows until its view says its own. */
export interface UIPush {
  state?: string;
  title?: string;
  ui?: string;
}

export interface UIChoice {
  value: string;
  title?: string;
}

/** One item of a section; which fields it has depends on `type`. */
export interface UIItem {
  type: string;
  text?: string;
  /** text: body | secondary | caption | code */
  style?: string;
  label?: string;
  value?: string;
  detail?: string;
  tone?: string;
  ratio?: number;
  title?: string;
  subtitle?: string;
  badge?: { text: string; tone?: string; color?: string };
  action?: UIAction;
  /** button: normal | destructive */
  role?: string;
  url?: string;
  /** field, segmented */
  name?: string;
  /** field: text | secret | number | toggle | choice; chart: bar | line */
  kind?: "text" | "secret" | "number" | "toggle" | "choice" | "bar" | "line" | string;
  choices?: UIChoice[];
  placeholder?: string;
  /** chart: its series (the same labels, in the same order), the unit of the values, bars stacked */
  series?: ChartSeries[];
  unit?: string;
  stacked?: boolean;
  /** stat_grid */
  stats?: UIStat[];
  /** UI version 3. Any item: what it is in this view, kept across draws (the list keeps its place, an item its state). */
  key?: string;
  /** row: one of an icon (ROW_ICONS), a picture with initials to fall back on, a thumbnail; empty: also its icon */
  icon?: string;
  avatar?: { url?: string; text?: string; ref?: string; path?: string };
  thumbnail?: { url?: string; aspect?: "square" | "wide" | string; ref?: string; path?: string };
  /** table */
  columns?: { title: string; align?: "start" | "end" | string }[];
  rows?: unknown[][];
  caption?: string;
  /** empty: a button to do something about it */
  button?: { title: string; action: UIAction };
  /** UI version 4 (#2951): header */
  badges?: { text: string; tone?: string }[];
  facts?: { label?: string; value: string; icon?: string }[];
  /** breadcrumb */
  crumbs?: { title: string; action?: UIAction }[];
  /** file_tree: its entries, the one selected; expand loads a directory given with nothing under it */
  entries?: TreeEntry[];
  selected?: string;
  expand?: UIAction;
  /** code, diff */
  path?: string;
  language?: string;
  start_line?: number;
  highlight?: { start: number; end: number };
  truncated?: boolean;
  load?: UIAction;
  old_path?: string;
  status?: string;
  additions?: number;
  deletions?: number;
  binary?: boolean;
  collapsed?: boolean;
  hunks?: Hunk[];
  threads?: Thread[];
  comment?: UIAction;
  /** comment_thread */
  comments?: Comment[];
  resolved?: boolean;
  reply?: UIAction;
  /** composer */
  buttons?: { title: string; action: UIAction; tone?: string }[];
  /** UI version 5 (#3136), diff: hidden lines asked for, viewed marks, generated files, drafts, suggestions */
  context?: UIAction;
  viewed?: boolean;
  mark_viewed?: UIAction;
  revision?: string;
  generated?: boolean;
  similarity?: number;
  draft?: UIAction;
  suggestions?: boolean;
  /** code: a link to lines on the site, {start} and {end} filled in */
  line_url?: string;
  /** UI version 6: image */
  src?: UIImageSource;
  alt?: string;
  fit?: "fill" | "fit" | string;
  no_zoom?: boolean;
  /** image: square | landscape | wide | portrait | auto */
  aspect?: string;
  /** grid, carousel */
  tiles?: UITile[];
  max_columns?: number;
  /** carousel: narrow | regular | wide */
  width?: string;
  /** row: a switch, slider or stepper; its extra actions */
  control?: UIRowControl;
  actions?: UIRowAction[];
  /** row, metric: a small trend line; row, metric, empty: the icon's color */
  spark?: UISpark;
  icon_color?: string;
  /** chart: a donut's words in the hole, a candlestick's rising color */
  center?: string;
  rising?: "green" | "red" | string;
  /** field: date, time, datetime limits */
  earliest?: string;
  latest?: string;
  /** UI version 10 (#9727), graph: its nodes, edges, folds, layout, direction and the node drawn as selected (its id) */
  nodes?: UIGraphNode[];
  edges?: { from: string; to: string }[];
  folded?: string[];
  layout?: string;
  direction?: string;
  /** Assistant cards only. */
  html?: string;
  height?: number;
}

/** A view's tabs on top (UI version 4): choosing one sends {name: value} (with the search's q) at once. */
export interface UITabs {
  name: string;
  value: string;
  items: { value: string; title?: string; badge?: string }[];
  action: UIAction;
}

/** A view's search box (UI version 3): what the user types goes to the extension as `q`, 0.3 s after they stop. */
export interface UISearch {
  placeholder?: string;
  value?: string;
  action: UIAction;
}

/** A view's filter next to its search box: one of a few, sent as `{name: value}` (with the search's `q`) at once. */
export interface UIFilter {
  name: string;
  title?: string;
  choices: UIChoice[];
  value?: string;
  action: UIAction;
}

/** A section's last line: more of the same, asked for when it scrolls into view (once) or when pressed. */
export interface UIMore {
  title?: string;
  action: UIAction;
}

/** One line, or one color of bars; no tone: the web's own series colors, in order. */
export interface ChartSeries {
  name?: string;
  tone?: string;
  /** UI version 6: a named color in place of the series palette */
  color?: string;
  points: ChartPoint[];
}

/** A value at a label; `display` is how to write it ("¥1.20"), else the web writes the value with the chart's unit. */
export interface ChartPoint {
  label: string;
  value: number;
  display?: string;
  /** UI version 6, candlestick: the day's open, high, low, close (value is the close) and volume */
  open?: number;
  high?: number;
  low?: number;
  close?: number;
  volume?: number;
}

/** One number of a stat_grid; the tone colors its detail. */
export interface UIStat {
  label: string;
  value: string;
  detail?: string;
  tone?: string;
  /** UI version 6 */
  spark?: UISpark;
}

export interface UISection {
  title?: string;
  footer?: string;
  items: UIItem[];
  key?: string;
  more?: UIMore;
  /** UI version 4: in a split view, side is the column at the start (the file tree) */
  pane?: "main" | "side" | string;
  /** UI version 8: in a columns view, full takes the whole row */
  span?: "full" | string;
  /** UI version 8: an icon before the title (from the row icons), in its color */
  icon?: string;
  icon_color?: string;
  /** UI version 8: a link beside the title */
  link?: UISectionLink;
  /** UI version 8: how many rows sit side by side on a wide screen (2 or 3; absent, one) */
  columns?: number;
}

/** A link beside a section's title (UI version 8): pressed, it does its action like a row's. */
export interface UISectionLink {
  title: string;
  action: UIAction;
}

export interface UIView {
  title?: string;
  sections: UISection[];
  /** The extension's own, sent back as it is. */
  state?: string;
  /** Draw again after this many seconds while on screen (30 at least, a day at most; 0 never). */
  refresh_after?: number;
  search?: UISearch;
  filter?: UIFilter;
  /** UI version 4 */
  tabs?: UITabs;
  /** UI version 4: split; 8: columns */
  layout?: "stack" | "split" | "columns" | string;
  /** UI version 5: the pending review's bar */
  review?: UIReview;
}

/** The pending review (UI version 5): how many drafts, a summary sent as name with the button pressed, discard. */
interface UIReview {
  count: number;
  name: string;
  placeholder?: string;
  buttons: { title: string; action: UIAction; tone?: string }[];
  discard?: UIAction;
  /** The summary already written (a session review whose send failed, #151); not sent by extensions. */
  value?: string;
}

/** What a button's press answered: a new view, a word, a link; nothing at all: draw again. */
export interface UIActionResult {
  view?: UIView;
  toast?: string;
  open_url?: string;
  /** UI version 3: open another page (a saved form's detail), or go back a page (the one below is drawn again). */
  push?: UIPush;
  pop?: boolean;
  /** UI version 5: lines of a file a diff's context asked for; components in place of those with the same key */
  lines?: { path: string; side?: string; start: number; lines: string[]; total?: number };
  items?: UIItem[];
}
