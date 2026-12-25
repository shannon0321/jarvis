// An extension's page and its route header, ready before the extension view loads.
import { useMemo, useState } from "react";
import { t } from "../../i18n";
import { useExtensionPlace } from "../../lib/extension-slots";
import { uiIcon, type UIIcon } from "../../lib/extension-ui-appearance";
import type { Route } from "../../lib/router";
import { cx, IconButton } from "../../ui/atoms";
import { PageHead } from "../../ui/PageHead";
import { Icon, type IconName } from "../../ui/icons";
import { ExtensionPlaceView, nameBesideTitle } from "./ExtensionPlaceView";
import { NEW_ICON_GLYPH } from "./icon-map";

/** A nav_page's icon from the fixed vocabulary, as one of the web's icons (unknown: the extension's). */
const NAV_ICON: Record<UIIcon, IconName> = { extension: "extension", plugin: "extension", chart: "chart", gauge: "gauge", list: "list", bell: "bell", doc: "read", calendar: "calendar", money: "money",
  branch: "branch", code: "code", pull_request: "pullRequest", merge: "merge", ...NEW_ICON_GLYPH };
export const navIcon = (icon?: string): IconName => NAV_ICON[uiIcon(icon)];

/** Where an extension's page opens: its own route (a nav_page, or a plugin_page a card opens). */
export const pageRoute = (extension: string, ui: string): Route => ({ name: "extension", extension, ui });

/** An extension's page, full size (a nav_page, or what a card opens). */
export function ExtensionNavPage({ extension, ui }: { extension: string; ui: string }) {
  const place = useExtensionPlace(extension, ui);
  const [n, setN] = useState(0);
  // a page a card or a section pushed opens here with the state it was pushed with (?state=)
  const state = useMemo(() => new URLSearchParams(location.search).get("state") ?? undefined, [extension, ui]);
  const title = place?.title || ui;
  // the extension's name after the title, unless it only says the title again
  const name = nameBesideTitle(place?.extension_name, title);
  // a code review or a file browser (UI version 4) and a dashboard of columns (8) take the page's whole width; everything
  // else stays a column
  const [wide, setWide] = useState(false);
  return (
    <div className="flex h-full flex-col">
      <PageHead>
        <span className="flex size-7 shrink-0 items-center justify-center rounded-[8px] bg-field text-ink-2 max-sm:hidden">
          <Icon name={navIcon(place?.icon)} size={14} />
        </span>
        <h1 className="min-w-0 truncate text-[14px] font-semibold text-ink">{title}</h1>
        {name && <span className="hidden min-w-0 truncate text-[12px] text-ink-3 sm:inline">{name}</span>}
        <span className="flex-1" />
        <IconButton icon="retry" label={t("extensions-extensionslots.redraw")} onClick={() => setN((x) => x + 1)} />
      </PageHead>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className={cx("mx-auto flex flex-col px-4 py-6 sm:px-8", wide ? "max-w-[1680px]" : "max-w-[880px]")}>
          <ExtensionPlaceView key={`${extension}/${ui}/${n}`} extension={extension} ui={ui} title={title} bare state={state} onWide={setWide} remember />
        </div>
      </div>
    </div>
  );
}
