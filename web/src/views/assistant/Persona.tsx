// Persona's look in the page (avatar; the app's PersonaStore / PersonaViews /
// PersonaPicker): the looks the hub offers (GET /looks: the built-in ones, its packages and the extensions'), the one
// chosen — the user's, kept on the hub so every device shows it — and its face (a still avatar). The butler, the default, is drawn
// by the page (ui/butler) and also shows while a chosen package is not there; seven more faces (ui/assistant-faces) and 团子 are
// drawn by the page too. An older hub without /looks gets the packages from /personas and the choice stays this browser's.
import { Suspense, useEffect, useState, useSyncExternalStore } from "react";
import { api, ApiError, errorText, getToken, isTransient } from "../../lib/api";
import { useAssistantIdentity } from "../../lib/assistant-identity";
import { lazyPage } from "../../lib/lazy-page";
import { shownName, useRoster } from "../../lib/managers";
import { hueOf, photoOf, useOwner } from "../../lib/owner";
import { avatarFile, BUILTIN_PERSONA, isBuiltinPersona, isFacePersona, lookPackages, MOCHI_PERSONA, normalizePersonaChoice, offersMochi, personaFileURL, personaFiles, usablePersonas, withChosenReady, type FacePersona, type LookCurrent, type LookView, type PersonaInfo, type PersonaState } from "../../lib/persona";
import { AssistantAvatar, AssistantPhoto, ASSISTANT_SHAPE } from "../../ui/AssistantAvatar";
import { isResumed } from "../../lib/reconnect";
import { onHubEvent } from "../../lib/store";
import type { UploadAnswer } from "../../lib/look-upload";
import { cx } from "../../ui/atoms";
import { Butler } from "../../ui/butler/Butler";
import { t } from "../../i18n";
import { MOCHI_ICON, setLookIcon } from "../../lib/look-icon";

const CHOSEN_KEY = "persona.persona";

// the seven faces are drawn in a chunk of their own, which only whoever wears one, or looks at them, loads
const Face = lazyPage(() => import("../../ui/Faces").then((m) => m.AssistantFace));

interface PersonaStoreState {
  list: PersonaInfo[];
  /** GET /looks's list; null on a hub without it. */
  looks: LookView[] | null;
  loaded: boolean;
  error: string;
  chosen: string;
}

let ps: PersonaStoreState = { list: [], looks: null, loaded: false, error: "", chosen: readChosen() };
const listeners = new Set<() => void>();
let loading: Promise<void> | null = null;
/** Whether the hub keeps the choice (it answered /looks): then choosing goes there. */
let synced = false;
/** Counts the choices made on this page and pushed from other devices: a list read that left before one keeps it. */
let choices = 0;
/** A choice made before the hub was known to keep it (no /looks answer yet): it is sent once one comes. */
let unsent = false;
/** Counts the looks uploaded and deleted from this page: a list read that left before one is older than what it shows. */
let edits = 0;

function readChosen() {
  try {
    const saved = localStorage.getItem(CHOSEN_KEY) || BUILTIN_PERSONA;
    const chosen = normalizePersonaChoice(saved);
    if (saved !== chosen) saveChosen(chosen);
    return chosen;
  } catch {
    return BUILTIN_PERSONA;
  }
}

/** Whether this browser chose a look itself before the hub kept the choice (what moves up to the hub). */
function choseHere(): string | null {
  try {
    return localStorage.getItem(CHOSEN_KEY);
  } catch {
    return null;
  }
}

function saveChosen(id: string) {
  try {
    if (id === BUILTIN_PERSONA) localStorage.removeItem(CHOSEN_KEY);
    else localStorage.setItem(CHOSEN_KEY, id);
  } catch {
    // private mode: this page only
  }
}

function setPS(patch: Partial<PersonaStoreState>) {
  ps = { ...ps, ...patch };
  setLookIcon(mochiShown(ps) ? MOCHI_PERSONA : (ps.list.find((p) => p.id === ps.chosen) ?? null));
  listeners.forEach((l) => l());
}

/** 团子 is on screen: chosen, on a hub that knows it. */
const mochiShown = (s: PersonaStoreState) => s.chosen === MOCHI_PERSONA && offersMochi(s.looks);

