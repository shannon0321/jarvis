import { useEffect, useId, useLayoutEffect, useRef, type ReactNode } from "react";
import { t } from "../i18n";
import { launchSlashTarget } from "../lib/cli-slash-commands";
import { computerIcon } from "../lib/computer-icon";
import { shortPath } from "../lib/format";
import type { NewAgentPreset } from "../lib/new-agent";
import { useStore } from "../lib/store";
import { hasFinePointer } from "../lib/viewport";
import { Button, Dialog } from "../ui/atoms";
import { Icon } from "../ui/icons";
import { useAddComputer } from "./machines/AddComputerEntry";
import { NewAgentComputers } from "./NewAgentComputers";
import { ProjectDocumentContext } from "./NewAgentProjectDocument";
import { NewAgentComposer } from "./new-agent/NewAgentComposer";
import { NewAgentDestinationFolder } from "./new-agent/NewAgentDestinationFolder";
import { NewAgentModelNotes, NewAgentModelPicker } from "./new-agent/NewAgentModelControls";
import { useDesktopDestination, useNewAgentDestination } from "./new-agent/use-new-agent-destination";
import { useNewAgentDraft } from "./new-agent/use-new-agent-draft";
import { useNewAgentModel } from "./new-agent/use-new-agent-model";
import { useNewAgentStart } from "./new-agent/use-new-agent-start";

type NewAgentProps = { open: boolean; onClose: () => void; preset?: NewAgentPreset | null };

