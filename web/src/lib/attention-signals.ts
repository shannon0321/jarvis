// The DOM side of the attention signals (#2332, logic in lib/attention.ts): the tab title, the favicon's badge, and the
// system notifications (#2971, lib/notify.ts). `<AttentionSignals>` is what App renders for them.
import { useEffect, useRef } from "react";
import { attentionReason, interactionCanAnswer, sessionTitle, stateOf } from "./format";
import { agentKey } from "./pins";
import { homeKey } from "./folded-rows";
import { useAgentSessions } from "./sessions";
import { useMissionPart } from "./mission-store";
import { getState, useStore, onHello, onHubEvent, send, sayHello, setHelloExtras, appSocketReady, connect } from "./store";
import { answeredTags, badgeText, batchDue, finishedBatch, detectNewCards, detectTransitions, isHeldLevel, SETTLE_MS, settledTags, tabTitle, trackTurns, type Turn } from "./attention";
import { claimNotification, closeNotification, dismissNotification, releaseClaim, FRONT_BEAT_MS, inQuietHours, loadNotifyPrefs, markFront, notificationText, notifyPrefs, waitingCard, otherTabInFront, postNotification, systemNotifyAllowed, systemNotifyActive, onSystemNotifyChange, wants, managerMuted } from "./notify";
import { webPushFlag } from "./web-push-flag";
import { defaultManager } from "./manager-choice";
import { failedTagsOver, listenForNotificationClicks } from "./notification-answer";
import { notificationIcon, setFaviconBadge } from "./favicon";
import { isMuted } from "./session-actions";
import { href, navigate, parse } from "./router";
import { hubNotice } from "./hub-notify";
import { stripBase } from "./base";
import { needsFieldValues } from "./quick-answers";
import { t } from "../i18n";
import { requestRoute } from "./card-focus";
import type { AgentState, Interaction, Session } from "./types";

// ── the hook ─────────────────────────────────────────────

/** The page is the one in front: its tab is showing and its window has the focus. */
function inFront(): boolean {
  return document.visibilityState === "visible" && document.hasFocus();
}

/** How long after the hello that starts asking for the hub's `notify` events they are taken as what the hub kept, not
 *  news (it sends those right after that hello). */
const HUB_REPLAY_MS = 3_000;

const ASK_TITLE = {
  question: "notify.question_title",
  plan: "notify.plan_title",
  permission: "notify.permission_title",
  screen: "notify.screen_title",
  elicitation: "notify.elicitation_title",
} as const;

/** No notification goes out from any tab now: they are off, or one of the tabs is in front (that one's title, badge and
 *  sounds cover it). */
const unannounced = () => !systemNotifyAllowed({ here: inFront(), other: otherTabInFront() });

/** A system notification for the event (Settings › Notifications): only while unannounced says so, and once for all
 *  the open tabs. Clicking it opens the agent's conversation. `card` is the new
 *  card of a session that was already "Needs you" (#4058): it replaces the agent's earlier "Needs you" one (same tag), and the tabs
 *  share it by the card, so a transition just posted does not keep it back. Undefined when it was not posted, else
 *  the card a "Needs you" one is about. */
