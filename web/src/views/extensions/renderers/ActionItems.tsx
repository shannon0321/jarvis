import { useEffect, useRef, type ReactNode } from "react";
import { t } from "../../../i18n";
import { initials } from "../../../lib/extension-ui-appearance";
import { numberProblem } from "../../../lib/extension-ui-forms";
import type { UIAction, UIItem, UIMore } from "../../../lib/extension-ui-model";
import { isHttps } from "../../../lib/extension-ui-read";
import { colorOf, hue, hueTint } from "../../../lib/extension-ui-v6";
import { openLink } from "../../../lib/links";
import { useLinkManager } from "../../../lib/manager-choice";
import { Button, cx, Spinner } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { Rolling } from "../../../ui/Rolling";
import { SegmentedTrack } from "../../../ui/Segmented";
import { Switch } from "../../settings/SettingsParts";
import { Badge, DateInput, glyphOf, MultiChoice, MultilineInput, SliderLine, Sparkline, TrailingControl, useImage, useRowMenu, type V6Handlers } from "../ViewBody6";
import { inputClass, ROW_ICON, type SectionProps, type ViewHandlers } from "./shared";

/**
 * "Load more" at a section's end: asked for once when it scrolls into view (the extension answers with the longer view), or
 * when pressed. The line is a new one each time the view changes, so the next page is asked for when it shows again.
 */
export function MoreLine({ more, busy, onMore, onObserveMore, divided, preserveObserver = false }: { more: UIMore; busy: string; onMore: (m: UIMore) => void; onObserveMore?: (m: UIMore) => boolean; divided: boolean; preserveObserver?: boolean }) {
  const ref = useRef<HTMLButtonElement>(null);
  const asked = useRef(false);
  const latestOnMore = useRef<(m: UIMore) => boolean | void>(onObserveMore ?? onMore);
  latestOnMore.current = onObserveMore ?? onMore;
  const observerCallback = preserveObserver ? undefined : onMore;
  const pending = busy === more.action.id;
  useEffect(() => {
    asked.current = false; // a new view: its "Load more" may ask once
    const el = ref.current;
    if (!el || typeof IntersectionObserver === "undefined") return;
    const io = new IntersectionObserver((entries) => {
      if (preserveObserver && busy) return;
      if (entries.some((e) => e.isIntersecting) && !asked.current) {
        const accepted = latestOnMore.current(more);
        asked.current = !preserveObserver || accepted !== false;
      }
    }, { rootMargin: "120px" });
    io.observe(el);
    return () => io.disconnect();
    // Stream handlers are version-bound; rebinding alone must not replay an unchanged callback.
  }, [more, observerCallback, preserveObserver ? !!busy : undefined]);
  return (
    <button
      ref={ref}
      type="button"
      disabled={!!busy}
      onClick={() => onMore(more)}
      className={cx("flex w-full items-center justify-center gap-2 px-4 py-2.5 text-[12.5px] whitespace-nowrap text-accent-ink transition-colors enabled:hover:bg-hover disabled:text-ink-3", divided && "border-t border-line")}
    >
      {pending && <Spinner />}
      <span className="truncate">{pending ? t("extensions-viewbody.loading") : more.title || t("extensions-viewbody.load_more")}</span>
    </button>
  );
}

export function ItemButton(props: { item: UIItem; dense?: boolean; busy: string; onPress: SectionProps["onPress"]; canPress?: ViewHandlers["canPress"]; chosen?: string; nodeHandlers?: ViewHandlers["nodeHandlers"] }) {
  const scoped = props.item.key ? props.nodeHandlers?.(props.item.key) : undefined;
  return <NativeItemButton {...props} {...scoped} />;
}

function NativeItemButton({ item, dense, busy, onPress, canPress, chosen }: { item: UIItem; dense?: boolean; busy: string; onPress: SectionProps["onPress"]; canPress?: ViewHandlers["canPress"]; chosen?: string }) {
  if (!item.action) return null;
  const destructive = item.role === "destructive";
  const picked = !!chosen && chosen === item.action.id;
  return (
    <Button
      size={dense ? "sm" : undefined}
      tone={item.action.submit ? "primary" : "secondary"}
      busy={busy === item.action.id}
      icon={picked ? "check" : undefined}
      disabled={(!!busy && busy !== item.action.id) || (canPress ? !canPress(item.action) : false)}
      onClick={() => onPress(item.action!, destructive)}
      title={item.title}
      className={cx("max-w-full min-w-0", destructive && "text-red")}
    >
      {/* one line: a title too long for the card is cut short, never wider than it */}
      <span className="truncate">{item.title}</span>
    </Button>
  );
}

