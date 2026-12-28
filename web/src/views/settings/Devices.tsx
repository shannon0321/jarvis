// Settings › Devices: the signed-in phones, browsers and keys, pairing a new one and signing one out. One line each; a
// press opens what it is and its sign-out. However many there are, the page stays about a screen: they can be searched,
// go in pages, and the signed-out ones are folded away.
import { useEffect, useState } from "react";
import { t } from "../../i18n";
import { api, errorText } from "../../lib/api";
import { revokeDeviceToken, splitDevices } from "../../lib/devices";
import { ago } from "../../lib/format";
import { Button, Collapse, cx, Loading, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { SearchField } from "../../ui/SearchField";
import { ConnectDevice } from "./ConnectDevice";
import { FoldGroup, Group, MANY, NoMatch, PagedList, Pill, RowConfirm, SettingsHint } from "./SettingsParts";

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

/** Unused this long, a device offers its sign-out on its own row: the stale ones go without opening each. */
const STALE_MS = 14 * 86_400_000;

/** A scope in words; null for one that has none. */
function scopeWords(scope: string): string | null {
  const [kind, id] = scope.split(":");
  if (kind === "a2a.lease") return t("settings-scoped-device.scope_a2a_lease");
  if (kind === "a2a.room") return t("settings-scoped-device.scope_a2a_room");
  if (kind === "a2a.callback") return id ? t("settings-scoped-device.scope_a2a_callback_peer") : t("settings-scoped-device.scope_a2a_callback");
  if (scope === "inbox.ingest") return t("settings-scoped-device.scope_inbox");
  if (scope === "decisions.write") return t("settings-scoped-device.scope_decisions");
  return null;
}

/** A scope as an opened row says it: the words and, for one bound to an Agent, whose. */
function scopeLine(scope: string): string {
  const id = scope.split(":")[1];
  const words = scopeWords(scope);
  return words === null ? scope : id ? `${words} · ${id}` : words;
}

/** The bare a2a.callback reports on every external Agent's tasks: older keys hold it. */
const broad = (tok: DeviceToken) => tok.scopes?.includes("a2a.callback") === true;

export function Devices() {
  const [data, setData] = useState<{ tokens: DeviceToken[]; current?: string } | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [confirm, setConfirm] = useState("");
  const [open, setOpen] = useState("");
  const [showOut, setShowOut] = useState(false);
  const [query, setQuery] = useState("");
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
      setConfirm("");
      setOpen("");
      void load();
    } catch (e) {
      toast(errorText(e), "error");
    }
  };
  const kind: Record<string, string> = { phone: t("settings.kind_phone"), watch: t("settings.kind_watch"), other: t("settings.kind_cli"), web: t("settings.kind_web"), link: t("settings.kind_link") };
  const roles: Record<string, string> = { answer: t("settings.role_answer"), scoped: t("settings.role_scoped") };
  const { active, revoked } = splitDevices(data?.tokens ?? [], data?.current);
  const stale = (tok: DeviceToken) => tok.id !== data?.current && Date.now() - Date.parse(tok.last_seen || tok.created_at || "") >= STALE_MS;

  /** What a limited key may do, in words for its row; nothing for a full one. */
  const limits = (tok: DeviceToken) => {
    if (tok.role === "full" && !broad(tok)) return "";
    const words = (tok.scopes ?? []).map(scopeWords);
    return words.length > 0 && words.every(Boolean) ? [...new Set(words)].join(" · ") : roles[tok.role] ?? tok.role;
  };

  const needle = active.length >= MANY ? query.trim().toLowerCase() : "";
  const holds = (tok: DeviceToken) => [tok.name || tok.id, kind[tok.kind] ?? tok.kind, ...(tok.scopes ?? []).flatMap((s) => [s, scopeWords(s) ?? ""])]
    .some((text) => text.toLowerCase().includes(needle));
  const shown = needle ? active.filter(holds) : active;

  const signOut = (tok: DeviceToken, size?: "sm") => (
    <RowConfirm
      open={confirm === tok.id}
      confirm={t("settings.confirm_revoke")}
      onCancel={() => setConfirm("")}
      onConfirm={() => void revoke(tok.id)}
      trigger={
        <Button tone="quiet" size={size} onClick={() => setConfirm(tok.id)} className={size ? "" : "text-red enabled:hover:text-red"}>
          {t("settings.revoke")}
        </Button>
      }
    />
  );

  // A signed-out credential is shown greyed, with when; it is offered no sign-out again (iOS DeviceCredentials.swift).
  // `room`: another row of the page has a sign-out on it, so this one keeps its place and the chevrons stay in line.
  const row = (tok: DeviceToken, gone = false, room = false) => {
    const isOpen = open === tok.id;
    const here = tok.id === data?.current;
    // opened, the line under the name says each scope and whom a bound one is for
    const note = (isOpen && tok.scopes?.map(scopeLine).join(" · ")) || (gone ? "" : limits(tok));
    // asked on the closed row, the question takes a line of its own under it, so the name stays whole
    const asking = confirm === tok.id && !isOpen;
    const when = gone
      ? tok.revoked_at && t("settings.revoked_ago", { time: ago(tok.revoked_at, undefined, "short") })
      : ago(tok.last_seen, undefined, "short");
    const facts = [kind[tok.kind] ?? tok.kind, tok.created_at && t("settings.added_ago", { time: ago(tok.created_at) }),
      gone && tok.last_seen && t("settings.used_ago", { time: ago(tok.last_seen) })].filter(Boolean).join(" · ");
    return (
      <li key={tok.id} data-device={tok.id}>
        <div className={cx("flex min-w-0 items-center", asking && "flex-wrap")}>
          <button type="button" aria-expanded={isOpen} onClick={() => { setOpen(isOpen ? "" : tok.id); setConfirm(""); }}
            className={cx("flex min-h-10 min-w-0 items-center gap-2.5 px-4 py-2 text-left transition-colors duration-(--dur-touch) hover:bg-hover active:bg-hover-2 focus-ring-inset pointer-coarse:min-h-11", asking ? "w-full" : "flex-1")}>
            <Icon name={tok.kind === "phone" ? "phone" : tok.kind === "watch" ? "watch" : "web"} size={15} className="shrink-0 text-ink-3" />
            <span className="min-w-0 flex-1">
              <span className="flex min-w-0 items-center gap-2">
                <span className={cx("truncate text-meta", gone ? "text-ink-3" : "text-ink")}>{tok.name || tok.id}</span>
                {here && <Pill tone="green">{t("settings.this_browser")}</Pill>}
              </span>
              {note && <span className={cx("block text-label", isOpen ? "break-words" : "truncate", broad(tok) ? "text-attention" : "text-ink-3")}>{note}</span>}
            </span>
            {when && <span className="shrink-0 text-label whitespace-nowrap text-ink-3">{when}</span>}
            <Chevron open={isOpen} from="down" size={12} className="shrink-0 text-ink-3" />
          </button>
          {room && <div className={cx("flex items-center justify-end gap-2", asking ? "w-full flex-wrap pr-4 pb-2.5 pl-10" : "w-20 shrink-0 pr-2")}>
            {asking && <p className="mr-auto text-label text-ink-2">{t("settings.sign_out_note")}</p>}
            {stale(tok) && !isOpen && signOut(tok, "sm")}
          </div>}
        </div>
        <Collapse open={isOpen} lazy>
          <div className="flex flex-col gap-1.5 pt-0.5 pr-4 pb-3 pl-10 text-label text-ink-2">
            {!gone && broad(tok) && (
              <p className="break-words text-attention" data-broad-scope="a2a.callback">{t("settings-scoped-device.broad_callback")}</p>
            )}
            <div className="flex flex-wrap items-center justify-end gap-2">
              <span className={cx("mr-auto", confirm !== tok.id && "text-ink-3")}>{confirm === tok.id ? t("settings.sign_out_note") : facts}</span>
              {!gone && !here && signOut(tok)}
            </div>
          </div>
        </Collapse>
      </li>
    );
  };

  const paging = (count: number) => (page: number, pages: number) => t("settings.devices_page_status", { page, pages, count });

  return (
    <>
      {!data && !error && <Loading />}
      {error && <div className="mb-4 flex items-center gap-3">
        <p role="alert" className="min-w-0 flex-1 text-[13px] break-words text-red">{error}</p>
        <Button icon="retry" onClick={() => void load()} busy={loading}>{t("settings.retry")}</Button>
      </div>}
      {data && <>
        <div className="mb-2 flex items-center gap-2">
          <h2 className="min-w-0 flex-1 text-sm font-semibold text-ink">{t("settings.devices_title", { count: active.length })}</h2>
          <Button tone="quiet" icon="plus" onClick={() => setConnecting(true)}>{t("settings-connectdevice.add")}</Button>
        </div>
        {active.length >= MANY && <SearchField value={query} onChange={setQuery} placeholder={t("settings.search_devices")} className="mb-3 pointer-coarse:h-11" />}
        {active.length === 0 ? <Group anchor="devices"><SettingsHint>{t("settings.no_devices")}</SettingsHint></Group>
          : shown.length === 0 ? <NoMatch anchor="devices-no-match" text={t("settings.no_device_match")} onClear={() => setQuery("")} />
            : <Group anchor="devices">
              <PagedList key={needle} items={shown} status={paging(shown.length)}>{(tok, onPage) => row(tok, false, onPage.some(stale))}</PagedList>
            </Group>}
      </>}
      {data && revoked.length > 0 && (
        <FoldGroup anchor="devices-signed-out" label={t("settings.revoked_title", { count: revoked.length })} open={showOut} onToggle={() => setShowOut((x) => !x)}>
          <PagedList items={revoked} status={paging(revoked.length)}>{(tok) => row(tok, true)}</PagedList>
        </FoldGroup>
      )}
      <ConnectDevice open={connecting} onClose={() => setConnecting(false)} onPaired={() => void load()} />
    </>
  );
}
