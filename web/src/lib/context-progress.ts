import { formatNumber, t } from "../i18n";
import { sessionContextCompacting } from "./context-usage";
import { overviewContextReading } from "./session-overview-data";
import type { Session } from "./types";

/** Only the Manager supplies a denominator. A pending reading can carry provisional numbers. */
export function contextProgress(session: Session, main = false, legacyCount?: number) {
  const reading = overviewContextReading(session);
  const used = reading.used_tokens ?? (!reading.state && legacyCount ? legacyCount : undefined);
  const limit = reading.limit_tokens || undefined;
  const pending = reading.state === "awaiting_confirmation";
  const mismatch = reading.state === "mismatch";
  const confirmed = !reading.state || reading.state === "effective";
  const percent = confirmed && used != null && limit ? Math.min(100, Math.floor(100 * used / limit)) : undefined;
  const rollover = reading.limit_kind ? reading.limit_kind === "main_rollover" : main;
  const compacts = reading.limit_kind ? reading.limit_kind === "regular_compaction" : !main && Boolean(reading.compact_threshold_tokens);
  const compacting = sessionContextCompacting(session);
  const rollingOver = percent === 100 && rollover && !compacting;
  const status = mismatch ? t("chat-modelpill.context_mismatch") : pending ? t("chat-modelpill.context_wait")
    : compacting ? t("chat-modelpill.context_compacting") : rollingOver ? t("chat-modelpill.context_rollover")
    : percent == null ? t("chat-modelpill.context_unknown") : undefined;
  return { reading, used, limit, percent, status, compacting, compacts, rollover, rollingOver, pending, mismatch };
}

export function contextLabel({ reading, percent, status, used, limit }: ReturnType<typeof contextProgress>) {
  const count = used == null
    ? reading.context_window && t("chat-modelpill.context_window", { value: formatNumber(reading.context_window) })
    : t("chat-modelpill.context_tokens", {
      value: percent != null && limit ? `${formatNumber(used)} / ${formatNumber(limit)}` : formatNumber(used),
    });
  const value = [count, status].filter(Boolean).join(" · ");
  return t("chat-modelpill.context_label", { value });
}
