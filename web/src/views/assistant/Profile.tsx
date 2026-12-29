// Persona's profile (/assistant, the app's AssistantProfileView), opened from the Persona page and a conversation's menu:
// who it is and where it runs, what it will do on its own next, its look in its states, and what it can reach. Its name and face are
// changed on the Names page (views/names), which the pencil leads to.
import { useEffect, useMemo, useRef, useState } from "react";
import { api, getToken } from "../../lib/api";
import { useAssistantIdentity, useAssistantName } from "../../lib/assistant-identity";
import { useRoster } from "../../lib/managers";
import { photoOf, useOwner } from "../../lib/owner";
import { dotFile, PERSONA_STATES, personaFileURL, type PersonaState } from "../../lib/persona";
import { navigate } from "../../lib/router";
import { dayLabel, hm, untilLabel, upcoming, type Task } from "../../lib/routines";
import { settingsHref } from "../../lib/settings-href";
import { useStore } from "../../lib/store";
import { IconButton, useNow } from "../../ui/atoms";
import { ButlerFilm } from "../../ui/butler/ButlerFilm";
import { FILM_MS } from "../../ui/butler/films";
import { PageHead } from "../../ui/PageHead";
import { Icon, type IconName } from "../../ui/icons";
import { Group, Pill } from "../settings/SettingsParts";
import { AssistantMark, usePersona } from "./Persona";
import { MochiFace } from "./MochiFace";
import { useReducedMotion } from "./face-motion";
import { t } from "../../i18n";
import { useMainPose } from "../../lib/main-pose";
import { stateName } from "../../lib/state-labels";
import { useScopedMachines } from "../../lib/current-assistant";

const REACH: { text: string; icon: IconName }[] = [
  { text: t("assistant-profile.reach_agents"), icon: "layers" },
  { text: t("assistant-profile.reach_lark"), icon: "chat" },
  { text: t("assistant-profile.reach_mail"), icon: "mail" },
  { text: t("assistant-profile.reach_phone"), icon: "bell" },
];

