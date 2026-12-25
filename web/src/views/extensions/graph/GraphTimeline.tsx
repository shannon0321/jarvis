import { useLayoutEffect, useRef, useState } from "react";
import { t } from "../../../i18n";
import { formatDuration } from "../../../lib/turn-labels";
import { cx } from "../../../ui/atoms";
import { Chevron } from "../../../ui/icons/IconTurn";
import { timelineColor } from "./graph-color";
import type { TimedNode } from "./graph-projection";

const STEPS = [15, 60, 300, 900, 3600, 21600, 86400, 604800, 2592000, 31536000];
const DEFAULT_TRACK_WIDTH = 600;
const pad2 = (n: number) => String(n).padStart(2, "0");

/** A tick uses local clock time, or a calendar date at day-sized intervals. */
function clockAt(seconds: number, step: number): string {
  const d = new Date(seconds * 1000);
  if (step >= 86400) return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
  const time = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
  return step < 60 ? `${time}:${pad2(d.getSeconds())}` : time;
}

function endAt(node: TimedNode, nowSec: number) {
  return node.ended_at ?? Math.max(nowSec, node.started_at);
}

function timelineScale(nodes: TimedNode[], nowSec: number, trackWidth: number) {
  const start = Math.min(...nodes.map((node) => node.started_at));
  const end = Math.max(...nodes.map((node) => Math.max(node.started_at, endAt(node, nowSec))));
  const span = Math.max(1, end - start);
  const perTick = Math.max(2, Math.floor(trackWidth / 84));
  const step = STEPS.find((s) => span / s <= perTick) ?? Math.max(STEPS[STEPS.length - 1], Math.ceil(span / perTick));
  const ticks: number[] = [];
  for (let tick = Math.ceil(start / step) * step; tick <= end && ticks.length < perTick + 4; tick += step) ticks.push(tick);
  if (!ticks.length) ticks.push(start, end);
  const offset = (time: number) => `${((time - start) / span) * 100}%`;
  return { offset, span, ticks: ticks.map((tick) => ({ left: offset(tick), label: clockAt(tick, step) })) };
}

interface TimelineProps {
  nodes: TimedNode[];
  nowSec: number;
  open: boolean;
  activeId?: string;
  onToggle: () => void;
  onPick: (id: string) => void;
}

export function GraphTimeline({ nodes, nowSec, open, activeId, onToggle, onPick }: TimelineProps) {
  const track = useRef<HTMLDivElement>(null);
  const [trackWidth, setTrackWidth] = useState(DEFAULT_TRACK_WIDTH);
  useLayoutEffect(() => {
    const el = track.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const measure = () => setTrackWidth(el.clientWidth || DEFAULT_TRACK_WIDTH);
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    measure();
    return () => observer.disconnect();
  }, [open]);

  const { offset, span, ticks } = timelineScale(nodes, nowSec, trackWidth);
  return (
    <div data-graph-timeline="" className="shrink-0 border-t border-line bg-surface">
      <button
        type="button"
        data-graph-timeline-toggle=""
        aria-expanded={open}
        onClick={onToggle}
        className="flex w-full items-center gap-1.5 px-3 py-1.5 text-left"
      >
        <Chevron open={open} className="text-ink-3" />
        <span className="text-submeta font-medium text-ink-2">{t("extensions-viewbody.graph_timeline")}</span>
        <span className="ml-auto text-submeta text-ink-3 tabular-nums">{`${nodes.length} · ${formatDuration(span)}`}</span>
      </button>
      {open && (
        <div className="max-h-40 overflow-y-auto pb-1 focus-ring-inset">
          <div className="flex items-end gap-1.5 px-3">
            <span className="w-[148px] shrink-0" />
            <div ref={track} className="relative h-5 flex-1">
              {ticks.map(({ left, label }, i) => (
                <span
                  key={i}
                  data-graph-timeline-tick=""
                  className="absolute bottom-0 -translate-x-1/2 text-submeta text-ink-3 tabular-nums"
                  style={{ left }}
                >
                  {label}
                </span>
              ))}
            </div>
          </div>
          {nodes.map((node) => {
            const color = timelineColor(node);
            const duration = endAt(node, nowSec) - node.started_at;
            return (
              <button
                key={node.id}
                type="button"
                data-graph-timeline-row={node.id}
                onClick={() => onPick(node.id)}
                className={cx("flex w-full items-center gap-1.5 px-3 text-left transition-colors hover:bg-hover", activeId === node.id && "bg-hover")}
              >
                <span className="flex w-[148px] shrink-0 items-center gap-1.5">
                  <span aria-hidden className="size-1.5 shrink-0 rounded-full" style={{ background: color }} />
                  <span className="min-w-0 flex-1 truncate text-submeta text-ink" title={node.title}>{node.title}</span>
                </span>
                <span className="relative h-6 flex-1">
                  {ticks.map(({ left }, i) => (
                    <span key={i} aria-hidden className="absolute inset-y-0 border-l border-line" style={{ left }} />
                  ))}
                  <span
                    data-graph-timeline-bar={node.id}
                    className="absolute top-1/2 h-2.5 -translate-y-1/2 rounded-xs"
                    style={{ left: offset(node.started_at), width: `max(4px, ${(duration / span) * 100}%)`, background: color }}
                  />
                </span>
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}
