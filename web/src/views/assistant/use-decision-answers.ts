import { useRef, useState, useSyncExternalStore } from "react";
import { t } from "../../i18n";
import { onCredentialChange } from "../../lib/api";
import { dismissDecision, sendDecision } from "../../lib/decision-answer";
import {
  draftFor,
  draftReady,
  getDecisionDraftsSnapshot,
  resetDecisionDrafts,
  setDecisionDraft,
  subscribeDecisionDrafts,
  type CardDraft,
} from "../../lib/decision-drafts";
import type { ExternalDecision } from "../../lib/types";
import { toast } from "../../ui/atoms";

export { resetDecisionDrafts };

onCredentialChange(resetDecisionDrafts);

/** What the owner answers `d` with. The draft outlives the card, which closes whenever another question is opened. `quiet`:
 *  Main is on screen and says that the answer arrived, so nothing else does. */
export function useDecisionAnswer(d: ExternalDecision, quiet = false) {
  const draft = draftFor(useSyncExternalStore(subscribeDecisionDrafts, getDecisionDraftsSnapshot, getDecisionDraftsSnapshot), d);
  const [sending, setSending] = useState(false);
  const [sent, setSent] = useState<{ hash: string; choice: string; at: number }>();
  const submitting = useRef(false);

  function edit(next: CardDraft) {
    // what was said of the last answer says nothing of this one
    if (!submitting.current) setDecisionDraft(d, next);
  }

  async function submit(answer = draft) {
    if (submitting.current || !draftReady(d, answer)) return;
    submitting.current = true;
    setSending(true);
    if (answer !== draft) setDecisionDraft(d, answer);
    const arrived = await sendDecision(d, answer);
    submitting.current = false;
    setSending(false);
    if (!arrived) return;
    const { choice, preset } = arrived;
    setSent({ hash: d.state_hash, choice, at: Date.now() });
    if (!quiet) toast(t(preset ? `decisions.done_${preset.on_pick}` : "decisions.custom_done"), "ok");
  }

  return { draft, sending, settled: sent?.hash === d.state_hash ? sent : undefined, edit, submit, dismiss: () => dismissDecision(d) };
}
