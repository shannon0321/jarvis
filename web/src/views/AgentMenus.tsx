// The menus of the Agents list: a row's (a right click, or a finger that rests on it), a space's on its page, and the confirmation of
// "Mark all as seen". What they do is in lib/agent-actions.ts.
import { flipMute, flipPin, openLiveLink } from "../lib/agent-actions";
import { sessionCanRename, sessionDeletable, sessionMenuActions } from "../lib/format";
import { appArchiveDeps, archiveAgent, archiveOffers } from "../lib/agent-archives";
import { useFeed } from "../lib/feed";
import { findDispatchTarget, jumpToDispatchMessage } from "../lib/handoff";
import { sessionPinChoice } from "../lib/pins";
import { isMuted } from "../lib/session-actions";
import { getState, markSeen, useStore } from "../lib/store";
import type { Session } from "../lib/types";
import { Button, Dialog, Menu, type MenuItem } from "../ui/atoms";
import { lazyOverlay } from "../ui/LazyOverlay";
import { grouped, type MenuAt } from "../ui/menu-model";
import { preloadSessionDialogs } from "./chat/SessionDialogs";
import { t } from "../i18n";
import { errorText } from "../lib/api";
import { afterBack, onOverlayEntry } from "../lib/back-close";
import { toast } from "../lib/toast";
import { markAllSeenLabel } from "../lib/state-labels";
import { useEffect } from "react";
import { prepareSidebarAgentRemoval } from "./sidebar-agent-removal";
import type { SpaceMenuProps } from "./SpaceMenu";

/** The reference in Main is off the first screen: its code comes as a menu opens, so that the press finds it there. */
let refer: typeof import("./link/refer-agent") | undefined;
const loadRefer = () => import("./link/refer-agent").then((m) => (refer = m));
export const preloadAgentMenu = () => { preloadSessionDialogs(); void loadRefer().catch(() => {}); };
/** In the press itself: on a phone the way to Main and the closing of the menu are one step back in the history then (lib/back-close.ts). Where
 *  the code is still on its way, the menu's own step comes first; two at once would lead out of the app. */
function referInMain(s: Session): void {
  if (refer) return refer.referInMain(s);
  void loadRefer().then((m) => { const go = () => m.referInMain(s); if (onOverlayEntry()) afterBack(go); else go(); }, (e: unknown) => toast(errorText(e), "error"));
}

/** What can be done with an Agent, word for word the same from its row and from the title of its conversation (chat/ConversationTitle.tsx): what
 *  it is for elsewhere, how it stands in the list, what becomes of it. What there is to copy of it is in its details. */
export function agentMenuGroups(s: Session, o: { pinned: boolean | undefined; muted: boolean; hasDispatch: boolean; features: readonly string[]; /** In place of Archive, for one that is archived. */ restore?: MenuItem; onPin?: MenuItem["onSelect"]; onRename?: () => void; /** Only where nothing can be archived. */ onDelete?: () => void; onDetails: MenuItem["onSelect"]; detailsHint?: string; onNavigate?: () => void }): (MenuItem | false)[][] {
  const { onRename, onDelete, onNavigate } = o, archive = o.restore ? [o.restore] : archiveItems(s, o.features);
  return [
    [
      !s.assistant && { key: "refer", label: t("agentmenus.refer_in_main"), icon: "mainAdd", onSelect: () => { referInMain(s); onNavigate?.(); } },
      o.hasDispatch && { key: "jump-dispatch", label: t("agentmenus.jump_to_dispatch"), icon: "cornerUpLeft", onSelect: () => { if (jumpToDispatchMessage(s)) onNavigate?.(); } },
      sessionMenuActions(s).includes("attach") && { key: "attach", label: t("chat-chatview.attach"), icon: "link", onSelect: () => void openLiveLink(s) },
    ],
    [
      { key: "pin", label: o.pinned ? t("agentmenus.unpin") : t("agentmenus.pin"), icon: "pin", accel: "p", disabled: o.pinned === undefined, onSelect: o.onPin ?? (() => void flipPin(s)) },
      { key: "mute", label: o.muted ? t("agentmenus.unmute") : t("agentmenus.mute"), icon: o.muted ? "bell" : "bellOff", onSelect: () => void flipMute(s) },
    ],
    [
      // by capabilities.rename where the node says so (a runtime's session, #6294)
      Boolean(onRename) && sessionCanRename(s) && { key: "rename", label: t("agentmenus.rename"), icon: "pencil", accel: "r", onSelect: onRename! },
      ...archive,
      // one way out of the list, not two (the owner, 2026-12-25): deleting did what archiving does, without a way back
      !archive.length && Boolean(onDelete) && sessionDeletable(s) && { key: "delete", label: t("agentmenus.delete_chat"), icon: "trash", danger: true, onSelect: onDelete! },
      { key: "details", label: t("chat-title.details"), icon: "info", hint: o.detailsHint, onSelect: o.onDetails },
    ],
  ];
}

