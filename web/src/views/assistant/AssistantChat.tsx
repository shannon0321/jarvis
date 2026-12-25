// What a Persona conversation adds to the chat page (the app's AssistantTopBar): the persona's dot in the header,
// moving with the conversation's state; the menu under its name, and the strip while it compacts (#1727). Its
// model is the composer's model pill (views/chat/ModelPill.tsx AssistantModelPill, #5033).
import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { isMainSession } from "../../lib/conversation-role";
import { api, errorText } from "../../lib/api";
import { keepChoice } from "../../lib/compatibility";
import { assistantInfoText, conversationKey, effectiveLauncher, shortModel, usePickedLauncher } from "../../lib/assistant-chat";
import { resumeCommand, stateOf } from "../../lib/format";
import { COMPACT_FEATURE, compactBody, compactionView, compactPath, NEW_MAIN_FEATURE, type CompactionView } from "../../lib/compaction";
import { runtimeFallbackText } from "../../lib/runtime-fallback";
import { lazyPage } from "../../lib/lazy-page";
import { CLEAR_MAIN_FEATURE, clearMainContext } from "../../lib/main-clear";
import { hubHas, useStore } from "../../lib/store";
import type { Session } from "../../lib/types";
import { Spinner, toast, type MenuItem } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";
import { lazyDialog } from "../../ui/LazyOverlay";
import { t } from "../../i18n";

const ModelFallbackCard = lazy(() => import("../chat/ModelFallbackCard").then((m) => ({ default: m.ModelFallbackCard })));

// ── the header ──────────────────────────────────────────

const NewMainDialog = lazyDialog(() => import("./NewMainDialog").then((m) => m.NewMainDialog));

/** What becomes of the main conversation, as far as the hub can, for its title's menu (ConversationTitle.tsx). Where one has to wait
 *  it says for what. `info`: the conversation's details as text. */
export function useMainActions(session: Session): { items: MenuItem[]; info: () => string; dialogs: React.ReactNode } {
  const assistant = useStore((s) => s.assistant);
  const machine = useStore((s) => s.machines.find((m) => m.id === session.machine_id)?.name ?? "");
  const canCompact = useStore((s) => hubHas(s.features, COMPACT_FEATURE));
  const canNewMain = useStore((s) => hubHas(s.features, NEW_MAIN_FEATURE));
  const canClear = useStore((s) => hubHas(s.features, CLEAR_MAIN_FEATURE));
  const picked = usePickedLauncher(conversationKey(session.machine_id, session.session_id));
  const [newMain, setNewMain] = useState(false);
  const compacting = session.compaction?.state === "running";
  // the hub refuses both while an answer is on its way; clearing stops the answer
  const answering = session.status === "working" || stateOf(session) === "working";
  const wait = compacting ? t("assistant-assistantchat.compacting") : answering ? t("assistant-assistantchat.after_this_turn") : undefined;
  const items: MenuItem[] = [
    ...(canNewMain ? [{ key: "newmain", label: t("assistant-assistantchat.new_main_ellipsis"), tip: t("assistant-assistantchat.new_main_detail"), detail: wait, icon: "plus" as const, disabled: Boolean(wait), onSelect: () => setNewMain(true) }] : []),
    ...(canCompact ? [{ key: "compact", label: t("chat-title.compact"), tip: t("assistant-assistantchat.compact_detail"), detail: wait, icon: "layers" as const, disabled: Boolean(wait), onSelect: () => void startCompaction(session) }] : []),
    // as /clear (#5095): no question, the old conversation is archived, not deleted
    ...(canClear ? [{ key: "clear", label: t("chat-title.clear"), tip: t("assistant-assistantchat.clear_detail"), detail: answering ? t("assistant-assistantchat.clear_detail_answering") : undefined, icon: "x" as const, onSelect: () => void clearMainContext(session.session_id) }] : []),
  ];
  const cwd = session.cwd || assistant?.cwd || "~/.persona/assistant";
  const launcher = effectiveLauncher({ isMain: true, picked: session.model_pick?.launcher || picked, session: session.launcher, config: assistant?.launcher });
  const info = () => assistantInfoText({ isMain: true, sessionId: session.session_id, machine, machineId: session.machine_id, cwd, launcher, model: shortModel(session.model) || undefined, resume: resumeCommand({ ...session, cwd }) });
  return { items, info, dialogs: canNewMain ? <NewMainDialog open={newMain} onClose={() => setNewMain(false)} session={session} /> : null };
}

// ── Compact context ─────────────────────────────────────

const COMPACT_REQUESTED = "persona:compact-requested";

/** Asks the hub to compact the conversation; its progress comes on the session (`compaction`). */
async function startCompaction(session: Session) {
  try {
    await api(compactPath(session.session_id), { method: "POST", json: compactBody(session.machine_id) });
    window.dispatchEvent(new CustomEvent(COMPACT_REQUESTED, { detail: { mid: session.machine_id, sid: session.session_id } }));
  } catch (e) {
    // 409: busy (answering), compacting, gone, unsupported — the hub's words say which
    toast(t("assistant-assistantchat.compact_start_failed", { error: errorText(e) }), "error");
  }
}

const dismissedKey = (mid: string, sid: string) => `compact-dismissed:${mid}/${sid}`;
/** How long a done compaction's notice stays. */
const DONE_SHOWN_MS = 4000;
/** How long the strip says "Compacting" after asking, before the hub's word on it arrives. */
const REQUEST_GRACE_MS = 15_000;

