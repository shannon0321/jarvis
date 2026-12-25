import { useCallback, useRef, useState, type ReactNode } from "react";
import { t } from "../../i18n";
import type { MachineFileEntry } from "../../lib/machine-files-api";
import type { Machine } from "../../lib/types";
import { Button, cx, IconButton } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { FileBrowserDirectory } from "./FileBrowserDirectory";
import { FileBrowserEntryAction } from "./FileBrowserEntryAction";
import { FileBrowserPreview } from "./FileBrowserPreview";
import { FileBrowserUpload } from "./FileBrowserUpload";
import { rootKindLabel } from "./file-browser-labels";
import { isNavigableDir, pathIsWithin } from "./file-browser-model";
import { useMachineFileDirectory } from "./use-machine-file-directory";
import { useMachineFileEntryAction, type EntryChange } from "./use-machine-file-entry-action";
import { useMachineFilePreview, type PreviewPreferences } from "./use-machine-file-preview";
import { useMachineFileUpload } from "./use-machine-file-upload";

export { machineFileDownloadURL } from "../../lib/machine-files-api";

export function FileBrowserPanel({ machines, initialMachineId }: { machines: Machine[]; initialMachineId?: string }) {
  const defaultMid = machines.find((machine) => machine.id === initialMachineId)?.id
    ?? machines.find((machine) => machine.online)?.id
    ?? machines[0]?.id
    ?? "";
  const [selectedMid, setSelectedMid] = useState(defaultMid);
  const [tailLines, setTailLines] = useState(200);
  const [wrap, setWrap] = useState(false);
  const restoreSwitcherFocus = useRef(false);
  const switcherRef = useCallback((element: HTMLSelectElement | null) => {
    if (element && restoreSwitcherFocus.current) {
      restoreSwitcherFocus.current = false;
      element.focus();
    }
  }, []);
  const machine = machines.find((candidate) => candidate.id === selectedMid)
    ?? machines.find((candidate) => candidate.id === defaultMid);
  // a computer that drops for a moment keeps the folder open and what is being typed
  const [opened, setOpened] = useState(machine?.online ? machine.id : "");
  if (machine?.online && opened !== machine.id) setOpened(machine.id);
  if (!machine) {
    return (
      <section className="rounded-card bg-surface p-6 text-center text-sm text-ink-3 shadow-card" data-testid="machine-file-browser">
        {t("machines-files.no_machines")}
      </section>
    );
  }

  const heading = (
    <div className="flex flex-wrap items-center gap-2">
      <div className="flex items-center gap-2">
        <Icon name="folder" size={16} className="text-ink-2" />
        <h2 className="text-sm font-semibold text-ink">{t("machines-files.title")}</h2>
      </div>
      <div className="flex-1" />
      <label className="flex items-center gap-2 text-xs text-ink-3">
        <span>{t("machines-files.machine_label")}</span>
        <select
          ref={switcherRef}
          aria-label={t("machines-files.machine_label")}
          value={machine.id}
          onChange={(event) => {
            restoreSwitcherFocus.current = event.currentTarget === document.activeElement;
            setSelectedMid(event.target.value);
          }}
          className="h-8 rounded-control bg-inset px-2.5 text-xs text-ink shadow-hairline outline-none"
        >
          {machines.map((m) => (
            <option key={m.id} value={m.id}>
              {m.name} {!m.online ? `(${t("machines.offline")})` : ""}
            </option>
          ))}
        </select>
      </label>
    </div>
  );

  return (
    <section className="flex flex-col gap-3" data-testid="machine-file-browser">
      {opened === machine.id && (
        <OnlineMachineFiles key={machine.id} mid={machine.id} heading={heading} preferences={{ tailLines, setTailLines, wrap, setWrap }} />
      )}
      {!machine.online && (
        <div className="rounded-card bg-surface p-4 shadow-card">
          {opened !== machine.id && heading}
          <p className="rounded-control bg-field px-3 py-2 text-xs text-ink-2">
            {t("machines-files.machine_offline")}
          </p>
        </div>
      )}
    </section>
  );
}

