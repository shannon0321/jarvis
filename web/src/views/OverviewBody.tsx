// /overview: the extensions' cards (docs: overview_card) and nothing else, in the order the user's kept arrangement
// gives them (lib/overview-cards.ts). ⌘K lists it only while there are cards, and without any it is Main.
import { useEffect, useMemo, useRef } from "react";
import { t } from "../i18n";
import { useExtensionPlacesKnown, useExtensionSlot } from "../lib/extension-slots";
import { arrangeOverview, useOverviewPrefs } from "../lib/overview-cards";
import { navigate } from "../lib/router";
import { useScrollMemory } from "../lib/scroll-memory";
import { Loading } from "../ui/atoms";
import { PageHead } from "../ui/PageHead";
import { OverviewCards } from "./extensions/ExtensionSlots";

export function OverviewBody() {
  const cards = useExtensionSlot("overview_card");
  const known = useExtensionPlacesKnown();
  const prefs = useOverviewPrefs();
  const arranged = useMemo(() => arrangeOverview(cards, prefs), [cards, prefs]);
  const none = known && !cards.length;
  useEffect(() => {
    if (none) navigate({ name: "persona" }, true);
  }, [none]);
  // back from a page opened from a card lands where the reader was (#5133)
  const scroller = useRef<HTMLDivElement>(null);
  useScrollMemory(scroller, "/overview");
  return (
    <div className="flex h-full flex-col">
      <PageHead>
        <h1 className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink">{t("app.title_home")}</h1>
      </PageHead>
      <div ref={scroller} className="min-h-0 flex-1 overflow-y-auto">
        <div className="@container mx-auto max-w-[1920px] px-5 pt-6 pb-16 sm:px-8">
          {cards.length ? <OverviewCards cards={arranged} /> : <Loading />}
        </div>
      </div>
    </div>
  );
}
