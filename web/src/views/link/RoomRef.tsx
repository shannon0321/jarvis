import { clickLink, linkHref } from "../../lib/links";
import { Icon } from "../../ui/icons";

/** The same link in the composer's attachment tray and beside the sent message. */
export function RoomRef({ url, title }: { url: string; title?: string }) {
  return (
    <a href={linkHref(url)} onClick={(e) => clickLink(e, url)} title={title}
      className="touch-hit flex max-w-full min-w-0 items-center gap-1.5 rounded-control py-1 text-label font-medium text-accent-ink focus-ring-inset hover:bg-hover-2">
      <Icon name="users" size={14} className="shrink-0 text-ink-3" />
      <span className="min-w-0 truncate">{title}</span>
      <Icon name="chevronRight" size={11} className="shrink-0 text-ink-3" />
    </a>
  );
}