/** The choice to keep given the hub's: the hub's once it has one; else this browser's moves up (once, if unset there). */
async function settleChoice(cur: LookCurrent): Promise<string> {
  if (cur.id) return normalizePersonaChoice(cur.id);
  // one chosen on this page before this answer is sent as it is once the answer is in (refreshPersonas)
  if (unsent) return BUILTIN_PERSONA;
  const mine = choseHere();
  if (!mine) return BUILTIN_PERSONA;
  try {
    const r = await api<LookCurrent>("/looks/current", { method: "PUT", json: { id: mine, if_unset: true } });
    return normalizePersonaChoice(r.id ?? BUILTIN_PERSONA);
  } catch {
    // the hub does not know it (the page's old mark, a package gone): the default
    return BUILTIN_PERSONA;
  }
}

/** What the hub offers now (each time the picker opens, once per page load, and when the hub says the list changed). */
export function refreshPersonas(): Promise<void> {
  if (loading) return loading;
  // the hub's `current` is its choice when the request left: one made since (here, or another device's push) stays
  const asked = choices;
  // a look uploaded or deleted here while this read is on its way: what it lists is older, and another read follows
  const edited = edits;
  let again = false;
  loading = api<{ looks: LookView[]; current: LookCurrent }>("/looks")
    .then(async (r) => {
      synced = true;
      return { list: usablePersonas(lookPackages(r.looks)), looks: r.looks, chosen: await settleChoice(r.current) };
    })
    .catch(async (e) => {
      if (!(e instanceof ApiError && e.status === 404)) throw e;
      synced = false; // an older hub: its packages, this browser's choice
      const r = await api<{ personas: PersonaInfo[] }>("/personas");
      return { list: usablePersonas(r.personas), looks: null, chosen: ps.chosen };
    })
    .then(async ({ list, looks, chosen: answered }) => {
      const pick = () => (choices === asked && !unsent ? answered : ps.chosen);
      const chosen = pick();
      const next = list.find((p) => p.id === chosen);
      const shown = ps.list.find((p) => p.id === chosen);
      const ready = !next || !shown || next.rev === shown.rev || (await preload(next));
      const now = pick(); // chosen again while the files loaded: that one was not waited for, it shows as it comes
      if (edits !== edited) {
        again = true;
        return;
      }
      if (now === answered) saveChosen(now);
      setPS({ list: withChosenReady(list, ps.list, now, now === chosen ? ready : true), looks, chosen: now, loaded: true, error: "" });
      // chosen before the hub was known to keep the choice: it goes now
      if (unsent) {
        unsent = false;
        if (synced) void api("/looks/current", { method: "PUT", json: { id: now } }).catch(() => undefined);
      }
    })
    .catch((e) => setPS({ loaded: true, error: e instanceof ApiError && e.status === 404 ? t("assistant-persona.hub_unsupported") : t("assistant-persona.load_failed", { error: errorText(e) }) }))
    .finally(() => {
      loading = null;
      if (again) void refreshPersonas();
    });
  return loading;
}

/** A read that leaves after now: one already on its way left before, so another follows it. */
export function readPersonasAgain() {
  const again = () => void refreshPersonas();
  if (loading) loading.then(again, again);
  else again();
}

/** Every file of the package in the browser's cache before it is shown; false when one did not come. */
function preload(p: PersonaInfo): Promise<boolean> {
  const token = getToken();
  return Promise.all(
    personaFiles(p.manifest).map(
      (f) =>
        new Promise<boolean>((done) => {
          const img = new Image();
          img.onload = () => done(true);
          img.onerror = () => done(false);
          img.src = personaFileURL(p, f, token);
        }),
    ),
  ).then((all) => all.every(Boolean));
}

// The list changed (an extension with looks came or went): list again, the new files loaded first.
onHubEvent("personas", readPersonasAgain);
// A reconnect the hub could not resume: a `personas` or `look` push missed meanwhile is not replayed (#4954). The read
// takes the hub's choice as a `look` push would; a page that has not read the looks yet reads them when it shows one.
// A read already on its way left before the drop: another one follows it.
onHubEvent("hello", (msg) => {
  if (isResumed(msg) || !ps.loaded) return;
  readPersonasAgain();
});
// Another device chose a look (or the hub went back to the default when its extension went).
onHubEvent("look", (m) => {
  const pushed = typeof m.id === "string" ? m.id : "";
  if (!pushed) return;
  const id = normalizePersonaChoice(pushed);
  choices++; // the hub's choice now, even when this page already shows it: a list read that left before is older
  if (id === ps.chosen) return;
  saveChosen(id);
  if (!isBuiltinPersona(id) && !ps.list.some((p) => p.id === id)) void refreshPersonas();
  setPS({ chosen: id });
});

