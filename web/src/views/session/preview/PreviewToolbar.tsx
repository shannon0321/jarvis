// Address bar, navigation controls, viewport toggle, element picker banner, and screenshot menu for the preview frame.
import { IconButton, Menu, Spinner, useMenu } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { t } from "../../../i18n";
import type { PageState } from "./model";

export function PreviewToolbar({
  open,
  page,
  address,
  addressField,
  phone,
  picking,
  hasCommentBox,
  onAddressChange,
  onAddressFocus,
  onAddressBlur,
  onGo,
  onSend,
  onTogglePhone,
  onTogglePick,
  onShoot,
}: {
  open: boolean;
  page: PageState;
  address: string;
  addressField: React.RefObject<HTMLInputElement | null>;
  phone: boolean;
  picking: boolean;
  hasCommentBox: boolean;
  onAddressChange: (value: string) => void;
  onAddressFocus: () => void;
  onAddressBlur: () => void;
  onGo: (value: string) => void;
  onSend: (m: Record<string, unknown>) => void;
  onTogglePhone: () => void;
  onTogglePick: (on: boolean) => void;
  onShoot: (full: boolean) => void;
}) {
  const shotMenu = useMenu();
  return (
    <>
      <div className="flex h-11 shrink-0 items-center gap-1 border-b border-line px-2">
        <IconButton icon="arrowLeft" label={t("preview.back")} onClick={() => onSend({ t: "back" })} disabled={!page.back || !open} />
        <IconButton icon="arrowRight" label={t("preview.forward")} onClick={() => onSend({ t: "forward" })} disabled={!page.forward || !open} />
        <IconButton icon="retry" label={t("preview.reload")} onClick={() => onSend({ t: "reload" })} disabled={!open} />
        <form
          className="min-w-0 flex-1"
          onSubmit={(e) => {
            e.preventDefault();
            onGo(address);
          }}
        >
          <input
            ref={addressField}
            value={address}
            onFocus={(e) => {
              onAddressFocus();
              e.currentTarget.select();
            }}
            onBlur={onAddressBlur}
            onChange={(e) => onAddressChange(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                e.preventDefault();
                e.stopPropagation();
                e.currentTarget.blur();
              }
            }}
            aria-label={t("preview.address")}
            spellCheck={false}
            className="h-8 w-full min-w-0 rounded-[8px] bg-field px-2.5 font-mono text-[12px] text-ink outline-none placeholder:text-ink-3 focus:shadow-[0_0_0_1.5px_var(--accent)]"
            data-preview-address
          />
        </form>
        {page.loading && open && <Spinner />}
        <IconButton icon={phone ? "phone" : "monitor"} label={phone ? t("preview.size_phone") : t("preview.size_desktop")} active={phone} onClick={onTogglePhone} />
        <IconButton icon="target" label={t("preview.pick")} active={picking} onClick={() => onTogglePick(!picking)} disabled={!open} />
        <IconButton icon="image" label={t("preview.screenshot")} onClick={shotMenu.open} disabled={!open} />
        {shotMenu.anchor && (
          <Menu
            items={[
              { key: "view", label: t("preview.shot_view"), icon: "image", onSelect: () => onShoot(false) },
              { key: "full", label: t("preview.shot_full"), icon: "expand", onSelect: () => onShoot(true) },
            ]}
            anchor={shotMenu.anchor}
            onClose={shotMenu.close}
            align="right"
            header={hasCommentBox ? t("preview.shot_header") : t("preview.shot_header_save")}
          />
        )}
      </div>
      {picking && (
        <div className="flex shrink-0 items-center gap-2 border-b border-line bg-accent/[0.08] px-3 py-1.5 text-[12px] text-ink-2" data-preview-picking>
          <Icon name="target" size={13} className="shrink-0 text-accent-ink" />
          <span className="min-w-0 flex-1 truncate">{t("preview.picking")}</span>
          <button type="button" onClick={() => onTogglePick(false)} className="shrink-0 rounded-[6px] px-1.5 py-0.5 font-medium whitespace-nowrap text-accent-ink hover:bg-hover">
            {t("preview.cancel")}
          </button>
        </div>
      )}
    </>
  );
}
