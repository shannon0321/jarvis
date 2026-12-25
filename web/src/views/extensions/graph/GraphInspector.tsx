import type { RefObject } from "react";
import { t } from "../../../i18n";
import type { UIAction, UIGraphNode } from "../../../lib/extension-ui";
import { linkHref } from "../../../lib/links";
import { formatDuration } from "../../../lib/turn-labels";
import { Spinner } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { ROW_ICON } from "../ViewBody";
import { Badge, glyphOf } from "../ViewBody6";
import { nodeColor } from "./graph-color";

interface InspectorProps {
  node: UIGraphNode;
  panelRef: RefObject<HTMLElement | null>;
  nowSec: number;
  busy: string;
  onClose: () => void;
  onOpenLink: (url: string, title: string) => void;
  onPress: (action: UIAction) => void;
  canPress?: (action: UIAction) => boolean;
}

export function GraphInspector({ node, panelRef, nowSec, busy, onClose, onOpenLink, onPress, canPress }: InspectorProps) {
  const action = node.action;
  return (
    <aside
      ref={panelRef}
      data-graph-inspector=""
      aria-label={t("extensions-viewbody.graph_inspector")}
      onKeyDown={(e) => {
        if (e.key !== "Escape") return;
        e.preventDefault();
        e.stopPropagation();
        onClose();
      }}
      className="flex max-h-56 shrink-0 flex-col overflow-y-auto border-t border-line bg-surface md:h-full md:max-h-full md:w-[284px] md:border-t-0 md:border-l"
    >
      <div className="sticky top-0 flex items-start gap-1.5 border-b border-line bg-surface px-3 py-2">
        <span aria-hidden className="mt-1.5 size-1.5 shrink-0 rounded-full" style={{ background: nodeColor(node) ?? "var(--ink-3)" }} />
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <div className="flex min-w-0 items-center gap-1.5">
            <span className="min-w-0 flex-1 text-meta font-semibold break-words text-ink">{node.title}</span>
            {node.badge && <Badge badge={node.badge} />}
          </div>
          {node.subtitle && <span className="text-submeta break-words text-ink-3">{node.subtitle}</span>}
        </div>
        <button
          type="button"
          data-graph-inspector-close=""
          aria-label={t("extensions-viewbody.graph_close")}
          title={t("extensions-viewbody.graph_close")}
          onClick={onClose}
          className="touch-hit flex size-6 shrink-0 items-center justify-center rounded-control text-ink-3 transition-colors hover:bg-hover hover:text-ink"
        >
          <Icon name="x" size={13} />
        </button>
      </div>
      {(node.facts?.length || node.started_at !== undefined) && (
        <div className="grid grid-cols-2 gap-1.5 px-3 py-2">
          {node.facts?.map((f, i) => {
            const fg = glyphOf(f.icon, ROW_ICON);
            return (
              <div key={i} className="min-w-0 rounded-lg bg-inset px-2.5 py-1.5">
                {f.label && (
                  <div className="flex items-center gap-1 truncate text-submeta text-ink-3">
                    {fg && <Icon name={fg} size={11} className="shrink-0" />}
                    <span className="truncate">{f.label}</span>
                  </div>
                )}
                <div className="flex items-center gap-1 text-submeta font-medium break-words text-ink tabular-nums">
                  {!f.label && fg && <Icon name={fg} size={11} className="shrink-0 text-ink-3" />}
                  <span className="break-words">{f.value}</span>
                </div>
              </div>
            );
          })}
          {node.started_at !== undefined && (
            <div className="min-w-0 rounded-lg bg-inset px-2.5 py-1.5">
              <div className="truncate text-submeta text-ink-3">{t(node.ended_at === undefined ? "extensions-viewbody.graph_running" : "extensions-viewbody.graph_timeline")}</div>
              <div className="text-submeta font-medium break-words text-ink tabular-nums">{formatDuration((node.ended_at ?? Math.max(nowSec, node.started_at)) - node.started_at)}</div>
            </div>
          )}
        </div>
      )}
      {node.detail && (
        <p className="mx-3 my-2 rounded-card bg-inset px-3 py-2 text-submeta leading-relaxed break-words whitespace-pre-wrap text-ink-2 select-text">{node.detail}</p>
      )}
      {!!node.links?.length && (
        <div className="flex min-w-0 flex-col gap-0.5 px-3 py-2">
          <span className="text-submeta font-medium text-ink-3">{t("extensions-viewbody.graph_links")}</span>
          {node.links.map((l) => (
            <a
              key={`${l.title}\u0000${l.url}`}
              data-graph-inspector-link=""
              href={linkHref(l.url)}
              target="_blank"
              rel="noreferrer noopener"
              title={l.url}
              onClick={(e) => {
                if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey) return;
                e.preventDefault();
                onOpenLink(l.url, l.title);
              }}
              className="flex min-w-0 items-center gap-1 rounded-control px-1.5 py-1 text-submeta font-medium text-accent-ink transition-colors hover:bg-hover"
            >
              <span className="min-w-0 flex-1 truncate">{l.title}</span>
              <Icon name="external" size={12} className="shrink-0" />
            </a>
          ))}
        </div>
      )}
      {action && (
        <div className="px-3 pb-3">
          <button
            type="button"
            data-graph-inspector-action=""
            disabled={(!!busy && busy !== action.id) || !(canPress?.(action) ?? true)}
            aria-busy={busy === action.id || undefined}
            onClick={() => onPress(action)}
            className="inline-flex h-8 w-full items-center justify-center gap-1.5 rounded-control bg-ink px-3 text-label font-medium text-surface transition-colors enabled:hover:opacity-90 disabled:opacity-45"
          >
            {busy === action.id && <Spinner size={12} />}
            {t("extensions-viewbody.graph_open_action")}
          </button>
        </div>
      )}
    </aside>
  );
}
