// Synchronous directory listing viewer for FileView.
import { joinPath } from "../../../lib/files";
import type { FileContent } from "../../../lib/file-reader";
import { t } from "../../../i18n";
import { Empty, FileGlyph } from "./parts";

export function FolderFileView({ file, onOpen }: { file: FileContent; onOpen: (p: string) => void }) {
  const entries = file.entries ?? [];
  if (!entries.length) return <Empty icon="folder" title={t("session-files-fileview.empty_folder")} />;
  return (
    <div className="min-h-0 flex-1 overflow-y-auto py-1 focus-ring-inset">
      {entries.map((e) => {
        const dir = e.endsWith("/");
        const n = e.replace(/\/$/, "");
        return (
          <button
            key={e}
            type="button"
            onClick={() => onOpen(joinPath(file.path, n))}
            className="flex h-10 w-full items-center gap-3 px-4 text-left text-[13px] text-ink transition-colors hover:bg-hover"
          >
            <FileGlyph name={n} dir={dir} />
            <span className="min-w-0 flex-1 truncate">{n}</span>
          </button>
        );
      })}
      {entries.length >= 500 && <p className="px-4 py-2 text-[11.5px] text-ink-3">{t("session-files-fileview.folder_truncated")}</p>}
    </div>
  );
}
