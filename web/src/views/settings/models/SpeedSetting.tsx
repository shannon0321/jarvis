import { useState } from "react";
import { t } from "../../../i18n";
import { ApiError, errorText } from "../../../lib/api";
import { toast } from "../../../ui/atoms";
import { SpeedPicker } from "../../../ui/SpeedPicker";

export function SpeedSetting({ speeds, value, inherited, save, onChanged }: {
  speeds?: string[];
  value?: string;
  inherited?: string;
  save: (speed: string) => Promise<string | undefined>;
  onChanged: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const change = async (speed: string) => {
    setBusy(true);
    try {
      const saved = await save(speed);
      if ((saved ?? "") !== speed) throw new Error(t("context-policy.stale"));
      toast(t("settings-modelconfiguration.saved"), "ok");
      onChanged();
    } catch (e) {
      toast(e instanceof ApiError && e.status === 409 ? t("settings-models.changed_elsewhere") : errorText(e), "error");
    } finally {
      setBusy(false);
    }
  };
  return <SpeedPicker speeds={speeds} value={value} inherited={inherited} disabled={busy} onChange={(s) => void change(s)} />;
}
