// The faces to choose from on the Names page and the welcome page: the butler and the seven the page draws, then what else the hub has (团子,
// uploaded pictures, extensions' looks), then a tile to upload one. An uploaded picture is deleted from here too. Persona.tsx keeps the look
// itself, which every page shows.
import { useEffect, useRef, useState } from "react";
import { ApiError } from "../../lib/api";
import { BUILTIN_PERSONA, isFacePersona, localized, MOCHI_PERSONA, offersMochi } from "../../lib/persona";
import { hueOf, useOwner } from "../../lib/owner";
import { hubHas, useStore } from "../../lib/store";
import { deleteUploadedLook, LOOK_UPLOADS_FEATURE, refusalText } from "../../lib/look-upload";
import { ASSISTANT_SHAPE } from "../../ui/AssistantAvatar";
import { Button, cx, Dialog } from "../../ui/atoms";
import { AssistantFace } from "../../ui/Faces";
import { Icon } from "../../ui/icons";
import { lazyDialog } from "../../ui/LazyOverlay";
import { arrowKeys } from "../../ui/radio-keys";
import { MochiFace } from "./MochiFace";
import { currentLanguage, t } from "../../i18n";
import { choiceMark, lookUploaded, PersonaAvatar, readPersonasAgain, refreshPersonas, uploadedLookDeleted, usePersonaStore } from "./Persona";

// the upload dialog (picking, cropping, sending an image) loads on its first open, not with the page
const LookUploadDialog = lazyDialog(() => import("./LookUpload").then((m) => m.LookUploadDialog));

/** A look by its id, as it stands to be chosen: the butler and the seven faces on the owner's colour, 团子, a package's picture. */
export function LookPicture({ id, size }: { id: string; size: number }) {
  const s = usePersonaStore();
  const hue = hueOf(useOwner()?.hue);
  if (id === BUILTIN_PERSONA || isFacePersona(id)) return <AssistantFace face={id} hue={hue} size={size} />;
  if (id === MOCHI_PERSONA) return <MochiFace size={size} />;
  return <PersonaAvatar size={size} persona={s.list.find((p) => p.id === id) ?? null} fallback={<AssistantFace face={BUILTIN_PERSONA} hue={hue} size={size} />} />;
}

/** A tile's box: the chosen one has a ring of ink. */
const tile = (chosen: boolean) => cx("touch-hit flex rounded-[11px] p-[3px] transition-shadow duration-(--dur-touch)", chosen ? "shadow-[inset_0_0_0_2px_var(--ink)]" : "hover:shadow-[inset_0_0_0_1px_var(--line-strong)]");

interface Tile { id: string; label: string; from?: string; uploaded?: boolean }

