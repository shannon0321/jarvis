import { formatPlainErrorNotice, isTerminalAPIErrorNotice } from "./api-errors";
import { transcriptProse } from "./transcript-prose";
import { isInteractiveUnhandledEventNotice, isUnhandledEventNotice, runtimeRestartPresentation } from "./turn-upcast";
import type { Item } from "./types";

export function isAnswerText(i: Item): boolean {
  return i.role === "assistant" && i.kind === "text" && Boolean(transcriptProse(i.text ?? "").trim());
}

export function noticeNeedsOwnLine(item: Item): boolean {
  return Boolean(isTerminalAPIErrorNotice(item) || item.model_refusal || runtimeRestartPresentation(item) === "show" || isInteractiveUnhandledEventNotice(item));
}

export function lineNotice(item: Item) {
  if (item.model_refusal) return { kind: "refusal" } as const;
  if (isUnhandledEventNotice(item)) return { kind: "unknown" } as const;
  const raw = item.text ?? "";
  const text = formatPlainErrorNotice(raw) ?? raw;
  return { kind: text.includes("\n") || text.length > 60 ? "long" : "short", text } as const;
}
