import { t } from "../../i18n";
import { plainMarkdown } from "../../lib/plain-markdown";
import { isConnectionApproval, isSecretHandoff } from "../../lib/tool-detail";
import type { Interaction, ScreenDialog } from "../../lib/types";
import { cardLine } from "./dock";

export type InteractionPresentation =
  | { kind: "connection" }
  | { kind: "question" }
  | { kind: "permission" }
  | { kind: "secretHandoff" }
  | { kind: "elicitation" }
  | { kind: "terminal"; terminalId: string }
  | { kind: "screen"; multi: ScreenDialog | undefined; command: boolean }
  | { kind: "plan" }
  | { kind: "unsupported" };

export function interactionPresentation(ix: Interaction): InteractionPresentation {
  // Even a malformed connection approval must stay on its protected path.
  if (isConnectionApproval(ix)) return { kind: "connection" };
  const kind = ix.kind;
  switch (kind) {
    case "question": return { kind };
    case "permission": return { kind: isSecretHandoff(ix) ? "secretHandoff" : kind };
    case "elicitation": return { kind };
    case "plan": return { kind };
    case "screen": {
      if (ix.interactive_terminal_id) return { kind: "terminal", terminalId: ix.interactive_terminal_id };
      const dialog = ix.dialog;
      return { kind, multi: dialog?.multi ? dialog : undefined, command: Boolean(dialog?.command) };
    }
    default:
      // The wire can carry a kind that this client does not know.
      kind satisfies never;
      return { kind: "unsupported" };
  }
}

export function interactionCardLine(ix: Interaction): string {
  const line = cardLine(ix);
  return typeof line === "string" && line ? line : t("app.title_request");
}

export function interactionCardSummary(ix: Interaction): string {
  return plainMarkdown(interactionCardLine(ix)).replace(/\s+/g, " ").trim();
}
