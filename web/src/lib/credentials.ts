import { storedCredentials, storeCredentials } from "./compatibility";
import { credentialEpoch, renewCredentialEpoch } from "./credential-epoch";
import { clearFeedCache } from "./feed-cache";

let ownerToken: string | undefined;
let ownerEpoch: string | undefined;
let ownerGeneration = 0;
const credentialListeners = new Set<(owner: string) => void>();
function publishCredentialOwner(): string {
  const owner = `credential-${++ownerGeneration}`;
  credentialListeners.forEach((listener) => listener(owner));
  return owner;
}
/** Opaque in-memory auth partition; never expose credentials in tree keys or persisted drafts. */
export function credentialOwner(): string {
  const token = getToken();
  const epoch = credentialEpoch();
  if (token !== ownerToken || epoch !== ownerEpoch) {
    ownerToken = token;
    ownerEpoch = epoch;
    return publishCredentialOwner();
  }
  return `credential-${ownerGeneration}`;
}

/** Retire work when pairing or sign-out replaces its credential, including a return to the same token. */
export function onCredentialChange(listener: (owner: string) => void): () => void {
  credentialListeners.add(listener);
  return () => { credentialListeners.delete(listener); };
}

/** React editors follow the shared credential subscription and other tabs' storage changes. */
export function subscribeCredentialOwner(listener: () => void): () => void {
  const stop = onCredentialChange(listener);
  const storage = () => { credentialOwner(); };
  window.addEventListener("storage", storage);
  return () => { stop(); window.removeEventListener("storage", storage); };
}

export function getToken(): string {
  return storedCredentials().token;
}

export function setToken(token: string, tokenId?: string) {
  if (token !== getToken() || !token) clearFeedCache();
  storeCredentials(token, tokenId);
  credentialOwner();
}

/** A successful sign-in is a new owner even if the hub returned the same token. */
export function setPairedToken(token: string, tokenId?: string) {
  credentialOwner();
  storeCredentials(token, tokenId);
  const shared = renewCredentialEpoch();
  clearFeedCache();
  if (shared) credentialOwner();
  else {
    ownerToken = getToken();
    ownerEpoch = credentialEpoch();
    publishCredentialOwner();
  }
}
