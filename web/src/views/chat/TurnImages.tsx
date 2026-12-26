// The pictures an agent looked at in a turn, under its answer (#1540; iOS / Mac #1543 draw the same): one picture is a
// card like a file card (its thumbnail, name, where it came from); several are a strip that scrolls sideways and fades
// at its edge. A tap opens the gallery of the turn's pictures. Tiles keep their keys and the strip its height, so a
// picture arriving while the agent works appends without moving anything above it.
import { useMemo, useRef, useState } from "react";
import { fileDownloadURL, fileThumbURL } from "../../lib/api";
import { openPanel } from "../../lib/panel";
import { usePictureFaults } from "../../lib/picture-faults";
import type { TurnImage } from "../../lib/turn-images";
import { copyText } from "../../ui/atoms";
import { edgeMask, useEdgeFade } from "./edge-fade";
import { Picture, UnreadPicture } from "./Picture";
import type { ViewerAction, ViewerImage } from "../../ui/ImageViewer";
import { ImageViewer } from "../../ui/LazyImageViewer";
import { imageSrc } from "./Steps";
import { t } from "../../i18n";

const TILE_H = 60;
const ONE_H = 88; // a lone picture: a little larger

/** The picture's own bytes (for the gallery) and a small one for the strip. */
function sources(img: TurnImage, mid: string, sid: string, cwd?: string): { full: string; thumb: string } {
  if (img.item) {
    const src = imageSrc(img.item, mid, sid);
    return { full: src, thumb: src };
  }
  return { full: fileDownloadURL(mid, img.path!, cwd, { inline: true }), thumb: fileThumbURL(mid, img.path!, cwd, 256) };
}

const SOURCE: Record<TurnImage["source"], string> = {
  read: t("chat-turnimages.source_read"),
  screenshot: t("chat-turnimages.source_screenshot"),
  browser: t("chat-turnimages.source_browser"),
  mcp: t("chat-turnimages.source_mcp"),
  tool: t("chat-turnimages.source_tool"),
};

/** A picture in a line, on hover and in the gallery: its name, what it came from, its size. */
function line(img: TurnImage): string {
  // a screenshot's label already says what it is ("Screenshot · MacBook"): only the size then
  const what = img.label.startsWith(SOURCE[img.source]) ? "" : SOURCE[img.source];
  return [img.label, what, img.width && img.height ? `${img.width} × ${img.height}` : ""].filter(Boolean).join(" · ");
}

/** The turn's pictures, between its work row and its answer (#1540). One that cannot be read has a line under the others.
 *  `tileHeight`: every tile's, where a place wants them smaller or larger than a turn draws them. */
export function TurnImages({ images, mid, sid, cwd, tileHeight }: { images: TurnImage[]; mid: string; sid: string; cwd?: string; tileHeight?: number }) {
  // the pictures as they were when the viewer opened: one that fails meanwhile must not move the others under it
  const [open, setOpen] = useState<{ images: TurnImage[]; start: number } | null>(null);
  const faults = usePictureFaults();
  if (!images.length) return null;
  const all = images.map((img) => ({ img, src: sources(img, mid, sid, cwd).full }));
  const shown = all.filter(({ src }) => !faults.has(src)).map(({ img }) => img);
  return (
    <div className="flex flex-col gap-1.5" data-turn-images="">
      {shown.length > 0 && <Strip images={shown} h={tileHeight ?? (images.length === 1 ? ONE_H : TILE_H)} mid={mid} sid={sid} cwd={cwd} onOpen={(start) => setOpen({ images: shown, start })} />}
      {all.map(({ img, src }) => {
        const fault = faults.get(src);
        return fault && <UnreadPicture key={img.key} src={src} name={img.label} fault={fault} />;
      })}
      {open && <Gallery {...open} mid={mid} sid={sid} cwd={cwd} onClose={() => setOpen(null)} />}
    </div>
  );
}

