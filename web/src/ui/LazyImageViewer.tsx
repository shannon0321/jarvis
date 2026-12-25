// The image viewer loads on the first open, behind the shared overlay boundary.
import { lazyOverlay } from "./LazyOverlay";

export const ImageViewer = lazyOverlay(() => import("./ImageViewer").then((m) => m.ImageViewer));