/** segmented: one of a few, acting as soon as it is chosen (the choice shows at once, the view follows). */
export function Segmented({ item, value, busy, pending, onChoose }: { item: UIItem; value: string; busy: boolean; pending: boolean; onChoose: (v: string) => void }) {
  const choices = item.choices ?? [];
  return (
    <div className="flex items-center gap-2 px-4 py-2.5">
      <SegmentedTrack role="radiogroup" label={item.label || item.name || ""} className="flex max-w-full items-center gap-0.5 overflow-x-auto rounded-control p-0.5 focus-ring-inset" thumbClassName="rounded-chip">
        {choices.map((c) => {
          const on = c.value === value;
          return (
            <button
              key={c.value}
              type="button"
              role="radio"
              aria-checked={on}
              data-selected={on}
              disabled={busy && !on}
              onClick={() => !on && onChoose(c.value)}
              className={cx(
                "relative z-[1] flex h-7 shrink-0 items-center whitespace-nowrap rounded-chip px-2.5 text-[12px] leading-tight transition-colors duration-150 disabled:opacity-60",
                on ? "font-medium text-ink" : "text-ink-3 hover:text-ink-2",
              )}
            >
              {c.title || c.value}
            </button>
          );
        })}
      </SegmentedTrack>
      {pending && <Spinner />}
    </div>
  );
}

export function Field({ item: it, dense, value, locked, onChange }: { item: UIItem; dense?: boolean; value: string; locked?: boolean; onChange: (v: string) => void }) {
  const id = `extension-ui-${it.name}`;
  const pad = dense ? "px-3 py-2" : "px-4 py-2.5";
  if (it.kind === "toggle")
    return (
      <div className={pad}>
        <div className="flex items-center gap-3">
          <span className="min-w-0 flex-1 truncate text-[13px] text-ink">{it.label}</span>
          <Switch on={value === "true"} disabled={locked} onChange={(on) => onChange(on ? "true" : "false")} label={it.label || it.name || ""} />
        </div>
        {it.detail && <p className="mt-1 text-[11.5px] leading-relaxed text-ink-3">{it.detail}</p>}
      </div>
    );
  const problem = it.kind === "number" ? numberProblem(value) : "";
  let control: ReactNode;
  // UI version 6
  if (it.kind === "date" || it.kind === "time" || it.kind === "datetime") control = <DateInput id={id} item={it} value={value} locked={locked} onChange={onChange} />;
  else if (it.kind === "multiline") control = <MultilineInput id={id} item={it} value={value} locked={locked} onChange={onChange} />;
  else if (it.kind === "multichoice") control = <MultiChoice id={id} item={it} value={value} locked={locked} onChange={onChange} />;
  else if (it.kind === "choice") {
    const choices = it.choices ?? [];
    control =
      choices.length <= 4 ? (
        <div id={id} role="radiogroup" aria-label={it.label} className="flex flex-wrap gap-1.5">
          {choices.map((c) => {
            const on = value === c.value;
            return (
              <button
                key={c.value}
                type="button"
                role="radio"
                aria-checked={on}
                disabled={locked}
                onClick={() => onChange(c.value)}
                className={cx(
                  "flex h-7 items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 text-[12px] transition-[background-color,box-shadow,color] duration-150 disabled:opacity-60",
                  on ? "bg-accent-tint font-medium text-accent-ink shadow-[inset_0_0_0_1px_var(--accent)]" : "text-ink-2 shadow-hairline hover:bg-hover",
                )}
              >
                {on && <Icon name="check" size={12} />}
                {c.title || c.value}
              </button>
            );
          })}
        </div>
      ) : (
        <select id={id} value={value} disabled={locked} onChange={(e) => onChange(e.target.value)} className={cx(inputClass, "max-w-[320px]")}>
          {choices.map((c) => (
            <option key={c.value} value={c.value}>
              {c.title || c.value}
            </option>
          ))}
        </select>
      );
  } else {
    control = (
      <input
        id={id}
        type={it.kind === "secret" ? "password" : "text"}
        inputMode={it.kind === "number" ? "decimal" : undefined}
        value={value}
        disabled={locked}
        onChange={(e) => onChange(e.target.value)}
        placeholder={it.placeholder}
        spellCheck={false}
        autoComplete={it.kind === "secret" ? "new-password" : "off"}
        autoCapitalize="off"
        className={cx(inputClass, it.kind === "number" && "max-w-[200px] font-mono", it.kind === "secret" && "font-mono", problem && "shadow-[inset_0_0_0_1px_var(--red)]")}
      />
    );
  }
  return (
    <div className={pad}>
      <label htmlFor={id} className="mb-1 block text-label font-medium text-ink-2">
        {it.label}
      </label>
      {control}
      {it.detail && <p className="mt-1 text-[11.5px] leading-relaxed text-ink-3">{it.detail}</p>}
      {problem && (
        <p role="alert" className="mt-1 text-[11.5px] text-red">
          {problem}
        </p>
      )}
    </div>
  );
}