/** Archive, and the row leaves the sidebar as it closes up; the toast has the way back. */
function archiveItems(s: Session, features: readonly string[]): MenuItem[] {
  const archive = archiveOffers(s, features).archive;
  return archive === "no" ? [] : [{ key: "archive", label: t("agentmenus.archive"), icon: "archive", disabled: archive === "busy", detail: archive === "busy" ? t("agentmenus.archive_busy") : undefined, onSelect: () => {
    const leave = prepareSidebarAgentRemoval(s.machine_id, s.session_id);
    void archiveAgent(s, false, appArchiveDeps);
    leave();
  } }];
}

/** `at`: where a right click opened it (the pointer); without it, beside `anchor`. */
export function AgentRowMenu({ s, anchor, at = { anchor }, onClose, ...o }: { s: Session; anchor: HTMLElement; at?: MenuAt; onClose: () => void; onPin: (s: Session) => void; onRename: (s: Session) => void; onDelete: (s: Session) => void; onDetails: (s: Session) => void; onNavigate?: () => void }) {
  const pinned = useStore((st) => sessionPinChoice(s, st.pins));
  const muted = useStore((st) => isMuted(s, st.mutes));
  const features = useStore((st) => st.features);
  const todos = useStore((st) => st.todos);
  const assistant = useStore((st) => st.assistant);
  const plans = useFeed((f) => f.plans);
  const feeds = useFeed((f) => f.feeds);
  const hasDispatch = Boolean(findDispatchTarget(s, { ...getState(), todos, assistant }, { feeds, plans }));
  // what its rows open are chunks of their own: on their way while the pointer moves to them (#10382)
  useEffect(preloadAgentMenu, []);
  return <Menu anchor={at.anchor ?? null} point={at.point} onClose={onClose} align="right" width={224}
    items={grouped(...agentMenuGroups(s, { pinned, muted, features, hasDispatch, onPin: () => o.onPin(s), onRename: () => o.onRename(s), onDelete: () => o.onDelete(s), onDetails: () => o.onDetails(s), onNavigate: o.onNavigate }))} />;
}

const LazySpaceMenu = lazyOverlay(() => import("./SpaceMenu").then((module) => module.SpaceMenu));
export function SpaceMenu(props: SpaceMenuProps) {
  useEffect(preloadSessionDialogs, []); // its Rename… opens a dialog from a chunk of its own (#10382)
  return <LazySpaceMenu {...props} />;
}

/** "Mark all as seen", asked first: it changes what the other devices show too. */
export function MarkSeenDialog({ list, onClose, onDone }: { list: Session[] | null; onClose: () => void; onDone?: () => void }) {
  const n = list?.length ?? 0;
  return (
    <Dialog
      open={Boolean(list)}
      onClose={onClose}
      title={markAllSeenLabel()}
      width={380}
      footer={
        <>
          <Button tone="quiet" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button
            tone="primary"
            icon="check"
            onClick={() => {
              if (list) markSeen(list);
              onDone?.();
              onClose();
            }}
          >
            {markAllSeenLabel(n)}
          </Button>
        </>
      }
    >
      <p className="text-[13px] leading-relaxed text-ink-2">{t("agentmenus.mark_all_seen_body", { count: n })}</p>
    </Dialog>
  );
}