export function Profile() {
  const persona = usePersona();
  const name = useAssistantName();
  const identity = useAssistantIdentity();
  const roster = useRoster();
  // only the hub's own assistant wears the look and moves in its states; another one has its monogram
  const own = !identity || !roster || identity.id === roster.default;
  const owner = useOwner();
  const assistant = useStore((s) => s.assistant);
  const machines = useStore((s) => s.machines);
  // what it can work on: the current assistant's computers
  const scoped = useScopedMachines();
  const pose = useMainPose();
  const [tasks, setTasks] = useState<Task[] | null>(null);
  const nowMs = useNow(30_000);
  const now = useMemo(() => new Date(nowMs), [nowMs]);

  useEffect(() => {
    api<{ tasks: Task[] }>("/assistant/tasks").then((r) => setTasks(r.tasks ?? []), () => setTasks([]));
  }, []);

  const machine = machines.find((m) => m.id === assistant?.machine_id);
  // "" (no computer yet) is not a name: "Runs on" then says there is none rather than leaving a gap
  const machineName = machine?.name || assistant?.machine_id || (assistant ? "" : t("assistant-profile.hub_machine"));
  const next = tasks ? upcoming(tasks, 3) : [];
  const reach = [{ text: scoped.length ? t("assistant-profile.reach_machines", { machines: scoped.map((m) => m.name).join(t("assistant-profile.list_separator")) }) : t("assistant-profile.reach_hub_computers"), icon: "machine" as IconName }, ...REACH];
  // Pixel faces and photos are still pictures.
  const states = own && !persona.face && !photoOf(owner, "assistant_photo");
  const butler = states && !persona.info && !persona.mochi;

  return (
    <div className="flex h-full flex-col">
      <PageHead>
        <h1 className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink">{name}</h1>
        {assistant?.main && <IconButton icon="chat" label={t("assistant-profile.main_chat")} onClick={() => navigate({ name: "persona" })} />}
      </PageHead>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="motion-arrive mx-auto max-w-[760px] px-5 py-8 sm:px-8">
          <div data-profile-head className="mb-8 flex flex-col items-center gap-2 text-center">
            {butler ? <Portrait pose={pose} /> : <AssistantMark size={PORTRAIT} state={pose} />}
            <h2 className="mt-2 flex max-w-full items-center gap-1.5 text-title font-semibold tracking-tight text-ink">
              <span className="min-w-0 truncate">{name}</span>
              {owner && <IconButton icon="pencil" label={t("assistant-profile.edit_name")} onClick={() => navigate(settingsHref("names", null, false))} />}
            </h2>
            <p className="max-w-full truncate text-meta text-ink-2">{machineName ? t("assistant-profile.subtitle", { machine: machineName }) : t("assistant-profile.subtitle_no_machine")}</p>
            <div className="mt-1 flex flex-wrap justify-center gap-1.5">
              {machine && <Pill tone={machine.online ? "green" : undefined}>{machine.online ? t("assistant-profile.online") : t("assistant-profile.offline")}</Pill>}
              {/* the word for what he is seen doing */}
              {(pose === "thinking" || pose === "working") && <Pill>{pose === "thinking" ? t("lib-persona.state_thinking") : stateName("working")}</Pill>}
              {next[0] && <Pill>{t("assistant-profile.next_up", { day: dayLabel(next[0].at, now), time: hm(next[0].at) })}</Pill>}
            </div>
          </div>

          {states && <div className="mb-5"><States key={persona.info?.id ?? String(persona.mochi)} name={name} /></div>}

          {next.length > 0 && (
            <Group title={t("assistant-profile.upcoming")}>
              {next.map((u) => (
                <button key={u.id} type="button" onClick={() => navigate({ name: "routines" })} className="flex w-full items-center gap-3 px-4 py-2.5 text-left transition-colors hover:bg-hover">
                  <span className="w-12 shrink-0">
                    <span className="block text-[14px] font-semibold text-ink tabular-nums">{hm(u.at)}</span>
                    <span className="block text-[11px] whitespace-nowrap text-ink-3">{dayLabel(u.at, now)}</span>
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="flex items-center gap-1.5">
                      <Icon name={u.repeating ? "loop" : "bell"} size={12} className="shrink-0 text-ink-3" />
                      <span className="truncate text-[13px] font-medium text-ink">{u.title}</span>
                    </span>
                    <span className="block truncate text-[11.5px] text-ink-3">{u.detail} · {untilLabel(u.at, now)}</span>
                  </span>
                </button>
              ))}
            </Group>
          )}

          <Group title={t("assistant-profile.access")} footer={t("assistant-profile.access_footer")}>
            {reach.map((r) => (
              <div key={r.text} className="flex items-center gap-3 px-4 py-2.5">
                <span className="flex size-7 shrink-0 items-center justify-center rounded-[8px] bg-field text-ink-3">
                  <Icon name={r.icon} size={14} />
                </span>
                <span className="min-w-0 flex-1 text-[13px] leading-snug text-ink">{r.text}</span>
              </div>
            ))}
          </Group>
        </div>
      </div>
    </div>
  );
}

/** How large the look stands at the head of its page: every look alike, so that nothing below it moves when another is chosen. */
const PORTRAIT = 128;

/** The butler at large, doing what Main does. He rises from the lower edge of his ground, as on the app icon. */
function Portrait({ pose }: { pose: PersonaState }) {
  return (
    <span className="flex items-end justify-center rounded-2xl bg-surface shadow-hairline" style={{ width: PORTRAIT, height: PORTRAIT }}>
      <PersonaDot size={96} state={pose} playing inStep />
    </span>
  );
}

/**
 * The look in a state. The butler moves while `playing`, `inStep` by the page's clock; a package has the state's frames, looping. With
 * reduced motion it is the first frame, which says the state by itself (a canvas draws an animated image's first frame). The
 * butler stands in for a package whose frames do not load.
 */
function PersonaDot({ size, state, playing, inStep }: { size: number; state: PersonaState; playing: boolean; inStep?: boolean }) {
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

const REST = { at: -1, through: false };

/** The look in its five states, and one plays at a time: all of them once, one after another, when the row comes into sight, and then the
 *  one a pointer comes to, or a finger. Five at once would be a fair. */
export function States({ name }: { name: string }) {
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
