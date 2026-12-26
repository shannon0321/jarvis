// The file viewer: one file or folder on a machine, read through the hub. Markdown
// rendered (or its source), code with line numbers and a little coloring, JSON indented, images, PDFs, folders.
// Text files come a page (2 MB) at a time; only the lines on screen are rendered, so big files stay smooth.
import { useEffect, useMemo, useRef, useState } from "react";
import { errorText, fileDownloadURL, fileThumbURL, isAbort } from "../../../lib/api";
import { dirName, fileName } from "../../../lib/files";
import { viewKind } from "../../../lib/file-reader";
import { bytes, shortPath } from "../../../lib/format";
import { Button, copyText, IconButton, Loading, Menu, toast, useMenu } from "../../../ui/atoms";
import { PanelHeader } from "../../../ui/PanelHeader";
import { t } from "../../../i18n";
import { CodeFileView } from "./CodeFileView";
import { editProblem, FileEdit } from "./FileEdit";
import { FolderFileView } from "./FolderFileView";
import { HtmlPreview } from "./HtmlPreview";
import { MarkdownFileView } from "./MarkdownFileView";
import { ImageView, MediaFileView, viewerImage } from "./MediaFileView";
import { NotebookView } from "./NotebookView";
import { OfficeView } from "./OfficeView";
import { BackHeader, Empty, Segmented } from "./parts";
import { PdfFileView } from "./PdfFileView";
import { SheetFileView } from "./SheetFileView";
import { codeNote, downloadFileBlob, fileURL as buildFileURL, inlineSrc, MAX_HTML, MAX_JSON, MAX_NOTEBOOK, parseJsonPreview, parseNotebookPreview, triggerDownloadLink, useFileDoc, usesStreamDownload, viewModeOptions, type FileDoc, type ViewMode } from "./use-file-doc";

export { ImageView, useFileDoc, viewerImage, type FileDoc };

export function fileURL(mid: string, path: string, cwd?: string, offset = 0) {
  return buildFileURL(mid, path, cwd, offset);
}

/**
 * One file (or folder) with its header: back (in a stack) or the file's icon, the name and path, the Markdown / JSON
 * switch, copy path, download. `onOpenPath` opens another path it links to (a folder's entry, a Markdown link).
 */
