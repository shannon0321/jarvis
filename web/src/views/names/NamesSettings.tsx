// Settings › You and your assistant › Names: the form, one Save that comes once something changed, and the two lines a colleague reads.
import { refreshAssistant, useStore } from "../../lib/store";
import { Button, Collapse, Loading, toast } from "../../ui/atoms";
import { ListError } from "../../ui/ListError";
import { t } from "../../i18n";
import { Group } from "../settings/SettingsParts";
import { AsSeen } from "./AsSeen";
import { Failures, NamesForm } from "./NamesForm";
import { useNames } from "./use-names";

export function NamesSettings() {
  const names = useNames();
  const error = useStore((s) => s.assistantError);
  if (!names.ready) return error ? <ListError text={t("names.failed_read", { error })} onRetry={() => void refreshAssistant().catch(() => {})} /> : <Loading />;
  const submit = async () => {
    if (names.canSave && await names.save()) toast(t("names.saved"), "ok");
  };
  return (
    <div data-names="settings">
      <Group title={t("settings-nav.group_yours")}>
        <div>
          <NamesForm names={names} onEnter={submit} team />
          <Collapse open={names.dirty || names.failures.length > 0}>
            <div className="flex items-center justify-end gap-3 border-t border-line px-4 py-2.5">
              <Failures names={names} />
              <Button size="sm" tone="primary" testId="names-save" disabled={!names.canSave} busy={names.busy} onClick={submit}>{t("common.save")}</Button>
            </div>
          </Collapse>
        </div>
      </Group>
      <Group title={t("names.preview_title")} footer={t("names.preview_note")}><AsSeen names={names} /></Group>
    </div>
  );
}
