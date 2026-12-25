// The model panel's columns on a wide screen (#12315, after T3 Code's composer picker): the launchers on the left, the
// chosen launcher's models in the middle (ModelPanel draws them with Row), the thinking levels of the model under the
// pointer (else the one that runs) on the right, and a footer with what that model adds: its speed, Claude Code's
// ultracode. A launcher that can't take a pick here says why in its tooltip and once above its models, not as a line
// under every such launcher. A narrow screen keeps the single launcher-first column (LauncherRow).
import type { ReactNode } from "react";
import { t } from "../../i18n";
import { shownEffort, type PanelProvider, type PanelRow, type PanelState } from "../../lib/model-panel";
import { weeklyQuota, type LauncherQuotaAnswer } from "../../lib/quota";
import { effortTitle } from "../../lib/session-actions";
import { cx } from "../atoms";
import { Icon } from "../icons";
import { ProviderMark } from "./ProviderMark";

/** The left column's entry for the saved setups (favorites, then recent). */
export const SAVED_SIDE = "\nsaved";

const ENTRY =
  "flex min-h-8 w-full min-w-0 items-center gap-2 rounded-control px-2.5 py-1 text-left text-meta transition-[background-color,box-shadow,color] duration-150 enabled:hover:bg-hover disabled:cursor-not-allowed";
const ENTRY_SELECTED = "bg-side-on font-medium text-ink enabled:hover:bg-side-on";

export function LauncherColumn({ providers, state, quotas, side, saved, frozen, onSide }: {
  providers: PanelProvider[];
  state: PanelState;
  quotas?: Readonly<Record<string, LauncherQuotaAnswer>>;
  /** The entry chosen: a provider's id or SAVED_SIDE. */
  side: string;
  /** There are saved setups to list. */
  saved: boolean;
  frozen: boolean;
  onSide: (side: string) => void;
}) {
  return (
    <div role="group" aria-label={t("ui-modelpanel.launchers")} data-panel-launchers className="flex w-[180px] min-[900px]:w-[200px] shrink-0 flex-col gap-px overflow-y-auto overscroll-contain border-r border-line p-1.5 focus-ring-inset">
      {saved && (
        <button type="button" data-panel-side={SAVED_SIDE} aria-pressed={side === SAVED_SIDE} disabled={frozen} onClick={() => onSide(SAVED_SIDE)} className={cx(ENTRY, side === SAVED_SIDE && ENTRY_SELECTED)}>
          <span className="flex size-4 shrink-0 items-center justify-center text-favorite-star">
            <Icon name="star" size={14} className="fill-current" />
          </span>
          <span className="min-w-0 flex-1 truncate">{t("ui-modelpanel.quick_picks")}</span>
        </button>
      )}
      {providers.map((p) => {
        const label = p.name;
        const named = p.idNote ? `${label} (${p.idNote})` : label;
        const why = p.unavailable || p.locked;
        const current = state.current?.provider === p.id;
        const quota = weeklyQuota(quotas?.[p.id]);
        const chosen = side === p.id;
        return (
          <button
            key={p.id}
            type="button"
            data-panel-side={p.id}
            aria-pressed={chosen}
            aria-description={why || p.launchWarning}
            title={why || p.launchWarning ? `${named}: ${why || p.launchWarning}` : named}
            disabled={frozen}
            onClick={() => onSide(p.id)}
            className={cx(ENTRY, chosen && ENTRY_SELECTED, why && !chosen && "text-ink-3")}
          >
            <ProviderMark engine={p.engine} label={p.engineLabel} size={16} />
            <span className="min-w-0 flex-1 truncate">{label}</span>
            {current && <span aria-label={t("ui-modelpanel.current_launcher")} title={t("ui-modelpanel.current_launcher")} className="size-1.5 shrink-0 rounded-full bg-accent" />}
            {quota && <span className={cx("shrink-0 text-submeta tabular-nums", quota.tone === "red" ? "text-red" : quota.tone === "orange" ? "text-attention" : "text-green")}>{quota.remaining}%</span>}
            {p.launchWarning && <span data-launcher-warning className="shrink-0 text-orange"><Icon name="warning" size={12} /></span>}
            {why && <Icon name="info" size={12} className="shrink-0 text-ink-3" />}
          </button>
        );
      })}
    </div>
  );
}

