import { useCallback, useEffect, useId, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import "./ModelPanel.css";
import { t } from "../../i18n";
import {
  engineChoices, modelKey, rowBlock, rowCustomizable,
  type PanelConfig, type PanelProvider, type PanelRow, type PanelScope, type PanelState,
} from "../../lib/model-panel";
import type { ModelSpeed } from "../../lib/model-speed";
import type { LauncherQuotaAnswer } from "../../lib/quota";
import { navigate } from "../../lib/router";
import { settingsHref } from "../../lib/settings-href";
import { cx } from "../atoms";
import { Icon } from "../icons";
import { LauncherColumn, LevelColumn } from "./Columns";
import { SpeedSegments } from "../SpeedPicker";
import { Flyout } from "./Flyout";
import { FollowRow } from "./FollowRow";
import { ModelList } from "./ModelList";
import { Row } from "./Row";
import { usePanelStore } from "./store";
import { useListNavigation } from "./use-list-navigation";
import { useModelActions } from "./use-model-actions";
import { useModelList, type ListAction } from "./use-model-list";
import { usePanelOverlay } from "./use-panel-overlay";

export interface ModelPanelProps {
  /** The element it opens from (the pill); the panel opens above it, right edges aligned. */
  anchor: HTMLElement;
  onClose: () => void;
  providers: PanelProvider[];
  state: PanelState;
  scope: PanelScope;
  /** Applies a whole setup (a row, a favorite, a recent entry); true when it was applied: the panel then records it in
   *  Recent and closes. false: the caller has said why; the panel stays open with the old setup. */
  onPick: (config: PanelConfig) => Promise<boolean>;
  /** A flyout edit (effort, Fast) on the model that runs now: applied at once, the flyout stays open. */
  onApplyCurrent?: (patch: { effort?: string; fast?: boolean }) => Promise<boolean>;
  /** Reads a provider's list again (its group's Retry). */
  onReload?: (provider: string) => void;
  onRecheck?: (provider: string) => Promise<void>;
  /** Forgets a typed model ID (#1644). */
  onForget?: (provider: string, model: string) => void;
  /** Drawn inside the flyout of the model that runs now, under its controls (Claude Code's ultracode switch, #3428). */
  currentExtra?: ReactNode;
  /** The launcher's existing quota answer, read by the chat for this computer; unknown providers have no entry. */
  quotas?: Readonly<Record<string, LauncherQuotaAnswer>>;
  /** A strip above the search (a Persona chat's "Following the default" / "Picked for this chat", #5033). */
  header?: ReactNode;
  /** The speed of the current session or draft, independent of the highlighted model row. */
  currentSpeed?: (onApplied: (speed?: ModelSpeed) => void) => ReactNode;
  /** The overview row for following a default instead of a model of one's own
   *  (New Agent: Model settings › New agent). Checked while `active`; a click applies it, and the panel closes once it did. */
  follow?: {
    active: boolean;
    label: string;
    detail?: string;
    warning?: string;
    onFollow: () => boolean | Promise<boolean>;
  };
  /** The flyout lists the other engines its model runs with here (other providers listing it) and picks one on a click. */
  engines?: boolean;
  /** "How to fix" after the reason under a provider that can't take a pick (New Agent's launcher that failed its check);
   *  the panel closes first. */
  onHelp?: (provider: string) => void;
  /** "Configure models" instead of opening Settings › Model providers from here (a dialog that closes first). */
  onConfigure?: () => void;
  /** A dialog the caller opened about the pick on its way is above the panel: the panel sits under its backdrop and
   *  doesn't close on its clicks, focus or Escape (they are the dialog's). */
  held?: boolean;
}

export function ModelPanel(props: ModelPanelProps): ReactNode {
  const { anchor, onClose, providers, state, scope, quotas, currentExtra, header, currentSpeed, follow, engines, onHelp, onConfigure, onForget, onReload, onRecheck, held } = props;
  const store = usePanelStore(scope);
  const listId = useId();
  const [fly, setFly] = useState<{ key: string; el: HTMLElement; keyboard: boolean } | null>(null);
  const closeFly = useCallback(() => setFly(null), []);
  const { panel, body, columns, phone, leave, style, placed, bodyHeight } = usePanelOverlay(anchor, onClose, held, fly?.el, closeFly);
  const catalog = useModelList(providers, state, store, columns);
  const { view, query, rows, side, sections, levelRow, searchPick } = catalog;
  const searching = view.kind === "search";
  const actions = useModelActions(props, store, columns, state, catalog.selectRow);
  const { live, picking, applying, flash } = actions;
  const recordSpeed = (speed?: ModelSpeed) => {
    const current = state.current;
    if (!current) return;
    const model = providers.find((provider) => provider.id === current.provider)?.models?.find((row) => row.id === current.model);
    const setup = { ...current, speed, fast: undefined };
    actions.recordApplied(setup);
    if (model) store.setOverride(current.provider, modelKey(model), { speed, fast: undefined });
  };
  const keys = useListNavigation(query, sections, fly?.el, placed, () => {
    if (searchPick) void actions.pick(searchPick);
  });

  const flyRow = fly ? rows.find((row) => row.key === fly.key) : undefined;
  useEffect(() => {
    if (fly && (held || !flyRow || !fly.el.isConnected)) closeFly();
  }, [fly, flyRow, held, closeFly]);

  const openFlyout = (key: string, el: HTMLElement, toggle: boolean, keyboard: boolean) => {
    setFly(toggle && fly?.key === key ? null : { key, el, keyboard });
  };
  const actOnList = (action: ListAction) => {
    if (action.kind === "toggle-launcher") closeFly();
    catalog.actOnList(action);
  };
  const chooseSide = (id: string) => {
    closeFly();
    catalog.chooseSide(id);
  };
  const help = onHelp && ((provider: string) => leave(() => onHelp(provider)));
  const levelOff = picking || Boolean(applying) || !levelRow || levelRow.kind === "typed" ||
    (Boolean(rowBlock(levelRow.provider, state, levelRow.current)) && !(levelRow.current && rowCustomizable(levelRow, state, live)));

  const renderRow = (row: PanelRow) => {
    const customizable = rowCustomizable(row, state, live);
    const removes = row.kind === "favorite" || (row.kind === "recent" && Boolean(row.starredUid));
    const detail = rowDetail(row, providers, searching);
    return (
      <Row
        key={row.key}
        row={row}
        asButton
        dense={columns}
        second={detail.text}
        keepSecond={searching || row.kind === "recent" || row.kind === "favorite"}
        describes={detail.describes}
        blocked={rowBlock(row.provider, state, row.current)}
        customizable={customizable}
        flyoutOpen={fly?.key === row.key}
        starred={removes || flash === row.key}
        starRemoves={removes}
        frozen={picking}
        onPick={() => void actions.pick(row)}
        onStar={() => actions.star(row)}
        onCustomize={(el, toggle) => openFlyout(row.key, el, toggle, false)}
        onCustomizeKey={(el) => openFlyout(row.key, el, false, true)}
        onForget={onForget && (() => onForget(row.provider.id, row.model.id))}
      />
    );
  };

  return createPortal(
    <>
      {/* under a dialog's backdrop (z-40) while one asks about the pick, above the page otherwise */}
      <div
        ref={panel}
        role="dialog"
        aria-label={t("ui-modelpanel.list")}
        data-model-panel
        data-held={held || undefined}
        className={cx("fixed flex w-max min-w-[300px] flex-col overflow-hidden rounded-[12px] bg-surface text-ink shadow-overlay", held ? "z-30" : "z-50")}
        style={style}
      >
        <div
          className="flex min-h-0 flex-col"
          style={{
            animation: placed ? "model-panel-content var(--model-panel-fade) var(--model-panel-ease) var(--model-panel-fade-delay) backwards" : undefined,
          }}
        >
          {header && <div className="shrink-0">{header}</div>}
          {currentSpeed && <div className="shrink-0 border-b border-line px-3.5 py-2">{currentSpeed(recordSpeed)}</div>}
          <div className="flex shrink-0 items-center gap-2 border-b border-line px-3.5 py-3 text-ink-3">
            <Icon name="search" size={14} className="shrink-0" />
            <input
              ref={keys.search}
              type="text"
              value={query}
              onChange={(e) => {
                closeFly();
                catalog.setQuery(e.target.value);
              }}
              onKeyDown={keys.searchKey}
              placeholder={t("ui-modelpanel.search")}
              aria-label={t("ui-modelpanel.search")}
              aria-controls={listId}
              spellCheck={false}
              autoComplete="off"
              className="min-w-0 flex-1 bg-transparent text-[13px] text-ink outline-none placeholder:text-ink-3"
            />
          </div>
          <div ref={body} className="flex min-h-0 min-w-0 shrink" style={{ height: bodyHeight }}>
            {columns && <LauncherColumn providers={providers} state={state} quotas={quotas} side={side} saved={Boolean(follow) || catalog.saved} frozen={picking} onSide={chooseSide} />}
            <div className="relative flex min-h-0 min-w-0 flex-1 flex-col">
              <div
                ref={keys.list}
                id={listId}
                role="group"
                aria-label={t("ui-modelpanel.list")}
                aria-busy={picking || undefined}
                onKeyDown={keys.listKey}
                onPointerMove={keys.onPointerMove}
                onPointerLeave={keys.onPointerLeave}
                onFocus={keys.onFocus}
                className={cx("relative flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto overscroll-contain [scrollbar-gutter:stable]", columns ? "p-1.5" : "p-2 pb-3")}
              >
                <div ref={keys.glide} aria-hidden className="pointer-events-none absolute top-0 left-0 z-0 rounded-control bg-hover-2 opacity-0 transition-[transform,height,opacity] duration-(--model-panel-glide) ease-out" />
                {follow && !searching && (!columns || view.kind === "saved") && (
                  <FollowRow follow={follow} frozen={picking} onPick={() => void actions.pickFollow(follow.onFollow)} />
                )}
                {state.busy && <PanelNote text={state.busy} icon="info" />}
                {state.note && <PanelNote text={state.note} icon={state.noteTone ?? "warning"} />}
                <ModelList view={view} columns={columns} state={state} quotas={quotas} frozen={picking}
                  renderRow={renderRow} onAction={actOnList} onHelp={help} onReload={onReload} onRecheck={onRecheck} />
              </div>
            </div>
            {columns && <LevelColumn row={levelRow} disabled={levelOff} onLevel={(effort) => levelRow && void actions.chooseLevel(levelRow, effort)} />}
          </div>
          <div className="flex shrink-0 items-center gap-2 border-t border-line px-3.5 py-[9px]">
            {columns && levelRow?.model.fast && !(currentSpeed && levelRow.current) && (
              <SpeedSegments speeds={["standard", "fast"]} value={levelRow.setup.fast ? "fast" : "standard"} disabled={picking || Boolean(applying) || !rowCustomizable(levelRow, state, live)} onChange={(speed) => void actions.edit(levelRow, { fast: speed === "fast" })} />
            )}
            {columns && levelRow?.kind === "model" && levelRow.current && currentExtra && <div data-panel-extra className="min-w-0">{currentExtra}</div>}
            <button
              type="button"
              onClick={() => leave(() => {
                if (onConfigure) onConfigure();
                else navigate(settingsHref("models", null, phone, null, "providers"));
              })}
              className={cx("flex min-w-0 items-center gap-1.5 text-[13px] whitespace-nowrap text-ink-2 transition-colors duration-150 hover:text-ink", columns && "ml-auto")}
            >
              <Icon name="plus" size={14} className="shrink-0" />
              <span className="truncate">{t("ui-modelpanel.configure")}</span>
            </button>
          </div>
        </div>
      </div>
      {fly && flyRow && panel.current && (
        <Flyout
          rowEl={fly.el}
          panelEl={panel.current}
          instead={phone}
          row={flyRow}
          setup={applying?.key === flyRow.key ? { ...flyRow.setup, ...applying.patch } : flyRow.setup}
          mode={flyRow.kind === "favorite" ? "favorite" : flyRow.customized ? "customized" : "recommended"}
          starred={flyRow.kind === "favorite" || flash === flyRow.key}
          disabled={picking || Boolean(applying)}
          focusOnOpen={fly.keyboard}
          reposition={sections}
          extra={!columns && flyRow.kind === "model" && flyRow.current ? currentExtra : undefined}
          setupElsewhere={columns}
          engines={engines ? engineChoices(providers, flyRow, state) : undefined}
          onEngine={(choice) => void actions.pickEngine(flyRow, choice)}
          onEffort={(effort) => void actions.edit(flyRow, { effort })}
          onFast={currentSpeed && flyRow.current ? undefined : (on) => void actions.edit(flyRow, { fast: on })}
          onReset={() => void actions.reset(flyRow)}
          onStar={() => actions.star(flyRow)}
          onClose={closeFly}
        />
      )}
    </>,
    document.body,
  );
}

function PanelNote({ text, icon }: { text: string; icon: "info" | "warning" }) {
  return (
    <div role="note" className={cx("flex w-0 min-w-full items-start gap-1.5 px-2.5 pt-1.5 pb-1 text-[11px] leading-[1.5]", icon === "info" ? "text-ink-3" : "text-orange")}>
      <Icon name={icon} size={12} className="mt-[2.5px] shrink-0" />
      <span className="min-w-0 break-words">{text}</span>
    </div>
  );
}

function rowDetail(row: PanelRow, providers: PanelProvider[], searching: boolean): { text: string; describes?: boolean } {
  const name = row.provider.name;
  if (row.kind === "typed") return { text: `${name} · ${t("ui-modelpanel.use_typed_note")}` };
  if (row.model.custom) return { text: `${name} · ${t("ui-modelpanel.typed_before")}` };
  if (!searching && row.kind === "model" && (row.model.providerDefault || row.model.id === "default")) {
    const detail = row.model.description ?? "";
    return { text: detail === name ? "" : detail, describes: true };
  }
  if (!searching && row.kind === "model" && providers.some((p) => p.id !== row.provider.id && p.models?.some((m) => m.name === row.model.name))) return { text: name };
  if (!searching && row.kind === "model") return { text: row.model.description ?? "", describes: true };
  return { text: name };
}