/** What leads a row: its icon (UI version 6: in its color), a picture (its initials until it loads, or when it does not), or a thumbnail. */
function RowLead({ item, dense, onImageFailed }: { item: UIItem; dense?: boolean; onImageFailed?: () => void }) {
  // UI version 6: an https url, or the hub's path for the extension's own picture (ref)
  const thumb = useImage(item.thumbnail, onImageFailed);
  const avatar = useImage(item.avatar, onImageFailed);
  if (item.thumbnail) {
    const wide = item.thumbnail.aspect === "wide";
    return (
      <span className={cx("flex shrink-0 items-center justify-center overflow-hidden rounded-[8px] bg-inset shadow-hairline", wide ? "h-9 w-16" : "size-10")}>
        {thumb.url ? <img src={thumb.url} alt="" referrerPolicy="no-referrer" loading="lazy" onError={thumb.onError} className="size-full object-cover" /> : <Icon name="image" size={14} className="text-ink-3" />}
      </span>
    );
  }
  if (item.avatar) {
    return (
      <span className="flex size-8 shrink-0 items-center justify-center overflow-hidden rounded-full bg-accent-tint text-[12px] font-medium text-accent-ink">
        {avatar.url ? <img src={avatar.url} alt="" referrerPolicy="no-referrer" loading="lazy" onError={avatar.onError} className="size-full object-cover" /> : initials(item.avatar.text, item.title)}
      </span>
    );
  }
  const glyph = glyphOf(item.icon, ROW_ICON);
  if (!glyph) return null;
  const colored = !!colorOf(item.icon_color);
  return (
    <span
      className={cx("flex shrink-0 items-center justify-center", dense ? "size-6 rounded-chip" : "size-7 rounded-[8px]", colored ? "" : dense ? "bg-field text-ink-2" : "bg-inset text-ink-2 shadow-hairline")}
      style={colored ? { background: hueTint(item.icon_color), color: hue(item.icon_color) } : undefined}
    >
      <Icon name={glyph} size={dense ? 13 : 14} />
    </span>
  );
}

/** A slider row's value as shown (the user's while it is on its way). */
function sliderText(c: NonNullable<UIItem["control"]>, h: V6Handlers): string {
  const v = Number(h.controls?.[c.name] ?? c.value ?? c.min ?? 0);
  return c.display && v === c.value ? c.display : `${v}${c.unit ? ` ${c.unit}` : ""}`;
}

/**
 * A row: what leads it, its title and subtitle, its value (UI version 6: with a spark), its badge; pressing it does its
 * action. UI version 6: a switch or a stepper at its end (a slider on a line under it), and its extra actions in a
 * menu (right click, a long press, the … button). The control and the … sit beside the row's button, never in it.
 */
