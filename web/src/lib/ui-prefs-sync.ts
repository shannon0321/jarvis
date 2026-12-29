// The hub keeps the owner's browser preferences for every device (GET / PUT /api/v1/ui/prefs, its default manager's, feature
// `ui_prefs_v1`), and this browser keeps them under their own keys (lib/ui-prefs.ts). At each hello this module reads the
// hub's document and keeps its values here, hands the hub the values kept here when it has none yet, sends each change made
// here, and follows the hub's pushes of it (`ui_prefs`). A hub without the feature, or a browser set to "this device only",
// keeps them here alone, as before.
//
// A change is sent on the revision it was made on: the leaves changed here since that revision, laid over the hub's
// document as it was then. Another device's change in between is refused (409 ui_prefs_stale): the document is read again,
// its values are kept here but for the leaves changed here, and those are sent again on the new revision.
import { api, ApiError } from "./api";
import { ReadRetry, retryableRead } from "./read-retry";
import { isResumed } from "./reconnect";
import { onHubEvent } from "./store";
import type { UIPrefs, UIPrefsDoc } from "./types";
import { deviceOnly, keepPrefs, keptForm, localPrefs, onDeviceOnly, onUIPrefChange, prefAt, samePref, UI_PREF_PATHS, UI_PREFS_FEATURE, withPref } from "./ui-prefs";

const UI_FAVORITE_SPEED_FEATURE = "ui_model_favorite_speed_v1";
const RETRIES = 3; // refusals in a row before a change waits for the next hello
const retry = new ReadRetry(); // a change made while the manager is away goes again by itself

let favoriteSpeed = false;
let active = false; // the hub has the feature
let revision = -1; // the hub's document's, as last read or pushed; -1 before any
let base: UIPrefs = {}; // that document
const dirty = new Set<string>(); // leaves changed here and not yet in the hub's document
let sending = false;
let again = false;
let refused = 0;
let hello = 0; // bumped by each hello: an answer to a read begun before the last one is not taken

const following = () => active && !deviceOnly();

/** A peer without speed keeps the favorite's identity and legacy fields. Its matching local row owns the extra value. */
function compatibleFavorites(prefs: UIPrefs, local?: UIPrefs): UIPrefs {
  if (!prefs.model_favorites || favoriteSpeed && !local) return prefs;
  const favorites = (scope: "agent" | "assistant") => prefs.model_favorites?.[scope]?.map((saved) => {
    if (favoriteSpeed && saved.speed) return saved;
    const own = local?.model_favorites?.[scope]?.find((row) => row.uid === saved.uid &&
      row.provider === saved.provider && row.model === saved.model && row.fast === saved.fast);
    if (own?.speed) return { ...saved, speed: own.speed };
    if (!saved.speed) return saved;
    const { speed: _, ...legacy } = saved;
    return legacy;
  });
  return { ...prefs, model_favorites: { agent: favorites("agent"), assistant: favorites("assistant") } };
}

/** The leaves changed here: where this browser's value is not the hub's document's, as it keeps it. */
function noteDirty() {
  const local = compatibleFavorites(localPrefs());
  const hub = keptForm(base);
  for (const path of UI_PREF_PATHS) if (!samePref(local, hub, path)) dirty.add(path);
}

/** Takes the hub's document: its values kept here but at the leaves changed here; a changed leaf it now has is sent. */
function take(doc: UIPrefsDoc) {
  revision = doc.revision;
  base = doc.prefs ?? {};
  if (!following()) return;
  const merged = compatibleFavorites(base, localPrefs());
  keepPrefs(merged, dirty);
  const local = compatibleFavorites(localPrefs());
  const hub = keptForm(base);
  for (const path of [...dirty]) if (samePref(local, hub, path)) dirty.delete(path);
  if (favoriteSpeed) {
    for (const path of ["model_favorites.agent", "model_favorites.assistant"]) {
      if (!samePref(merged, base, path)) dirty.add(path);
    }
  }
}

function send() {
  if (!following() || !dirty.size) return;
  if (sending) return void (again = true);
  sending = true;
  const at = hello;
  const local = compatibleFavorites(localPrefs());
  let prefs = base;
  for (const path of dirty) prefs = withPref(prefs, path, prefAt(local, path));
  api<UIPrefsDoc>("/ui/prefs", { method: "PUT", json: { revision: Math.max(revision, 0), prefs } }).then(
    (doc) => {
      sending = false;
      if (at !== hello) return void send();
      refused = 0;
      retry.reset();
      take(doc);
      if (again) {
        again = false;
        send();
      }
    },
    (e: unknown) => {
      sending = false;
      if (at !== hello) return;
      if (retryableRead(e)) return void retry.later(send);
      if (!(e instanceof ApiError) || e.status !== 409 || ++refused > RETRIES) return; // sent again at the next hello
      void read().then((doc) => {
        if (!doc) return;
        take(doc);
        send();
      });
    },
  );
}

/** The hub's document, unless a later hello began meanwhile or the read failed. */
async function read(): Promise<UIPrefsDoc | null> {
  const at = hello;
  const doc = await api<UIPrefsDoc>("/ui/prefs").catch(() => null);
  return doc && at === hello && typeof doc.revision === "number" ? doc : null;
}

onUIPrefChange(() => {
  if (!following()) return;
  noteDirty();
  send();
});

// Back to the account's: its values replace the ones this browser kept for itself.
onDeviceOnly(() => {
  if (!following()) return;
  dirty.clear();
  keepPrefs(compatibleFavorites(base, localPrefs()));
});

onHubEvent("hello", (msg) => {
  hello++;
  retry.reset();
  const features = Array.isArray(msg.features) ? msg.features : [];
  active = features.includes(UI_PREFS_FEATURE);
  const supportsFavoriteSpeed = features.includes(UI_FAVORITE_SPEED_FEATURE);
  const speedCapabilityChanged = supportsFavoriteSpeed !== favoriteSpeed;
  favoriteSpeed = supportsFavoriteSpeed;
  if (!active) {
    revision = -1;
    base = {};
    return;
  }
  if (isResumed(msg) && revision >= 0 && !speedCapabilityChanged) return void send(); // the pushes it missed come again
  refused = 0;
  void read().then((doc) => {
    if (!doc) return;
    if (doc.revision > 0 || !following()) take(doc);
    else {
      // a hub that has none yet is handed what this browser keeps
      revision = 0;
      base = {};
      noteDirty();
    }
    send();
  });
});

onHubEvent("ui_prefs", (msg) => {
  if (!active || typeof msg.revision !== "number" || msg.revision <= revision || !msg.prefs || typeof msg.prefs !== "object") return;
  take({ revision: msg.revision, prefs: msg.prefs as UIPrefs });
});
