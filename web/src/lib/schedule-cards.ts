import { scheduleTools } from "./persona-action-cards";
import { toolString } from "./persona-tool-address";
import { personaToolCall } from "./persona-tool-call";
import type { Step } from "./timeline-types";

export function scheduleCard(step: Step) {
  if (step.kind !== "tool") return null;
  const call = personaToolCall(step.use, scheduleTools);
  if (!call) return null;
  const { args } = call;
  const prompt = toolString(args.prompt);
  const first = prompt.split(/\n|(?<=[。！？])|(?<=[.!?])\s/, 1)[0].trim();
  const result = step.result?.text ?? "";
  const cancelled = call.name === "schedule_cancel";
  const failed = step.result?.is_error || ["failed", "denied", "blocked", "timed_out", "interrupted"].includes(step.result?.outcome?.status ?? "");
  const status: "failed" | "pending" | "cancelled" | "saved" = failed ? "failed" : !step.result ? "pending" : cancelled ? "cancelled" : "saved";
  // The schedule tool returns its effective rule and first date when a run changes its own schedule.
  const interval = /\b(?:Scheduled \S+ every |now repeats every |already repeats \(every )([^,;()]+?)(?= by itself|[,;)]|$)/.exec(result)?.[1];
  const every = interval || toolString(args.every);
  const cron = toolString(args.cron) || /\bcron `([^`]+)`/.exec(result)?.[1] || "";
  const at = /\b(\d{2}-\d{2} \d{2}:\d{2}) (?:Mon|Tue|Wed|Thu|Fri|Sat|Sun)\b/.exec(result)?.[1] ?? toolString(args.at);
  return { tool: call.name, title: toolString(args.title) || first, preview: prompt !== first || !!args.title ? prompt : "", every, cron, at, status };
}