function notify(s: Session | undefined, kind: "needs" | "finished", card?: Interaction): { about?: string } | undefined {
  if (unannounced()) return;
  if (!s && card?.session_id !== "") return;
  const tag = `${s ? agentKey(s) : `card:${card!.id}`}#${kind}`;
  if (!claimNotification(card ? `${tag}@${card.id}` : tag)) return;
  // "Needs you": what the card asks, not the agent's last words (#4056); the hub tells the card before the session's state
  const waiting = kind === "needs" ? { ix: card ?? (s ? waitingCard(getState().interactions, s) : undefined), reason: s ? attentionReason(s) : undefined } : {};
  const { title, body } = notificationText(
    s ?? { title: card?.agent_label || card?.session_title || "", cwd: card?.cwd ?? "", last_text: "" },
    kind,
    {
      needs: (name) => t("notify.needs_title", { name }),
      finished: (name) => t("notify.finished_title", { name }),
      needsBody: t("notify.needs_body"),
      finishedBody: t("notify.finished_body"),
      asks: (ask, name) => t(ASK_TITLE[ask], { name }),
    },
    waiting,
  );
  const route = card ? requestRoute(card) : { name: "session", mid: s!.machine_id, sid: s!.session_id } as const;
  const icon = notificationIcon();
  // a permission card's gets Allow / Deny (#4464), when the session can be answered from here and nothing has to be
  // filled in first (fields: as the hub's push); the rest need the conversation
  const ix = waiting.ix?.kind === "permission" && !needsFieldValues(waiting.ix) && interactionCanAnswer(waiting.ix, s) ? waiting.ix.id : undefined;
  // inside quiet hours a "Needs you" one comes silently (a finished one doesn't come at all: wants)
  postNotification({ title, body, tag, url: href(route), icon, ix, silent: inQuietHours(notifyPrefs()) }, () => navigate(route));
  return { about: waiting.ix?.id };
}

/** The tag of the one notification for several finished turns (#4945): the next batch replaces it. */
const BATCH_TAG = "finished#batch";
/** What the tabs claim a batch by: its agents, so the tabs post one batch once. */
const batchClaim = (keys: readonly string[]) => `${BATCH_TAG}@${[...keys].sort().join(",")}`;

/** One notification for several finished turns (#4945), under the same rules as notify's; clicking it opens Main.
 *  `names` are the first few of `keys` (finishedBatch), `more` that there are others. The caller checked unannounced. */
function notifyBatch(keys: readonly string[], names: readonly string[], more: boolean): void {
  // this tab's own single ones are told in the batch now; their claims stay, another tab may hold them
  for (const k of keys) dismissNotification(`${k}#finished`);
  // the tabs see the same batch: the first to post it does
  if (!claimNotification(batchClaim(keys))) return;
  const list = names.join(t("notify.finished_batch_separator"));
  const title = t("notify.finished_batch_title", { count: keys.length, names: more ? t("notify.finished_batch_more", { names: list }) : list });
  const route = { name: "persona" } as const;
  const icon = notificationIcon();
  postNotification({ title, body: t("notify.finished_batch_body"), tag: BATCH_TAG, url: href(route), icon }, () => navigate(route));
}

/**
 * The tab title (`label` is the page's label, as App works it out), the favicon badge and the system
 * notifications. The first two say the cockpit's number of what needs the owner, which is none until its lists are read.
 * The notifications follow this browser's Settings › Notifications (lib/notify.ts): "Needs you" by its switch, "Done" by its three
 * choices, a turn's length as the page saw it (trackTurns).
 */
