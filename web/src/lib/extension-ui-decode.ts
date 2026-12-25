// HTTP and persisted snapshots may contain fields from several UI versions.
import { t } from "../i18n";
import { array, finite, readButton, readChoice, readList } from "./extension-ui-fields";
import { readItem } from "./extension-ui-items";
import type { UIActionResult, UIFilter, UIItem, UISection, UISearch, UITabs, UIView } from "./extension-ui-model";
import { isObject, readAction, readPush } from "./extension-ui-read";
import { readReview } from "./extension-ui-review";

function readSearch(raw: unknown): UISearch | undefined {
  if (!isObject(raw)) return undefined;
  const action = readAction(raw.action);
  if (!action) return undefined;
  return {
    action,
    ...(typeof raw.placeholder === "string" ? { placeholder: raw.placeholder } : {}),
    ...(typeof raw.value === "string" ? { value: raw.value } : {}),
  };
}

function readFilter(raw: unknown): UIFilter | undefined {
  if (!isObject(raw) || typeof raw.name !== "string" || !raw.name || !array(raw.choices)) return undefined;
  const action = readAction(raw.action);
  if (!action) return undefined;
  const choices = raw.choices.map(readChoice).filter((choice) => choice !== undefined);
  if (choices.length < 2) return undefined;
  return {
    name: raw.name, choices, action,
    ...(typeof raw.title === "string" ? { title: raw.title } : {}),
    ...(typeof raw.value === "string" ? { value: raw.value } : {}),
  };
}

function readTabs(raw: unknown): UITabs | undefined {
  if (!isObject(raw) || typeof raw.name !== "string" || !raw.name || !array(raw.items)) return undefined;
  const action = readAction(raw.action);
  if (!action) return undefined;
  const items: UITabs["items"] = [];
  for (const entry of raw.items) {
    const choice = readChoice(entry);
    if (!choice?.value || !isObject(entry)) continue;
    items.push({ ...choice, ...(typeof entry.badge === "string" && entry.badge ? { badge: entry.badge } : {}) });
  }
  return items.length > 1 ? { name: raw.name, value: typeof raw.value === "string" ? raw.value : items[0].value, items, action } : undefined;
}

function readItems(raw: unknown[], html = false): UIItem[] {
  const items: UIItem[] = [];
  for (const entry of raw) {
    const item = readItem(entry, html);
    if (item) items.push(item);
  }
  return items;
}

function readSection(raw: unknown, html: boolean): UISection | undefined {
  if (!isObject(raw)) return undefined;
  const entries = array(raw.items) ? raw.items : [];
  const items = readItems(entries, html);
  const footer = typeof raw.footer === "string" ? raw.footer : undefined;
  const more = isObject(raw.more) ? readAction(raw.more.action) : undefined;
  if (entries.length && !items.length && !footer && !more) return undefined;
  const section: UISection = { items };
  if (typeof raw.title === "string") section.title = raw.title;
  if (footer) section.footer = footer;
  if (typeof raw.key === "string" && raw.key) section.key = raw.key;
  if (more && isObject(raw.more)) {
    section.more = { action: more, ...(typeof raw.more.title === "string" && raw.more.title ? { title: raw.more.title } : {}) };
  }
  if (raw.pane === "side") section.pane = "side";
  // UI version 8 adds section metadata for the columns layout.
  for (const field of ["span", "icon", "icon_color"] as const) {
    const value = raw[field];
    if (typeof value === "string" && value) section[field] = value;
  }
  if (typeof raw.columns === "number" && raw.columns > 1) section.columns = Math.min(3, Math.floor(raw.columns));
  const link = readButton(raw.link);
  if (link?.title) section.link = { title: link.title, action: link.action };
  return section;
}

/** HTML stays opt-in for assistant cards. Extension snapshots skip it. */
export function readView(raw: unknown, opts: { html?: boolean } = {}): UIView {
  if (!isObject(raw) || !array(raw.sections)) throw new Error(t("lib-extension-ui.unreadable_view"));
  const sections: UISection[] = [];
  for (const entry of raw.sections) {
    const section = readSection(entry, opts.html === true);
    if (section) sections.push(section);
  }
  const view: UIView = { sections };
  if (typeof raw.title === "string") view.title = raw.title;
  if (typeof raw.state === "string") view.state = raw.state;
  if (typeof raw.refresh_after === "number") view.refresh_after = raw.refresh_after;
  if (raw.layout === "split" || raw.layout === "columns") view.layout = raw.layout;
  const search = readSearch(raw.search);
  if (search) view.search = search;
  const tabs = readTabs(raw.tabs);
  if (tabs) view.tabs = tabs;
  const review = readReview(raw.review);
  if (review) view.review = review;
  const filter = readFilter(raw.filter);
  if (filter) view.filter = filter;
  return view;
}

function readFileLines(raw: unknown): UIActionResult["lines"] {
  if (!isObject(raw) || typeof raw.path !== "string" || typeof raw.start !== "number") return undefined;
  const lines = readList(raw.lines, (line) => typeof line === "string" ? line : undefined);
  if (!lines) return undefined;
  const total = finite(raw.total);
  return {
    path: raw.path, start: raw.start, lines,
    ...(typeof raw.side === "string" ? { side: raw.side } : {}),
    ...(total !== undefined ? { total } : {}),
  };
}

export function readActionResult(raw: unknown): UIActionResult {
  if (!isObject(raw)) throw new Error(t("lib-extension-ui.unreadable_view"));
  const result: UIActionResult = {
    view: raw.view ? readView(raw.view) : undefined,
    items: undefined,
  };
  if (array(raw.items)) {
    const items = readItems(raw.items);
    if (items.length || !raw.items.length) result.items = items.filter((item) => item.key);
  }
  if (typeof raw.toast === "string") result.toast = raw.toast;
  if (typeof raw.open_url === "string") result.open_url = raw.open_url;
  if (typeof raw.pop === "boolean") result.pop = raw.pop;
  const push = readPush(raw.push);
  if (push) result.push = push;
  const lines = readFileLines(raw.lines);
  if (lines) result.lines = lines;
  return result;
}
