// Shared by connection settings, the Inbox and external delegations.
import type { ReactNode } from "react";
import { t } from "../i18n";
import { a2aBindingKey, a2aStateKey, a2aTone, a2aV1StateKey, a2aV1Tone, type A2ATone } from "../lib/peer-a2a";
import { cx } from "./atoms";

export const A2A_TONE: Record<A2ATone, string> = {
  wait: "bg-field text-ink-2",
  attention: "bg-field text-attention",
  bad: "bg-red-tint text-red",
  ok: "bg-green-tint text-green",
  plain: "bg-field text-ink-3",
};

const PILL = "inline-flex h-5.5 shrink-0 items-center rounded-chip px-2 text-label leading-tight font-medium";

export function A2AStateBadge({ state }: { state: string }) {
  const key = a2aStateKey(state);
  return (
    <span className={cx(PILL, A2A_TONE[a2aTone(state)])} data-a2a-state={state}>
      {key ? t(`outbox.a2a_state_${key}`) : t("outbox.a2a_unknown")}
    </span>
  );
}

/** A peer's own A2A v1.0 state (TASK_STATE_*), from a Standard A2A task. */
export function A2AV1StateBadge({ state }: { state: string }) {
  const key = a2aV1StateKey(state);
  return (
    <span className={cx(PILL, A2A_TONE[a2aV1Tone(state)])} data-a2a-v1-state={state}>
      {key ? t(`outbox.a2a_v1_state_${key}`) : t("outbox.a2a_unknown")}
    </span>
  );
}

export function A2AChip({ children, mono, tone = "plain", title, ...data }: { children: ReactNode; mono?: boolean; tone?: "plain" | "attention" | "ok" | "bad"; title?: string } & { [k: `data-${string}`]: string | undefined }) {
  const tones = { plain: "bg-field text-ink-2", attention: "bg-field text-attention", ok: "bg-green-tint text-green", bad: "bg-red-tint text-red" };
  return (
    <span {...data} title={title} className={cx("inline-flex h-5.5 max-w-full shrink-0 items-center rounded-chip px-2 text-label", tones[tone], mono && "font-mono")}>
      <span className="truncate">{children}</span>
    </span>
  );
}

export function A2ABindingBadge({ binding }: { binding: string | undefined }) {
  const key = a2aBindingKey(binding);
  return (
    <A2AChip data-a2a-binding={binding || "persona-push-v1"}>
      {key ? t(`outbox.a2a_binding_${key}`) : t("outbox.a2a_unknown")}
    </A2AChip>
  );
}
