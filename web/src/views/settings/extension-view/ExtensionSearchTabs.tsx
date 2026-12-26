import { t } from "../../../i18n";
import type { UIFilter, UISearch, UITabs } from "../../../lib/extension-ui";
import { cx, Spinner } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";

const inputClass =
  "h-8 w-full rounded-control bg-field px-2.5 text-meta text-ink shadow-inset-field outline-none placeholder:text-ink-3 focus:shadow-[inset_0_0_0_1px_var(--accent)] disabled:opacity-60";

/** A view's search box and filter bar (UI version 3): shared between live and cached views so refresh swaps only data. */
export function SearchFilterBar({
  search, filter, query, filterValue, compact, busy, onQuery, onFilter,
}: {
  search?: UISearch; filter?: UIFilter; query: string; filterValue: string; compact?: boolean; busy: string;
  onQuery: (v: string) => void; onFilter: (v: string) => void;
}) {
  return (
    <div className={cx("flex items-center gap-2", compact ? "px-4" : "px-0")}>
      {search && (
        <label className="relative min-w-0 flex-1">
          <Icon name="search" size={13} className="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-ink-3" />
          <input
            type="search"
            value={query}
            onChange={(e) => onQuery(e.target.value)}
            placeholder={search.placeholder || t("settings-extensionview.search")}
            aria-label={search.placeholder || t("settings-extensionview.search")}
            spellCheck={false}
            autoComplete="off"
            className={cx(inputClass, "pl-8")}
          />
        </label>
      )}
      {filter && (
        <select
          aria-label={filter.title || filter.name}
          value={filterValue}
          disabled={!!busy}
          onChange={(e) => onFilter(e.target.value)}
          className={cx(inputClass, "w-auto max-w-[200px] shrink-0")}
        >
          {filter.choices.map((c) => (
            <option key={c.value} value={c.value}>
              {c.title || c.value}
            </option>
          ))}
        </select>
      )}
      {busy && <Spinner />}
    </div>
  );
}

/** A view's tabs (UI version 4): a row of them under the title, the chosen one underlined; scrolls sideways when narrow. */
export function Tabs({ tabs, value, busy, onChoose }: { tabs: UITabs; value: string; busy: string; onChoose: (v: string) => void }) {
  return (
    <div role="tablist" aria-label={tabs.name} className="-mb-2 flex items-end gap-1 overflow-x-auto border-b border-line px-1 focus-ring-inset">
      {tabs.items.map((it) => {
        const on = it.value === value;
        return (
          <button
            key={it.value}
            type="button"
            role="tab"
            aria-selected={on}
            disabled={!!busy && !on}
            onClick={() => onChoose(it.value)}
            className={cx(
              "relative flex h-9 shrink-0 items-center gap-1.5 px-3 text-meta whitespace-nowrap transition-colors",
              on ? "font-semibold text-ink" : "text-ink-3 enabled:hover:text-ink",
            )}
          >
            {it.title || it.value}
            {it.badge && <span className="rounded-full bg-field px-1.5 text-[length:var(--extension-meta-size)] leading-[18px] font-medium text-ink-2 tabular-nums">{it.badge}</span>}
            {busy === tabs.action.id && on && <Spinner size={10} />}
            {on && <span className="absolute inset-x-2 -bottom-px h-[2px] rounded-full bg-accent" />}
          </button>
        );
      })}
    </div>
  );
}