export function FileView({
  mid,
  sid,
  path,
  cwd,
  line,
  lineTo,
  onBack,
  onOpenPath,
  onShowInFolder,
}: {
  mid: string;
  /** The session whose message box takes the comments made on this file's lines (else the box last used). */
  sid?: string;
  path: string;
  cwd?: string;
  line?: number;
  /** The last line of the range marked, when it is one. */
  lineTo?: number;
  onBack?: () => void;
  onOpenPath: (path: string) => void;
  /** Show in Files (#5827): the Files panel at the file's folder with the file marked. */
  onShowInFolder?: (path: string) => void;
}) {
  const doc = useFileDoc(mid, path, cwd);
  const f = doc.file;
  const kind = f ? viewKind(f) : null;
  const [mode, setMode] = useState<ViewMode>(line ? "source" : "rendered");
  const [saving, setSaving] = useState(false), menu = useMenu();
  // Edit (#5829): text files up to 1 MB read whole, where the hub writes files
  const [editing, setEditing] = useState(false);
  const place = useRef(0); // the first code line in view, for the editor and back

  // JSON is indented from the whole text: read the rest first (as the app does), up to a cap.
  const cap = kind === "notebook" ? MAX_NOTEBOOK : kind === "html" ? MAX_HTML : MAX_JSON;
  const wantAll = (kind === "json" || kind === "notebook" || kind === "html") && doc.next > 0 && (f?.size ?? 0) <= cap;
  const { all } = doc;
  useEffect(() => {
    if (wantAll) void all(cap).catch(() => {}); // the document exposes change/failure recovery
  }, [wantAll, all, cap]);
  const notebook = useMemo(() => (kind === "notebook" && doc.next <= 0 ? parseNotebookPreview(doc.text) : null), [kind, doc.next, doc.text]);
  const json = useMemo(() => (kind === "json" && doc.next <= 0 ? parseJsonPreview(doc.text) : null), [kind, doc.next, doc.text]);

  const download = async () => {
    if (!f || doc.changed) return;
    if (usesStreamDownload(f, doc.next)) {
      // the hub sends it as an attachment, by Range: the browser saves it without holding it here
      triggerDownloadLink(fileDownloadURL(mid, f.path, cwd), f.name || fileName(path));
      return;
    }
    setSaving(true);
    try {
      await downloadFileBlob(f, path, doc.all);
    } catch (e) {
      if (!isAbort(e)) toast(t("session-files-fileview.download_failed", { error: errorText(e) }), "error");
    } finally {
      setSaving(false);
    }
  };

  const name = f?.name || fileName(path);
  const full = f?.path || path;
  const where = kind === "directory" ? shortPath(full) : shortPath(dirName(full)) || full; // the name is the title
  const modeOptions = viewModeOptions(kind, f, json, notebook);
  // wanted less often: in a narrow bar they stand behind one button, and the name has their room
  const rest = [
    ...(onShowInFolder && kind !== "directory" ? [{ key: "folder", icon: "folder" as const, label: t("files-nav.show_in_files"), onSelect: () => onShowInFolder(f?.path || path) }] : []),
    { key: "copy", icon: "copy" as const, label: t("session-files-fileview.copy_path"), onSelect: () => void copyText(f?.path || path) },
    ...(kind !== "directory" ? [{ key: "download", icon: "arrowDown" as const, label: saving ? t("session-files-fileview.downloading") : t("session-files-fileview.download"), onSelect: () => void download(), disabled: !f || saving || doc.changed }] : []),
  ], folds = rest.length > 1;
  const actions = (
    <>
      {modeOptions && <Segmented label={t("session-files-fileview.view_mode")} value={mode} onChange={setMode} options={modeOptions} />}
      {kind !== "directory" && kind !== "image" && f && (
        <IconButton icon="pencil" label={editProblem(f, doc.next === 0) ?? t("files-editor.edit")} onClick={() => setEditing(true)} disabled={editProblem(f, doc.next === 0) !== null || doc.changed} />
      )}
      {rest.map(({ key, icon, label, onSelect, disabled }) => <IconButton key={key} icon={icon} label={label} onClick={onSelect} disabled={disabled} className={folds ? "@max-[28rem]/bar:hidden" : undefined} />)}
      {folds && <IconButton icon="more" label={t("session-filespanel.more")} onClick={menu.open} active={Boolean(menu.anchor)} className="@min-[28rem]/bar:hidden" />}
      {menu.anchor && <Menu anchor={menu.anchor} onClose={menu.close} align="right" items={rest} />}
    </>
  );

  let body: React.ReactNode;
  if (doc.changed) {
    body = <Empty icon="info" title={t("session-files-fileview.file_changed")} detail={t("session-files-fileview.file_changed_detail")} action={<Button icon="retry" onClick={doc.reload}>{t("session-files-fileview.reload")}</Button>} />;
  } else if (doc.error) {
    body = <Empty icon="info" title={t("session-files-fileview.open_failed")} detail={doc.error} action={<Button icon="retry" onClick={doc.reload}>{t("session-files-fileview.retry")}</Button>} />;
  } else if (!f || !kind) {
    body = <div className="flex flex-1 items-center justify-center"><Loading label={t("session-files-fileview.reading")} /></div>;
  } else if (kind === "directory") {
    body = <FolderFileView file={f} onOpen={onOpenPath} />;
  } else if (kind === "image" && !(typeof f.text === "string" && mode === "source")) {
    body = <ImageView file={f} src={inlineSrc(mid, f, cwd)} fallback={/^image\/hei[cf]/.test(f.mime ?? "") || /\.(heic|heif)$/i.test(f.name) ? fileThumbURL(mid, f.path, cwd, 1024) : undefined} />;
  } else if (kind === "video" || kind === "audio") {
    body = <MediaFileView mid={mid} cwd={cwd} file={f} kind={kind} />;
  } else if (kind === "pdf") {
    body = <PdfFileView file={f} src={f.stream ? inlineSrc(mid, f, cwd) : ""} />;
  } else if (kind === "html" && mode === "rendered" && !(doc.next > 0 && !wantAll)) {
    body = doc.next > 0 ? <div className="flex flex-1 items-center justify-center"><Loading label={t("session-files-fileview.reading_size", { size: bytes(f.size) })} /></div> : <HtmlPreview html={doc.text} title={f.name} mid={mid} path={f.path} />;
  } else if (kind === "notebook" && mode === "rendered" && !notebook?.error && !(doc.next > 0 && !wantAll)) {
    body = notebook?.nb ? <NotebookView nb={notebook.nb} /> : <div className="flex flex-1 items-center justify-center"><Loading label={t("session-files-fileview.reading_notebook", { size: bytes(f.size) })} /></div>;
  } else if (kind === "office") {
    body = <OfficeView mid={mid} cwd={cwd} file={f} onDownload={download} />;
  } else if (kind === "sheet" && mode === "rendered") {
    body = <SheetFileView mid={mid} cwd={cwd} doc={doc} file={f} onDownload={download} />;
  } else if (kind === "binary") {
    body = <Empty icon="read" title={t("session-files-fileview.no_preview")} detail={`${f.mime || t("session-files-fileview.binary_file")} · ${bytes(f.size)}`} action={<Button icon="arrowDown" onClick={download} busy={saving}>{t("session-files-fileview.download")}</Button>} />;
  } else if (kind === "markdown" && mode === "rendered") {
    body = <MarkdownFileView doc={doc} file={f} mid={mid} onOpenPath={onOpenPath} />;
  } else {
    const shown = kind === "json" && mode === "rendered" && json?.pretty != null ? json.pretty : doc.text;
    body = <CodeFileView doc={doc} file={f} text={shown} line={line} lineTo={lineTo} place={place} note={codeNote(kind, f, doc.next, wantAll, notebook, json)} where={{ mid, sid, cwd }} />;
  }

  if (editing && f) {
    return <FileEdit mid={mid} cwd={cwd} file={f} text={doc.text} place={place} onDone={(changed) => { setEditing(false); if (changed) doc.reload(); }} />;
  }

  return (
    <>
      {onBack ? <BackHeader title={name} subtitle={where} actions={actions} onBack={onBack} /> : <PanelHeader title={name} subtitle={where} actions={actions} />}
      <div className="flex min-h-0 flex-1 flex-col" key={path}>
        {doc.pageError && !doc.changed && (kind !== "sheet" || mode === "source") && (
          <div role="alert" className="flex shrink-0 flex-wrap items-center gap-2 border-b border-line px-3 py-2 text-xs text-ink-2">
            <span className="min-w-0 flex-1">{t("session-files-fileview.more_failed", { error: doc.pageError })}</span>
            <Button icon="retry" busy={doc.loadingMore} onClick={() => { if (wantAll) void all(cap).catch(() => {}); else void doc.more(); }}>{t("session-files-fileview.retry")}</Button>
          </div>
        )}
        {body}
      </div>
    </>
  );
}
