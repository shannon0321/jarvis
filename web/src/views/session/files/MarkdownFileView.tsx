// Synchronous Markdown file viewer with relative machine-image resolution and relative link navigation.
import { useLayoutEffect, useMemo, useRef } from "react";
import { api } from "../../../lib/api";
import { dirName, isMachineRef, resolveRef } from "../../../lib/files";
import { markdownChunks, simplifyHTML, type FileContent } from "../../../lib/file-reader";
import { bytes } from "../../../lib/format";
import { Button } from "../../../ui/atoms";
import { Markdown } from "../../../ui/Markdown";
import { t } from "../../../i18n";
import { fileURL, inlineSrc, type FileDoc } from "./use-file-doc";

const images = new Map<string, Promise<string | null>>();

/** An image a Markdown file refers to, read from the same machine (cached for the page's life). */
function machineImage(mid: string, path: string): Promise<string | null> {
  const key = `${mid}\u0000${path}`;
  let p = images.get(key);
  if (!p) {
    if (images.size > 64) images.clear();
    p = api<FileContent>(fileURL(mid, path))
      .then((f) => (f.mime?.startsWith("image/") ? inlineSrc(mid, f) : null))
      .catch(() => null);
    images.set(key, p);
  }
  return p;
}

export function MarkdownFileView({ doc, file, mid, onOpenPath }: { doc: FileDoc; file: FileContent; mid: string; onOpenPath: (p: string) => void }) {
  const chunks = useMemo(() => markdownChunks(simplifyHTML(doc.text)), [doc.text]);
  const box = useRef<HTMLDivElement>(null);
  const base = dirName(file.path);

  // Relative images point at the machine, not at this page: swap them for the bytes read from there before paint.
  useLayoutEffect(() => {
    for (const img of box.current?.querySelectorAll("img") ?? []) {
      const src = img.getAttribute("src");
      if (!src || img.dataset.machine || !isMachineRef(src)) continue;
      const p = resolveRef(base, src);
      img.dataset.machine = p;
      img.removeAttribute("src");
      img.title = p;
      void machineImage(mid, p).then((url) => {
        if (url && img.dataset.machine === p) img.src = url;
      });
    }
  }, [chunks, mid, base]);

  // Links to files next to it open in the viewer; in-page anchors stay put.
  const click = (e: React.MouseEvent) => {
    if (e.defaultPrevented) return; // the link already went where it belongs (lib/links.ts: a document, a conversation)
    const a = (e.target as HTMLElement).closest("a");
    const href = a?.getAttribute("href");
    if (!href) return;
    if (href.startsWith("#")) e.preventDefault();
    else if (isMachineRef(href)) {
      e.preventDefault();
      onOpenPath(resolveRef(base, href));
    }
  };

  return (
    <div className="min-h-0 flex-1 overflow-y-auto" onClick={click} data-testid="file-markdown">
      <div ref={box} className="mx-auto flex max-w-[760px] flex-col gap-4 px-5 py-5 sm:px-7">
        {chunks.map((c, i) => (
          <div key={i} style={{ contentVisibility: "auto", containIntrinsicSize: "auto 480px" }}>
            <Markdown text={c} />
          </div>
        ))}
        {doc.next > 0 && (
          <div className="flex items-center gap-3 pt-2">
            <Button icon="arrowDown" onClick={() => void doc.more()} busy={doc.loadingMore}>
              {t("session-files-fileview.load_more")}
            </Button>
            <span className="text-[11.5px] whitespace-nowrap text-ink-3">
              {t("session-files-fileview.read_progress", { read: bytes(doc.next), size: bytes(file.size) })}
            </span>
          </div>
        )}
      </div>
    </div>
  );
}
