import { t } from "../../i18n";
import { pickerIcon } from "../../lib/header-mode";
import { setRoomPermission } from "../../lib/room-talk";
import { BYPASS_MODE, modeTitle, switchableModes } from "../../lib/session-actions";
import { getSession, useStore } from "../../lib/store";
import type { RoomRow } from "../../lib/types";
import { Menu, useMenu, type MenuItem } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { NO_HOVER, useMedia } from "../../ui/media-query";

/** The room owns the choice even before its assistant starts. Only the local owner's page sees it. */
export function RoomPermission({ room, inherited }: { room: RoomRow; inherited: string }) {
  const menu = useMenu();
  const touch = useMedia(NO_HOVER);
  const enabled = useStore((s) => s.features.includes("room_permission_mode_v1"));
  const session = room.session;
  const supported = useStore(() => session && getSession(session.machine_id, session.session_id)?.capabilities?.harness?.supported_permission_modes);
  if (!enabled) return null;
  const assistant = room.people[0].assistant;
  const mode = room.permission_mode || inherited;
  const label = t("rooms.permission_label", { assistant, mode: modeTitle(mode) });
  const choice = (id: string, title: string, detail: string): MenuItem => ({
    key: id || "inherit", label: title, icon: id ? pickerIcon(id) : "gear",
    checked: (room.permission_mode || "") === id, radio: true, inline: true,
    ...(!id ? { hint: detail } : touch ? { detail } : { tip: detail }),
    ...((id || inherited) === BYPASS_MODE && mode !== BYPASS_MODE && {
      confirm: t("chat-sessiondialogs.bypass_confirm"), confirmDetail: t("rooms.permission_full_warning", { assistant }),
    }),
    onSelect: () => setRoomPermission(room.id, id),
  });
  return (
    <>
      <button type="button" data-room-permission={mode} title={label} aria-label={label}
        aria-haspopup="menu" aria-expanded={Boolean(menu.anchor)} onClick={menu.open}
        className="touch-hit flex h-7 shrink-0 items-center gap-1.5 rounded-control px-2 text-label font-medium text-ink-2 hover:bg-hover hover:text-ink aria-expanded:bg-hover pointer-coarse:min-w-11 pointer-coarse:justify-center">
        <Icon name={pickerIcon(mode)} size={16} />
        <span className="hidden sm:inline">{modeTitle(mode)}</span>
      </button>
      {menu.anchor && <Menu anchor={menu.anchor} onClose={menu.close} header={t("rooms.permission_header", { assistant })} headerAsWritten align="right" width={328} items={[
        choice("", t("rooms.permission_inherit"), modeTitle(inherited)),
        ...switchableModes(true).filter((m) => !supported?.length || supported.includes(m.id)).map((m) => choice(m.id, m.title, m.detail)),
      ]} />}
    </>
  );
}