/** `value`: the look chosen in the form. */
export function PersonaPicker({ value, onPick, onUploaded, onGone }: { value: string; onPick: (id: string) => void; onUploaded: () => void; onGone: (id: string) => void }) {
  const s = usePersonaStore();
  const lang = currentLanguage();
  // making avatars from images (#2404): only a hub that says it can
  const uploads = useStore((st) => hubHas(st.features, LOOK_UPLOADS_FEATURE));
  const [refreshing, setRefreshing] = useState(true);
  // the upload dialog, a new one each time it opens (`key`)
  const [upload, setUpload] = useState({ open: false, key: 0 });
  const [deleting, setDeleting] = useState<{ id: string; name: string; current: boolean } | null>(null);
  // where the choices stood as the upload left (takeChoice)
  const uploadSent = useRef(0);
  const row = useRef<HTMLDivElement>(null);
  const load = () => {
    setRefreshing(true);
    void refreshPersonas().finally(() => setRefreshing(false));
  };
  useEffect(load, []);
  const looks = s.looks ?? [];
  const tiles: Tile[] = [
    { id: BUILTIN_PERSONA, label: t("assistant-persona.butler") },
    ...looks.filter((look) => isFacePersona(look.id)).map((look) => ({ id: look.id, label: localized(look.name, look.names, lang) })),
    ...(value === MOCHI_PERSONA || (s.loaded && !s.error && offersMochi(s.looks)) ? [{ id: MOCHI_PERSONA, label: t("assistant-persona.mochi") }] : []),
    ...s.list.map((p) => {
      const look = looks.find((l) => l.id === p.id);
      return { id: p.id, label: localized(p.manifest.name, p.manifest.names, lang), from: look?.extension_name ?? p.manifest.source?.extension_name, uploaded: look?.uploaded };
    }),
  ];
  const at = tiles.findIndex((one) => one.id === value);
  // what the hub keeps as the choice is not among what can be chosen: its package or its face is gone, and the butler stands in
  const missing = value && s.loaded && !s.error && !tiles.some((one) => one.id === s.chosen);
  return (
    <div className="flex w-full flex-col items-center gap-2">
      <div ref={row} className="flex flex-wrap justify-center gap-1.5">
        <div role="radiogroup" aria-label={t("assistant-persona.avatar")} onKeyDown={arrowKeys(tiles.length, at, "data-look", (i) => onPick(tiles[i].id))} className="contents">
          {tiles.map((one, i) => (
            <span key={one.id} className="relative flex">
              <button type="button" role="radio" disabled={refreshing || !!s.error} aria-checked={i === at} aria-label={one.label} data-look={i} data-look-id={one.id}
                title={one.from ? `${one.label} · ${t("assistant-persona.from_extension", { name: one.from })}` : one.label}
                tabIndex={i === Math.max(at, 0) ? 0 : -1} onClick={() => onPick(one.id)} className={tile(i === at)}>
                <LookPicture id={one.id} size={32} />
              </button>
              {one.uploaded && uploads && i === at && (
                <button type="button" data-delete-look aria-label={t("assistant-persona.delete_label", { name: one.label })} title={t("assistant-persona.delete")}
                  onClick={() => setDeleting({ id: one.id, name: one.label, current: one.id === s.chosen })}
                  className="touch-hit-corner absolute! -top-1 -right-1 flex size-[18px] items-center justify-center rounded-full bg-surface text-ink-3 shadow-raised hover:text-red">
                  <Icon name="trash" size={11} />
                </button>
              )}
            </span>
          ))}
        </div>
        {uploads && (
          <button type="button" data-upload-look aria-label={t("assistant-persona.upload_label")} title={t("assistant-persona.upload_label")} onClick={() => setUpload((u) => ({ open: true, key: u.key + 1 }))} className={tile(false)}>
            <span className={cx("flex size-8 items-center justify-center border border-dashed border-line-strong text-ink-3", ASSISTANT_SHAPE)}>
              <Icon name="plus" size={15} />
            </span>
          </button>
        )}
      </div>
      {missing && <p className="text-center text-label text-ink-3">{t("assistant-persona.missing")}</p>}
      {s.error && (
        <div className="flex w-full items-center gap-3">
          <p role="alert" className="min-w-0 flex-1 text-label break-words text-red">{s.error}</p>
          <Button size="sm" icon="retry" onClick={load} busy={refreshing}>{t("assistant-persona.retry")}</Button>
        </div>
      )}
      {uploads && (
        <LookUploadDialog
          key={upload.key}
          open={upload.open}
          onClose={() => setUpload((u) => ({ ...u, open: false }))}
          onSend={() => (uploadSent.current = choiceMark())}
          onUploaded={(answer) => {
            lookUploaded(answer, uploadSent.current);
            onUploaded();
          }}
        />
      )}
      <DeleteLookDialog
        look={deleting}
        onClose={() => setDeleting(null)}
        onDeleted={(id) => {
          setDeleting(null);
          onGone(id);
          // the tile that opened it is gone: the focus goes to the face now chosen (unless it moved on meanwhile)
          requestAnimationFrame(() => {
            if (document.activeElement && document.activeElement !== document.body) return;
            row.current?.querySelector<HTMLElement>('[role="radio"][aria-checked="true"]')?.focus({ preventScroll: true });
          });
        }}
      />
    </div>
  );
}

/** Asks before deleting an uploaded look: it goes from every device, and the current one gives way to the default. */
function DeleteLookDialog({ look, onClose, onDeleted }: { look: { id: string; name: string; current: boolean } | null; onClose: () => void; onDeleted: (id: string) => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [was, setWas] = useState(look);
  if (look && look !== was) {
    // another look (or the same one again): it starts over
    setWas(look);
    setBusy(false);
    setError("");
  }
  const remove = async () => {
    if (!look || busy) return;
    setBusy(true);
    setError("");
    const since = choiceMark();
    try {
      uploadedLookDeleted(look.id, await deleteUploadedLook(look.id), since);
      setBusy(false);
      onDeleted(look.id);
    } catch (e) {
      setBusy(false);
      setError(refusalText(e));
      // gone already (another device deleted it): a list read after this says so (one on its way may be older)
      if (e instanceof ApiError && e.code === "not_found") readPersonasAgain();
    }
  };
  const shown = look ?? was;
  return (
    <Dialog
      open={!!look}
      onClose={onClose}
      title={shown ? t("assistant-persona.delete_title", { name: shown.name }) : undefined}
      width={400}
      footer={
        <>
          <Button tone="quiet" onClick={onClose}>{t("common.cancel")}</Button>
          <Button tone="danger" icon="trash" busy={busy} onClick={() => void remove()}>{t("assistant-persona.delete")}</Button>
        </>
      }
    >
      <p className="text-meta leading-relaxed text-ink-2">{t(shown?.current ? "assistant-persona.delete_body_current" : "assistant-persona.delete_body")}</p>
      {error && <p role="alert" className="mt-2 text-label leading-relaxed break-words text-red">{error}</p>}
    </Dialog>
  );
}
