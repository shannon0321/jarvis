import { t } from "../../i18n";
import { Button } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";
import { sensitiveReasonLabel } from "./file-browser-labels";
import type { useMachineFileEntryAction } from "./use-machine-file-entry-action";

export function FileBrowserEntryAction({
  dialog: { form, setForm, busy, sensitive, submit, close },
}: { dialog: ReturnType<typeof useMachineFileEntryAction>["dialog"] }) {
  if (!form) return null;

  if (form.kind === "create") {
    return (
      <div className="mt-3 flex flex-col gap-2 rounded-control bg-field p-3 text-xs" data-testid="create-entry-panel">
        <div className="font-semibold text-ink">
          {form.createKind === "file" ? t("machines-files.create_file_title") : t("machines-files.create_folder_title")}
        </div>
        <input
          type="text"
          disabled={busy}
          value={form.name}
          onChange={(e) => setForm({ ...form, name: e.target.value, acknowledged: false, serverReason: undefined })}
          placeholder={t("machines-files.create_name_placeholder")}
          aria-label={t("machines-files.create_name_placeholder")}
          data-testid="create-name-input"
          className="h-8 rounded-control bg-inset px-2.5 font-mono text-xs text-ink shadow-hairline outline-none placeholder:text-ink-3"
        />
        {form.createKind === "file" && (
          <textarea
            disabled={busy}
            value={form.text}
            onChange={(e) => setForm({ ...form, text: e.target.value })}
            placeholder={t("machines-files.create_text_placeholder")}
            data-testid="create-text-input"
            className="rounded-control bg-inset p-3 font-mono text-xs text-ink shadow-hairline outline-none placeholder:text-ink-3"
            style={{ minHeight: "5rem" }}
          />
        )}
        {sensitive.sensitive && (
          <Notice
            tone="attention"
            compact
            icon={<Icon name="lock" size={12} />}
            message={
              <label className="flex items-start gap-2">
                <input
                  type="checkbox"
                  disabled={busy}
                  checked={form.acknowledged}
                  onChange={(e) => setForm({ ...form, acknowledged: e.target.checked })}
                  data-testid="create-sensitive-checkbox"
                />
                <span>{t("machines-files.sensitive_confirm_checkbox", { reason: sensitiveReasonLabel(sensitive.reason) })}</span>
              </label>
            }
          />
        )}
        <div className="flex flex-wrap items-center gap-2">
          <Button
            tone="primary"
            disabled={busy || !form.name.trim() || (sensitive.sensitive && !form.acknowledged)}
            onClick={() => void submit()}
          >
            {t("machines-files.create_submit")}
          </Button>
          <Button tone="secondary" disabled={busy} onClick={close}>
            {t("machines-files.cancel")}
          </Button>
        </div>
      </div>
    );
  }

  if (form.kind === "rename") {
    return (
      <div className="mt-3 flex flex-col gap-2 rounded-control bg-field p-3 text-xs" data-testid="rename-entry-panel">
        <div className="font-semibold text-ink">
          {t("machines-files.rename_title", { name: form.target.name })}
        </div>
        <p className="text-ink-3">{t("machines-files.rename_hint")}</p>
        <input
          type="text"
          disabled={busy}
          value={form.destination}
          onChange={(e) => setForm({ ...form, destination: e.target.value, acknowledged: false })}
          placeholder={t("machines-files.rename_dest_placeholder")}
          aria-label={t("machines-files.rename_dest_placeholder")}
          data-testid="rename-dest-input"
          className="h-8 rounded-control bg-inset px-2.5 font-mono text-xs text-ink shadow-hairline outline-none placeholder:text-ink-3"
        />
        {sensitive.sensitive && (
          <Notice
            tone="attention"
            compact
            icon={<Icon name="lock" size={12} />}
            message={
              <label className="flex items-start gap-2">
                <input
                  type="checkbox"
                  disabled={busy}
                  checked={form.acknowledged}
                  onChange={(e) => setForm({ ...form, acknowledged: e.target.checked })}
                  data-testid="rename-sensitive-checkbox"
                />
                <span>{t("machines-files.sensitive_confirm_checkbox", { reason: sensitiveReasonLabel(sensitive.reason) })}</span>
              </label>
            }
          />
        )}
        <div className="flex flex-wrap items-center gap-2">
          <Button
            tone="primary"
            disabled={busy || !form.destination.trim() || (sensitive.sensitive && !form.acknowledged)}
            onClick={() => void submit()}
          >
            {t("machines-files.rename_submit")}
          </Button>
          <Button tone="secondary" disabled={busy} onClick={close}>
            {t("machines-files.cancel")}
          </Button>
        </div>
      </div>
    );
  }

  return (
      <div className="mt-3 flex flex-col gap-2 rounded-control bg-field p-3 text-xs text-ink" data-testid="delete-entry-panel">
        <div className="flex items-center gap-2 font-semibold text-red">
          <Icon name="warning" size={14} className="shrink-0" />
          <span>{t("machines-files.delete_title", { name: form.target.name })}</span>
        </div>
        <p className="font-mono text-ink-2">{t("machines-files.delete_body", { path: form.target.path })}</p>
        {form.target.kind === "dir" && <p className="text-ink-2">{t("machines-files.delete_dir_note")}</p>}
        {form.target.symlink && <p className="text-ink-2">{t("machines-files.delete_symlink_note")}</p>}
        {form.target.sensitive && (
          <>
            <Notice
              tone="attention"
              compact
              icon={<Icon name="lock" size={12} />}
              data-testid="delete-sensitive-warning"
              message={<span className="font-medium">{t("machines-files.delete_sensitive_warning", { reason: sensitiveReasonLabel(form.target.sensitive_reason) })}</span>}
            />
            <label className="flex items-start gap-2">
              <input
                type="checkbox"
                disabled={busy}
                checked={form.acknowledged}
                onChange={(e) => setForm({ ...form, acknowledged: e.target.checked })}
                data-testid="delete-sensitive-checkbox"
              />
              <span>{t("machines-files.sensitive_confirm_checkbox", { reason: sensitiveReasonLabel(form.target.sensitive_reason) })}</span>
            </label>
          </>
        )}
        <div className="flex flex-wrap items-center gap-2">
          <Button
            tone="primary"
            disabled={busy || (Boolean(form.target.sensitive) && !form.acknowledged)}
            onClick={() => void submit()}
          >
            {t("machines-files.delete_confirm")}
          </Button>
          <Button tone="secondary" disabled={busy} onClick={close}>
            {t("machines-files.cancel")}
          </Button>
        </div>
      </div>
  );
}