export function useAttentionSignals(label: string): void {
  const needs = useMissionPart((mission) => mission.needs.length);
  useEffect(() => {
    document.title = tabTitle(label, needs);
  }, [label, needs]);
  useEffect(() => {
    setFaviconBadge(badgeText(needs));
    window.personaDesktop?.setBadge(needs);
  }, [needs]);

  useEffect(() => {
    const desktop = window.personaDesktop;
    if (!desktop) return;
    // What this socket was last told: the shell repeats its presence every 30 s whether it changed or not, and a
    // repeat tells the hub nothing new. A hello is a new socket, told again.
    let told: "on" | "off" | undefined;
    const reconcile = () => {
      if (!appSocketReady()) return;
      // A newer web app can run in an older desktop: missing additive capabilities retain the browser behavior.
      const active = desktop.desktopPresence?.().active ?? true;
      const want = active && systemNotifyActive() ? "on" : "off";
      if (want === told) return;
      told = want;
      if (want === "on") {
        send({ type: "register_desktop", device_name: desktop.deviceName });
        return;
      }
      send({ type: "unregister_desktop" });
    };
    const offHello = onHello(() => {
      told = undefined;
      reconcile();
    });
    // Recovery must also work after an old hub's socket-close withdrawal: there is no new hello without reconnecting.
    // Only a socket that is gone is opened again: connect() replaces an open one, which every presence repeat did.
    const restore = () => {
      if (!appSocketReady() && (desktop.desktopPresence?.().active ?? true) && systemNotifyActive()) connect();
      reconcile();
    };
    const offPresence = desktop.onPresenceChange?.(restore) ?? (() => {});
    const offNotifications = onSystemNotifyChange(restore);
    const offNotification = desktop.onOpenNotification?.((route: string) => {
      if (route.startsWith("/") && !route.startsWith("//") && !route.includes("\\")) navigate(stripBase(route));
    }) ?? (() => {});
    return () => { offHello(); offPresence(); offNotifications(); offNotification(); };
  }, []);

  // Allow / Deny clicked on a permission card's notification: the service worker hands it to this page (#4464)
  useEffect(listenForNotificationClicks, []);

  // Tells the other tabs whether this one is in front (notify: none of them posts then).
  useEffect(() => {
    const mark = () => markFront(inFront());
    mark();
    const beat = setInterval(() => inFront() && markFront(true), FRONT_BEAT_MS);
    const away = () => markFront(false);
    window.addEventListener("focus", mark);
    window.addEventListener("blur", mark);
    document.addEventListener("visibilitychange", mark);
    window.addEventListener("pagehide", away);
    return () => {
      clearInterval(beat);
      away();
      window.removeEventListener("focus", mark);
      window.removeEventListener("blur", mark);
      document.removeEventListener("visibilitychange", mark);
      window.removeEventListener("pagehide", away);
    };
  }, []);

  const sessions = useAgentSessions();
  const loaded = useStore((s) => s.loaded);
  const interactions = useStore((s) => s.interactions);
  const pushGrading = Boolean(useStore((s) => s.pushGrading));
  useEffect(() => {
    if (loaded) loadNotifyPrefs().catch(() => {}); // the cached copy stays when the hub can't say
    // Web Push on in this browser (#7459): its subscription is still the hub's, in this page's language
    if (loaded && webPushFlag()) void import("./web-push").then((m) => m.syncWebPush());
  }, [loaded]);
  const prev = useRef<ReadonlyMap<string, AgentState>>(new Map());
  const turns = useRef<ReadonlyMap<string, Turn>>(new Map());
  const latest = useRef(sessions);
  latest.current = sessions;
  const timers = useRef(new Set<ReturnType<typeof setTimeout>>());
  // the card ids seen pending (undefined before the first run), the card each "Needs you" notification is about, and the
  // sessions whose "Needs you" came before any card (its first card is the same wait, CardEvent.follows)
  const cards = useRef<ReadonlyMap<string, number> | undefined>(undefined);
  const announced = useRef(new Map<string, string>());
  const bare = useRef(new Set<string>());
  // finished turns gathering for one notification (#4945), and the agents the finished notification on screen names
  const batch = useRef<{ keys: string[]; firstAt: number; timer?: ReturnType<typeof setTimeout> }>({ keys: [], firstAt: 0 });
  const batched = useRef<string[]>([]);

  useEffect(() => {
    if (!loaded) return;
    const now = Date.now();
    const { next, events } = detectTransitions(prev.current, sessions, getState().mutes, interactions, pushGrading);
    // a session already "Needs you" that gets another card speaks again (#4058)
    const fresh = detectNewCards(cards.current, interactions, prev.current, next, sessions, bare.current, now, pushGrading);
    cards.current = fresh.ids;
    for (const k of bare.current) if (next.get(k) !== "needs_you") bare.current.delete(k);
    for (const e of fresh.events) bare.current.delete(e.key);
    for (const e of events) if (e.kind === "needs" && !interactions.some((ix) => homeKey(ix) === e.key)) bare.current.add(e.key);
    // answered or seen, here or elsewhere: its system notification goes too (#3458); and one about a card that is gone,
    // while the session waits on another; and a Could not allow one about a card that is gone
    const settled = new Set([...settledTags(prev.current, next), ...answeredTags(announced.current, interactions), ...failedTagsOver(interactions)]);
    settled.forEach(closeNotification);
    // every agent the batch notification names was seen (or is gone): it goes too (a single one goes by settledTags)
    if (batched.current.length && !batched.current.some((k) => next.get(k) === "unread")) {
      releaseClaim(batchClaim(batched.current)); // the same agents finishing again post again
      batched.current = [];
      closeNotification(BATCH_TAG);
    }
    for (const tag of settled) if (tag.endsWith("#needs")) announced.current.delete(tag.slice(0, -"#needs".length));
    // what was pushed while every page was closed (#7459) goes too once its event is over, as the page's own do
    if (webPushFlag()) {
      const pending = new Set(interactions.map((ix) => ix.id));
      void import("./web-push").then((m) => m.settlePushed(next, pending));
    }
    prev.current = next;
    turns.current = trackTurns(turns.current, sessions, now);
    const prefs = notifyPrefs();
    const ran = (k: string) => {
      const turn = turns.current.get(k);
      return turn?.endedAt !== undefined ? turn.endedAt - turn.start : undefined;
    };
    // a manager this device turned off (Settings › Managers) says nothing here either, as its pushes don't reach the phone
    const ownMuted = (e: { key: string; card?: Interaction }) => managerMuted(prefs, e.card?.manager ?? latest.current.find((x) => agentKey(x) === e.key)?.manager, defaultManager());
    const wanted = [...events, ...fresh.events].filter((e) => wants(e.kind, prefs, e.kind === "finished" ? ran(e.key) : undefined) && !ownMuted(e));
    const find = (k: string) => latest.current.find((x) => agentKey(x) === k);
    // The finished turns of a batch make one notification (#4945): one alone is its own, as before.
    const flush = () => {
      if (getState().pushGrading) return;
      const keys = batch.current.keys;
      batch.current = { keys: [], firstAt: 0 };
      const unread = new Map(latest.current.filter((x) => stateOf(x) === "unread").map((x) => [agentKey(x), sessionTitle(x)]));
      if (finishedBatch(keys, unread).kind === "none") return;
      // it replaces the batch notification on screen: the agents that one named and are still unseen stay in it
      const shown = finishedBatch([...batched.current, ...keys], unread);
      if (shown.kind === "none" || unannounced()) return;
      // remembered whichever tab won the claim, so every tab forms the next batch from the same agents
      if (shown.kind === "one") {
        const s = find(shown.key);
        if (!s) return;
        notify(s, "finished");
        batched.current = [shown.key]; // a batch after it, while it is unseen, takes it in
      } else {
        notifyBatch(shown.keys, shown.names, shown.more);
        batched.current = shown.keys;
      }
    };
    const gather = (k: string) => {
      const at = Date.now();
      const b = batch.current;
      if (!b.keys.length) b.firstAt = at;
      b.keys.push(k);
      if (b.timer) {
        clearTimeout(b.timer);
        timers.current.delete(b.timer);
      }
      const timer = setTimeout(() => {
        timers.current.delete(timer);
        flush();
      }, batchDue(b.firstAt, at) - at);
      b.timer = timer;
      timers.current.add(timer);
    };
    const urgent = wanted.filter((e) => e.kind === "needs");
    // "Needs you" does not look at mutes (detectTransitions); the notification does, as the phone's push and
    // the Mac's do (hub announce, MacAttention.transitions).
    for (const e of urgent) {
      const s = find(e.key);
      if (s ? isMuted(s, getState().mutes) : e.card?.session_id !== "") continue;
      const about = notify(s, "needs", e.card)?.about;
      if (about) announced.current.set(e.key, about);
    }
    // A finished turn speaks once it has stayed finished (the status flaps working → done → working around a turn).
    for (const done of wanted.filter((e) => e.kind === "finished")) {
      const t = setTimeout(() => {
        timers.current.delete(t);
        if (getState().pushGrading) return;
        const s = find(done.key);
        if (!s || stateOf(s) !== "unread") return;
        gather(done.key);
      }, SETTLE_MS);
      timers.current.add(t);
    }
  }, [sessions, interactions, loaded, pushGrading]);

  // The hub's `notify` events (#8145, lib/hub-notify.ts): what the hub tells a phone of the conversations this page does
  // not follow itself (the assistant's), a decision, or an alert. Asked for only while this page can alert
  // (system notifications on), so the hub counts it as a device that hears them only then. The hello
  // that starts asking has the hub send what it kept while this browser was not asking (hub/notifyring.go): opening the
  // page announces none of that, as it announces no state it finds on loading.
  const quietUntil = useRef(0);
  useEffect(() => {
    let asking: boolean | undefined;
    const able = () => systemNotifyActive();
    setHelloExtras(() => {
      const on = able();
      if (on && !asking) quietUntil.current = Date.now() + HUB_REPLAY_MS;
      asking = on;
      return on ? ["ws_notify"] : [];
    });
    const follow = () => {
      if (able() !== Boolean(asking)) sayHello();
    };
    follow();
    const offSystem = onSystemNotifyChange(follow);
    const offNotify = onHubEvent("notify", (msg) => {
      if (Date.now() < quietUntil.current) return;
      const state = getState();
      const ixId = typeof msg.interaction_id === "string" ? msg.interaction_id : "";
      const cardLevel = ixId ? state.interactions.find((c) => c.id === ixId)?.push_level : undefined;
      const msgLevel = typeof msg.push_level === "string" ? msg.push_level : undefined;
      if (state.pushGrading && (isHeldLevel(msgLevel) || isHeldLevel(cardLevel))) return;
      const n = hubNotice(msg, (k) => prev.current.has(k), state.interactions);
      if (!n) return;
      const mid = typeof msg.machine_id === "string" ? msg.machine_id : "";
      const sid = typeof msg.session_id === "string" ? msg.session_id : "";
      const row = (state.sessions[mid] ?? []).find((x) => x.session_id === sid);
      const prefs = notifyPrefs();
      if ((n.needs && !wants("needs", prefs)) || managerMuted(prefs, n.manager ?? row?.manager, defaultManager())) return;
      const hushed = n.hush && inQuietHours(prefs);
      if (unannounced() || !claimNotification(n.card ? `${n.tag}@${n.card}` : n.tag)) return;
      const ix = n.card ? state.interactions.find((c) => c.id === n.card) : undefined;
      const answer = ix?.kind === "permission" && !needsFieldValues(ix) && interactionCanAnswer(ix, row) ? ix.id : undefined;
      const route = parse(n.path);
      const icon = notificationIcon();
      postNotification({ title: n.title, body: n.body, tag: n.tag, url: href(route), icon, ix: answer, silent: hushed }, () => navigate(route));
      // taken back once its card is answered or withdrawn (answeredTags), as a card the page announced itself
      if (n.card && n.key) announced.current.set(n.key, n.card);
    });
    return () => {
      offSystem();
      offNotify();
      setHelloExtras(() => []);
    };
  }, []);

  useEffect(() => {
    const pending = timers.current;
    const gathering = batch;
    return () => {
      pending.forEach(clearTimeout);
      gathering.current = { keys: [], firstAt: 0 }; // nothing gathered is posted by a later mount
    };
  }, []);
}

/**
 * `useAttentionSignals` as a component that draws nothing. It reads every session push (the transitions): rendered as a
 * leaf, a push re-renders only it, not the shell with the sidebar and the page around it.
 */
export function AttentionSignals({ label }: { label: string }): null {
  useAttentionSignals(label);
  return null;
}
