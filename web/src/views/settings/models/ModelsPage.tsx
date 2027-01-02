// Settings › Models, for a person: who works with which model, what can be used and how much of it is left, and one quiet
// way to connect another. When all is well there is nothing else to read; what is wrong stands where it belongs, in one line
// with what can be done about it. Everything technical is folded: an account's in its card, the rest under Advanced.
import { useEffect, useMemo, useRef, useState } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { managedProvider } from "../../../lib/compatibility";
import { dropImportLink, importLinkHeld, onImportLink } from "../../../lib/import-link";
import { useChosenManager, useKnownDefault } from "../../../lib/manager-choice";
import { launcherOf } from "../../../lib/model-uses";
import { foundAliases, type EditDraft, type FoundAlias } from "../../../lib/provider-paste";
import { mainConversation } from "../../../lib/conversation-role";
import { getSession, useStore } from "../../../lib/store";
import { Button, Collapse, Loading, toast } from "../../../ui/atoms";
import { Chevron } from "../../../ui/icons/IconTurn";
import { lazyDialog, lazyOverlay, useOpened } from "../../../ui/LazyOverlay";
import type { EndpointSpec } from "../../../lib/harness-descriptors";
import { useModelConfiguration } from "../ModelConfiguration";
import { ProviderLinkCopy } from "../ProviderLinkCopy";
import { useHarnessDescriptors } from "../use-harness-descriptors";
import { AccountsCard, useAccounts } from "./AccountsCard";
import { Advanced } from "./Advanced";
import { launcherMachines, useLaunchers, type LauncherView } from "./launchers";
import { useModelNames, type Placed } from "./names";
import { ContextSettings } from "./ContextSettings";
import { UsesCard } from "./UsesCard";

// The provider wizard and the import open on a click, so their chunks (with ProviderPaste and ProviderScope, which only
// they use) load on the first open, not with every Settings page: about 110 KB of the Settings chunk (#8840).
// The wizard stays mounted once opened: it keeps what each opening started (ProviderWizard.tsx).
const ProviderWizard = lazyOverlay(() => import("../ProviderWizard").then((m) => m.ProviderWizard));
const ProviderImport = lazyDialog(() => import("../ProviderImport").then((m) => m.ProviderImport));
const ProviderEndpointDialog = lazyDialog(() => import("../ProviderEndpointDialog").then((m) => m.ProviderEndpointDialog));

/** Forgets `add` / `launcher` once what they opened is closed, so going back or reloading does not open it again. */
function dropLinkParams() {
  const q = new URLSearchParams(location.search);
  if (!q.has("add") && !q.has("launcher")) return;
  q.delete("add");
  q.delete("launcher");
  history.replaceState(history.state, "", `${location.pathname}?${q.toString()}`);
}

const NOTHING: never[] = [];

