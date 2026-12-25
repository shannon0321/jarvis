// The lazy entry point for an extension's interactive graph and compact preview.
import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { t } from "../../i18n";
import { useCloseOnBack } from "../../lib/back-close";
import { ownerContext } from "../../lib/extension-owner";
import type { UIAction, UIItem } from "../../lib/extension-ui";
import { openLink, opensInApp } from "../../lib/links";
import { useLinkManager } from "../../lib/manager-choice";
import { cx, IconButton } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { useEscapeClose, useModalFocus } from "../../ui/overlay";
import { GraphInspector } from "./graph/GraphInspector";
import { GraphOutline } from "./graph/GraphOutline";
import { GraphStage } from "./graph/GraphStage";
import { GraphTimeline } from "./graph/GraphTimeline";
import { layoutGraph } from "./graph/graph-layout";
import { projectGraph, type GraphRow } from "./graph/graph-projection";
import { useGraphCamera, ZOOM_STEP } from "./graph/use-graph-camera";
import { useGraphFades } from "./graph/use-graph-fades";
import { useGraphInput } from "./graph/use-graph-input";
import { useGraphStore } from "./graph/use-graph-store";

export { forgetGraphStores } from "./graph/use-graph-store";

export function GraphCanvas({ item, compact, busy, onPress, canPress }: {
  item: UIItem;
  compact?: boolean;
  busy: string;
  onPress: (a: UIAction, destructive?: boolean) => void;
  canPress?: (a: UIAction) => boolean;
}) {
  const { nodes, edges, layout: mode, direction, selected } = item;
  const scope = useContext(ownerContext) ?? (typeof location !== "undefined" ? location.pathname : "");
  const key = typeof item.key === "string" ? item.key : undefined;
  const { folds, toggleFold, readCamera } = useGraphStore(scope, key, item.folded);
  const [full, setFull] = useState(false);
  const still = Boolean(compact && !full);
  const layout = useMemo(
    () => layoutGraph({ nodes, edges, layout: mode, direction }, folds, still),
    [nodes, edges, mode, direction, folds, still],
  );
  const graph = useMemo(() => projectGraph(nodes ?? [], layout.slots), [nodes, layout.slots]);
  const declared = selected ? graph.byId.get(selected) : undefined;
  const { stage, layer, controls, focusNode, revealNode } = useGraphCamera({
    layout, selectedId: declared?.node.id, attentionId: graph.attentionId, still, full, readCamera,
  });
  useGraphInput(stage, controls, full, still);
  const fades = useGraphFades(graph.rows);

  const [outlineOpen, setOutlineOpen] = useState(true);
  const [timelineOpen, setTimelineOpen] = useState(true);
  const [pickedId, setPickedId] = useState(() => declared?.rich ? selected : undefined);
  const [inspectorOpen, setInspectorOpen] = useState(() => Boolean(declared?.rich));
  const picked = pickedId ? graph.byId.get(pickedId) : undefined;
  const activeId = picked?.node.id;
  const selectedId = activeId ?? declared?.node.id;
  const inspectorNode = inspectorOpen ? picked?.node : undefined;

  const dialog = useRef<HTMLDivElement>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const inspector = useRef<HTMLElement>(null);
  const wasFull = useRef(false);
  useLayoutEffect(() => {
    if (full) {
      wasFull.current = true;
    } else if (wasFull.current) {
      wasFull.current = false;
      // The opener is replaced by the portal and remounted on close.
      if ((!document.activeElement || document.activeElement === document.body) && opener.current?.isConnected) {
        opener.current.focus({ preventScroll: true });
      }
    }
  }, [full]);

  const closeInspector = () => {
    const hadFocusInside = inspector.current?.contains(document.activeElement);
    setPickedId(undefined);
    setInspectorOpen(false);
    if (hadFocusInside) (full ? dialog.current : stage.current)?.focus({ preventScroll: true });
  };
  const closeOverlay = () => {
    if (inspectorNode) closeInspector();
    else setFull(false);
  };
  useModalFocus(dialog, full);
  useEscapeClose(full, closeOverlay);
  useCloseOnBack(full, closeOverlay);

  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000));
  const liveClockNeeded = !still && graph.timed.some((node) => node.ended_at === undefined)
    && (timelineOpen || inspectorNode?.started_at !== undefined && inspectorNode.ended_at === undefined);
  useEffect(() => {
    if (!liveClockNeeded) return;
    const timer = setInterval(() => setNowSec(Math.floor(Date.now() / 1000)), 1000);
    return () => clearInterval(timer);
  }, [liveClockNeeded]);

  const linkManager = useLinkManager();
  const openNodeLink = (url: string, title: string) => {
    if (full && opensInApp(url)) setFull(false);
    openLink(url, title, linkManager);
  };
  const inspect = useCallback((id: string) => {
    setPickedId(id);
    setInspectorOpen(true);
  }, []);
  const selectRow = ({ node, rich }: GraphRow) => {
    setPickedId(node.id);
    if (rich) setInspectorOpen(true);
  };
  const navigateToRow = (row: GraphRow) => {
    focusNode(row.node.id);
    selectRow(row);
  };
  const pressAction = (action: UIAction | undefined) => {
    if (action && (canPress?.(action) ?? true)) onPress(action);
  };

  const canvas = (
    <GraphStage
      stage={stage}
      layer={layer}
      layout={layout}
      rows={graph.rows}
      still={still}
      busy={busy}
      selectedId={selectedId}
      folds={folds}
      fades={fades}
      onReveal={revealNode}
      onInspect={inspect}
      onToggleFold={toggleFold}
      onPress={onPress}
      canPress={canPress}
    />
  );

  if (still) {
    return (
      <div className="px-4 py-3">
        <button
          type="button"
          ref={opener}
          aria-label={t("extensions-viewbody.graph_full_screen")}
          title={t("extensions-viewbody.graph_full_screen")}
          onClick={() => setFull(true)}
          className="graph-preview block w-full cursor-zoom-in overflow-hidden rounded-card"
        >
          {canvas}
        </button>
      </div>
    );
  }

  const timelineVisible = graph.timed.length > 0 && timelineOpen;
  const canvasBandClass = full ? "min-h-[180px] md:h-full" : timelineVisible ? "graph-canvas-timed" : "graph-canvas";
  const room = (
    <div
      className={full ? "flex h-full min-h-0 w-full flex-col overflow-hidden rounded-card border border-line bg-surface" : "graph-shell relative flex w-full flex-col"}
      onKeyDown={(e) => {
        if (e.key !== "Escape" || !inspectorNode) return;
        e.preventDefault();
        e.stopPropagation();
        closeInspector();
      }}
    >
      <div className={cx("flex w-full flex-col md:flex-row", full ? "min-h-0 flex-1" : timelineVisible ? "md:graph-canvas-timed" : "md:graph-canvas")}>
        {outlineOpen && graph.rows.length >= 2 && (
          <div className="contents">
            <GraphOutline
              rows={graph.rows}
              selectedId={selectedId}
              activeId={activeId}
              onCollapse={() => setOutlineOpen(false)}
              onClearSelection={closeInspector}
              onNavigate={navigateToRow}
              onClickRow={(row) => {
                navigateToRow(row);
                if (!row.rich) pressAction(row.node.action);
              }}
              onActivate={(row) => {
                selectRow(row);
                const firstLink = row.node.links?.[0];
                if (firstLink) openNodeLink(firstLink.url, firstLink.title);
                else pressAction(row.node.action);
              }}
            />
          </div>
        )}
        <div className={cx("relative min-w-0 w-full flex-1", !full && "max-md:flex-none", canvasBandClass)}>
          {canvas}
          {!outlineOpen && graph.rows.length >= 2 && (
            <button
              type="button"
              data-graph-outline-toggle=""
              aria-expanded={false}
              aria-label={t("extensions-viewbody.graph_outline")}
              title={t("extensions-viewbody.graph_outline")}
              onClick={() => setOutlineOpen(true)}
              className="touch-hit absolute top-3 left-3 z-[2] hidden size-8 items-center justify-center rounded-full bg-surface/90 text-ink-3 shadow-overlay backdrop-blur transition-colors hover:text-ink md:flex"
            >
              <Icon name="list" size={14} />
            </button>
          )}
          <div className="absolute right-3 bottom-3 z-[2] flex items-center gap-0.5 rounded-full bg-surface/90 p-1 shadow-overlay backdrop-blur">
            {/* round, as the pill that holds them: its radius is theirs and its 4 px of padding */}
            <IconButton icon="minus" label={t("extensions-viewbody.graph_zoom_out")} size={32} className="rounded-full!" onClick={() => controls.current?.zoom(1 / ZOOM_STEP)} />
            <IconButton icon="plus" label={t("extensions-viewbody.graph_zoom_in")} size={32} className="rounded-full!" onClick={() => controls.current?.zoom(ZOOM_STEP)} />
            <IconButton icon="fit" label={t("extensions-viewbody.graph_fit")} size={32} className="rounded-full!" onClick={() => controls.current?.fit()} />
            {!full && <IconButton icon="expand" label={t("extensions-viewbody.graph_full_screen")} size={32} className="rounded-full!" buttonRef={opener} onClick={() => setFull(true)} />}
          </div>
        </div>
        {inspectorNode && <GraphInspector node={inspectorNode} panelRef={inspector} nowSec={nowSec} busy={busy} onClose={closeInspector} onOpenLink={openNodeLink} onPress={onPress} canPress={canPress} />}
      </div>
      {graph.timed.length > 0 && (
        <GraphTimeline
          nodes={graph.timed}
          nowSec={nowSec}
          open={timelineOpen}
          activeId={activeId}
          onToggle={() => setTimelineOpen((open) => !open)}
          onPick={(id) => {
            focusNode(id);
            inspect(id);
          }}
        />
      )}
    </div>
  );

  if (!full) return room;
  return (
    <>
      {/* Keep the card's height while its interactive graph is in the portal. */}
      {compact && (
        <div aria-hidden className="px-4 py-3">
          <div className="graph-preview" />
        </div>
      )}
      {createPortal(
        <div
          ref={dialog}
          role="dialog"
          aria-modal="true"
          aria-label={t("extensions-viewbody.graph")}
          tabIndex={-1}
          className="fixed inset-0 z-40 flex flex-col p-2 outline-none sm:p-4" style={{ background: "var(--page)" }}
        >
          <div className="flex shrink-0 justify-end">
            <IconButton icon="x" label={t("extensions-viewbody.graph_close")} size={36} onClick={() => setFull(false)} />
          </div>
          <div className="relative min-h-0 flex-1">{room}</div>
        </div>,
        document.body,
      )}
    </>
  );
}