export function NewAgent({ open, onClose, preset }: NewAgentProps) {
  const destination = useNewAgentDestination(open, preset);
  const draft = useNewAgentDraft(open, preset);
  const { machines, machine, mid, targetOnline, purposeManager, workspace, cwd } = destination;
  const features = useStore((s) => s.features);
  const model = useNewAgentModel(open, { mid, machine, purposeManager, preset }, features);
  const desktop = useDesktopDestination(open, destination, {
    desktopStart: model.desktopStart, launcher: model.launcher, source: model.entry?.source, agent: model.agent,
  }, preset);
  const launch = useNewAgentStart(open, onClose, { destination, desktop, model, draft, preset });
  const loaded = useStore((s) => s.loaded);
  const adding = useAddComputer();
  const formTop = useRef<HTMLDivElement>(null);
  const firstMessage = useRef<HTMLTextAreaElement>(null);
  const focusMessage = () => firstMessage.current?.focus({ preventScroll: true });
  const placed = Boolean(preset?.workspace || (preset?.machineId && preset.cwd !== undefined));

  useLayoutEffect(() => {
    if (!open) return;
    const body = formTop.current?.closest<HTMLElement>("[data-dialog-body]");
    if (body) body.scrollTop = 0;
  }, [open]);
  useEffect(() => {
    if (open && placed && hasFinePointer()) firstMessage.current?.focus();
  }, [open, placed]);

  const cancel = <Button tone="quiet" onClick={launch.dismiss}>{t("common.cancel")}</Button>;
  if (loaded && machines.length === 0) {
    return (
      <>
        <Dialog open={open} onClose={launch.dismiss} title={t("newagent.title")} width={576} footer={cancel}>
          <Step n={1} label={t("newagent.computer")}>
            <div data-testid="new-agent-no-computer" className="flex flex-col items-start gap-3 rounded-card bg-surface px-3.5 py-3 shadow-card">
              <div className="flex items-start gap-2.5">
                <Icon name="machine" size={15} className="mt-0.5 shrink-0 text-ink-3" />
                <div className="flex min-w-0 flex-col gap-0.5">
                  <span className="text-meta font-medium text-ink">{t("newagent.no_computer_title")}</span>
                  <span className="text-label leading-relaxed text-ink-2">{t("newagent.no_computer_body")}</span>
                </div>
              </div>
              <Button tone="primary" icon="plus" onClick={() => { launch.dismiss(); adding.open(); }}>{t("machines.add")}</Button>
            </div>
          </Step>
        </Dialog>
        {adding.dialog}
      </>
    );
  }

  const machineName = machine?.name ?? "";
  const folderName = desktop.desktopScratch ? t("newagent.temporary_session")
    : workspace ? shortPath(workspace.cwd) : cwd.trim() ? shortPath(cwd.trim()) : t("newagent.pick_folder");
  const slashTarget = open && targetOnline && !model.desktopStart
    ? launchSlashTarget(mid, model.launcher, cwd.trim(), model.entry?.harness?.slash_commands === true) : undefined;
  const modelActions = { model, onDismiss: launch.dismiss, focusMessage };

  return (
    <ProjectDocumentContext value={{
      open, scope: launch.documentScope, attached: draft.projectDocument?.snapshot ?? null, blocked: launch.documentBlocked,
      onAttach: (snapshot) => { if (launch.attachDocument(snapshot)) focusMessage(); },
      onRemove: () => { if (launch.removeDocument()) focusMessage(); },
    }}>
      <Dialog
        open={open}
        onClose={launch.dismiss}
        title={t("newagent.title")}
        width={576}
        footer={
          <>
            <span data-testid="new-agent-summary" className="mr-auto flex min-w-0 items-baseline gap-1 text-label text-ink-3">
              {machineName && <span className="max-w-40 shrink-0 truncate font-medium text-ink-2 max-sm:hidden">{machineName}</span>}
              {machineName && <span aria-hidden className="shrink-0 max-sm:hidden">·</span>}
              <span className="min-w-0 truncate">{folderName}</span>
            </span>
            {cancel}
            <Button tone="primary" disabled={!launch.canStart} onClick={launch.start}>{t("newagent.start")}</Button>
          </>
        }
      >
        <div ref={formTop} className="flex flex-col gap-5">
          {model.presetUnavailable && <p role="alert" className="text-label text-red">{t("newagent.desktop_unavailable")}</p>}
          {desktop.detached && <p role="status" className="text-label text-ink-3">{t("newagent.desktop_project_detached")}</p>}
          <Step n={1} label={t("newagent.computer")}>
            <NewAgentComputers machines={machines} picked={mid} locked={Boolean(workspace)} onPick={destination.setMid} />
          </Step>
          <Step n={2} label={t("newagent.folder")}>
            <NewAgentDestinationFolder open={open} destination={destination} desktop={desktop} desktopStart={model.desktopStart} onStart={launch.start} />
          </Step>
          <Step n={3} label={t(model.behavior.needsFirst ? "newagent.first_message" : "newagent.first_message_optional")}>
            <NewAgentComposer
              draft={draft}
              input={firstMessage}
              slashTarget={slashTarget}
              onStart={launch.start}
              machineName={machineName}
              computerMark={computerIcon(machine)}
              folderName={folderName}
              cwd={cwd}
              focusStep={(step) => formTop.current?.querySelector<HTMLElement>(`[data-new-agent-step="${step}"] :is(input, button):enabled`)?.focus()}
              controls={<NewAgentModelPicker open={open} mid={mid} manager={purposeManager} {...modelActions} />}
            />
            <NewAgentModelNotes {...modelActions} />
          </Step>
        </div>
      </Dialog>
      {adding.dialog}
    </ProjectDocumentContext>
  );
}

function Step({ n, label, children }: { n: number; label: string; children: ReactNode }) {
  const id = useId();
  return (
    <section aria-labelledby={id} data-new-agent-step={n}>
      <h3 id={id} className="mb-2 flex items-center gap-2 text-meta font-medium text-ink">
        <span aria-hidden className="flex size-4.5 shrink-0 items-center justify-center rounded-full bg-field text-submeta font-semibold text-ink-2 tabular-nums">{n}</span>
        {label}
      </h3>
      {children}
    </section>
  );
}
