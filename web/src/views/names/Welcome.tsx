// The welcome page (/welcome): the two names before anything else, the same form as in Settings. It opens by itself once, when no name was
// ever chosen or the assistant has none (lib/owner.ts useWelcome), and names no product.
import { useEffect } from "react";
import { goHome } from "../../lib/handoff";
import { navigate } from "../../lib/router";
import { refreshAssistant, useStore } from "../../lib/store";
import { Button, Loading } from "../../ui/atoms";
import { ListError } from "../../ui/ListError";
import { PageHead } from "../../ui/PageHead";
import { t } from "../../i18n";
import { Group } from "../settings/SettingsParts";
import { AsSeen } from "./AsSeen";
import { Failures, NamesForm } from "./NamesForm";
import { useNames } from "./use-names";

const toMain = () => { if (!goHome()) navigate({ name: "persona" }); };

export function Welcome() {
  const names = useNames();
  const error = useStore((s) => s.assistantError);
  // a manager from before names has no page like this one
  const none = names.answered && !names.ready;
  useEffect(() => {
    if (none) navigate({ name: "persona" }, true);
  }, [none]);
  const start = async () => {
    if (names.complete && await names.save({ first: true })) toMain();
  };
  return (
    <div data-names="welcome" className="flex h-full flex-col">
      <PageHead><span className="flex-1" /></PageHead>
      <div className="min-h-0 flex-1 overflow-y-auto">
        {!names.ready ? error ? <ListError text={t("names.failed_read", { error })} onRetry={() => void refreshAssistant().catch(() => {})} /> : <div className="motion-wait flex h-full items-center justify-center px-6"><Loading /></div> : (
          <div className="mx-auto flex max-w-[720px] flex-col px-5 pt-6 pb-10">
            <h1 className="text-title font-semibold tracking-tight text-ink">{t("names.welcome")}</h1>
            <p className="mt-1 mb-5 text-reading text-ink-2">{t("names.intro")}</p>
            <Group><NamesForm names={names} onEnter={start} /></Group>
            {names.retryRoster && <ListError text={t("names.assistant_read_failed")} onRetry={names.retryRoster} />}
            <Group title={t("names.preview_title_welcome")}><AsSeen names={names} /></Group>
            <div className="mt-1 flex flex-wrap items-center justify-end gap-3">
              <span className="mr-auto text-label text-ink-3">{t("names.later")}</span>
              <Failures names={names} />
              <Button tone="primary" testId="welcome-start" disabled={!names.complete} busy={names.busy} onClick={start}>
                <span className="max-w-[min(16rem,60vw)] truncate">{names.kept.assistant ? t("names.start_with", { assistant: names.kept.assistant }) : t("names.start")}</span>
              </Button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