function OnlineMachineFiles({ mid, heading, preferences }: { mid: string; heading: ReactNode; preferences: PreviewPreferences }) {
  const directory = useMachineFileDirectory(mid);
  const { roots, dir, pathInput, setPathInput, loading: loadingDir, notice: dirNotice, isCurrent, load } = directory;
  const upload = useMachineFileUpload(mid, directory);
  const file = useMachineFilePreview(mid, preferences, () => {
    if (dir && isCurrent(dir.path)) void load(dir.path);
  });
  const action = useMachineFileEntryAction(mid, directory, applyChange);
  const fileInput = useRef<HTMLInputElement>(null);

  function navigate(path: string) {
    if (path !== dir?.path) {
      file.clear();
      action.dialog.close();
      upload.clearPending();
    }
    void load(path);
  }

  function openEntry(entry: MachineFileEntry) {
    if (isNavigableDir(entry)) {
      navigate(entry.path);
    } else if (dir && isCurrent(dir.path)) {
      file.open(entry);
    }
  }

  function applyChange(change: EntryChange, path: string) {
    if (change.kind === "create" && change.entry) file.open(change.entry, "preview");
    if (change.kind === "delete") file.remove(change.target.path);
    if (change.kind === "rename") {
      const oldPath = change.target.path;
      const renamedDirectory = change.target.kind === "dir" || change.entry.kind === "dir" || path === oldPath;
      file.rename(oldPath, change.entry, change.path, renamedDirectory);
      if (renamedDirectory && change.path && pathIsWithin(path, oldPath)) {
        const base = oldPath.replace(/\/+$/, "");
        const next = path.replace(/\/+$/, "") === base
          ? change.path
          : `${change.path.replace(/\/+$/, "")}${path.slice(base.length)}`;
        navigate(next);
        return;
      }
    }
    void load(path);
  }

  return (
    <>
      <div className="rounded-card bg-surface p-4 shadow-card">
        {heading}

        {roots.length > 0 && (
          <div className="mt-3 flex flex-wrap items-center gap-1.5" aria-label={t("machines-files.roots_label")}>
            <span className="mr-1 text-xs text-ink-3">{t("machines-files.roots_label")}</span>
            {roots.map((r) => (
              <button
                key={r.id}
                type="button"
                onClick={() => navigate(r.path)}
                title={r.path}
                className={cx(
                  "inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-xs transition-colors",
                  dir?.path === r.path
                    ? "bg-ink text-surface font-medium"
                    : "bg-inset text-ink-2 shadow-hairline hover:bg-hover hover:text-ink",
                )}
              >
                <Icon name={r.kind === "home" ? "home" : r.kind === "workspace" ? "layers" : "gear"} size={12} />
                <span>{r.label}</span>
                <span className="opacity-70">{rootKindLabel(r.kind)}</span>
              </button>
            ))}
          </div>
        )}

        <form
          className="mt-3 flex flex-wrap items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            if (pathInput.trim()) navigate(pathInput.trim());
          }}
        >
          <Button
            tone="secondary"
            icon="up"
            disabled={!dir?.parent || loadingDir}
            onClick={() => { if (dir?.parent) navigate(dir.parent); }}
          >
            {t("machines-files.up")}
          </Button>
          <input
            type="text"
            value={pathInput}
            onChange={(e) => setPathInput(e.target.value)}
            placeholder={t("machines-files.path_placeholder")}
            aria-label={t("machines-files.path_label")}
            className="h-8 min-w-[200px] flex-1 rounded-control bg-inset px-2.5 font-mono text-xs text-ink shadow-hairline outline-none placeholder:text-ink-3"
          />
          <Button type="submit" tone="primary" disabled={loadingDir || !pathInput.trim()}>
            {t("machines-files.go")}
          </Button>
          <IconButton
            icon="retry"
            label={t("machines-files.refresh")}
            disabled={loadingDir}
            onClick={() => navigate(dir?.path || pathInput || "~")}
          />
        </form>

        {dir && (
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <Button tone="secondary" icon="file" onClick={() => action.create("file")}>
              {t("machines-files.new_file")}
            </Button>
            <Button tone="secondary" icon="folder" onClick={() => action.create("dir")}>
              {t("machines-files.new_folder")}
            </Button>
            <Button tone="secondary" icon="upload" disabled={Boolean(upload.progress)} onClick={() => fileInput.current?.click()}>
              {t("machines-files.upload")}
            </Button>
            <input
              ref={fileInput}
              type="file"
              className="hidden"
              data-testid="machine-file-upload-input"
              onChange={(event) => {
                const picked = event.target.files?.[0];
                event.target.value = "";
                upload.pick(picked, dir);
              }}
            />
          </div>
        )}

        {action.dialog.form?.kind === "create" && <FileBrowserEntryAction dialog={action.dialog} />}
        <FileBrowserUpload upload={upload} />
        {action.dialog.form && action.dialog.form.kind !== "create" && <FileBrowserEntryAction dialog={action.dialog} />}

        {dirNotice && (
          <p className="mt-3 rounded-control bg-green-tint px-3 py-2 text-xs text-green" data-testid="dir-notice">
            {dirNotice}
          </p>
        )}
      </div>

      <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
        <FileBrowserDirectory
          directory={directory}
          selectedPath={file.view.entry?.path}
          openEntry={openEntry}
          onRename={action.rename}
          onDelete={action.remove}
        />
        <FileBrowserPreview mid={mid} view={file.view} />
      </div>
    </>
  );
}