/** Choosing one keeps it when its package leaves the hub (the built-in shows meanwhile), as on the phone; on a hub that
 *  keeps the choice, every device follows. */
export function choosePersona(choice: string) {
  const id = normalizePersonaChoice(choice);
  choices++;
  saveChosen(id);
  setPS({ chosen: id });
  if (!synced) unsent = true; // the list being read says whether this hub keeps it
  else void api("/looks/current", { method: "PUT", json: { id } }).catch((e) => {
    if (isTransient(e)) unsent = true; // it goes with the next list read, once the hub is back
    else readPersonasAgain(); // refused: back to the look the hub has
  });
}

/** Choosing for a Save, which says when it did not go through: the hub's choice first, the page's after. */
export async function saveLook(choice: string): Promise<void> {
  const id = normalizePersonaChoice(choice);
  if (!synced) return choosePersona(id);
  const since = choices;
  await api("/looks/current", { method: "PUT", json: { id } });
  unsent = false;
  setPS({ chosen: takeChoice(id, since) });
}

/** Where the choices stand: taken as a request that makes the hub choose (an upload, a delete) leaves. */
export function choiceMark(): number {
  return choices;
}

/**
 * The hub's choice in the answer to an upload or a delete that left at `since` (choiceMark): the newest, as a `look`
 * push would be, unless another choice came meanwhile (another device's push, or one made here) — the hub pushes its
 * own before it answers, so which of the two it kept last only the hub can say. Then the one on screen stays and a
 * fresh read settles it.
 */
function takeChoice(id: string, since: number) {
  if (choices !== since && id !== ps.chosen) {
    readPersonasAgain();
    return ps.chosen;
  }
  choices++;
  saveChosen(id);
  return id;
}

/**
 * A look the hub made from an uploaded image (#2404), shown at once with the choice the upload made (it left at
 * `since`, choiceMark): in the hub's order (its own packages, then the extensions'). Its `personas` and `look` pushes
 * come too and change nothing.
 */
export function lookUploaded({ look, current }: UploadAnswer, since: number) {
  edits++;
  const theirs = (l: LookView) => l.source === "extension";
  let looks = ps.looks;
  if (looks) {
    const rest = looks.filter((l) => l.id !== look.id);
    const at = rest.findIndex(theirs);
    looks = at < 0 ? [...rest, look] : [...rest.slice(0, at), look, ...rest.slice(at)];
  }
  // the packages already listed stay as they are shown (one still loading keeps its old files, withChosenReady)
  const shown = new Map(ps.list.map((p) => [p.id, p]));
  const made = usablePersonas(lookPackages([look]));
  const list = looks ? usablePersonas(lookPackages(looks)).map((p) => (p.id === look.id ? p : (shown.get(p.id) ?? p))) : [...ps.list.filter((p) => p.id !== look.id), ...made];
  setPS(current ? { looks, list, chosen: takeChoice(normalizePersonaChoice(current.id ?? current.effective), since) } : { looks, list });
}

/**
 * An uploaded look deleted (#2404; the request left at `since`, choiceMark): gone from the list, and the hub's choice
 * after it (the default when it was the chosen one).
 */
export function uploadedLookDeleted(id: string, current: LookCurrent | undefined, since: number) {
  edits++;
  const chosen = current?.id ? normalizePersonaChoice(current.id) : ps.chosen === id ? BUILTIN_PERSONA : ps.chosen;
  // the look on screen is the one deleted: nothing newer can name it any more, so the answer stands
  setPS({ looks: ps.looks?.filter((l) => l.id !== id) ?? null, list: ps.list.filter((p) => p.id !== id), chosen: takeChoice(chosen, ps.chosen === id ? choices : since) });
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => {
    listeners.delete(l);
  };
}

export function usePersonaStore(): PersonaStoreState {
  // The third arg is the server snapshot, so views rendered with renderToStaticMarkup work (the same shape as
  // useRoster); the module-level state is its stable value.
  const s = useSyncExternalStore(subscribe, () => ps, () => ps);
  useEffect(() => {
    if (!ps.loaded && !loading) void refreshPersonas();
  }, []);
  return s;
}

