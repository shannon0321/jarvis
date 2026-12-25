import { Suspense, type ReactElement } from "react";
import { t } from "../../i18n";
import { useAnswerFailure, usePendingLine } from "../../lib/card-answer";
import { answerBlock, sessionCan } from "../../lib/format";
import { interactionDraftKey } from "../../lib/interaction-drafts";
import { lazyPage } from "../../lib/lazy-page";
import { getSession, useStore } from "../../lib/store";
import type { Interaction } from "../../lib/types";
import { useChildRow } from "../../lib/use-child-sessions";
import { useVoiceAsking } from "../../lib/voice/calls";
import { Loading } from "../../ui/atoms";
import { ElicitationCard } from "./ElicitationCard";
import { InteractionCardFrame } from "./InteractionCardFrame";
import { InteractiveTerminalCard } from "./InteractiveTerminalCard";
import { PermissionCard } from "./PermissionCard";
import { QuestionCard } from "./QuestionCard";
import { MultiScreenCard, PlainScreenCard } from "./ScreenCards";
import { SecretHandoffCard } from "./SecretHandoffCard";
import { lateLines, permissionFrom } from "./interaction-attribution";
import { CardPresentation } from "./interaction-card-context";
import { interactionCardSummary, interactionPresentation, type InteractionPresentation } from "./interaction-card-model";

const ConnectionApproval = lazyPage(() => import("./ConnectionApproval").then((m) => m.ConnectionApproval));
const CommandScreenCard = lazyPage(() => import("./CommandScreenCard").then((m) => m.CommandScreenCard));
const CardBlockedLine = lazyPage(() => import("./CardBlockedLine").then((m) => m.CardBlockedLine));
const ReadOnlyInteractionCard = lazyPage(() => import("./ReadOnlyInteractionCard").then((m) => m.ReadOnlyInteractionCard));

export function InteractionCard({ ix }: { ix: Interaction }) {
  return <InteractionCardContent key={interactionDraftKey(ix)} ix={ix} />;
}

function InteractionCardContent({ ix }: { ix: Interaction }) {
  const presentation = interactionPresentation(ix);
  // The parent's paged child list can hold a more recent capability row than the store.
  const child = useChildRow(ix.machine_id, ix.session_id);
  const session = useStore(() => child ?? getSession(ix.machine_id, ix.session_id));
  const passive = presentation.kind === "plan" || presentation.kind === "unsupported";
  const block = passive ? null : answerBlock(ix, session);
  const { pending, line } = usePendingLine(ix);
  const failure = useAnswerFailure(ix.id);
  const asked = useVoiceAsking(ix);
  // The permission body already shows its source. The handoff card has a different body.
  const from = lateLines(ix) || (ix.folded_under && presentation.kind !== "permission" && presentation.kind !== "connection" ? permissionFrom(ix) : "");
  const about = presentation.kind === "connection" ? "" : interactionCardSummary(ix);
  return (
    <div data-card={ix.id} className="contents">
      <CardPresentation.Provider value={{ asked, sending: line, from, about, failure }}>
        <fieldset disabled={pending || block !== null} className={block ? undefined : "contents"}>
          {renderInteraction(ix, presentation, sessionCan(session, "terminal"))}
        </fieldset>
        {block && <Suspense fallback={null}><CardBlockedLine ix={ix} block={block} /></Suspense>}
      </CardPresentation.Provider>
    </div>
  );
}

function renderInteraction(ix: Interaction, presentation: InteractionPresentation, hasTerminal: boolean): ReactElement {
  switch (presentation.kind) {
    case "connection":
      return <Suspense fallback={null}><ConnectionApproval ix={ix} /></Suspense>;
    case "question":
      return <QuestionCard ix={ix} />;
    case "permission":
      return <PermissionCard ix={ix} />;
    case "secretHandoff":
      return <SecretHandoffCard ix={ix} />;
    case "elicitation":
      return <ElicitationCard ix={ix} />;
    case "terminal":
      return <InteractiveTerminalCard key={presentation.terminalId} ix={ix} />;
    case "screen": {
      const screen = presentation.multi ? <MultiScreenCard ix={ix} dialog={presentation.multi} /> : <PlainScreenCard ix={ix} />;
      return presentation.command ? <Suspense fallback={screen}><CommandScreenCard ix={ix} /></Suspense> : screen;
    }
    case "plan":
    case "unsupported":
      return (
        <Suspense fallback={
          <InteractionCardFrame
            title={presentation.kind === "plan" ? t("lib-interaction-ask.ix_plan") : t("app.title_request")}
            kicker={t("lib-state-labels.needs_you")} waits footer={null}
          >
            <Loading />
          </InteractionCardFrame>
        }>
          <ReadOnlyInteractionCard ix={ix} kind={presentation.kind} hasTerminal={hasTerminal} />
        </Suspense>
      );
  }
}
