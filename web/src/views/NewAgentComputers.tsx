// New agent's first step: the computer the Agent runs on. One tile per computer, the ones online first; an offline one
// is dimmed, cannot be picked and says since when it is away (the hub's reason on hover). Picking another computer
// reads its folders and its launchers again (NewAgent.tsx).
import { computerIcon } from "../lib/computer-icon";
import { ago } from "../lib/format";
import { machineErrorText, neverConnected } from "../lib/add-computer";
import { hubLabel } from "../lib/mesh";
import type { Machine } from "../lib/types";
import { cx } from "../ui/atoms";
import { Icon } from "../ui/icons";
import { Away, Here } from "../ui/StatusMark";
import { t } from "../i18n";

/** The computers as the step lists them: online first, each group in the hub's order. */
export function computerOrder(machines: readonly Machine[]): Machine[] {
  return [...machines.filter((m) => m.online), ...machines.filter((m) => !m.online)];
}

/** What an offline computer's tile says under its name. */
function awayLine(m: Machine): string {
  if (neverConnected(m)) return t("machines.not_connected_yet");
  const since = ago(m.last_seen, Date.now(), "narrow");
  return since ? t("newagent.offline_since", { ago: since }) : t("machines.offline");
}

export function NewAgentComputers({ machines, picked, locked, onPick }: {
  machines: Machine[];
  /** The computer chosen. */
  picked: string;
  /** Opened on a place of its own (a project's workspace): only its computer, which is kept. */
  locked: boolean;
  onPick: (id: string) => void;
}) {
  const shown = computerOrder(machines);
  const noneOnline = machines.length > 0 && !machines.some((m) => m.online);
  return (
    <>
      <div role="group" aria-label={t("newagent.computer")} data-testid="new-agent-computers" className="grid grid-cols-[repeat(auto-fit,minmax(9.5rem,1fr))] gap-2">
        {shown.map((m) => {
          const on = m.id === picked;
          const hub = hubLabel(m, machines);
          const reason = m.online ? "" : machineErrorText(m.error_code);
          const line = [m.online ? t("machines.online") : awayLine(m), hub].filter(Boolean).join(" · ");
          return (
            <button
              key={m.id}
              type="button"
              data-computer={m.id}
              aria-pressed={on}
              disabled={locked ? !on : !m.online}
              title={[m.name, reason].filter(Boolean).join("\n")}
              onClick={() => { if (!on) onPick(m.id); }}
              className={cx(
                "flex min-h-14 min-w-0 items-center gap-2 rounded-card px-3 py-2 text-left transition-[background-color,box-shadow,opacity] duration-150",
                on ? "bg-accent-tint shadow-btn" : "bg-surface shadow-btn enabled:hover:bg-hover",
                !m.online && "opacity-55",
                locked && on && "disabled:opacity-100",
              )}
            >
              <span aria-hidden className={cx("flex size-7 shrink-0 items-center justify-center rounded-control", on ? "bg-surface text-ink" : "bg-field text-ink-2", !m.online && "text-ink-3")}>
                <Icon name={computerIcon(m)} size={14} />
              </span>
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="truncate text-meta font-medium text-ink">{m.name}</span>
                {line && <span className="flex min-w-0 items-center gap-1.5 text-label text-ink-3">
                  {m.online ? <Here /> : <Away />}
                  <span className="truncate">{line}</span>
                </span>}
              </span>
              {on && <Icon name="check" size={14} className="shrink-0 text-ink" />}
            </button>
          );
        })}
      </div>
      {noneOnline && <p role="status" data-testid="new-agent-all-offline" className="mt-2 text-label leading-snug text-ink-3">{t("newagent.all_offline")}</p>}
    </>
  );
}
