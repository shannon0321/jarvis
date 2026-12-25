// The request API and public entry point for the extension snapshot UI.
import { api, ApiError, enc } from "./api";
import { itemHeaders } from "./manager-choice";
import { extRoot } from "./extension-api";
import { isObject } from "./extension-ui-read";
import { readActionResult, readView } from "./extension-ui-decode";

export { isHttps } from "./extension-ui-read";
export { readView } from "./extension-ui-decode";
export { KNOWN_ITEMS } from "./extension-ui-items";
export { isGraphLink, type UIGraphNode } from "./extension-ui-graph";
export type {
  ChartPoint, ChartSeries, UIAction, UIActionResult, UIFilter, UIItem, UIMore, UIPush,
  UISearch, UISection, UISectionLink, UITabs, UITone, UIView,
} from "./extension-ui-model";
export { imageURL, initials, NEW_ICONS_6, percent, rowIcon, toneOf, uiIcon, type RowIcon, type UIIcon } from "./extension-ui-appearance";
export { fieldValues, numberProblem, submitValues } from "./extension-ui-forms";
export { blocks, inboxSourceItem, MAX_STACK, outcome, pushPage, refreshDelay, tableRows, type UIBlock, type UIPage } from "./extension-ui-presentation";
export { applyBadge, placeOf, placesOf, uiPlaces, type BadgeEvent, type SlotName, type UIPlace } from "./extension-ui-places";
export {
  barSpans, chartExtent, compactNumber, edgeLabels, labelWidth, linear, niceTicks, pointText,
  seriesColors, sliceColors, stackedShare, thinLabels, type BarSpan, type SharePart,
} from "./extension-ui-charts";

/**
 * The UI version the web draws (context.ui_version): all of 10, the graph canvas (views/extensions/ViewBody10.tsx),
 * the columns layout's (views/extensions/ViewBody8.tsx) and a tile's gauge (views/extensions/ViewBody9.tsx) too.
 */
export const UI_VERSION = 10;

/** Where a view is drawn: the launcher (launcher_section), the machine (machine_section), the inbox item (inbox_item), the size (a card). */
export interface UIContext {
  launcher?: string;
  machine?: string;
  item?: string;
  size?: "compact" | "full";
}

/** What the web says with every render and action: time zone, language, platform, UI version. */
export interface UIContextSent extends UIContext {
  tz?: string;
  locale?: string;
  platform: "web";
  ui_version: number;
}

/** The context sent: the place's, with the browser's time zone and language. */
export function uiContext(context?: UIContext): UIContextSent {
  let tz: string | undefined;
  try {
    tz = Intl.DateTimeFormat().resolvedOptions().timeZone || undefined;
  } catch {
    tz = undefined;
  }
  const locale = typeof navigator !== "undefined" ? navigator.language || undefined : undefined;
  const out: UIContextSent = { platform: "web", ui_version: UI_VERSION };
  if (tz) out.tz = tz;
  if (locale) out.locale = locale;
  if (context?.launcher) out.launcher = context.launcher;
  if (context?.machine) out.machine = context.machine;
  if (context?.item) out.item = context.item;
  if (context?.size) out.size = context.size;
  return out;
}

// ── the hub ─────────────────────────────────────────────

const uiPath = (extension: string, ui: string) => `${extRoot()}/${enc(extension)}/-/ui/${enc(ui)}`;

/** Draws the view (no action). A view that does not read at all is an error; unknown items are left out. `manager`:
 *  whose extension it is (another manager's inbox item, or computer); none: the default's. */
export const renderUI = (extension: string, ui: string, context?: UIContext, state?: string, manager?: string) =>
  api<unknown>(uiPath(extension, ui), { method: "POST", json: { context: uiContext(context), ...(state ? { state } : {}) }, headers: itemHeaders(manager) }).then((r) => readView(isObject(r) ? r.view : undefined));

/** A press of a button (or a row): the action's id, the view's state, and the fields' values when it submits. */
export const actUI = (extension: string, ui: string, action: string, opts: { context?: UIContext; state?: string; values?: Record<string, string>; manager?: string } = {}) =>
  api<unknown>(uiPath(extension, ui), {
    method: "POST",
    json: { context: uiContext(opts.context), ...(opts.state ? { state: opts.state } : {}), action, ...(opts.values ? { values: opts.values } : {}) },
    headers: itemHeaders(opts.manager),
  }).then(readActionResult);

/**
 * The extension said this is not its gateway (a launcher_section without `hosts` is listed on every launcher
 * "Declarative UI"): 404 {code: "unsupported"}. The section is hidden, not an error.
 */
export const isUnsupported = (e: unknown) => e instanceof ApiError && e.status === 404 && e.code === "unsupported";