export function Row({ item: it, dense, busy, onPress, pressable, chosen, h }: { item: UIItem; dense?: boolean; busy: string; onPress: ViewHandlers["onPress"]; pressable: (a: UIAction) => boolean; chosen?: string; h: V6Handlers }) {
  const menu = useRowMenu(it.actions, ROW_ICON, onPress, !busy);
  const c = it.control;
  const slider = c?.kind === "slider";
  const pl = dense ? "py-1.5 pl-3" : "py-2.5 pl-4";
  const prEnd = dense ? "pr-3" : "pr-4";
  const body = (
    <>
      <RowLead item={it} dense={dense} onImageFailed={h.onImageFailed} />
      <div className="min-w-0 flex-1">
        <div className="truncate text-[13px] text-ink">{it.title}</div>
        {it.subtitle && <div className="mt-0.5 truncate text-[11.5px] text-ink-3">{it.subtitle}</div>}
      </div>
      {it.spark && <Sparkline spark={it.spark} />}
      {it.value && !slider && <span className="shrink-0 truncate text-[12.5px] text-ink-2 tabular-nums"><Rolling value={it.value} /></span>}
      {/* a slider's row says the value it is at, as the thumb moves */}
      {slider && <span className="shrink-0 truncate text-[12.5px] text-ink-2 tabular-nums">{sliderText(c, h)}</span>}
      {it.badge?.text && <Badge badge={it.badge} />}
      {it.action && (busy === it.action.id ? <Spinner /> : <Icon name={chosen === it.action.id ? "check" : "chevronRight"} size={12} className={cx("shrink-0", chosen === it.action.id ? "text-accent" : "text-ink-3")} />)}
    </>
  );
  const line = it.action ? (
    <button
      type="button"
      disabled={!!busy || !pressable(it.action)}
      aria-pressed={chosen ? chosen === it.action.id : undefined}
      onClick={() => onPress(it.action!)}
      className={cx("flex min-w-0 flex-1 w-full items-center gap-2.5 text-left whitespace-nowrap focus-ring-inset transition-colors enabled:hover:bg-hover", pl, chosen === it.action.id && "bg-accent-tint", c && !slider ? "pr-2" : menu.button ? "pr-1" : prEnd)}
    >
      {body}
    </button>
  ) : (
    <div className={cx("flex min-w-0 flex-1 items-center gap-2.5 whitespace-nowrap", pl, c && !slider ? "pr-2" : menu.button ? "pr-1" : prEnd)}>{body}</div>
  );
  if (!c && !menu.button) return line;
  return (
    <div {...menu.props} className="group/row">
      <div className="flex items-center">
        {line}
        {c && !slider && (
          <span className={cx("flex shrink-0 items-center", menu.button ? "pr-1" : "pr-4")}>
            <TrailingControl control={c} label={it.title || c.name} h={h} />
          </span>
        )}
        {menu.button && <span className="flex shrink-0 items-center pr-3">{menu.button}</span>}
      </div>
      {slider && <SliderLine control={c} label={it.title || c.name} h={h} />}
      {menu.menu}
    </div>
  );
}

export function LinkItem({ item: it, padX, padY }: { item: UIItem; padX: string; padY: string }) {
  const manager = useLinkManager();
  if (!isHttps(it.url)) return null;
  const host = new URL(it.url!).host;
  return (
    <a
      href={it.url}
      target="_blank"
      rel="noreferrer noopener"
      onClick={(e) => {
        if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey) return;
        e.preventDefault();
        openLink(it.url!, it.title, manager);
      }}
      className={cx("flex items-center gap-3 whitespace-nowrap transition-colors hover:bg-hover", padX, padY)}
    >
      <span className="min-w-0 flex-1 truncate text-[13px] text-accent-ink">{it.title || host}</span>
      <span className="min-w-0 shrink truncate text-[12px] text-ink-3">{host}</span>
      <Icon name="external" size={12} className="shrink-0 text-ink-3" />
    </a>
  );
}

/** empty: nothing here yet, in the web's empty-state look, with a button to do something about it. */
export function Empty({ item, compact, busy, onPress }: { item: UIItem; compact?: boolean; busy: string; onPress: ViewHandlers["onPress"] }) {
  const glyph = glyphOf(item.icon, ROW_ICON);
  // UI version 6: the icon in its color
  const tinted = colorOf(item.icon_color) ? { background: hueTint(item.icon_color), color: hue(item.icon_color) } : undefined;
  return (
    <div className={cx("flex flex-col items-center gap-2 px-6 text-center", compact ? "py-4" : "py-8")}>
      <span className={cx("flex size-9 items-center justify-center rounded-[10px]", tinted ? "" : "bg-inset text-ink-3 shadow-hairline")} style={tinted}>
        <Icon name={glyph ?? "extension"} size={16} />
      </span>
      <p className="text-[13px] font-medium text-ink">{item.title}</p>
      {item.detail && <p className="max-w-[420px] text-[12px] leading-relaxed break-words text-ink-3">{item.detail}</p>}
      {item.button && (
        <Button tone="secondary" busy={busy === item.button.action.id} disabled={!!busy && busy !== item.button.action.id} onClick={() => onPress(item.button!.action)} className="mt-1">
          {item.button.title}
        </Button>
      )}
    </div>
  );
}