export interface CurrentPersona {
  /** The package on screen; null: one the page draws. */
  info: PersonaInfo | null;
  /** 团子 is on screen. With none of info, mochi and face it is the butler: the default, and what stands in for a chosen look that is not there. */
  mochi: boolean;
  /** One of the seven faces the page draws (ui/assistant-faces.ts) is on screen. */
  face: FacePersona | null;
  chosen: string;
}

/** The id of the look on screen: the chosen one, or the butler standing in for one that is not there. */
export const shownLook = (look: Pick<CurrentPersona, "info" | "mochi" | "face">): string => look.face ?? (look.mochi ? MOCHI_PERSONA : (look.info?.id ?? BUILTIN_PERSONA));

/** One of the seven is on screen: chosen, and on a hub that lists it. Until its list is in, the remembered choice stands. */
const faceShown = (s: PersonaStoreState): FacePersona | null => isFacePersona(s.chosen) && (!s.looks || s.looks.some((l) => l.id === s.chosen)) ? s.chosen : null;

/** The look on screen: the chosen package once the hub listed it, else one the page draws. */
export function usePersona(): CurrentPersona {
  const s = usePersonaStore();
  const info = isBuiltinPersona(s.chosen) ? null : (s.list.find((p) => p.id === s.chosen) ?? null);
  return { info, mochi: mochiShown(s), face: faceShown(s), chosen: s.chosen };
}

/** Whether the page is dark now (the theme's class on <html>), for the dark avatar. */
export function useDarkPage(): boolean {
  const read = () => typeof document !== "undefined" && document.documentElement.classList.contains("dark");
  const [dark, setDark] = useState(read);
  useEffect(() => {
    if (typeof MutationObserver === "undefined") return;
    const o = new MutationObserver(() => setDark(read()));
    o.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
    return () => o.disconnect();
  }, []);
  return dark;
}

/**
 * The look on screen, still. A picture stands in a rounded square: the package's avatar at the size it needs (its SVG, its dark one on a
 * dark page), or 团子's, or one of the seven faces on the owner's colour, its eyes shut while `state` is offline. The butler stands free,
 * in the pose of `state` where he is small. With `persona` given (a tile in the picker), that package's, or `fallback` when its file
 * does not load.
 */
export function PersonaAvatar({ size, state, persona, fallback, className }: { size: number; state?: PersonaState; persona?: PersonaInfo | null; fallback?: React.ReactNode; className?: string }) {
  const current = usePersona();
  const owner = useOwner();
  const photo = photoOf(owner, "assistant_photo");
  const dark = useDarkPage();
  const p = persona === undefined ? current.info : persona;
  const [broken, setBroken] = useState(false);
  const file = p ? avatarFile(p.manifest, size * Math.max(2, Math.ceil(typeof devicePixelRatio === "number" ? devicePixelRatio : 2)), dark) : undefined;
  useEffect(() => setBroken(false), [p?.id, p?.rev]);
  if (persona === undefined && photo) return <AssistantPhoto src={photo} size={size} className={className} />;
  if (persona === undefined && current.face) return (
    <Suspense fallback={<span aria-hidden className={cx("inline-block shrink-0 bg-inset", ASSISTANT_SHAPE, className)} style={{ width: size, height: size }} />}>
      <Face face={current.face} hue={hueOf(owner?.hue)} size={size} asleep={state === "offline"} className={className} />
    </Suspense>
  );
  const none = !p || !file || broken;
  if (none && persona !== undefined) return <>{fallback}</>;
  if (none && (broken || !current.mochi)) return <Butler size={size} state={state} className={className} />;
  return (
    <img
      src={none ? (dark ? MOCHI_ICON.dark : MOCHI_ICON.light) : personaFileURL(p, file, getToken())}
      alt=""
      aria-hidden
      draggable={false}
      onError={() => setBroken(true)}
      width={size}
      height={size}
      className={cx("shrink-0 object-cover", ASSISTANT_SHAPE, className)}
      style={{ width: size, height: size }}
    />
  );
}

/** The assistant on screen, as it looks everywhere: the hub's own wears the chosen look, another one its monogram. */
export function AssistantMark({ size, state, className }: { size: number; state?: PersonaState; className?: string }) {
  const identity = useAssistantIdentity();
  const roster = useRoster();
  if (identity && roster && identity.id !== roster.default) return <AssistantAvatar id={identity.id} name={shownName(identity)} isDefault={false} size={size} className={className} />;
  return <PersonaAvatar size={size} state={state} className={className} />;
}
