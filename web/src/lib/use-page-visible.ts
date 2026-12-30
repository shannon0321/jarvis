import { useSyncExternalStore } from "react";
import { documentPage } from "./visible-poll";

// A static render has no visible page and cannot acknowledge a read.
export function usePageVisible() {
  return useSyncExternalStore(documentPage.subscribe, documentPage.visible, () => false);
}
