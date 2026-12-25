// The profile page's avatar setting: the looks to choose from, uploading and deleting one, and the chosen one in each state.
// Persona.tsx keeps the look itself, which every page shows.
import { useEffect, useRef, useState } from "react";
import { ApiError, getToken } from "../../lib/api";
import { BUILTIN_PERSONA, dotFile, isBuiltinPersona, localized, MOCHI_PERSONA, offersMochi, PERSONA_STATES, personaFileURL, type PersonaInfo, type PersonaState } from "../../lib/persona";
import { hubHas, useStore } from "../../lib/store";
import { deleteUploadedLook, LOOK_UPLOADS_FEATURE, refusalText } from "../../lib/look-upload";
import { Button, cx, Dialog, IconButton } from "../../ui/atoms";
import { Butler } from "../../ui/butler/Butler";
import { ButlerFilm } from "../../ui/butler/ButlerFilm";
import { FILM_MS } from "../../ui/butler/films";
import { Icon } from "../../ui/icons";
import { lazyDialog } from "../../ui/LazyOverlay";
import { MochiFace } from "./MochiFace";
import { useReducedMotion } from "./face-motion";
import { currentLanguage, t } from "../../i18n";
import { choiceMark, choosePersona, lookUploaded, PersonaAvatar, readPersonasAgain, refreshPersonas, uploadedLookDeleted, usePersona, usePersonaStore } from "./Persona";

// the upload dialog (picking, cropping, sending an image) loads on its first open, not with the persona page
const LookUploadDialog = lazyDialog(() => import("./LookUpload").then((m) => m.LookUploadDialog));

/**
 * The look in a state. The butler moves while `playing`, `inStep` by the page's clock; a package has the state's frames, looping. With
 * reduced motion it is the first frame, which says the state by itself (a canvas draws an animated image's first frame). The
 * butler stands in for a package whose frames do not load.
 */
export function PersonaDot({ size, state, playing, inStep }: { size: number; state: PersonaState; playing: boolean; inStep?: boolean }) {
  const { info: p, mochi } = usePersona();
  const still = useReducedMotion();
  const [broken, setBroken] = useState(false);
  const file = p ? dotFile(p.manifest, state) : undefined;
  const url = p && file ? personaFileURL(p, file, getToken()) : "";
  useEffect(() => setBroken(false), [url]);
  if (mochi) return <MochiFace size={size} state={state} />;
  if (!p || !file || broken) return <ButlerFilm size={size} state={state} playing={playing} inStep={inStep} />;
  if (still) return <StillFrame url={url} size={size} onError={() => setBroken(true)} />;
  return (
    <img
      src={url}
      alt=""
      aria-hidden
      draggable={false}
      onError={() => setBroken(true)}
      width={size}
      height={size}
      className="shrink-0 object-contain"
      style={{ width: size, height: size }}
    />
  );
}

function StillFrame({ url, size, onError }: { url: string; size: number; onError: () => void }) {
  const ref = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    const img = new Image();
    let live = true;
    img.onload = () => {
      const c = ref.current;
      if (!live || !c) return;
      const k = Math.max(1, Math.ceil(typeof devicePixelRatio === "number" ? devicePixelRatio : 1));
      c.width = size * k;
      c.height = size * k;
      const g = c.getContext("2d");
      g?.clearRect(0, 0, c.width, c.height);
      g?.drawImage(img, 0, 0, c.width, c.height);
    };
    img.onerror = () => live && onError();
    img.src = url;
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [url, size]);
  return <canvas ref={ref} aria-hidden className="shrink-0" style={{ width: size, height: size }} />;
}

/** The palette's colors as small dots (a card in the picker); they are the package's own, data rather than page tokens. */
function Swatches({ p }: { p: PersonaInfo }) {
  const c = p.manifest.colors?.light ?? p.manifest.colors?.dark;
  const keys = ["primary", "secondary", "accent", "bubble"].filter((k) => c?.[k]);
  if (!keys.length) return <span className="text-[11px] text-ink-3">{t("assistant-persona.no_colors")}</span>;
  return (
    <span className="flex items-center gap-1" aria-hidden>
      {keys.map((k) => (
        <span key={k} className="size-3 rounded-full shadow-hairline" style={{ background: c![k] }} />
      ))}
    </span>
  );
}

const REST = { at: -1, through: false };

/** The look in its five states, and one plays at a time: all of them once, one after another, when the row comes into sight, and then the
 *  one a pointer comes to, or a finger. Five at once would be a fair. */
