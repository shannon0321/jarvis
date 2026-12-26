// Settings › Devices: the signed-in phones and browsers, pairing a new one and revoking one; a scoped token is minted
// from here too.
import { useEffect, useState } from "react";
import { t } from "../../i18n";
import { api, errorText } from "../../lib/api";
import { revokeDeviceToken, SCOPED_DEVICE_MINT, splitDevices } from "../../lib/devices";
import { ago } from "../../lib/format";
import { useStore } from "../../lib/store";
import { Button, cx, Loading, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { ConnectDevice } from "./ConnectDevice";
import { ScopedDeviceToken } from "./ScopedDeviceToken";
import { Group, Pill, RowConfirm } from "./SettingsParts";

interface DeviceToken {
  id: string;
  name: string;
  kind: string;
  role: string;
  scopes?: string[];
  created_at?: string;
  last_seen?: string;
  /** Set once revoked: the hub keeps listing it (lib/devices.ts). */
  revoked_at?: string;
}

function deviceScopeLabel(scope: string) {
  const [kind, id] = scope.split(":");
  if (kind === "a2a.lease") return t("settings-scoped-device.scope_a2a_lease") + " · " + id;
  if (kind === "a2a.callback") return id ? t("settings-scoped-device.scope_a2a_callback_peer") + " · " + id : t("settings-scoped-device.scope_a2a_callback");
  return scope;
}

export function Devices() {
  const canMint = useStore((s) => s.features.includes(SCOPED_DEVICE_MINT));
  const [data, setData] = useState<{ tokens: DeviceToken[]; current?: string } | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [confirm, setConfirm] = useState<string | null>(null);
  const [connecting, setConnecting] = useState(false);
  const load = () => {
    setLoading(true);
    return api<{ tokens: DeviceToken[]; current?: string }>("/auth/tokens")
      .then((r) => (setData({ tokens: r.tokens ?? [], current: r.current }), setError("")))
      .catch((e) => setError(errorText(e)))
      .finally(() => setLoading(false));
  };
  useEffect(() => void load(), []);

  const revoke = async (id: string) => {
    try {
      await revokeDeviceToken(id);
      toast(t("settings.revoked_toast"), "ok");
      setConfirm(null);
      void load();
    } catch (e) {
      toast(errorText(e), "error");
    }
  };
  const kind: Record<string, string> = { phone: t("settings.kind_phone"), watch: t("settings.kind_watch"), other: t("settings.kind_cli"), web: t("settings.kind_web") };
  const roles: Record<string, string> = { answer: t("settings.role_answer"), scoped: t("settings.role_scoped") };
  const { active, revoked } = splitDevices(data?.tokens ?? [], data?.current);
  const current = active.find((device) => device.id === data?.current);

  // A revoked credential is shown greyed, with when it was revoked and no "Revoke" (iOS DeviceCredentials.swift).
  const row = (tok: DeviceToken, gone: boolean) => (
    <div key={tok.id} className="flex items-center gap-3 px-4 py-2.5">
      <Icon name={tok.kind === "phone" ? "phone" : tok.kind === "watch" ? "watch" : "web"} size={15} className="shrink-0 text-ink-3" />
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2">
          <span className={cx("truncate text-[13px]", gone ? "text-ink-3" : "text-ink")}>{tok.name || tok.id}</span>
          {tok.id === data?.current && <Pill tone="green">{t("settings.this_browser")}</Pill>}
          {tok.role !== "full" && <Pill>{roles[tok.role] ?? tok.role}</Pill>}
        </div>
        <div className="mt-0.5 truncate text-[11.5px] text-ink-3">
          {kind[tok.kind] ?? tok.kind}
          {gone && tok.revoked_at ? ` · ${t("settings.revoked_ago", { time: ago(tok.revoked_at) })}` : ""}
          {!gone && tok.last_seen ? ` · ${t("settings.used_ago", { time: ago(tok.last_seen) })}` : ""}
          {tok.created_at ? ` · ${t("settings.added_ago", { time: ago(tok.created_at) })}` : ""}
        </div>
        {tok.scopes?.length ? (
          <div className="mt-0.5 break-words text-xs text-ink-3">{tok.scopes.map(deviceScopeLabel).join(" · ")}</div>
        ) : null}
        {/* the bare a2a.callback reports on every external Agent's tasks: older tokens hold it */}
        {!gone && tok.scopes?.includes("a2a.callback") && (
          <div className="mt-0.5 break-words text-xs text-attention" data-broad-scope="a2a.callback">{t("settings-scoped-device.broad_callback")}</div>
        )}
      </div>
      {!gone && tok.id !== data?.current && (
        <RowConfirm
          open={confirm === tok.id}
          confirm={t("settings.confirm_revoke")}
          onCancel={() => setConfirm(null)}
          onConfirm={() => void revoke(tok.id)}
          trigger={
            <Button tone="quiet" onClick={() => setConfirm(tok.id)} className="text-red enabled:hover:text-red">
              {t("settings.revoke")}
            </Button>
          }
        />
      )}
    </div>
  );

  return (
    <>
      {!data && !error && <Loading />}
      {error && <div className="mb-4 flex items-center gap-3">
        <p role="alert" className="min-w-0 flex-1 text-[13px] break-words text-red">{error}</p>
        <Button icon="retry" onClick={() => void load()} busy={loading}>{t("settings.retry")}</Button>
      </div>}
      {data && (
        <Group
          anchor="devices"
          title={t("settings.devices_title", { count: active.length })}
          footer={t("settings.devices_footer")}
          right={
            <div className="flex shrink-0 flex-wrap items-center justify-end gap-1">
              <Button tone="quiet" icon="plus" onClick={() => setConnecting(true)} className="whitespace-nowrap">
                {t("settings-connectdevice.add")}
              </Button>
            </div>
          }
        >
          {active.length === 0 && <p className="px-4 py-3 text-[12.5px] text-ink-3">{t("settings.no_devices")}</p>}
          {active.map((tok) => row(tok, false))}
        </Group>
      )}
      {canMint && (data?.current === "" || current?.role === "full" && current.kind === "web") &&
        <ScopedDeviceToken onCreated={() => void load()} />}
      {data && revoked.length > 0 && <Group title={t("settings.revoked_title", { count: revoked.length })}>{revoked.map((tok) => row(tok, true))}</Group>}
      <ConnectDevice open={connecting} onClose={() => setConnecting(false)} onPaired={() => void load()} />
    </>
  );
}