export function LevelColumn({ row, disabled, onLevel }: {
  /** The model under the pointer, else the one that runs, else the list's first; none: nothing to show. */
  row?: PanelRow;
  disabled: boolean;
  onLevel: (effort: string) => void;
}) {
  const model = row?.model;
  const levels = model?.efforts ?? [];
  const now = row && model ? shownEffort(row.setup, model) : "";
  const note = model?.effortUnavailable || model?.effortNote;
  return (
    <div role="group" aria-label={t("ui-modelpanel.effort")} data-panel-levels className="flex w-[176px] min-[900px]:w-[196px] shrink-0 flex-col gap-px overflow-y-auto overscroll-contain border-l border-line p-1.5 focus-ring-inset">
      <div className="flex min-w-0 flex-col gap-0.5 px-2.5 pt-1 pb-1.5 text-submeta text-ink-3">
        <span className="shrink-0">{t("ui-modelpanel.effort")}</span>
        {model && <span data-panel-level-model title={model.name} className="line-clamp-2 min-w-0 leading-[1.35] break-words text-ink-2">{model.name}</span>}
      </div>
      {model && levels.length > 0 &&
        levels.map((e) => (
          <button
            key={e}
            type="button"
            data-panel-level={e}
            aria-pressed={e === now}
            disabled={disabled || Boolean(model.effortUnavailable)}
            onClick={() => onLevel(e)}
            className={cx(ENTRY, e === now && ENTRY_SELECTED, "disabled:opacity-50")}
          >
            <span className="min-w-0 flex-1 truncate">{effortTitle(e)}</span>
            {e === model.defaultEffort && <span className="shrink-0 text-submeta text-ink-3">{t("ui-modelpanel.recommended")}</span>}
            {e === now && <Icon name="check" size={13} className="shrink-0 text-ink" />}
          </button>
        ))}
      {model && !levels.length && now && (
        <div
          data-panel-level-current={now}
          className="flex min-h-8 items-center gap-2 rounded-control bg-side-on px-2.5 py-1 text-meta font-medium text-ink"
        >
          <span className="min-w-0 flex-1 truncate">{effortTitle(now)}</span>
          <Icon name="check" size={13} className="shrink-0 text-ink-2" />
        </div>
      )}
      {model && !levels.length && !note && !now && <p className="px-2.5 text-label leading-[1.4] text-ink-3">{t("ui-modelpanel.no_levels")}</p>}
      {note && <p className="px-2.5 pt-2 text-label leading-[1.4] text-ink-3">{note}</p>}
    </div>
  );
}

/** Standard or Fast (Codex's priority speed, where the model has it), as one control of two halves. */
export function SpeedSwitch({ fast, disabled, onFast }: { fast: boolean; disabled: boolean; onFast: (on: boolean) => void }) {
  const half = (on: boolean, label: ReactNode, name: string) => (
    <button
      type="button"
      data-panel-speed={on ? "fast" : "standard"}
      aria-pressed={fast === on}
      aria-label={name}
      title={on ? t("ui-modelpanel.fast") : undefined}
      disabled={disabled}
      onClick={() => fast !== on && onFast(on)}
      className={cx(
        "flex h-7 items-center gap-1 rounded-[7px] px-2.5 text-label whitespace-nowrap transition-[background-color,box-shadow,color] duration-150 disabled:cursor-not-allowed disabled:opacity-50",
        fast === on ? "bg-float font-medium text-ink shadow-hairline" : "text-ink-2 enabled:hover:text-ink",
      )}
    >
      {label}
    </button>
  );
  return (
    <div role="group" aria-label={t("ui-modelpanel.speed")} className="flex shrink-0 items-center rounded-control bg-inset p-0.5">
      {half(false, t("ui-modelpanel.speed_standard"), t("ui-modelpanel.speed_standard"))}
      {half(
        true,
        <>
          <Icon name="bolt" size={12} className="fill-current" />
          {t("ui-modelpanel.fast_short")}
        </>,
        t("ui-modelpanel.fast_short"),
      )}
    </div>
  );
}