function States({ name }: { name: string }) {
  const [{ at, through }, setTurn] = useState(REST);
  const row = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!row.current || typeof IntersectionObserver !== "function") return;
    const seen = new IntersectionObserver(([entry]) => {
      if (!entry.isIntersecting) return;
      seen.disconnect();
      setTurn({ at: 0, through: true });
    }, { threshold: 1 });
    seen.observe(row.current);
    return () => seen.disconnect();
  }, []);
  useEffect(() => {
    if (at < 0) return;
    const over = setTimeout(() => setTurn(through && at + 1 < PERSONA_STATES.length ? { at: at + 1, through } : REST), FILM_MS[PERSONA_STATES[at].id]);
    return () => clearTimeout(over);
  }, [at, through]);
  return (
    <div ref={row} className="grid grid-cols-5 gap-1 rounded-card bg-inset py-3 shadow-hairline" aria-label={t("assistant-persona.states_label", { name })} role="img">
      {PERSONA_STATES.map((st, i) => (
        <span key={st.id} className="flex flex-col items-center gap-1.5" onPointerEnter={() => setTurn({ at: i, through: false })} onPointerLeave={(e) => e.pointerType === "mouse" && setTurn(REST)}>
          <PersonaDot size={48} state={st.id} playing={i === at} />
          <span className="text-[11px] whitespace-nowrap text-ink-3">{st.title}</span>
        </span>
      ))}
    </div>
  );
}

/**
 * Avatar (the profile page): the one setting for Persona's face, name, the page's mark and icon (#3200): the butler, 团子, then the
 * hub's packages and the extensions' looks, and the chosen one in each state. On a hub that keeps the choice every device follows it.
 */
