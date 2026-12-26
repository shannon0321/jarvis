import { Suspense, type ReactNode } from "react";
import type { UIAction, UIItem } from "../../../lib/extension-ui-model";
import { lazyPage } from "../../../lib/lazy-page";
import { Loading } from "../../../ui/atoms";
import { scrollBehavior } from "../../../ui/stream/motion";
import { ChartFrame, LABEL_H, plotHeight } from "../ChartFrame";
import { ExtensionChart } from "../view-sections-lazy";
import type { SectionProps } from "./shared";

// UI version 4's code hosting items (CodeViews.tsx, DiffReview.tsx) are their own chunks too: only an extension's code
// review or file browser draws them, never the assistant's cards (AssistantCard.tsx), which bring ViewBody into the
// app's first chunk (#1794). They load with the first such item, not at idle (lib/lazy-page.ts), and each is drawn under
// CodeItem's Suspense, so the page-level one never shows.
const codeViews = () => import("../CodeViews");
const Header = lazyPage(() => codeViews().then((m) => m.Header));
const Breadcrumb = lazyPage(() => codeViews().then((m) => m.Breadcrumb));
const FileTree = lazyPage(() => codeViews().then((m) => m.FileTree));
const CodeView = lazyPage(() => codeViews().then((m) => m.CodeView));
const CommentThread = lazyPage(() => codeViews().then((m) => m.CommentThread));
const Composer = lazyPage(() => codeViews().then((m) => m.Composer));
const DiffView = lazyPage(() => import("../DiffReview").then((m) => m.DiffView));

// UI version 10's graph canvas (ViewBody10.tsx) is a chunk of its own as well: only an extension's page or card with a
// graph draws it, so it stays out of the first screen and the idle preload. It loads with the first view that has one;
// meanwhile the space keeps its height and shows nothing (the graph is a canvas of its own, not a row). A compact
// card's fallback mirrors the drawn card's own wrapper (px-4 py-3 around the 200 px preview), so the card does not
// jump when the chunk arrives. The canvas reads whose view it is from lib/extension-owner.tsx's context.
const GraphCanvas = lazyPage<{
  item: UIItem;
  compact?: boolean;
  busy: string;
  onPress: (a: UIAction, destructive?: boolean) => void;
  canPress?: (a: UIAction) => boolean;
}>(() => import("../ViewBody10").then((m) => m.GraphCanvas));

function CodeItem({ children }: { children: ReactNode }) {
  return <Suspense fallback={<Loading />}>{children}</Suspense>;
}

/** Scrolls the page to a file's diff (a file tree without an action, on a page of diffs). */
function revealDiff(path: string) {
  const el = [...document.querySelectorAll<HTMLElement>("[data-diff-path]")].find((e) => e.dataset.diffPath === path);
  el?.scrollIntoView({ behavior: scrollBehavior(), block: "start" });
}

type LazyItemProps = Pick<
  SectionProps,
  "compact" | "busy" | "onPress" | "canPress" | "locked" | "onAct" | "onPicked" | "draft" | "local" | "nativeFetch" | "nativeAvailable"
> & { item: UIItem };

export function CodeDiffItem({ item: it, compact, busy, onPress, canPress, locked, onAct, onPicked, draft, local, nativeFetch, nativeAvailable }: LazyItemProps) {
  const code = { act: onAct ?? ((a: UIAction) => onPress(a)), busy: locked ? busy || "stream-locked" : busy, reveal: revealDiff, local, fetch: nativeFetch, canFetch: nativeAvailable };
  switch (it.type) {
    case "header":
      return <CodeItem><Header item={it} native={!!local} /></CodeItem>;
    case "breadcrumb":
      return <CodeItem><Breadcrumb item={it} {...code} /></CodeItem>;
    case "file_tree":
      return <CodeItem><FileTree item={it} onPicked={onPicked} {...code} /></CodeItem>;
    case "code":
      return <CodeItem><CodeView item={it} {...code} /></CodeItem>;
    case "diff":
      return <CodeItem key={local?.identity}><DiffView item={it} {...code} /></CodeItem>;
    case "comment_thread":
      return <CodeItem><CommentThread item={it} {...code} /></CodeItem>;
    case "composer":
      return locked && !local ? null : <CodeItem><Composer item={it} draft={draft} {...code} /></CodeItem>;
    case "chart":
      return (
        // the chart's own frame (header, detail) around an empty plot of its height while its chunk loads, so the
        // page-level Suspense never shows and nothing jumps
        <Suspense fallback={<ChartFrame item={it} compact={compact}><div aria-hidden data-chart-placeholder style={{ height: plotHeight(compact) + LABEL_H }} /></ChartFrame>}>
          <ExtensionChart item={it} compact={compact} />
        </Suspense>
      );
    // UI version 10: a graph is a canvas of its own (ViewBody10.tsx), drawn from its own chunk; the space keeps its
    // height meanwhile, so the page does not jump when it comes in. The canvas itself reads whose view it is (the
    // extension, else the page's own path) from lib/extension-owner.tsx's context, so two owners' graphs never share
    // what a key keeps.
    case "graph":
      return (
        <div className={compact ? "" : "graph-shell"}>
          <Suspense fallback={<div className={compact ? "px-4 py-3" : "graph-canvas w-full"} aria-hidden>{compact && <div className="graph-preview" />}</div>}>
            <GraphCanvas item={it} compact={compact} busy={busy} onPress={onPress} canPress={canPress} />
          </Suspense>
        </div>
      );
    default:
      return null;
  }
}
