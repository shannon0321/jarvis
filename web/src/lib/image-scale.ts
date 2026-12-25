// A picture made ready for a message (#12973), as the iPhone makes it (MessagePhotos.payload): its long side scaled down
// to max_side, JPEG at 0.75; again at 0.6 and then at 1280 px when it is still over image_bytes. One already within
// max_side and image_bytes goes as it is, so a PNG screenshot stays sharp and a GIF keeps moving. Loaded only when a
// picture is added (it is not on the first screen).
import { imagePayload } from "./attachments";
import { uuid } from "./format";
import { MAX_PICTURE_SOURCE, type ImageLimits } from "./image-limits";

/** Types a message carries as they are. */
const AS_IS = new Set(["image/jpeg", "image/png", "image/webp", "image/gif"]);

/** A picked picture and its preview, or null when it must be attached as a file. */
export async function pictureAttachment(file: File, limits: ImageLimits) {
  if (file.size > MAX_PICTURE_SOURCE) return null;
  const fit = await fitPicture(file, limits);
  return fit && { ...fit, id: uuid(), name: file.name || "image.png", url: URL.createObjectURL(file) };
}

/** `file` as a message's picture, or null when the page cannot read it or bring it under image_bytes (it goes as a file). */
export async function fitPicture(file: Blob, l: ImageLimits): Promise<{ mime: string; data: string } | null> {
  let bitmap: ImageBitmap;
  try {
    bitmap = await createImageBitmap(file, { imageOrientation: "from-image" });
  } catch {
    return null;
  }
  try {
    if (Math.max(bitmap.width, bitmap.height) <= l.max_side && file.size <= l.image_bytes && AS_IS.has(file.type)) return await imagePayload(file);
    for (const [side, quality] of [[l.max_side, 0.75], [l.max_side, 0.6], [Math.min(l.max_side, 1280), 0.6]]) {
      const jpeg = await draw(bitmap, side, quality);
      if (jpeg && jpeg.size <= l.image_bytes) return await imagePayload(jpeg);
    }
    return null;
  } finally {
    bitmap.close();
  }
}

/** `bitmap` with its long side at most `side`, on white (a transparent PNG is not black in a JPEG), as a JPEG. */
async function draw(bitmap: ImageBitmap, side: number, quality: number): Promise<Blob | null> {
  const scale = Math.min(1, side / Math.max(bitmap.width, bitmap.height));
  const canvas = document.createElement("canvas");
  canvas.width = Math.max(1, Math.round(bitmap.width * scale));
  canvas.height = Math.max(1, Math.round(bitmap.height * scale));
  const g = canvas.getContext("2d");
  if (!g) return null;
  g.fillStyle = "white";
  g.fillRect(0, 0, canvas.width, canvas.height);
  g.imageSmoothingQuality = "high";
  g.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
  return new Promise((ok) => canvas.toBlob(ok, "image/jpeg", quality));
}

// Prefer the lossless screenshot representation that every browser can read.
const pictureFormats = ["image/png", "image/webp", "image/jpeg", "image/bmp", "image/tiff"];
const previewSide = 96;

interface Preview {
  width: number;
  height: number;
  pixels: Uint8ClampedArray;
}

async function preview(file: File): Promise<Preview | undefined> {
  if (file.size > MAX_PICTURE_SOURCE) return;
  try {
    const image = await createImageBitmap(file, { imageOrientation: "from-image" });
    try {
      const canvas = document.createElement("canvas");
      canvas.width = Math.min(image.width, previewSide);
      canvas.height = Math.min(image.height, previewSide);
      const ctx = canvas.getContext("2d");
      if (!ctx) return;
      ctx.imageSmoothingQuality = "high";
      ctx.drawImage(image, 0, 0, canvas.width, canvas.height);
      return { width: image.width, height: image.height, pixels: ctx.getImageData(0, 0, canvas.width, canvas.height).data };
    } finally {
      image.close();
    }
  } catch {
    // A format the browser cannot compare remains available to attach as a file.
    return;
  }
}

function samePicture(a: Preview, b: Preview): boolean {
  if (a.width !== b.width || a.height !== b.height) return false;
  let totalDifference = 0;
  let largeDifferences = 0;
  for (let i = 0; i < a.pixels.length; i++) {
    const delta = Math.abs(a.pixels[i] - b.pixels[i]);
    if (i % 4 === 3 && delta !== 0) return false;
    totalDifference += delta;
    if (delta > 12) largeDifferences++;
  }
  // A lossy re-encoding can vary slightly, including at a few sharp edges.
  return totalDifference <= a.pixels.length && largeDifferences <= a.pixels.length / 400;
}

/** Paste flattens clipboard representations into files, sometimes with different names for the same picture. */
export async function uniquePastePictures(files: File[]): Promise<File[]> {
  const distinct = [...new Set(files)];
  const rows = distinct.map((file) => ({
    file,
    rank: pictureFormats.indexOf(file.type),
    types: new Set([file.type]),
    image: undefined as Preview | undefined,
  }));
  const formats = new Set(rows.filter((row) => row.rank >= 0).map((row) => row.rank));
  if (formats.size < 2) return distinct;
  for (const row of rows) {
    if (row.rank >= 0) row.image = await preview(row.file);
  }
  const kept: typeof rows = [];
  for (const row of rows) {
    const image = row.image;
    const match = image && kept.find((other) =>
      !other.types.has(row.file.type) && other.image && samePicture(image, other.image),
    );
    if (!match) {
      kept.push(row);
      continue;
    }
    match.types.add(row.file.type);
    if (row.rank < match.rank) {
      match.file = row.file;
      match.rank = row.rank;
      match.image = row.image;
    }
  }
  return kept.map(({ file }) => file);
}
