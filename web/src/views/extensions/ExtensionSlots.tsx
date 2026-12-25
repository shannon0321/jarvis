// Extension cards on /overview and sections on machine pages.
import { useEffect, useMemo, useRef, useState } from "react";
import { useExtensionSlot } from "../../lib/extension-slots";
import type { UIPlace } from "../../lib/extension-ui-places";
import { halvesPaired, type ArrangedCard, type CardSpan } from "../../lib/overview-cards";
import { href, navigate, onLinkClick } from "../../lib/router";
import { useKnownDefault } from "../../lib/manager-choice";
import { useStore } from "../../lib/store";
import { t } from "../../i18n";
import { cx, EASE, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { pageRoute } from "./ExtensionNavigation";
import { ExtensionPlaceView, nameBesideTitle } from "./ExtensionPlaceView";

/** The cards on /overview (overview_card) in the user's arrangement (lib/overview-cards.ts, views/OverviewBody.tsx): in
 *  their order, a hidden one not drawn (nor asked for), each half a row or the whole row. Half-row cards go two a row
 *  once there are two of them; one alone fills the row, and on a page wide enough for two columns takes one of them. */
export function OverviewCards({ cards }: { cards: readonly ArrangedCard<UIPlace>[] }) {
  const shown = cards.filter((c) => !c.hidden);
  if (!shown.length) return null;
  return (
    <section aria-label={t("extensions-extensionslots.extensions")} data-overview-cards>
      <CardGrid cards={shown} />
    </section>
  );
}

function CardGrid({ cards }: { cards: readonly ArrangedCard<UIPlace>[] }) {
  return (
    // from 60rem of the page a card is never wider than one of two columns unless the user made it a full row: alone at 1920 px it stretched its chart to 1540 px of sparse bars,
    // and to 1300 px at 1680.
    // the cards of a row are one height (the grid's default stretch): each as tall as its own content left a gap under
    // the shorter one in every row, and the rows read as ragged (#11093 tried it, #11109 took it back)
    <div className={cx("grid grid-cols-1 gap-3 @min-[60rem]:grid-cols-2", halvesPaired(cards) && "md:grid-cols-2")}>
      {cards.map((c, i) => (
        <OverviewCard key={c.key} place={c.card} i={i} span={c.span} />
      ))}
    </div>
  );
}

const INTERACTIVE = "a,button,input,select,textarea,label,[role=radio],[role=switch],[tabindex]";

// The most of its view a card that opens a page shows (#11149), in rem so it follows the text size: a stat grid with
// its chart, or a stat grid and three rows. A card is a glance at its extension; one long list made its whole row,
// and the card beside it, twice as tall. What is under the limit fades out over CARD_FADE, and "See all" opens the page.
const CARD_MAX = "max-h-[18.75rem]";
const CARD_FADE = "[mask-image:linear-gradient(to_bottom,black_calc(100%-2.75rem),transparent)]";

/** One card. */
function OverviewCard({ place, i, span = "half" }: { place: UIPlace; i: number; span?: CardSpan }) {
  const [gone, setGone] = useState(false);
  // its entrance plays once: a card a newer arrangement moves is moved in the DOM, which would play it again (and keep
  // the card invisible for its delay), so once played it is dropped; the card looks the same after it either way
  const [entered, setEntered] = useState(false);
  const context = useMemo(() => ({ size: "compact" as const }), []);
  const to = place.opens ? pageRoute(place.extension, place.opens) : null;
  // whose card it is, unless its title already is that name
  const name = nameBesideTitle(place.extension_name, place.title);
  // Cut only when there is a page to read the rest on; whether the view is taller than the limit is measured (its
  // height is the extension's, and changes as it redraws).
  const view = useRef<HTMLDivElement>(null);
  const [cut, setCut] = useState(false);
  const limited = to !== null;
  useEffect(() => {
    const el = view.current;
    if (!el || !limited || typeof ResizeObserver === "undefined") return;
    const check = () => setCut(el.offsetHeight > (el.parentElement?.clientHeight ?? Infinity) + 1);
    const ro = new ResizeObserver(check);
    ro.observe(el);
    check();
    return () => ro.disconnect();
  }, [limited, gone]);
  if (gone) return null;
  // the whole card opens the page; a button, a row or the chart inside it keeps its own click
  const open = (e: React.MouseEvent) => {
    if (!to || (e.target as HTMLElement).closest(INTERACTIVE)) return;
    if (window.getSelection()?.toString()) return;
    navigate(to);
  };
  // its own head: the title (a link to the page it opens) and the extension's name
  const head = (
    <div className="flex min-w-0 items-center gap-2 px-4 pt-3 pb-0.5">
      {to ? (
        <a href={href(to)} onClick={(e) => onLinkClick(e, to)} className="flex min-w-0 flex-1 items-center gap-1 outline-none focus-visible:underline">
          <span className="truncate text-[13px] font-medium text-ink">{place.title}</span>
          <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
        </a>
      ) : (
        <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-ink">{place.title}</span>
      )}
      {/* its last view is on screen while it is drawn again (KeptView): a quiet mark, only once that takes a moment */}
      <span aria-hidden data-card-updating className="hidden shrink-0 group-has-[[data-kept-view]]/card:inline-flex" style={{ animation: `fade-in 200ms ${EASE} 600ms both` }}>
        <Spinner size={10} />
      </span>
      {name && <span data-extension-name className="max-w-[45%] shrink-0 truncate text-[11px] text-ink-3">{name}</span>}
    </div>
  );
  return (
    <div
      data-extension-card={`${place.extension}/${place.id}`}
      onClick={open}
      className={cx(
        "group/card flex min-w-0 flex-col rounded-card bg-surface pb-1.5 shadow-card",
        span === "full" && "col-span-full",
        to && "cursor-pointer transition-colors hover:bg-inset",
      )}
      style={entered ? undefined : { animation: `fade-up 420ms ${EASE} ${Math.min(i, 6) * 50}ms both` }}
      onAnimationEnd={(e) => e.target === e.currentTarget && setEntered(true)}
    >
      {head}
      {/* `remember`: a card drawn before is there at once, as tall as it was, while its extension draws it again (#11091) */}
      <div data-card-view data-cut={limited && cut ? true : undefined} className={cx(limited && `${CARD_MAX} overflow-hidden`, limited && cut && CARD_FADE)}>
        <div ref={view} className="flex flex-col">
          <ExtensionPlaceView extension={place.extension} ui={place.id} context={context} compact remember onMissing={() => setGone(true)} />
        </div>
      </div>
      {limited && cut && to && (
        // at the card's foot, also when its row neighbour makes the card taller than its own view
        <a data-card-see-all href={href(to)} onClick={(e) => onLinkClick(e, to)} className="mt-auto flex items-center gap-1 px-4 pt-1.5 pb-1 text-label text-ink-3 outline-none hover:text-ink-2 focus-visible:underline">
          {t("extensions-extensionslots.card_see_all")}
          <Icon name="chevronRight" size={11} className="shrink-0" />
        </a>
      )}
    </div>
  );
}

/** The extensions' sections on a machine's page (machine_section), after its own; the extension is told which machine.
 *  A computer of another manager than the default gets that manager's extensions' sections, asked with its name */
export function MachineExtensionSections({ mid, heading }: { mid: string; heading: (title: string, right?: React.ReactNode) => React.ReactNode }) {
  const manager = useStore((s) => s.machines.find((m) => m.id === mid)?.manager);
  const known = useKnownDefault();
  const sections = useExtensionSlot("machine_section", manager);
  // whether the computer is another manager's goes by the roster's default: nothing is drawn before it is known
  if (manager && !known) return null;
  return (
    <>
      {sections.map((s) => (
        <MachineSection key={`${manager ?? ""}/${s.extension}/${s.id}`} place={s} mid={mid} manager={manager} heading={heading} />
      ))}
    </>
  );
}

function MachineSection({ place, mid, manager, heading }: { place: UIPlace; mid: string; manager?: string; heading: (title: string, right?: React.ReactNode) => React.ReactNode }) {
  const [gone, setGone] = useState(false);
  const context = useMemo(() => ({ machine: mid }), [mid]);
  const name = nameBesideTitle(place.extension_name, place.title);
  if (gone) return null;
  return (
    <section data-extension-section={`${place.extension}/${place.id}`}>
      {heading(
        place.title,
        name && (
          <span data-extension-name className="flex min-w-0 items-center gap-1 text-[11.5px] text-ink-3">
            <Icon name="extension" size={11} className="shrink-0" />
            <span className="truncate">{name}</span>
          </span>
        ),
      )}
      <ExtensionPlaceView extension={place.extension} ui={place.id} context={context} manager={manager} bare title={place.title} pages="open" onMissing={() => setGone(true)} />
    </section>
  );
}
