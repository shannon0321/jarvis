import { getToken } from "./credentials";
import { remoteImageURL, REMOTE_IMAGES_FEATURE } from "./reply-images";
import { useStore } from "./store-state";

export function useRemoteImages() {
  return useStore((state) => state.features.includes(REMOTE_IMAGES_FEATURE));
}

export function proxiedImageURL(src: string, size: number) {
  return remoteImageURL(src, size, getToken());
}