const MainChatAgentNotice = lazyPage(() => import("./MainChatAgentNotice").then((m) => m.MainChatAgentNotice));

/** Only the main conversation loads the mismatch check; the existing New-main dialog is shared with the header menu. */
function MainChatAgentNoticeHost({ session }: { session: Session }) {
  const isMain = useStore((s) => isMainSession(s.assistant, session.session_id));
  const canNewMain = useStore((s) => hubHas(s.features, NEW_MAIN_FEATURE));
  const [open, setOpen] = useState(false);
  return (
    <>
      {isMain && <Suspense fallback={null}><MainChatAgentNotice session={session} isMain onNewMain={canNewMain ? () => setOpen(true) : undefined} /></Suspense>}
      {isMain && canNewMain && <NewMainDialog open={open} onClose={() => setOpen(false)} session={session} />}
    </>
  );
}

/** Above the composer of an assistant conversation: its runtime fallback (#2455), then the compaction strip. */
export function CompactionStrip({ session }: { session: Session }) {
  return (
    <>
      <MainChatAgentNoticeHost session={session} />
      {session.runtime_fallback && <RuntimeFallbackNote reason={session.runtime_fallback} />}
      {session.model_fallback && <AssistantModelFallback session={session} />}
      <Compaction session={session} />
    </>
  );
}

/** The refusal fallback's card in a Persona conversation (#2528): "Back to the configured model", and in the main
 *  conversation the existing "New main chat" too (the same dialog as the menu's). */
function AssistantModelFallback({ session }: { session: Session }) {
  const isMain = useStore((s) => isMainSession(s.assistant, session.session_id));
  const canNewMain = useStore((s) => hubHas(s.features, NEW_MAIN_FEATURE));
  const [open, setOpen] = useState(false);
  const offer = isMain && canNewMain;
  return (
    <>
      <Suspense fallback={null}><ModelFallbackCard session={session} headless onNewMain={offer ? () => setOpen(true) : undefined} /></Suspense>
      {offer && <NewMainDialog open={open} onClose={() => setOpen(false)} session={session} />}
    </>
  );
}

/** The conversation asked for the Agent SDK and runs on the CLI: neutral attention Notice instead of orange tint fill. */
function RuntimeFallbackNote({ reason }: { reason: string }) {
  const text = runtimeFallbackText(reason);
  return <Notice tone="attention" compact role="status" title={text} message={text} />;
}

/** Above the composer while the conversation compacts ("Compacting context…"), briefly once it is done ("Context compacted"), and a
 *  failure until it is closed (lib/compaction.ts compactionView: only what this page saw change, or just now). */
function Compaction({ session }: { session: Session }) {
  const mid = session.machine_id;
  const sid = session.session_id;
  const c = session.compaction;
  const sig = c ? `${c.started_at}|${c.state}|${c.finished_at ?? ""}|${c.error ?? ""}` : "";
  const prev = useRef<NonNullable<typeof c>["state"] | undefined>(undefined);
  const [view, setView] = useState<CompactionView>(null);
  // asked here and the hub has not said anything new yet: already compacting
  const [requested, setRequested] = useState<{ sig: string; at: number } | null>(null);

  useEffect(() => {
    const v = compactionView(c, prev.current, Date.now(), localStorage.getItem(dismissedKey(mid, sid)) ?? undefined);
    prev.current = c?.state;
    setView(v);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mid, sid, sig]);

  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent<{ mid: string; sid: string }>).detail;
      if (d.mid === mid && d.sid === sid) setRequested({ sig, at: Date.now() });
    };
    window.addEventListener(COMPACT_REQUESTED, on);
    return () => window.removeEventListener(COMPACT_REQUESTED, on);
  }, [mid, sid, sig]);
  useEffect(() => {
    if (!requested) return;
    if (requested.sig !== sig) {
      setRequested(null);
      return;
    }
    const timer = setTimeout(() => setRequested(null), REQUEST_GRACE_MS);
    return () => clearTimeout(timer);
  }, [requested, sig]);
  useEffect(() => {
    if (view?.kind !== "done") return;
    const timer = setTimeout(() => setView(null), DONE_SHOWN_MS);
    return () => clearTimeout(timer);
  }, [view]);

  const shown: CompactionView = requested ? { kind: "running" } : view;
  if (!shown || shown.kind === "running" && c?.state === "running") return null;
  const dismiss = () => {
    if (shown.kind === "failed") keepChoice(dismissedKey(mid, sid), shown.key);
    setView(null);
  };
  if (shown.kind === "failed") {
    return (
      <Notice
        tone="danger"
        compact
        role="status"
        message={t("assistant-assistantchat.compact_failed", { error: shown.error })}
        onDismiss={dismiss}
        dismissLabel={t("assistant-assistantchat.close")}
        style={{ animation: "fade-up 200ms ease-out both" }}
      />
    );
  }
  return (
    <Notice
      tone="info"
      compact
      role="status"
      icon={shown.kind === "running" ? <Spinner size={12} /> : <Icon name="check" size={13} className="shrink-0 text-green" />}
      message={t(shown.kind === "running" ? "assistant-assistantchat.compacting" : "assistant-assistantchat.compacted")}
      style={{ animation: "fade-up 200ms ease-out both" }}
    />
  );
}
