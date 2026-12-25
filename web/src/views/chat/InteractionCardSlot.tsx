import { Component, Suspense, useEffect, useLayoutEffect, useRef, type ErrorInfo, type ReactNode } from "react";
import { t } from "../../i18n";
import { cardEntry } from "../../lib/card-focus";
import { isChunkError, recoverChunk } from "../../lib/chunk-error";
import { reportBoundary } from "../../lib/error-reports";
import { lazyPage } from "../../lib/lazy-page";
import { useStore } from "../../lib/store";
import { cardToolName } from "../../lib/turn-labels";
import type { Interaction } from "../../lib/types";
import { Button, Loading } from "../../ui/atoms";
import { CardFrame } from "../../ui/CardFrame";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { interactionCardSummary } from "./interaction-card-model";

// The cards come with the first question, not with the first screen.
const Card = lazyPage(() => import("./InteractionCard").then((m) => m.InteractionCard), { idle: true });
export const loadInteractionCard = Card.preload;

/** Fetches the cards' code as the first question reaches the page, before anything draws it. Draws nothing. */
export function InteractionCardAhead() {
  const asked = useStore((s) => s.interactions.length > 0);
  useEffect(() => {
    if (asked) void loadInteractionCard().catch(() => {}); // asked for again as it is drawn
  }, [asked]);
  return null;
}

/** The keyboard sent to a question before its card had come waits on the box around it, and goes on to the card here.
 *  (Suspense runs a layout effect again as it shows what it held back.) */
export function CardArrival() {
  const at = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    const box = at.current?.closest<HTMLElement>("[data-task-evidence]");
    if (box && box === document.activeElement) cardEntry(box)?.focus({ preventScroll: true });
  }, []);
  return <span ref={at} hidden />;
}

/** What is asked, in the card's place: a tool by the name its card gives it. */
function Waiting({ ix, actions, children }: { ix: Interaction; actions?: ReactNode; children: ReactNode }) {
  const asks = ix.kind === "permission" ? t("chat-interactions.permission_title", { tool: cardToolName(ix) }) : interactionCardSummary(ix);
  return (
    <CardFrame kind="ask" ariaLabel={asks} title={asks} data={{ "data-pending-card": "" }} className="shrink-0"
      identity={<span className="text-submeta font-medium text-attention">{t("lib-state-labels.needs_you")}</span>} identityClassName="pe-12" actionsBar actions={actions}>
      {children}
    </CardFrame>
  );
}

/** A question's card. What is asked keeps its place while the card's code is on its way and when it does not come: then
 *  with a retry of its own, and the shared Web recovery when that fails too. */
export class InteractionCard extends Component<{ ix: Interaction; children?: ReactNode }, { error: unknown }> {
  state = { error: null as unknown };
  failures = 0;

  static getDerivedStateFromError(error: unknown) {
    return { error };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    const chunk = isChunkError(error);
    reportBoundary(error, "interaction_card", chunk, info.componentStack);
    if (chunk && this.failures++) recoverChunk(error);
  }

  render() {
    const { ix, children } = this.props;
    if (this.state.error) {
      return (
        <Waiting ix={ix} actions={<Button size="sm" onClick={() => this.setState({ error: null })}>{t("app.retry")}</Button>}>
          <ErrorNotice role="alert" className="border-0 bg-transparent p-0" message={t("chat-interactions.card_load_failed")} description={t("chat-interactions.card_load_hint")} />
        </Waiting>
      );
    }
    return <Suspense fallback={<Waiting ix={ix}><Loading /></Waiting>}>{children ?? <Card ix={ix} />}<CardArrival /></Suspense>;
  }
}