export function PersonaPicker() {
  const s = usePersonaStore();
  const current = usePersona();
  const lang = currentLanguage();
  // making avatars from images (#2404): only a hub that says it can
  const uploads = useStore((st) => hubHas(st.features, LOOK_UPLOADS_FEATURE));
  const [refreshing, setRefreshing] = useState(false);
  // the upload dialog, a new one each time it opens (`key`)
  const [upload, setUpload] = useState({ open: false, key: 0 });
  const [deleting, setDeleting] = useState<{ id: string; name: string; current: boolean } | null>(null);
  // where the choices stood as the upload left (takeChoice)
  const uploadSent = useRef(0);
  const grid = useRef<HTMLDivElement>(null);
  const load = () => {
    setRefreshing(true);
    void refreshPersonas().finally(() => setRefreshing(false));
  };
  useEffect(load, []);
  const sub = (text: string) => <span className="max-w-full truncate text-[11px] whitespace-nowrap text-ink-3">{text}</span>;
  const lookOf = (id: string) => s.looks?.find((l) => l.id === id);
  const cards: { id: string; title: string; label: string; sub: React.ReactNode; face: React.ReactNode; uploaded?: boolean }[] = [
    { id: BUILTIN_PERSONA, title: t("assistant-persona.butler"), label: t("assistant-persona.butler_default"), sub: sub(t("assistant-persona.default_avatar")), face: <Butler size={48} /> },
    ...(current.mochi || (s.loaded && !s.error && offersMochi(s.looks)) ? [{ id: MOCHI_PERSONA, title: t("assistant-persona.mochi"), label: t("assistant-persona.mochi"), sub: sub(t("assistant-persona.mochi_sub")), face: <MochiFace size={56} /> }] : []),
    ...s.list.map((p) => {
      const title = localized(p.manifest.name, p.manifest.names, lang);
      const look = lookOf(p.id);
      const from = look?.extension_name ?? p.manifest.source?.extension_name;
      // one made from an image says what the user wrote under it, else that it is theirs (it has no colors to show)
      if (look?.uploaded) {
        const about = p.manifest.subtitle ? localized(p.manifest.subtitle, p.manifest.subtitles, lang) : "";
        return { id: p.id, title, label: title, uploaded: true, sub: sub(about || t("assistant-persona.uploaded")), face: <PersonaAvatar size={56} persona={p} fallback={<Butler size={48} />} /> };
      }
      return {
        id: p.id,
        title,
        label: title,
        sub: p.manifest.about ? sub(p.manifest.about) : from ? sub(t("assistant-persona.from_extension", { name: from })) : <Swatches p={p} />,
        face: <PersonaAvatar size={56} persona={p} fallback={<Butler size={48} />} />,
      };
    }),
  ];
  const missing = !isBuiltinPersona(s.chosen) && s.loaded && !s.list.some((p) => p.id === s.chosen);
  const shownId = current.mochi ? MOCHI_PERSONA : (current.info?.id ?? BUILTIN_PERSONA);
  return (
    <div className="flex flex-col gap-3 p-3">
      <div ref={grid} role="radiogroup" aria-label={t("assistant-persona.avatar")} className="grid grid-cols-2 gap-2.5 sm:grid-cols-3">
        {cards.map((c) => {
          const selected = c.id === shownId;
          const card = (
            <button
              key={c.id}
              type="button"
              role="radio"
              aria-checked={selected}
              aria-label={c.label}
              onClick={() => choosePersona(c.id)}
              className={cx(
                "flex min-w-0 flex-col items-center gap-2 rounded-card px-2 pt-3.5 pb-2.5 transition-[background-color,box-shadow] duration-150",
                c.uploaded && uploads && "flex-1",
                selected ? "bg-inset shadow-[inset_0_0_0_1.5px_var(--ink)]" : "bg-inset shadow-hairline hover:bg-hover",
              )}
            >
              <span className="flex h-14 items-center justify-center">{c.face}</span>
              <span className="flex max-w-full items-center gap-1 text-[12.5px] font-medium whitespace-nowrap text-ink">
                {selected && <Icon name="check" size={12} className="shrink-0 text-ink" />}
                <span className="truncate">{c.title}</span>
              </span>
              {c.sub}
            </button>
          );
          if (!c.uploaded || !uploads) return card;
          // Delete sits in the card's corner: shown on hover and keyboard focus, always on touch screens.
          return (
            <div key={c.id} className="group/look relative flex min-w-0">
              {card}
              <span className="absolute top-1 right-1 opacity-0 transition-opacity duration-150 group-hover/look:opacity-100 focus-within:opacity-100 [@media(hover:none)]:opacity-100">
                <IconButton icon="trash" label={t("assistant-persona.delete_label", { name: c.title })} onClick={() => setDeleting({ id: c.id, name: c.title, current: selected })} />
              </span>
            </div>
          );
        })}
        {uploads && (
          <button
            type="button"
            aria-label={t("assistant-persona.upload_label")}
            onClick={() => setUpload((u) => ({ open: true, key: u.key + 1 }))}
            className="flex min-w-0 flex-col items-center gap-2 rounded-card bg-inset px-2 pt-3.5 pb-2.5 shadow-hairline transition-[background-color,box-shadow] duration-150 hover:bg-hover"
          >
            <span className="flex h-14 items-center justify-center">
              <span className="flex size-14 items-center justify-center rounded-full border border-dashed border-line-strong text-ink-3">
                <Icon name="plus" size={22} />
              </span>
            </span>
            <span className="max-w-full truncate text-[12.5px] font-medium whitespace-nowrap text-ink">{t("assistant-persona.upload")}</span>
            {sub(t("assistant-persona.upload_sub"))}
          </button>
        )}
      </div>
      <States key={shownId} name={current.name} />
      {missing && <p className="px-1 text-[11.5px] text-ink-3">{t("assistant-persona.missing")}</p>}
      {s.error && <div className="flex items-center gap-3 px-1">
        <p role="alert" className="min-w-0 flex-1 text-[11.5px] break-words text-red">{s.error}</p>
        <Button icon="retry" onClick={load} busy={refreshing}>{t("assistant-persona.retry")}</Button>
      </div>}
      {uploads && (
        <LookUploadDialog
          key={upload.key}
          open={upload.open}
          onClose={() => setUpload((u) => ({ ...u, open: false }))}
          onSend={() => (uploadSent.current = choiceMark())}
          onUploaded={(answer) => lookUploaded(answer, uploadSent.current)}
        />
      )}
      <DeleteLookDialog
        look={deleting}
        onClose={() => setDeleting(null)}
        onDeleted={() => {
          setDeleting(null);
          // the card that opened it is gone: the focus goes to the avatar now chosen (unless it moved on meanwhile)
          requestAnimationFrame(() => {
            if (document.activeElement && document.activeElement !== document.body) return;
            grid.current?.querySelector<HTMLElement>('[role="radio"][aria-checked="true"]')?.focus({ preventScroll: true });
          });
        }}
      />
    </div>
  );
}

/** Asks before deleting an uploaded look: it goes from every device, and the current one gives way to the default. */
function DeleteLookDialog({ look, onClose, onDeleted }: { look: { id: string; name: string; current: boolean } | null; onClose: () => void; onDeleted: () => void }) {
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
      onDeleted();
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
      <p className="text-[13px] leading-relaxed text-ink-2">{t(shown?.current ? "assistant-persona.delete_body_current" : "assistant-persona.delete_body")}</p>
      {error && <p role="alert" className="mt-2 text-[12px] leading-relaxed break-words text-red">{error}</p>}
    </Dialog>
  );
}
