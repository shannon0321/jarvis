// Inline interactive entity reference rendered inside main-chat assistant
// Markdown replies. Preserves the original ID text and inline-code feel while
// adding a subtle link treatment, live status dot, real-time hover/focus
// preview, and lazy P1 click-time resolution.

import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { t } from "../i18n";
import {
  activateEntityReference,
  openEntityCandidate,
  useEntityReferenceLive,
  type EntityReferenceOverlayPayload,
  type EntityTone,
} from "../lib/entity-reference-live";
import type { EntityReferenceKind } from "../lib/entity-references";
import { useLinkManager } from "../lib/manager-choice";
import { cx } from "./atoms";
import { lazyOverlay } from "./LazyOverlay";
import { copyInlineCode } from "./ReplyBlocks";
import { Mark } from "./WorkMark";

// Loaded strictly on click (never idle: true) so first-screen & idle budgets stay minimal.
const LazyEntityReferenceOverlay = lazyOverlay(() =>
  import("./EntityReferenceOverlay").then((m) => m.EntityReferenceOverlay),
);

function kindLabel(kind: EntityReferenceKind): string {
  switch (kind) {
    case "todo":
      return t("ui-entityref.kind_todo");
    case "agent":
      return t("ui-entityref.kind_agent");
    case "decision":
      return t("ui-entityref.kind_decision");
    case "plan":
      return t("ui-entityref.kind_plan");
  }
}

const DOT_CLASS: Record<EntityTone, string> = {
  working: "bg-status-working",
  needs_you: "bg-amber",
  unread: "bg-green",
  done: "bg-green",
  error: "bg-red",
  muted: "bg-ink-3",
};

// Weighted visual budget (full-width CJK = 2, ASCII = 1) keeps inline title chips compact on desktop and 390px phones.
const MAX_CHIP_UNITS = 34;

function compactChipTitle(title: string): string {
  const normalized = title.replace(/\s+/g, " ").trim();
  let units = 0;
  let out = "";
  for (const ch of normalized) {
    const code = ch.codePointAt(0) ?? 0;
    const width = code > 0x2e7f ? 2 : 1;
    if (units + width > MAX_CHIP_UNITS) {
      return `${out.trimEnd()}…`;
    }
    units += width;
    out += ch;
  }
  return normalized;
}

export interface EntityReferenceProps {
  kind: EntityReferenceKind;
  raw: string;
  id: string;
  machine?: string;
  bareHex?: boolean;
  inlineCode?: boolean;
  gap?: string;
  taskHref?: string;
  children?: ReactNode;
}