/** The pictures as a row of thumbnails that scrolls sideways, fading at the edge that has more; one picture is just a
 * larger thumbnail. No words: names and sizes are on hover and in the gallery. A row that scrolls clips what reaches
 * past it, so it keeps room for its tiles' focus rings on every side and gives it back (DESIGN_SYSTEM 2.9). */
function Strip({ images, h, mid, sid, cwd, onOpen }: { images: TurnImage[]; h: number; mid: string; sid: string; cwd?: string; onOpen: (i: number) => void }) {
  const row = useRef<HTMLDivElement>(null);
  const { edges, measure } = useEdgeFade(row, [images.length]);
  const mask = edgeMask(edges);
  // A tile focused from the keyboard comes whole into the row, past its fades (`scroll-px-12` clears the 44 px one and the
  // ring): a browser leaves one that is partly in sight where it is (as KeyBar.tsx does). A click moves nothing.
  return (
    <div
      ref={row}
      onScroll={measure}
      onFocus={(e) => e.target.matches(":focus-visible") && e.target.scrollIntoView?.({ block: "nearest" })}
      className="-m-ring flex gap-2 overflow-x-auto overscroll-x-contain p-ring scroll-px-12 scrollbar-none"
      style={{ height: h + 8, maskImage: mask, WebkitMaskImage: mask }}
    >
      {images.map((img, i) => (
        <Tile key={img.key} img={img} mid={mid} sid={sid} cwd={cwd} h={h} onOpen={() => onOpen(i)} />
      ))}
    </div>
  );
}

function Tile({ img, mid, sid, cwd, h, onOpen }: { img: TurnImage; mid: string; sid: string; cwd?: string; h: number; onOpen: () => void }) {
  const { full, thumb } = sources(img, mid, sid, cwd);
  // the picture's shape, kept between square and a wide screenshot, so a row of mixed pictures stays even
  const ratio = img.width && img.height ? img.width / img.height : 1;
  const w = Math.round(h * Math.max(h === ONE_H ? 0.75 : 1, Math.min(1.78, ratio)));
  return (
    <button
      type="button"
      onClick={onOpen}
      title={line(img)}
      aria-label={img.label}
      className="group relative shrink-0 overflow-hidden rounded-[10px] bg-field shadow-hairline"
      style={{ width: w, height: h, animation: "fade-in 220ms ease-out both" }}
    >
      <Picture src={full} small={thumb} className="transition-transform duration-200 group-hover:scale-[1.05]" />
      {/* a tile narrower than a turn's 60 px (the card's small ones) cuts its name to two letters over half the picture:
          it leaves the name to the hover title and the gallery */}
      {w >= 60 && <span className="pointer-events-none absolute inset-x-0 bottom-0 truncate bg-gradient-to-t from-black/70 to-transparent px-1.5 pt-3 pb-1 text-left text-[10.5px] font-medium text-white opacity-0 transition-opacity duration-150 group-hover:opacity-100 group-focus-visible:opacity-100">
        {img.label}
      </span>}
    </button>
  );
}

/** The turn's pictures in the chat's image viewer (pinch, double tap, swipe; ← / →, Esc), with the file's own
 *  buttons for a picture read from disk: copy its path, open it in the file panel. */
function Gallery({ images, start, mid, sid, cwd, onClose }: { images: TurnImage[]; start: number; mid: string; sid: string; cwd?: string; onClose: () => void }) {
  const shown = useMemo(
    () => images.map<ViewerImage>((img) => ({ id: img.key, src: sources(img, mid, sid, cwd).full, label: line(img), name: img.path?.split("/").pop() })),
    [images, mid, sid, cwd],
  );
  const actions = (i: number): ViewerAction[] => {
    const path = images[i]?.path;
    if (!path) return [];
    return [
      { key: "path", icon: "link", label: t("chat-turnimages.copy_path"), run: () => void copyText(path) },
      {
        key: "file",
        icon: "folder",
        label: t("chat-turnimages.open_in_files"),
        run: () => {
          onClose();
          openPanel({ kind: "file", mid, path, cwd });
        },
      },
    ];
  };
  return <ImageViewer images={shown} start={start} onClose={onClose} actions={actions} />;
}
