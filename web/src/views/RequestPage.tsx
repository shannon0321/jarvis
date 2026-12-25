// A request from a script outside an agent session has a card but no chat.
import { useStore } from "../lib/store";
import { navigate } from "../lib/router";
import { IconButton, Loading } from "../ui/atoms";
import { PageHead } from "../ui/PageHead";
import { AnsweredCard } from "./chat/AnsweredInteractions";
import { InteractionCard } from "./chat/InteractionCardSlot";
import { t } from "../i18n";

export function RequestPage({ id }: { id: string }) {
  const loaded = useStore((s) => s.loaded);
  const request = useStore((s) => s.interactions.find((ix) => ix.id === id));
  const answered = useStore((s) => s.answered[id]);
  return (
    <div className="flex h-full flex-col">
      <PageHead>
        <IconButton icon="chevronLeft" label={t("request-page.back")} onClick={() => navigate({ name: "persona" })} className="max-sm:hidden" />
        <h1 className="min-w-0 flex-1 truncate text-sm font-semibold text-ink">{t("app.title_request")}</h1>
      </PageHead>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto max-w-3xl p-3 sm:p-4">
          {!loaded ? <Loading /> : request ? <InteractionCard key={request.id} ix={request} /> : answered ? <AnsweredCard card={answered} /> : <p role="status" className="text-sm text-ink-2">{t("request-page.ended")}</p>}
        </div>
      </div>
    </div>
  );
}
