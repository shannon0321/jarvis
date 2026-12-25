import { useState } from "react";
import { t } from "../../i18n";
import type { PanelProvider } from "../../lib/model-panel";
import { Icon } from "../icons";

interface LauncherHealthProps {
  provider: PanelProvider;
  onRecheck?: (provider: string) => Promise<void>;
}

export function LauncherWarning({ provider, onRecheck }: LauncherHealthProps) {
  if (!provider.launchWarning) return null;
  return <RecheckWarning key={provider.id} detail={provider.launchWarning} onRecheck={onRecheck && (() => onRecheck(provider.id))} />;
}

interface LauncherDetailsProps extends LauncherHealthProps {
  frozen: boolean;
  onHelp?: (provider: string) => void;
  onReload?: (provider: string) => void;
}

export function LauncherDetails({ provider: p, frozen, onHelp, onReload, onRecheck }: LauncherDetailsProps) {
  const why = p.unavailable || p.locked;
  const status = p.status && p.status !== why ? p.status : undefined;
  if (!why && !status && !p.error) return <LauncherWarning provider={p} onRecheck={onRecheck} />;
  return (
    <div role="note" data-panel-side-note className="flex w-0 min-w-full items-start gap-1.5 px-2.5 pt-1.5 pb-2 text-submeta leading-[1.5] text-ink-3">
      <Icon name="info" size={12} className="mt-[2.5px] shrink-0" />
      <div className="min-w-0 break-words">
        {why && (
          <div>
            {why}{" "}
            {p.unavailable && onHelp && (
              <button type="button" disabled={frozen} onClick={() => onHelp(p.id)} className="text-accent-ink hover:underline">
                {t("ui-modelpanel.how_to_fix")}
              </button>
            )}
          </div>
        )}
        {status && <div>{status}</div>}
        <LauncherWarning provider={p} onRecheck={onRecheck} />
        {p.error && (
          <div role="alert">
            {p.error}{" "}
            {onReload && (
              <button type="button" disabled={frozen} onClick={() => onReload(p.id)} className="text-accent-ink hover:underline">
                {t("ui-modelpanel.retry")}
              </button>
            )}
          </div>
        )}
      </div>
    </div>
  );
}

function RecheckWarning({ detail, onRecheck }: { detail: string; onRecheck?: () => Promise<void> }) {
  const [checking, setChecking] = useState(false);
  const recheck = async () => {
    if (!onRecheck || checking) return;
    setChecking(true);
    try {
      await onRecheck();
    } finally {
      setChecking(false);
    }
  };
  return (
    <div role="note" data-launcher-health-warning className="mx-2 mb-1 min-w-0 break-words rounded-control px-2 py-1.5 text-submeta text-ink-2">
      <p className="font-medium text-orange">{t("ui-modelpanel.launcher_try_start")}</p>
      <p className="line-clamp-2" title={detail}>{detail}</p>
      {onRecheck && (
        <button type="button" disabled={checking} onClick={() => void recheck()} className="mt-1 text-accent-ink hover:underline disabled:opacity-60">
          {checking ? t("ui-modelpanel.launcher_checking") : t("ui-modelpanel.launcher_recheck")}
        </button>
      )}
    </div>
  );
}
