// The one row over a page, in the middle, in the right column or on a phone: the way back, named after what lies there, the
// page's name, and what can be done.
import { createContext, useContext, type ComponentProps, type ReactNode } from "react";
import { t } from "../i18n";
import { hanLang } from "../lib/fonts";
import { goBack } from "../lib/back-close";
import { cx } from "./atoms/cx";
import { IconButton } from "./atoms/IconButton";
import { Loading } from "./atoms/Loading";
import { Icon } from "./icons";

/** What the bar of the page it is around says: that page's name, and what it was opened from (`under`, none for Main or where
 *  that stands beside it) with the way there. `start` and `end`: what the shell has in every bar of the middle. On a phone,
 *  where every page has one: `task`, if a task's page lies under it, and where Main is further down, the way `home`. */
export interface Bar { name: string; under?: string; backTask?: string; back?: () => void; start?: ReactNode; end?: ReactNode; phone?: { task?: string; home?: () => void } }
export const PageBar = createContext<Bar | null>(null);
/** The same on a phone, where one page is all there is; null on a wide window. */
export function usePhonePage() {
  const bar = useContext(PageBar);
  return bar?.phone ? bar : null;
}

/** A page of the phone: all of the screen that a keyboard leaves, and nothing seen through it. */
export const PHONE_PAGE = "fixed inset-x-0 top-(--kb-top) flex h-(--kb-h) flex-col overflow-hidden bg-page outline-none";
export const CLEAR_OF_EDGE = "[:root:not([data-kb])_&]:pb-[env(safe-area-inset-bottom)]";

/** The way back. `to`: what a page inside this one leads back to; `onBack`: how, if not as the page itself does. The page's own
 *  name has the room first: this one's is cut, and goes, wrapped out of sight, once three characters do not fit. It has all of the
 *  bar while that name is not in it, and lies over what a title beside it reaches out with (ConversationTitle.tsx). */
export function BackButton({ to, onBack }: { to?: string; onBack?: () => void }) {
  const page = useContext(PageBar), under = to ?? page?.under;
  if (!under) return null;
  return (
    <button type="button" data-page-back aria-label={t("cockpit.back_to_task", { title: under })} onClick={() => (onBack ?? page?.back ?? goBack)()}
      className="relative z-1 -ml-2 flex h-8 max-w-[38%] min-w-8 shrink-[99999] has-[+.opacity-0]:max-w-full flex-wrap items-center gap-x-0.5 overflow-hidden rounded-control pr-1.5 pl-1 text-meta text-ink-3 focus-ring-inset hover:bg-hover hover:text-ink active:bg-hover max-sm:h-11 max-sm:min-w-11 [@media(pointer:coarse)]:h-11">
      <Icon name="chevronLeft" size={18} className="h-8! shrink-0 max-sm:h-11! [@media(pointer:coarse)]:h-11!" /><span lang={hanLang(under)} className="max-w-max min-w-0 grow basis-[3.5em] truncate">{under}</span>
    </button>
  );
}

export function HomeButton() {
  const home = usePhonePage()?.phone?.home;
  // 44 px in a bar of 48 that its column clips: the ring goes inside, as the way back's does
  return home ? <IconButton icon="main" nav label={t("cockpit.back_to_task", { title: t("sidebar.main_chat") })} onClick={home} className="-mr-2 size-11! focus-ring-inset" /> : null;
}

/** The bar alone, for a page that is not there yet, did not come or has no name. */
export const EmptyHead = () => <PageHead className="border-transparent"><span className="flex-1" /></PageHead>;

/** The bar and a centred loader, for a page or conversation that is still loading. */
export function PageLoading() {
  return (
    <div data-page-loading className="flex h-full flex-col">
      <EmptyHead />
      <div className="motion-wait flex min-h-0 flex-1 items-center justify-center px-6"><Loading /></div>
    </div>
  );
}

export function PageHead({ className, children, ...rest }: ComponentProps<"header">) {
  const bar = useContext(PageBar);
  return <header {...rest} className={cx("flex h-12 shrink-0 items-center gap-2 border-b border-line px-3 [&>.flex-1]:basis-auto sm:px-4", className)}>{bar?.start ?? <BackButton />}{children}{bar?.end ?? <HomeButton />}</header>;
}
