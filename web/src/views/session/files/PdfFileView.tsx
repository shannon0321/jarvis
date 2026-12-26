// Synchronous PDF iframe viewer for FileView.
import { useEffect, useState } from "react";
import { base64Bytes, type FileContent } from "../../../lib/file-reader";

/** A PDF in the browser's own viewer: straight from file/download (it reads by Range), or a blob of the old base64. */
export function PdfFileView({ file, src }: { file: FileContent; src: string }) {
  const [url, setUrl] = useState(src);
  useEffect(() => {
    if (src) {
      setUrl(src);
      return;
    }
    const u = URL.createObjectURL(new Blob([base64Bytes(file.data ?? "")], { type: "application/pdf" }));
    setUrl(u);
    return () => URL.revokeObjectURL(u);
  }, [file, src]);
  return url ? <iframe src={url} title={file.name} className="min-h-0 w-full flex-1 border-0 bg-inset" /> : null;
}
