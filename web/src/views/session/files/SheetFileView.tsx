// Table and spreadsheet loader/viewer for FileView (CSV/TSV delimited text and binary workbooks).
import { useEffect, useReducer, useState } from "react";
import { errorText, isAbort } from "../../../lib/api";
import { delimitedSheet, type Sheet } from "../../../lib/sheets";
import type { SheetReply, SheetRequest } from "../../../lib/sheets.worker";
import { extOf } from "../../../lib/files";
import type { FileContent } from "../../../lib/file-reader";
import { bytes } from "../../../lib/format";
import { Button, Loading } from "../../../ui/atoms";
import { t } from "../../../i18n";
import { fileBytes } from "./file-data";
import { OfficeView } from "./OfficeView";
import { Empty } from "./parts";
import { SheetView } from "./SheetView";
import type { FileDoc } from "./use-file-doc";

const MAX_TABLE_TEXT = 64 << 20; // a CSV is read whole up to this, then parsed
const MAX_TABLE_BYTES = 200 << 20; // a workbook bigger than this is not opened in the browser

/** Parses a table file in a worker: a workbook's bytes, or delimited text (small ones right here). */
function parseSheets(req: SheetRequest, signal: AbortSignal): Promise<Sheet[]> {
  if ("text" in req && req.text.length < 256 << 10) return Promise.resolve([delimitedSheet(req.name, req.text)]);
  return new Promise((resolve, reject) => {
    const w = new Worker(new URL("../../../lib/sheets.worker.ts", import.meta.url), { type: "module" });
    const done = () => w.terminate();
    signal.addEventListener("abort", () => {
      done();
      reject(new DOMException("aborted", "AbortError"));
    });
    w.onmessage = (e: MessageEvent<SheetReply>) => {
      done();
      if ("error" in e.data) reject(new Error(e.data.error));
      else resolve(e.data.sheets);
    };
    w.onerror = (e) => {
      done();
      reject(new Error(e.message || t("session-files-fileview.sheet_parse_failed")));
    };
    w.postMessage(req, "bytes" in req ? [req.bytes] : []);
  });
}

/** Reads a bounded CSV/TSV preview or a workbook's whole bytes and parses it off the main thread. */
export function SheetFileView({ mid, cwd, doc, file, onDownload }: { mid: string; cwd?: string; doc: FileDoc; file: FileContent; onDownload: () => void }) {
  const [state, setState] = useState<{ sheets?: Sheet[]; error?: string; note?: string }>({});
  const [attempt, retry] = useReducer((n: number) => n + 1, 0);
  const { read } = doc;
  useEffect(() => {
    const ac = new AbortController();
    setState({});
    (async () => {
      let req: SheetRequest;
      let note = "";
      if (typeof file.text === "string") {
        const { text, complete } = await read(MAX_TABLE_TEXT);
        if (ac.signal.aborted) return;
        if (!complete) note = t("session-files-fileview.sheet_partial", { size: bytes(text.length) });
        req = { name: file.name, text };
      } else {
        if (file.size > MAX_TABLE_BYTES) throw new Error(t("session-files-fileview.sheet_too_large", { size: bytes(file.size) }));
        req = { name: file.name, bytes: await fileBytes(mid, file, cwd, ac.signal) };
      }
      const sheets = await parseSheets(req, ac.signal);
      if (!ac.signal.aborted) setState({ sheets, note });
    })().catch((e) => {
      if (!isAbort(e) && !ac.signal.aborted) setState({ error: errorText(e) });
    });
    return () => ac.abort();
  }, [mid, cwd, file, read, attempt]);
  // a Numbers file SheetJS cannot read still has the preview Numbers wrote into it
  if (state.error && extOf(file.name) === "numbers") return <OfficeView mid={mid} cwd={cwd} file={file} onDownload={onDownload} />;
  if (state.error) return <Empty icon="info" title={t("session-files-fileview.sheet_open_failed")} detail={state.error}
    action={<Button icon="retry" onClick={retry}>{t("session-files-fileview.retry")}</Button>} />;
  if (!state.sheets)
    return (
      <div className="flex flex-1 items-center justify-center">
        <Loading label={typeof file.text === "string" ? t("session-files-fileview.reading_sheet") : t("session-files-fileview.reading_sheet_size", { size: bytes(file.size) })} />
      </div>
    );
  if (!state.sheets.length) return <Empty icon="info" title={t("session-files-fileview.no_sheets")} />;
  return <SheetView sheets={state.sheets} note={state.note} />;
}
