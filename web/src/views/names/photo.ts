// A photo as it is kept: the middle square of the picture the owner chose, 160 px on a side, a JPEG data URL of at most 32 KB (the manager
// checks the same before it keeps it).
import { centeredCrop, exportRect, readImage, type PickedImage } from "../../lib/look-upload";

const SIDE = 160;
/** The smallest side the manager takes: a smaller picture is made this large. */
const LEAST = 64;
const MOST = 32 * 1024;

/** The data URL of the photo made of `file`; rejects when the browser cannot read it, or it cannot be made small enough. */
export async function photoFrom(file: Blob, read: (file: Blob) => Promise<PickedImage> = readImage): Promise<string> {
  const image = await read(file);
  try {
    const { sx, sy, side } = exportRect(image.size, centeredCrop(image.size));
    const canvas = document.createElement("canvas");
    canvas.width = canvas.height = Math.max(LEAST, Math.min(SIDE, Math.round(side)));
    const g = canvas.getContext("2d");
    if (!g) throw new Error("canvas");
    g.imageSmoothingEnabled = true;
    g.imageSmoothingQuality = "high";
    // a JPEG has no transparency: what was clear stands on white
    g.fillStyle = "white";
    g.fillRect(0, 0, canvas.width, canvas.height);
    g.drawImage(image.source, sx, sy, side, side, 0, 0, canvas.width, canvas.height);
    for (let quality = 0.9; quality > 0.35; quality -= 0.1) {
      const url = canvas.toDataURL("image/jpeg", quality);
      if (url.length <= MOST) return url;
    }
    throw new Error("too large");
  } finally {
    image.release();
  }
}
