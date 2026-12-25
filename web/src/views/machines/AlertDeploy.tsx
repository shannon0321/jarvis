// The alert sheet's section for a computer whose Persona is not the hub's build, or whose last update failed (#8037):
// both builds side by side and how far apart they are, why it matters; Redeploy, then a stepper the machine's pushed
// `deploy_phase` drives, ending in the build the node reports, or the error and Try again. An update interrupts no Agent,
// so nothing is asked first. Where the hub cannot update it (`can_deploy` false), the hub's reason instead.
import { useEffect, useRef, useState } from "react";
import { formatDate, t } from "../../i18n";
import { buildGap, buildTime, gapText } from "../../lib/machine-alerts";
import { useStore } from "../../lib/store";
import type { Machine } from "../../lib/types";
import { Button } from "../../ui/atoms";
import { Steps } from "../../ui/Steps";
import { useDeploy } from "./MachineDeploy";
import { SheetPart } from "./AlertParts";

const STEPS = ["transferring", "pending_reload", "confirming", "done"] as const;
/** The step each phase stands at: what a node without the staged update does first or instead shares one with it. */
const AT: Record<NonNullable<Machine["deploy_phase"]>, number> = { waiting_idle: 0, transferring: 0, pending_reload: 1, restarting: 1, confirming: 2 };

const stepLabel = (s: (typeof STEPS)[number]): string => {
  switch (s) {
    case "transferring":
      return t("lib-machine-deploy.transferring");
    case "pending_reload":
      return t("lib-machine-deploy.pending_reload");
    case "confirming":
      return t("lib-machine-deploy.confirming");
    default:
      return t("machines-alerts.step_done");
  }
};

/** Where an update stands: the step under way (or reached), and how it ended. */
export interface DeployProgress {
  step: number;
  outcome: "running" | "done" | "failed" | "idle";
}

/** The stepper's state from what the page saw: `started` (Redeploy was pressed here), `sawBusy` (the hub has said it is
 *  updating since), the furthest step seen, and the machine as pushed now. */
function deployProgress(m: Machine, started: boolean, sawBusy: boolean, furthest: number, requesting: boolean, refused: string): DeployProgress {
  const busy = !!(m.deploying || m.deploy_phase);
  if (busy) return { step: m.deploy_phase ? AT[m.deploy_phase] : furthest, outcome: "running" };
  if (!started) return { step: 0, outcome: "idle" };
  if (requesting) return { step: 0, outcome: "running" };
  if (refused) return { step: furthest, outcome: "failed" };
  if (sawBusy && m.deploy_error) return { step: furthest, outcome: "failed" };
  if (!m.node_mismatch && !m.deploy_error && m.online) return { step: STEPS.length - 1, outcome: "done" };
  if (sawBusy && m.node_mismatch) return { step: furthest, outcome: "failed" };
  return { step: 0, outcome: "running" };
}

export function DeploySection({ machine }: { machine: Machine }) {
  const hubVersion = useStore((s) => s.version);
  const { deployment, pending, deploy, error } = useDeploy(machine);
  const [started, setStarted] = useState(false);
  const sawBusy = useRef(false);
  const furthest = useRef(0);
  const busy = !!(machine.deploying || machine.deploy_phase);
  if (busy && started) sawBusy.current = true;
  if (machine.deploy_phase) furthest.current = Math.max(furthest.current, AT[machine.deploy_phase]);
  const progress = deployProgress(machine, started || busy, sawBusy.current || busy, furthest.current, pending, error);
  const nodeVersion = machine.node_version;
  const gap = buildGap(hubVersion, nodeVersion);
  // a stepper already under way (another device pressed it) shows as well
  useEffect(() => {
    if (busy && !started) {
      sawBusy.current = true;
      setStarted(true);
    }
  }, [busy, started]);

  const run = async () => {
    sawBusy.current = false;
    furthest.current = 0;
    setStarted(true);
    await deploy();
  };

  return (
    <>
      <SheetPart part="what">
        <div className="grid grid-cols-2 gap-3" data-testid="builds">
          <Build label={t("machines-alerts.build_hub")} version={hubVersion} />
          <Build label={t("machines-alerts.build_node", { machine: machine.name })} version={nodeVersion} />
        </div>
        <p className="mt-2 text-meta text-ink-2" data-testid="build-gap">
          {!hubVersion ? t("machines-alerts.build_hub_unknown")
            : gap === undefined ? t("machines-alerts.build_gap_unknown")
            : gap > 0 ? t("machines-alerts.build_older", { gap: gapText(gap) })
            : gap < 0 ? t("machines-alerts.build_newer", { gap: gapText(gap) })
            : t("machines-alerts.build_same_time")}
        </p>
        {machine.deploy_error && progress.outcome !== "running" && <p className="mt-1 break-words text-meta text-red" data-testid="deploy-error">{t("lib-machine-deploy.last_failed", { error: machine.deploy_error })}</p>}
      </SheetPart>
      <SheetPart part="why">
        <p className="text-meta leading-relaxed text-ink-2">{progress.outcome === "done" ? t("machines-alerts.mismatch_resolved") : t("machines-alerts.mismatch_why")}</p>
      </SheetPart>
      <SheetPart part="do">
        {progress.outcome !== "idle" && <Steps steps={STEPS.map((s) => ({ key: s, label: stepLabel(s) }))} step={progress.step} outcome={progress.outcome} label={t("machines-alerts.stepper_label")} testId="deploy-stepper" />}
        {busy && <p className="mt-2 text-meta text-ink-2" role="status">{deployment.message}</p>}
        {progress.outcome === "done" && <p className="mt-2 text-meta text-green" role="status" data-testid="deploy-done">{t("machines-alerts.deploy_done", { build: nodeVersion || "—" })}</p>}
        {progress.outcome === "failed" && (
          <p className="mt-2 break-words text-meta text-red" role="alert" data-testid="deploy-failed">
            {t("machines-alerts.deploy_failed_why", { error: error || machine.deploy_error || t("machines-alerts.deploy_still_mismatch") })}
          </p>
        )}
        {!deployment.supported ? (
          <p className="text-meta leading-relaxed text-ink-2" data-testid="deploy-reason">{deployment.reason}</p>
        ) : progress.outcome !== "running" && progress.outcome !== "done" ? (
          <div className="mt-2 flex flex-wrap items-center gap-2">
            <Button tone="primary" icon="retry" disabled={!deployment.canDeploy} title={deployment.reason || undefined} onClick={() => void run()} testId="redeploy">
              {progress.outcome === "failed" ? t("machines-alerts.try_again") : t("lib-machine-deploy.redeploy")}
            </Button>
            {deployment.reason && <span className="text-submeta text-ink-3">{deployment.reason}</span>}
          </div>
        ) : null}
      </SheetPart>
    </>
  );
}

function Build({ label, version }: { label: string; version?: string }) {
  const at = buildTime(version);
  return (
    <div className="min-w-0 rounded-control bg-field px-3 py-2">
      <div className="truncate text-submeta text-ink-3">{label}</div>
      <div className="truncate font-mono text-meta text-ink" title={version || undefined}>{version || "—"}</div>
      {at !== undefined && <div className="text-submeta text-ink-3 tabular-nums">{formatDate(at, { year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })}</div>}
    </div>
  );
}
