import { t } from "../../../i18n";
import { Button, Dialog } from "../../../ui/atoms";
import { FileGlyph } from "./parts";
import type { OpTarget } from "./use-file-ops-scope";

/** "Move to trash?": what goes, and that it can be put back. */
export function FileTrashDialog({ targets, busy, onClose, onTrash }: { targets: OpTarget[]; busy: boolean; onClose: () => void; onTrash: () => void }) {
  const one = targets.length === 1 ? targets[0] : null;
  return (
    <Dialog
      open
      onClose={onClose}
      title={one ? t("files-ops.trash_one_title", { name: one.name }) : t("files-ops.trash_title", { count: targets.length })}
      width={400}
      footer={
        <>
          <Button tone="quiet" onClick={onClose} disabled={busy}>
            {t("files-ops.cancel")}
          </Button>
          <Button tone="danger" onClick={onTrash} busy={busy}>
            {t("files-ops.trash")}
          </Button>
        </>
      }
    >
      <p className="text-[13px] leading-relaxed text-ink-2">{one?.dir ? t("files-ops.trash_folder_body") : t("files-ops.trash_body")}</p>
      {targets.length > 1 && (
        <ul className="mt-2 max-h-32 overflow-y-auto text-[12.5px] text-ink">
          {targets.map((x) => (
            <li key={x.path} className="flex items-center gap-2 py-0.5">
              <FileGlyph name={x.name} dir={x.dir} />
              <span className="truncate">{x.name}</span>
            </li>
          ))}
        </ul>
      )}
    </Dialog>
  );
}