/** `purpose`: the use whose editor is open (`?purpose=`), under Advanced. */
export function ModelsPage({ purpose, onPurpose }: { purpose: string | null; onPurpose: (id: string | null) => void }) {
  const picked = useChosenManager(), knownDefault = useKnownDefault(), manager = picked ?? knownDefault ?? "";
  const machines = useStore((s) => s.machines);
  const config = useModelConfiguration(manager);
  const { list, sync, error, loading, refresh, load } = useLaunchers();
  const { descriptors, protocols, endpoints, reloadEndpoints } = useHarnessDescriptors(true);
  // an import link this page was opened with (#5420, lib/import-link.ts): Add opens on it. Read without taking it
  // (StrictMode runs this twice), then forgotten there once mounted; closing the wizard forgets it here too.
  const [link, setLink] = useState(importLinkHeld);
  // `?add=1` opens the wizard, `?launcher=<name>` a launcher's details: where "Connect a model" / "Change the key" lead (lib/readiness.ts)
  const [linked, setLinked] = useState(() => (link ? null : new URLSearchParams(location.search).get("launcher")));
  const [editing, setEditing] = useState<LauncherView | "new" | null>(() => (link || new URLSearchParams(location.search).get("add") === "1" ? "new" : null));
  const [bindEndpointId, setBindEndpointId] = useState<string | null>(null);
  const [editingEndpoint, setEditingEndpoint] = useState<EndpointSpec | "new" | null>(null);
  // the provider whose import link is being copied (#5420)
  const [copying, setCopying] = useState<LauncherView | null>(null);
  const [importing, setImporting] = useState(false);
  // the import opened for one alias the wizard found (#5193); null: the computer's whole list
  const [importAlias, setImportAlias] = useState<FoundAlias | null>(null);
  // what a stored provider opens with when a paste goes on with it
  const [editDraft, setEditDraft] = useState<EditDraft | null>(null);
  const [more, setMore] = useState(false);

  // An import link opened while the page is up (pasted over it) opens Add, but never over a dialog with something typed in
  // it (the wizard, the copy dialog, the alias import): it waits, held, until that closes.
  const busy = editing !== null || editingEndpoint !== null || copying !== null || importing;
  const wizardOpened = useOpened(editing !== null);
  const busyNow = useRef(busy);
  busyNow.current = busy;
  const takeLink = (l: string) => {
    dropImportLink();
    setLinked(null);
    setImportAlias(null);
    setEditDraft(null);
    setLink(l);
    setEditing("new");
  };
  useEffect(() => {
    dropImportLink();
    return onImportLink((l) => (busyNow.current ? toast(t("settings-providerlink.link_waits"), "info") : takeLink(l)));
  }, []);
  useEffect(() => {
    const l = importLinkHeld();
    if (!busy && l) takeLink(l);
  }, [busy]);
  // the page is there and another place links to one of its launchers (a chat's "Change the key")
  useEffect(() => {
    const go = () => {
      const q = new URLSearchParams(location.search);
      if (q.get("add") === "1") setEditing((now) => now ?? "new");
      setLinked(q.get("launcher"));
    };
    addEventListener("popstate", go);
    return () => removeEventListener("popstate", go);
  }, []);

  // what runs now: the main chat's own, every use's and every kind of task's
  const main = useStore((s) => { const c = mainConversation(s.assistant); return (c?.mid && getSession(c.mid, c.sid)?.model_pick?.launcher) || s.assistant?.launcher || ""; });
  const runs = [...new Set([main, ...(config.data?.tiers ?? NOTHING).map((tier) => tier.launcher), ...(config.data?.purposes ?? NOTHING).map((p) => launcherOf(p.effective?.provider))])].filter(Boolean).sort().join("\n");
  const inUse = useMemo(() => new Set(runs.split("\n").filter(Boolean)), [runs]);
  const accounts = useAccounts(list, inUse);
  // whose lists name the models: of what runs, of one launcher for each maker's account, of every launcher of a gateway
  const placed = useMemo(() => {
    const out = new Map<string, Placed>();
    for (const v of config.data?.providers ?? NOTHING) if (v.kind === "launcher" && inUse.has(launcherOf(v.id))) out.set(launcherOf(v.id), { name: launcherOf(v.id), machines: v.machines });
    for (const a of accounts) for (const { launcher: l } of a.gateway ? a.members : a.members.slice(0, 1)) if (l.kind !== "api" && !out.has(l.name)) out.set(l.name, { name: l.name, machines: launcherMachines(l, machines) });
    return [...out.values()];
  }, [config.data, inUse, accounts, machines]);
  const names = useModelNames(placed, config.data?.providers ?? NOTHING);

  // a launcher that is gone leads to Add, one that no account has (a hidden one) to its row under Advanced
  const shown = linked && list?.some((l) => l.name === linked) ? linked : undefined;
  const apart = Boolean(shown) && !accounts.some((a) => a.members.some((m) => m.launcher.name === shown));
  const missing = Boolean(linked && list && !shown);
  useEffect(() => {
    if (!missing) return;
    setLinked(null);
    setEditing((now) => now ?? "new");
  }, [missing]);
  useEffect(() => { if (purpose || apart) setMore(true); }, [purpose, apart]);

  const found = useMemo(() => foundAliases(list ?? [], machines), [list, machines]);
  const closeWizard = () => (setEditing(null), setBindEndpointId(null), setEditDraft(null), setLink(null), dropLinkParams());
  // The wizard swaps to a stored provider the paste matched; one added since this list loaded is in a fresh one.
  const editWith = async (name: string, draft: EditDraft) => {
    const find = (ls?: LauncherView[] | null) => ls?.find((l) => managedProvider(l.source) && l.name === name);
    let l = find(list);
    if (!l) {
      try {
        l = find(await refresh());
      } catch (e) {
        return toast(t("settings.launchers_failed", { error: errorText(e) }), "error");
      }
    }
    if (!l) return toast(t("settings-providerpaste.provider_missing", { name }), "error");
    setLink(null);
    setEditDraft(draft);
    setEditing(l);
  };
  // what somebody runs on may have changed with it
  const changed = () => (void load(), void config.load(), reloadEndpoints());
  const actions = {
    onChanged: changed,
    onEdit: (l: LauncherView) => (setBindEndpointId(null), setEditing(l)),
    onCopyLink: (l: LauncherView) => setCopying(l),
    onBindEndpoint: (endpointId: string) => (setBindEndpointId(endpointId), setEditing("new")),
    descriptors,
    protocols,
  };
  const ready = list && (config.data || config.error || !manager);

  return (
    <div className="flex flex-col gap-7">
      <section id="settings-model-config" className="scroll-mt-4">
        <h2 className="mb-2 px-1 text-sm font-semibold text-ink">{t("settings-models.uses")}</h2>
        {config.error ? <Failed text={config.error} busy={false} onRetry={() => void config.load()} />
          : config.data ? <UsesCard manager={manager} config={config.data} names={names} onChanged={() => void config.load()} /> : <Loading />}
        {config.data && <ContextSettings manager={manager} config={config.data} names={names} launchers={list ?? NOTHING} onChanged={() => void config.load()} />}
      </section>
      <section id="settings-providers" className="scroll-mt-4">
        <h2 className="mb-2 px-1 text-sm font-semibold text-ink">{t("settings-models.accounts")}</h2>
        {error && <Failed text={t("settings-models.failed", { error })} busy={loading} onRetry={() => void load()} />}
        {ready ? <AccountsCard accounts={accounts} names={names} inUse={inUse} sync={sync} reloading={loading} shown={apart ? undefined : shown} onReload={() => void load()} {...actions} /> : !error && <Loading />}
        <div className="mt-2 -ml-2"><Button tone="quiet" icon="plus" onClick={() => (setBindEndpointId(null), setEditing("new"))}>{t("settings-models.add")}</Button></div>
      </section>
      <section className="-mt-3">
        <button type="button" aria-expanded={more} onClick={() => setMore(!more)} className="inline-flex h-8 items-center gap-1.5 rounded-control px-1 text-meta text-ink-3 transition-colors duration-(--dur-touch) hover:text-ink focus-ring">
          {t("settings-models.advanced")}<Chevron open={more} from="down" size={12} />
        </button>
        <Collapse open={more} lazy>
          <Advanced launchers={list ?? NOTHING} endpoints={endpoints} sync={sync} reloading={loading} shown={apart ? shown : undefined} manager={manager} config={config} purpose={purpose} onPurpose={onPurpose}
            onReload={changed} onImport={() => (setImportAlias(null), setImporting(true))}
            onAddEndpoint={() => setEditingEndpoint("new")} onEditEndpoint={(ep) => setEditingEndpoint(ep)} {...actions} />
        </Collapse>
      </section>
      {wizardOpened && <ProviderWizard open={editing !== null} existing={editing} initialEndpointId={bindEndpointId} descriptors={descriptors} protocols={protocols} endpoints={endpoints} draft={editDraft} link={link} found={found} onClose={closeWizard} onSaved={changed}
        onImportAlias={(a) => (closeWizard(), setImportAlias(a), setImporting(true))} onEditWith={(name, draft) => void editWith(name, draft)} />}
      <ProviderEndpointDialog open={editingEndpoint !== null} endpoint={editingEndpoint} protocols={protocols} onClose={() => setEditingEndpoint(null)} onSaved={changed} />
      <ProviderImport open={importing} machine={importAlias?.machine} alias={importAlias?.name} onClose={() => setImporting(false)} onImported={changed} />
      <ProviderLinkCopy provider={copying} onClose={() => (setCopying(null), dropLinkParams())} />
    </div>
  );
}

function Failed({ text, busy, onRetry }: { text: string; busy: boolean; onRetry: () => void }) {
  return (
    <div className="mb-2 flex items-center gap-3 px-1">
      <p role="alert" className="min-w-0 flex-1 text-label break-words text-red">{text}</p>
      <Button size="sm" icon="retry" busy={busy} onClick={onRetry}>{t("settings-models.do_retry")}</Button>
    </div>
  );
}
