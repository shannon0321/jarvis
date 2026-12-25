import { interactiveTerminalPane } from "../../lib/harness-capabilities";
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { navigate } from "../../lib/router";
import { canShowTerminal, sessionShellCwd, useSessionView } from "../../lib/session-view";
import { upsertSession } from "../../lib/store";
import type { Session } from "../../lib/types";
import { Loading } from "../../ui/atoms";
import { PageBoundary } from "../PageBoundary";
import { ViewLayer } from "../session/ViewLayer";
import { useSessionShell } from "./use-session-shell";

// The terminal view (TerminalPanel and its stream / cell parsing) loads on demand: most visits only read the chat, so it
// stays out of the main chunk. A page that can switch to it fetches it in the background (loadTerminal below), so the
// first switch does not slide in an empty layer.
const loadTerminal = () => import("../session/TerminalPanel");
const TerminalPanel = lazy(() => loadTerminal().then((m) => ({ default: m.TerminalPanel })));
const SessionFacetStrip = lazy(() => import("./SessionFacetStrip").then((m) => ({ default: m.SessionFacetStrip })));

export function useChatTerminal(mid: string, sid: string, session: Session | undefined, options: {
  inPage?: boolean;
  embedded?: boolean;
  isMain: boolean;
}) {
  const { inPage, embedded, isMain } = options;
  const switchable = Boolean(inPage && canShowTerminal(session));
  const shellCwd = !embedded ? sessionShellCwd(session, isMain) : undefined;
  const shellHere = Boolean(shellCwd);
  const shell = useSessionShell(mid, sid, shellCwd, session?.workspace_id);
  const interactivePane = session?.deleted ? undefined : interactiveTerminalPane(session);
  const terminalID = interactivePane ? `pane:${interactivePane}` : sid;
  const [view, setView] = useSessionView(mid, sid, switchable);
  const diagnostics = session?.facets?.diagnostics;
  const reportsUnhandled = Boolean(diagnostics && diagnostics.unhandled_count > 0);
  const canOpenInteractive = view === "chat" && Boolean(interactivePane);
  // The terminal connects when first shown and stays connected while the page is on screen (the chat is hidden under it,
  // not gone: coming back is instant). In the background, or when the agent stops being reachable, it lets the pane go.
  const [termKept, setTermKept] = useState(false);
  if (switchable && view === "term" && !termKept) setTermKept(true);
  if (!switchable && termKept) setTermKept(false);
  useEffect(() => {
    // a failed prefetch is not an error yet: the lazy load retries it on the switch, under PageBoundary
    if (switchable) loadTerminal().catch(() => {});
  }, [switchable]);
  const viewNow = useRef(view);
  viewNow.current = view;
  useEffect(() => {
    const hide = () => document.visibilityState === "hidden" && viewNow.current !== "term" && setTermKept(false);
    document.addEventListener("visibilitychange", hide);
    return () => document.removeEventListener("visibilitychange", hide);
  }, []);
  // one function while this chat stays put: the header takes it, and must not draw again for every pushed item
  const openTerminal = useCallback(
    () => (switchable ? setView("term") : navigate({ name: "session", mid, sid, view: "term" })),
    [switchable, setView, mid, sid],
  );
  const alive = useRef(false);
  useLayoutEffect(() => {
    alive.current = true;
    return () => { alive.current = false; };
  }, []);
  const captureSendPage = useCallback(() => inPage ? location.href : undefined, [inPage]);
  const afterSend = useCallback((page: string | undefined, began: Session | undefined, terminalCommand: boolean) => {
    const stillOnPage = Boolean(page && alive.current && location.href === page);
    if (began?.session_id && began.session_id !== sid) {
      upsertSession({ ...began, machine_id: mid });
      if (stillOnPage) navigate({ name: "session", mid, sid: began.session_id }, true);
    } else if (switchable && terminalCommand && stillOnPage) setView("term");
  }, [mid, sid, switchable, setView]);
  return { switchable, shellHere, shell, view, viewNow, setView, openTerminal, captureSendPage, afterSend,
    diagnostics, reportsUnhandled, canOpenInteractive, interactivePane, terminalID, termKept };
}

export function ChatTerminalLayers({ mid, sid, session, terminal, termLayer }: {
  mid: string;
  sid: string;
  session?: Session;
  terminal: Pick<ReturnType<typeof useChatTerminal>, "shellHere" | "shell" | "switchable" | "termKept" | "view" | "terminalID" | "interactivePane">;
  termLayer: React.RefObject<HTMLDivElement | null>;
}) {
  const { shellHere, shell, switchable, termKept, view, terminalID, interactivePane } = terminal;
  return <>
      {shellHere && shell.terminal && (
        <ViewLayer on={shell.open} from="end" enter>
          <PageBoundary page={"shell:" + mid + "/" + sid}>
            <Suspense fallback={<div className="flex h-full items-center justify-center"><Loading /></div>}>
              <TerminalPanel key={shell.terminal} mid={mid} sid={shell.terminal} cwd={session?.cwd} singlePane embedded />
            </Suspense>
          </PageBoundary>
        </ViewLayer>
      )}
      {switchable && termKept && (
        <ViewLayer on={view === "term"} from="end" enter layerRef={termLayer}>
          {/* Files opens beside it from the page's header; the page's header is the panel's, so the panel keeps a toolbar of its own controls ("Single pane" / "Full view"…) */}
          <PageBoundary page={`term:${mid}/${sid}`}>
            <Suspense fallback={<div className="flex h-full items-center justify-center"><Loading /></div>}>
              <TerminalPanel key={terminalID} mid={mid} sid={terminalID} cwd={interactivePane ? session?.cwd : undefined} singlePane={Boolean(interactivePane)} embedded />
            </Suspense>
          </PageBoundary>
        </ViewLayer>
      )}
  </>;
}

export function ChatTerminalFacets({ session, terminal, onClose }: {
  session?: Session;
  terminal: Pick<ReturnType<typeof useChatTerminal>, "diagnostics" | "reportsUnhandled" | "canOpenInteractive" | "openTerminal">;
  onClose?: () => void;
}) {
  const { reportsUnhandled, canOpenInteractive, diagnostics, openTerminal } = terminal;
  if (!reportsUnhandled && !canOpenInteractive) return null;
  return <Suspense fallback={null}>
    <SessionFacetStrip diagnostics={reportsUnhandled ? diagnostics : undefined}
      interactiveTerminal={session?.facets?.interactive_terminal}
      onOpenTerminal={canOpenInteractive ? () => { openTerminal(); onClose?.(); } : undefined} />
  </Suspense>;
}
