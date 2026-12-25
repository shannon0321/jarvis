import { useEffect, useState, type FormEvent } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { mintScopedDeviceToken } from "../../lib/devices";
import { Button, copyText, SECRET_INPUT } from "../../ui/atoms";
import { Group } from "./SettingsParts";

// `id` tells two options apart that grant the same scope, bare or bound to one peer: a peer-bound scope is
// "<scope>:<peer id>" (the bare a2a.callback is the broad legacy grant over every external Agent's tasks; a2a.lease is
// never granted bare).
const options: { id: string; scope: string; label: string; peer?: true }[] = [
  { id: "inbox.ingest", scope: "inbox.ingest", label: "inbox" },
  { id: "decisions.write", scope: "decisions.write", label: "decisions" },
  { id: "a2a.callback", scope: "a2a.callback", label: "a2a_callback" },
  { id: "a2a.callback:peer", scope: "a2a.callback", label: "a2a_callback_peer", peer: true },
  { id: "a2a.lease:peer", scope: "a2a.lease", label: "a2a_lease", peer: true },
];

const peerID = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const inputClass = "min-h-11 w-full rounded-control bg-field px-3 text-base text-ink shadow-inset-field focus-ring";

export function ScopedDeviceToken({ onCreated }: { onCreated: () => void }) {
  const [name, setName] = useState("");
  const [peer, setPeer] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [token, setToken] = useState("");
  useEffect(() => {
    if (!token) return;
    const clear = () => setToken("");
    const timer = window.setTimeout(clear, 60_000);
    window.addEventListener("pagehide", clear);
    document.addEventListener("visibilitychange", clear);
    return () => {
      clearTimeout(timer);
      window.removeEventListener("pagehide", clear);
      document.removeEventListener("visibilitychange", clear);
    };
  }, [token]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const needsPeer = options.some((option) => option.peer && selected.includes(option.id));
  const ready = name.trim() && selected.length > 0 && (!needsPeer || peerID.test(peer.trim()));

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!ready || busy || token) return;
    setBusy(true);
    setError("");
    const scopes = options.filter(({ id }) => selected.includes(id)).map((option) => option.peer ? `${option.scope}:${peer.trim()}` : option.scope);
    try {
      setToken(await mintScopedDeviceToken(name.trim(), scopes));
      setName("");
      setSelected([]);
      setPeer("");
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
      onCreated();
    }
  }

  async function copy() {
    setBusy(true);
    try {
      if (await copyText(token)) setToken("");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Group title={t("settings-scoped-device.title")} footer={t("settings-scoped-device.hint")}>
      {token ? (
        <div className="space-y-3 px-4 py-3">
          <p role="status" className="text-meta text-ink-2">{t("settings-scoped-device.once")}</p>
          <input className={inputClass} type="password" readOnly value={token} autoComplete="off"
            aria-label={t("settings-scoped-device.token")} {...SECRET_INPUT} />
          <div className="flex flex-wrap gap-2">
            <Button tone="primary" icon="copy" onClick={() => void copy()} busy={busy}>{t("settings-scoped-device.copy")}</Button>
            <Button onClick={() => setToken("")} disabled={busy}>{t("settings-scoped-device.hide")}</Button>
          </div>
        </div>
      ) : (
        <form onSubmit={(event) => void create(event)} className="space-y-3 px-4 py-3">
          <fieldset disabled={busy} className="space-y-3">
            <label className="block space-y-1 text-meta text-ink-2">
              <span>{t("settings-scoped-device.name")}</span>
              <input className={inputClass} required maxLength={80} value={name} onChange={(event) => setName(event.target.value)} />
            </label>
            <fieldset>
              <legend className="text-meta font-medium text-ink">{t("settings-scoped-device.permissions")}</legend>
              {options.map(({ id, label }) => (
                <label key={id} className="flex min-h-11 items-center gap-2 text-meta text-ink">
                  <input type="checkbox" className="focus-ring" checked={selected.includes(id)} data-scope-option={id}
                    onChange={(event) => setSelected(event.target.checked ? [...selected, id] : selected.filter((value) => value !== id))} />
                  {t(`settings-scoped-device.scope_${label}`)}
                </label>
              ))}
            </fieldset>
            {needsPeer && (
              <label className="block space-y-1 text-meta text-ink-2">
                <span>{t("settings-scoped-device.peer")}</span>
                <input className={inputClass} required maxLength={64} value={peer} onChange={(event) => setPeer(event.target.value)} />
                <span className="block text-submeta">{t("settings-scoped-device.peer_hint")}</span>
              </label>
            )}
          </fieldset>
          {error && <p role="alert" className="text-meta break-words text-red">{error}</p>}
          <Button type="submit" tone="primary" disabled={!ready} busy={busy}>{t("settings-scoped-device.create")}</Button>
        </form>
      )}
    </Group>
  );
}
