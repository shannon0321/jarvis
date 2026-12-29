import { t } from "../../i18n";
import { shortPath } from "../../lib/format";
import { copyText, IconButton } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

/** The inspector links to the computer and files. The details dialog also names the transcript. */
export function SessionLocation({ machineName, cwd, branch, transcript, onComputer, onFiles }: {
  machineName: string;
  cwd?: string;
  branch?: string;
  transcript?: string;
  onComputer?: () => void;
  onFiles?: () => void;
}) {
  return (
    <dl data-session-location className="divide-y divide-line text-label">
      <LocationRow label={t("chat-sessioninfo.machine")} value={machineName} onOpen={onComputer} />
      {cwd && <LocationRow label={t("chat-sessiondialogs.folder")} value={cwd} onOpen={onFiles}>
        <IconButton icon="copy" size={44} label={t("chat-sessioninfo.copy_folder")} onClick={() => void copyText(cwd)} />
      </LocationRow>}
      {branch && <LocationRow label={t("chat-sessioninfo.branch")} value={branch} />}
      {transcript && <LocationRow label={t("chat-sessioninfo.transcript")} value={shortPath(transcript)} />}
    </dl>
  );
}

function LocationRow({ label, value, onOpen, children }: {
  label: string;
  value: string;
  onOpen?: () => void;
  children?: React.ReactNode;
}) {
  return (
    <div className="flex min-h-9 items-center gap-2">
      <dt className="shrink-0 text-ink-2">{label}</dt>
      <dd className="flex min-w-0 flex-1 items-center justify-end gap-2 text-right text-ink [overflow-wrap:anywhere]" title={value}>
        {onOpen ? (
          <button type="button" data-rail-stop onClick={onOpen}
            className="flex min-h-8 pointer-coarse:min-h-11 min-w-0 flex-1 items-center justify-end gap-1 rounded-control py-1.5 text-right hover:bg-hover focus-ring-inset">
            <span>{value}</span>
            <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
          </button>
        ) : <span className="py-1.5">{value}</span>}
        {children}
      </dd>
    </div>
  );
}
