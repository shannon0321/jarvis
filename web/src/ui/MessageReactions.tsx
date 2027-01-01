import { useCallback, useState, type ReactNode } from "react";
import { formatList, t } from "../i18n";
import type { MessageReactions } from "../lib/reactions";
import { cx } from "./atoms";
import { Icon } from "./icons";
import { lazyOverlay } from "./LazyOverlay";

const Picker = lazyOverlay(() => import("./ReactionPicker").then((m) => m.ReactionPicker));

/** One picker per message, opened by the button or by its context menu. */
export function useReactionPicker(value: MessageReactions | undefined, button?: { className: string; size: number }) {
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const close = useCallback(() => setAnchor(null), []);
  const label = t("chat-messageactions.react");
  return {
    open: setAnchor,
    trigger: value && <button type="button" aria-label={label} title={label} aria-expanded={!!anchor} aria-haspopup="dialog" data-react
      onClick={(e) => setAnchor(anchor ? null : e.currentTarget)}
      className={button?.className ?? cx("touch-hit flex size-6 shrink-0 items-center justify-center rounded-chip text-ink-3 transition-[background-color,color,opacity] duration-(--dur-touch) hover:bg-hover-2 hover:text-ink",
        anchor ? "bg-hover-2 text-ink" : "[@media(hover:hover)]:opacity-0 group-hover/msg:opacity-100 focus-visible:opacity-100")}>
      <Icon name="react" size={button?.size ?? 15} />
    </button>,
    picker: value && anchor && <Picker anchor={anchor} value={value} onClose={close} />,
  };
}

export function ReactionPills({ value, right, children }: { value: MessageReactions; right: boolean; children?: ReactNode }) {
  const { reactions, mine, toggle, room } = value;
  if (!reactions.length) return null;
  return (
    <div className={cx("flex max-w-full flex-wrap gap-1.5", right && "justify-end", !room && "mt-1.5")}>
      {reactions.map(({ emoji, actors }) => {
        const active = mine(emoji);
        const names = formatList(actors.map((actor) => room ? room.people.find((p) => p.side === actor)?.name ?? "" : t("chat-messageactions.me")).filter(Boolean));
        return (
          <button key={emoji} type="button" title={names} aria-label={`${emoji} ${actors.length} · ${names}`} aria-pressed={active}
            data-reaction={emoji} disabled={room && room.state !== "open"} onClick={() => toggle(emoji)}
            className={cx("touch-hit motion-arrive flex h-6 min-w-11 items-center justify-center gap-1 rounded-full border px-2 text-label tabular-nums transition-[background-color,scale] duration-(--dur-touch) motion-safe:enabled:active:scale-95",
              active ? "border-accent/50 bg-accent-tint font-semibold text-accent-ink" : "border-line bg-surface text-ink-2 enabled:hover:bg-hover-2")}>
            <span className="font-emoji text-meta leading-none">{emoji}</span>{actors.length}
          </button>
        );
      })}
      {children && <span className="pointer-coarse:ml-2">{children}</span>}
    </div>
  );
}
