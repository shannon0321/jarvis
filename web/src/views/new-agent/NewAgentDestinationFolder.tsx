import { Suspense } from "react";
import { t } from "../../i18n";
import { baseName } from "../../lib/format";
import { lazyPage } from "../../lib/lazy-page";
import { Button } from "../../ui/atoms";
import { NewAgentFolder } from "../NewAgentFolder";
import type { useDesktopDestination, useNewAgentDestination } from "./use-new-agent-destination";

const DesktopTemporaryRow = lazyPage(() => import("../NewAgentDesktop").then((m) => m.DesktopTemporaryRow));
const DesktopFolderNote = lazyPage(() => import("../NewAgentDesktop").then((m) => m.DesktopFolderNote));

export function NewAgentDestinationFolder({ open, destination, desktop, desktopStart, onStart }: {
  open: boolean;
  destination: ReturnType<typeof useNewAgentDestination>;
  desktop: ReturnType<typeof useDesktopDestination>;
  desktopStart: boolean;
  onStart: () => void;
}) {
  const { workspace, workspaceCurrent, targetOnline, mid, machine, credential, manager, cwd } = destination;
  const { desktopScratch, browseStart, canCreateDir, createDir, naming, setNaming, placeable } = desktop;
  if (workspace) {
    return (
      <div data-testid="new-agent-workspace" className="flex min-w-0 flex-col items-start gap-1.5 rounded-card bg-surface px-3.5 py-3 text-meta text-ink shadow-card">
        <span className="font-medium [overflow-wrap:anywhere]">{workspace.label || baseName(workspace.cwd) || t("newagent-workspace.destination")}</span>
        <span className="font-mono text-label text-ink-2 [overflow-wrap:anywhere]">{workspace.cwd}</span>
        <p className="text-label text-ink-3">{t("newagent-workspace.existing_hint")}</p>
        {!workspaceCurrent && <p role="alert" className="text-label text-red">{t("newagent-workspace.owner_changed")}</p>}
        <Button tone="secondary" size="sm" onClick={destination.clearWorkspace}>{t("newagent-workspace.choose_folder")}</Button>
      </div>
    );
  }

  return (
    <>
      {desktopScratch && <Suspense fallback={null}><DesktopTemporaryRow /></Suspense>}
      {targetOnline ? (
        <NewAgentFolder
          open={open}
          mid={mid}
          home={machine?.home ?? ""}
          scope={`${credential}\n${manager}`}
          cwd={cwd}
          picked={destination.cwdPicked}
          scratch={desktopScratch}
          browseStart={browseStart}
          sessions={destination.sessionRecents}
          onType={destination.pickCwd}
          onPick={destination.pickCwd}
          onSubmit={onStart}
          newFolder={desktopStart || canCreateDir ? {
            naming,
            onName: () => setNaming(true),
            onCancel: () => setNaming(false),
            onUse: (made) => { destination.pickNewFolder(made); setNaming(false); },
          } : undefined}
        />
      ) : (
        <p data-testid="new-agent-folder-waits" className="rounded-card bg-inset px-3.5 py-3 text-label text-ink-3 shadow-hairline">{t("newagent.folder_needs_computer")}</p>
      )}
      {targetOnline && createDir && !desktopStart && (
        <p data-testid="new-agent-new-folder-pending" className="mt-1.5 text-label text-ink-3">{t("newagent-desktop.new_folder_pending", { name: baseName(cwd.trim()) })}</p>
      )}
      {targetOnline && !placeable && cwd.trim() && <p data-testid="new-agent-folder-hint" className="mt-1.5 text-label text-ink-3">{t("newagent.folder_needs_full_path")}</p>}
      {desktopStart && (
        <Suspense fallback={null}><DesktopFolderNote scratch={desktopScratch} onUseTemporary={destination.useTemporary} /></Suspense>
      )}
    </>
  );
}
