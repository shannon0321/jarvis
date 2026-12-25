import { useMemo, useState } from "react";
import { launcherSearch, launcherSections, quickPicks } from "../../lib/launcher-column";
import { rowBlock, type PanelProvider, type PanelRow, type PanelSection, type SectionsInput } from "../../lib/model-panel";
import { SAVED_SIDE } from "./Columns";

type LauncherSection = PanelSection & { provider: PanelProvider };

export type ModelListView =
  | { kind: "search"; rows: PanelRow[]; launchers: PanelProvider[]; loading: boolean }
  | { kind: "saved"; rows: PanelRow[] }
  | { kind: "launcher"; section: LauncherSection | undefined }
  | { kind: "groups"; sections: LauncherSection[]; expanded: ReadonlySet<string>; quick: PanelRow[] };

export type ListAction =
  | { kind: "show-launcher" | "toggle-launcher"; id: string }
  | { kind: "toggle-family"; key: string };

function toggle(set: ReadonlySet<string>, key: string) {
  const next = new Set(set);
  if (!next.delete(key)) next.add(key);
  return next;
}

function visibleRows(view: ModelListView): PanelRow[] {
  switch (view.kind) {
    case "search":
    case "saved":
      return view.rows;
    case "launcher":
      return view.section?.rows ?? [];
    case "groups":
      return [...view.quick, ...view.sections.filter(({ provider }) => view.expanded.has(provider.id)).flatMap((section) => section.rows)];
  }
}

export function useModelList(
  providers: PanelProvider[],
  state: SectionsInput["state"],
  { favorites, recent, overrides }: Pick<SectionsInput, "favorites" | "recent" | "overrides">,
  columns: boolean,
) {
  const [query, setQuery] = useState("");
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(() => new Set(state.current ? [state.current.provider] : []));
  const [openFamilies, setOpenFamilies] = useState<ReadonlySet<string>>(() => new Set());
  const [side, setSide] = useState(() => state.current?.provider ?? providers[0]?.id ?? SAVED_SIDE);
  const [selectedKey, selectRow] = useState<string | null>(null);
  const input = useMemo(
    () => ({ providers, state, query, favorites, recent, overrides, openFamilies }),
    [providers, state, query, favorites, recent, overrides, openFamilies],
  );
  const sections = useMemo(() => launcherSections(input).filter(
    (section): section is LauncherSection => section.provider !== undefined,
  ), [input]);
  const quick = useMemo(() => quickPicks(input), [input]);
  const view = useMemo<ModelListView>(() => {
    if (query.trim()) {
      const words = query.trim().toLowerCase().split(/\s+/);
      const launchers = columns ? [] : providers.filter((provider) => words.every(
        (word) => [provider.name, provider.id, provider.engineLabel].some((value) => value?.toLowerCase().includes(word)),
      ));
      return { kind: "search", rows: launcherSearch(input), launchers, loading: sections.some((section) => section.loading) };
    }
    if (!columns) return { kind: "groups", sections, expanded, quick };
    if (side === SAVED_SIDE) return { kind: "saved", rows: quick };
    return { kind: "launcher", section: sections.find(({ provider }) => provider.id === side) };
  }, [input, providers, query, sections, quick, expanded, columns, side]);
  const rows = useMemo(() => visibleRows(view), [view]);
  const levelRow = columns ? rows.find((row) => row.key === selectedKey) ?? rows.find((row) => row.current) : undefined;
  const searchPick = useMemo(() => view.kind === "search"
    ? view.rows.find((row) => !rowBlock(row.provider, state, row.current))
    : undefined, [view, state]);

  const chooseSide = (id: string) => {
    selectRow(null);
    setQuery("");
    setSide(id);
  };
  const actOnList = (action: ListAction) => {
    switch (action.kind) {
      case "show-launcher":
        setQuery("");
        setExpanded((now) => new Set([...now, action.id]));
        break;
      case "toggle-launcher":
        setExpanded((now) => toggle(now, action.id));
        break;
      case "toggle-family":
        setOpenFamilies((now) => toggle(now, action.key));
        break;
    }
  };

  return { view, query, rows, sections, side, saved: quick.length > 0, levelRow, searchPick, setQuery, chooseSide, selectRow, actOnList };
}