export function EntityReference({ kind, raw, id, machine, bareHex, inlineCode, gap, taskHref }: EntityReferenceProps) {
  const manager = useLinkManager();
  const ref = useMemo(() => ({ kind, raw, id, machine, bareHex }), [kind, raw, id, machine, bareHex]);
  const live = useEntityReferenceLive(ref, manager);
  const href = taskHref ?? live.href;
  const [previewOpen, setPreviewOpen] = useState(false);
  const [previewPos, setPreviewPos] = useState<{ left: number; top: number; below: boolean } | null>(null);
  const [busy, setBusy] = useState(false);
  const [overlay, setOverlay] = useState<EntityReferenceOverlayPayload | null>(null);
  const anchorRef = useRef<HTMLSpanElement | null>(null);
  const tipRef = useRef<HTMLSpanElement | null>(null);
  const closeTimer = useRef<number | null>(null);
  const tipId = useId();

  const cancelClose = () => {
    if (closeTimer.current !== null) {
      window.clearTimeout(closeTimer.current);
      closeTimer.current = null;
    }
  };
  const openPreview = () => {
    cancelClose();
    const rect = anchorRef.current?.getBoundingClientRect();
    if (rect) {
      const below = rect.top < 110;
      const maxLeft = typeof window !== "undefined" ? Math.max(8, window.innerWidth - 296) : rect.left;
      const left = Math.max(8, Math.min(rect.left, maxLeft));
      setPreviewPos({ left, top: below ? rect.bottom : rect.top, below });
    } else {
      setPreviewPos({ left: 8, top: 8, below: true });
    }
    setPreviewOpen(true);
  };
  const closePreviewNow = () => {
    cancelClose();
    setPreviewOpen(false);
  };
  const scheduleClose = () => {
    cancelClose();
    closeTimer.current = window.setTimeout(() => {
      closeTimer.current = null;
      setPreviewOpen(false);
    }, 120);
  };
  const onFocusLeave = (e: React.FocusEvent<HTMLElement>) => {
    const next = e.relatedTarget as Node | null;
    if (anchorRef.current?.contains(next) || tipRef.current?.contains(next)) return;
    closePreviewNow();
  };
  useEffect(() => cancelClose, []);

  // Bare 8-char hex that does not match any real session stays completely unlinked plain text / copyable code.
  if (bareHex && !live.clickable) {
    if (inlineCode) {
      return (
        <code
          className="focus-ring"
          role="button"
          tabIndex={0}
          title={t("ui-markdown.copy")}
          onClick={copyInlineCode}
          onKeyDown={copyInlineCode}
          data-copy-code
          data-gap={gap}
        >
          {raw}
        </code>
      );
    }
    return <>{raw}</>;
  }

  const runActivate = (openInNewTab: boolean) => {
    if (taskHref) {
      openEntityCandidate({ kind: "todo", id: raw }, openInNewTab);
      return;
    }
    if (busy) return;
    setBusy(true);
    void activateEntityReference(ref, manager, live.match, setOverlay, openInNewTab).finally(() => setBusy(false));
  };

  const onLinkClick = (e: React.MouseEvent<HTMLAnchorElement>) => {
    if (e.defaultPrevented) return;
    if (window.getSelection()?.toString()) return;
    const mod = e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0;
    if (mod) {
      // Preserve native browser new-tab behavior when a direct href is already known.
      if (href) return;
      if (e.button === 0 && (e.metaKey || e.ctrlKey)) {
        e.preventDefault();
        runActivate(true);
      }
      return;
    }
    e.preventDefault();
    runActivate(false);
  };

  const onLinkKeyDown = (e: React.KeyboardEvent<HTMLAnchorElement>) => {
    if (e.key === "Enter" || e.key === " ") {
      if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && href) return;
      e.preventDefault();
      runActivate(e.metaKey || e.ctrlKey);
    }
  };

  const kindText = kindLabel(kind);
  const resolvedTitle = live.title?.trim() || undefined;
  const hasTitle = Boolean(resolvedTitle && resolvedTitle !== raw && resolvedTitle !== id);
  const displayText = hasTitle ? compactChipTitle(resolvedTitle!) : raw;
  const fullId = live.match.status === "unique" && live.match.candidate ? live.match.candidate.id : raw;
  const summaryParts = [
    kindText,
    resolvedTitle,
    fullId,
    live.machineName,
    live.archived ? t("ui-entityref.archived") : undefined,
    live.statusLabel,
    live.why,
    !resolvedTitle ? live.hint : undefined,
  ].filter(Boolean);
  const nativeTitle = summaryParts.join(" · ");

  return (
    <span
      ref={anchorRef}
      className="entity-ref relative inline-flex max-w-full items-baseline align-baseline"
      data-entity-ref={kind}
      data-entity-id={id}
      data-entity-raw={raw}
      data-entity-busy={busy ? "true" : undefined}
      data-gap={gap}
      onMouseEnter={openPreview}
      onMouseLeave={scheduleClose}
      onFocus={openPreview}
      onBlur={onFocusLeave}
    >
      <a
        href={href}
        role={href ? undefined : "button"}
        tabIndex={0}
        aria-describedby={previewOpen ? tipId : undefined}
        aria-label={nativeTitle ? `${displayText} (${nativeTitle})` : displayText}
        title={previewOpen ? undefined : nativeTitle}
        onClick={onLinkClick}
        onKeyDown={onLinkKeyDown}
        className={cx(
          "entity-ref-link inline-flex items-baseline gap-1 rounded-chip text-link transition-colors",
          !hasTitle && inlineCode && "font-mono",
          busy && "opacity-70",
        )}
      >
        {live.mark ? <span className="self-center"><Mark state={live.mark} task={fullId} inline calm /></span> : live.tone && (
          <span
            aria-hidden
            data-entity-dot={live.tone}
            className={cx("entity-ref-dot inline-block size-1.5 shrink-0 self-center rounded-full", DOT_CLASS[live.tone])}
          />
        )}
        {hasTitle ? (
          <span data-entity-label="title">{displayText}</span>
        ) : inlineCode ? (
          <code data-linked data-entity-label="id">{raw}</code>
        ) : (
          <span data-entity-label="id">{raw}</span>
        )}
      </a>
      {previewOpen && previewPos && typeof document !== "undefined" && createPortal(
        <span
          ref={tipRef}
          style={{
            position: "fixed",
            left: previewPos.left,
            top: previewPos.top,
            transform: previewPos.below ? undefined : "translateY(-100%)",
          }}
          className={cx("z-50", previewPos.below ? "pt-1.5" : "pb-1.5")}
          onMouseEnter={cancelClose}
          onMouseLeave={scheduleClose}
          onBlur={onFocusLeave}
        >
        <span
          id={tipId}
          role="tooltip"
          data-entity-ref-tooltip
          className="flex w-max max-w-72 flex-col gap-0.5 rounded-control border border-tooltip-border bg-tooltip-bg px-2.5 py-1.5 font-sans text-left text-label leading-snug text-tooltip-fg shadow-float-sm select-none"
        >
          <span className="flex items-center gap-1.5 text-submeta text-tooltip-muted">
            <span>{kindText}</span>
            {live.machineName && (
              <>
                <span aria-hidden>·</span>
                <span data-entity-tooltip-machine>{live.machineName}</span>
              </>
            )}
            {live.archived && (
              <>
                <span aria-hidden>·</span>
                <span data-entity-tooltip-archived>{t("ui-entityref.archived")}</span>
              </>
            )}
            {live.statusLabel && (
              <>
                <span aria-hidden>·</span>
                <span className="inline-flex items-center gap-1 text-tooltip-fg" data-entity-tooltip-status>
                  {/* the card is dark in both themes, and its marks are those of the dark one */}
                  {live.mark ? <span className="dark"><Mark state={live.mark} task={fullId} inline calm /></span>
                    : live.tone && <span aria-hidden className={cx("dark size-1.5 rounded-full", DOT_CLASS[live.tone])} />}
                  {live.statusLabel}
                </span>
              </>
            )}
          </span>
          {resolvedTitle ? (
            <span className="font-medium text-tooltip-fg [overflow-wrap:anywhere]" data-entity-tooltip-title>
              {resolvedTitle}
            </span>
          ) : live.hint ? (
            <span className="text-tooltip-muted" data-entity-tooltip-hint>
              {live.hint}
            </span>
          ) : null}
          {live.why && <span className="text-tooltip-muted [overflow-wrap:anywhere]" data-entity-tooltip-why>{live.why}</span>}
          <span className="font-mono text-submeta text-tooltip-muted [overflow-wrap:anywhere]" data-entity-tooltip-id>
            {fullId}
          </span>
        </span>
        </span>,
        document.body,
      )}
      {overlay && (
        <LazyEntityReferenceOverlay
          open
          payload={overlay}
          onClose={() => setOverlay(null)}
          onSelectCandidate={(candidate) => {
            setOverlay(null);
            openEntityCandidate(candidate, false);
          }}
        />
      )}
    </span>
  );
}

type EntityRefElementProps = {
  "data-kind"?: string;
  "data-raw"?: string;
  "data-id"?: string;
  "data-machine"?: string;
  "data-bare"?: string;
  "data-code"?: string;
  "data-gap"?: string;
  children?: ReactNode;
};

function isEntityKind(value: string | undefined): value is EntityReferenceKind {
  return value === "todo" || value === "agent" || value === "decision" || value === "plan";
}

/** Adapter registered as the `<entity-ref>` Markdown component. */
export function EntityReferenceNode(props: EntityRefElementProps) {
  const kind = props["data-kind"];
  const raw = props["data-raw"] ?? "";
  const id = props["data-id"] ?? raw;
  if (!isEntityKind(kind) || !raw) return <>{props.children}</>;
  return (
    <EntityReference
      kind={kind}
      raw={raw}
      id={id}
      machine={props["data-machine"] || undefined}
      bareHex={props["data-bare"] === "1"}
      inlineCode={props["data-code"] === "1"}
      gap={props["data-gap"] || undefined}
    >
      {props.children}
    </EntityReference>
  );
}
