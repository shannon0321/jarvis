// One launcher, technically: where it comes from, what it sets on each computer, its key's quota, its source, and what can
// be done with it (test, edit, copy a link, hide, show again, delete). In an account's technical details and in the list
// of them all under Advanced; opened, it is read from the hub, which asks the computers.
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { formatList, t } from "../../../i18n";
import { agentName } from "../../../lib/agent-kind";
import { api, errorText } from "../../../lib/api";
import { managedProvider } from "../../../lib/compatibility";
import { hubHasExt } from "../../../lib/extension-api";
import {
  FALLBACK_DESCRIPTORS,
  FALLBACK_PROTOCOLS,
  harnessDisplayName,
  protocolLabel,
  resolveDescriptor,
  type HarnessDescriptor,
  type ProtocolSummary,
} from "../../../lib/harness-descriptors";
import { rcFilesOf, runtimeLauncher } from "../../../lib/launcher-list";
import { linkable } from "../../../lib/provider-link";
import { forgetProviderNames, providerIdNote, providerTitle } from "../../../lib/provider-names";
import { scopeSummary } from "../../../lib/provider-scope";
import { asksAuth } from "../../../lib/providers";
import { referenceState } from "../../../lib/secret-reference";
import { useStore } from "../../../lib/store";
import { Button, Collapse, cx, Loading, Spinner, toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { Chevron } from "../../../ui/icons/IconTurn";
import { LauncherExtensionSections } from "../ExtensionView";
import { LauncherQuota } from "../LauncherQuota";
import { RowConfirm } from "../SettingsParts";
import { currentModelRow, modelList, readModels, useModelLists } from "../../../lib/session-models";
import { SpeedSetting } from "./SpeedSetting";
import { launcherMachines, launcherPath, useLauncherCheck, type LauncherCheck, type LauncherDetail, type LauncherView } from "./launchers";

const narrow = (items: string[]) => formatList(items, { type: "conjunction", style: "narrow" });

/** Where a launcher comes from, for who set it up. */
export function launcherSource(l: LauncherView): string {
  if (managedProvider(l.source)) return t("settings.managed");
  if (l.source === "builtin") return t("settings-models.builtin", { agent: agentName(l.agent) });
  if (runtimeLauncher(l)) return t("settings.runtime_source", { agent: agentName(l.agent) });
  return l.source === "path" ? t("settings.path_script") : t("settings.zshrc_function", { file: rcFilesOf(l).join(" / ") });
}

export interface LauncherActions {
  onChanged: () => void;
  onEdit: (l: LauncherView) => void;
  /** "Copy import link" (#5420): for a provider that can be shared. */
  onCopyLink: (l: LauncherView) => void;
  /** Open the wizard pre-bound to this launcher's shared ProviderEndpoint for attaching another CLI. */
  onBindEndpoint?: (endpointId: string) => void;
  descriptors?: readonly HarnessDescriptor[];
  protocols?: readonly ProtocolSummary[];
}

/** A launcher as a line that opens to its details in place. */
export function LauncherRow({ launcher: l, open, onToggle, ...actions }: { launcher: LauncherView; open: boolean; onToggle: () => void } & LauncherActions) {
  const id = providerIdNote(l), machines = l.machines?.length ?? 0;
  return (
    <div data-launcher={l.name}>
      <button type="button" aria-expanded={open} onClick={onToggle} className={cx("flex w-full min-w-0 items-center gap-2 px-3 py-2.5 text-left text-label transition-colors duration-(--dur-touch) focus-ring-inset", !open && "hover:bg-hover")}>
        <span className="flex shrink-0 text-ink-3"><Chevron open={open} size={11} /></span>
        <span className={cx("min-w-0 truncate text-ink", !l.display_name && "font-mono")}>{providerTitle(l)}</span>
        {id && <span className="min-w-0 truncate font-mono text-ink-3">{id}</span>}
        <span className="min-w-0 flex-1 truncate text-ink-3">{[launcherSource(l), machines > 0 && t("settings-models.on_computers", { count: machines })].filter(Boolean).join(" · ")}</span>
        {l.hidden && <span className="shrink-0 text-ink-3">{t("settings.hidden")}</span>}
      </button>
      <Collapse open={open} lazy><LauncherDetails name={l.name} {...actions} /></Collapse>
    </div>
  );
}

export function LauncherDetails({ name, onChanged, onEdit, onCopyLink, onBindEndpoint, descriptors, protocols }: { name: string } & LauncherActions) {
  const machines = useStore((s) => s.machines);
  // extensions draw a section here (docs/extensions/extensions.md "Declarative UI" launcher_section)
  const hasExtensions = useStore((s) => hubHasExt(s.features, "manager"));
  const [l, setL] = useState<LauncherView | null>(null);
  const [error, setError] = useState("");
  const [asking, setAsking] = useState(false);
  // what still names a computer's own launcher, asked when its Hide is confirmed: they keep running on it (#4661)
  const [uses, setUses] = useState<string[]>([]);
  const mname = (id: string) => machines.find((m) => m.id === id)?.name ?? id;
  const online = (l?.machines ?? []).filter((id) => machines.find((m) => m.id === id)?.online !== false);
  const { checks, run, running, possible } = useLauncherCheck(l, online);

  useEffect(() => {
    let live = true;
    api<{ launcher: LauncherView }>(launcherPath(name))
      .then((r) => live && setL(r.launcher))
      .catch((e) => live && setError(errorText(e)));
    return () => { live = false; };
  }, [name]);

  useModelLists();
  const machine = l && l.kind !== "api" && launcherMachines(l, machines).find((id) => machines.some((m) => m.id === id && m.online));
  useEffect(() => {
    if (machine) void readModels(machine, name);
  }, [machine, name]);
  const rows = machine ? modelList(machine, name).list?.models : undefined;

  // the computers on which it sets the same, once
  const groups = useMemo(() => {
    const out: { ids: string[]; d: LauncherDetail }[] = [];
    for (const [id, d] of Object.entries(l?.details ?? {}).sort()) {
      const g = out.find((x) => JSON.stringify(x.d) === JSON.stringify(d));
      if (g) g.ids.push(id);
      else out.push({ ids: [id], d });
    }
    return out;
  }, [l]);

  if (!l) return <div className="px-3 pb-3 pl-8">{error ? <p role="alert" className="text-label text-red">{error}</p> : <Loading />}</div>;
  const managed = managedProvider(l.source);
  const change = async (path: string, method: "DELETE" | "POST", done: string) => {
    try {
      await api(path, { method });
      forgetProviderNames();
      toast(t(done, { name: providerTitle(l) }), "ok");
      onChanged();
    } catch (e) {
      toast(errorText(e), "error");
    }
  };
  const ask = () => {
    setAsking(true);
    if (managed) return;
    api<{ uses?: string[] }>(`${launcherPath(l.name)}/uses`).then((r) => setUses(r.uses ?? []), () => {}); // an older hub: the plain confirmation
  };
  const definitions = Object.entries(l.definitions ?? {});
  const gateway = Boolean(l.base_url || Object.values(l.details ?? {}).some((d) => d.base_url));

  return (
    <div className="flex flex-col gap-3 px-3 pb-3 pl-8 text-label max-sm:pl-3">
      <Facts rows={managed ? managedFacts(l, mname, descriptors, protocols) : [
        [t("settings.devices"), narrow((l.machines ?? []).map((id) => [mname(id), l.versions?.[id], l.stale?.includes(id) && `(${t("settings.stale_mark")})`].filter(Boolean).join(" ")))],
        ...(groups.length === 1 ? launcherFacts(groups[0].d) : []),
      ]} />
      {rows && <SpeedSetting speeds={currentModelRow(rows, l.model)?.speeds} value={l.speed} onChanged={onChanged}
        save={async (speed) => {
          const saved = await api<{ speed: string }>(`${launcherPath(l.name)}/speed`, { method: "PATCH", json: { speed } });
          setL({ ...l, speed: saved.speed });
          return saved.speed;
        }} />}
      {groups.length > 1 && groups.map((g) => (
        <section key={g.ids.join()}>
          <h5 className="mb-1.5 text-ink-3">{narrow(g.ids.map(mname))}</h5>
          <Facts rows={launcherFacts(g.d)} />
        </section>
      ))}
      {gateway && l.kind !== "api" && <LauncherQuota name={l.name} />}
      {hasExtensions && <LauncherExtensionSections launcher={l.name} machine={managed ? undefined : online[0] || undefined} />}
      {definitions.length > 0 && (
        <section>
          <h5 className="mb-1.5 text-ink-3">{l.source === "path" ? t("settings.script_source") : t("settings.function_source")}{t("settings.function_source_note")}</h5>
          {definitions.map(([id, text]) => (
            <div key={id} className="mt-1.5">
              {definitions.length > 1 && <div className="mb-1 text-ink-3">{mname(id)}</div>}
              <pre className="overflow-x-auto rounded-control bg-page p-3 font-mono leading-relaxed text-ink-2">{text}</pre>
            </div>
          ))}
        </section>
      )}
      {Object.keys(checks).length > 0 && <div className="flex flex-col gap-2"><CheckLines checks={checks} nameOf={(id) => (id ? mname(id) : t("settings.hub_machine_title"))} /></div>}
      {asking && !managed && uses.length > 0 && <p className="text-ink-2">{t("settings.hide_uses", { uses: uses.join(", ") })}</p>}
      <div className="flex flex-wrap items-center gap-1.5">
        <Button size="sm" icon={running ? undefined : "run"} busy={running} disabled={!possible} onClick={() => void run()}>{Object.keys(checks).length ? t("settings.test_again") : t("settings.test")}</Button>
        {managed && <Button size="sm" tone="quiet" onClick={() => onEdit(l)}>{t("settings.edit")}</Button>}
        {managed && l.endpoint_id && onBindEndpoint && (
          <Button size="sm" tone="quiet" onClick={() => onBindEndpoint(l.endpoint_id!)}>{t("settings-models.bind_another_cli")}</Button>
        )}
        {linkable(l) && <Button size="sm" tone="quiet" onClick={() => onCopyLink(l)}>{t("settings-providerlink.copy_link")}</Button>}
        {l.hidden ? <Button size="sm" tone="quiet" onClick={() => void change(`${launcherPath(l.name)}/restore`, "POST", "settings.restored")}>{t("settings.restore")}</Button> : (
          <RowConfirm open={asking} confirm={managed ? t("settings.confirm_delete") : t("settings.confirm_hide")} onCancel={() => setAsking(false)}
            onConfirm={() => void change(launcherPath(l.name), "DELETE", managed ? "settings.deleted" : "settings.hid")}
            trigger={<Button size="sm" tone="quiet" className="text-red enabled:hover:text-red" onClick={ask}>{managed ? t("settings.delete_provider") : t("settings.hide_in_persona")}</Button>} />
        )}
      </div>
    </div>
  );
}

/** How a try went on each computer: a mark, its name, how long it took, what failed. */
export function CheckLines({ checks, nameOf, plain }: { checks: Record<string, LauncherCheck | null>; nameOf: (id: string) => string; /** Without the model's id and its answer. */ plain?: boolean }) {
  return Object.entries(checks).map(([id, c]) => (
    <div key={id} data-check={id} className="flex items-start gap-2 text-label">
      <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">{c === null ? <Spinner /> : <Icon name={c.ok ? "check" : "x"} size={13} className={c.ok ? "text-green" : "text-red"} />}</span>
      <div className="min-w-0 flex-1">
        <span className="text-ink">{nameOf(id)}</span>
        {c && c.millis > 0 && <span className="ml-2 text-ink-3 tabular-nums">{t("settings.elapsed_seconds", { seconds: (c.millis / 1000).toFixed(c.millis >= 10_000 ? 0 : 1) })}</span>}
        {c === null && <span className="ml-2 text-ink-3">{t("settings.requesting")}</span>}
        {c?.ok && !plain && <div className="truncate text-ink-3">{[c.model, c.answer && t("settings.answered", { answer: c.answer })].filter(Boolean).join(" · ")}</div>}
        {c && !c.ok && <pre className="mt-0.5 font-mono whitespace-pre-wrap text-red [overflow-wrap:anywhere]">{c.error}</pre>}
      </div>
    </div>
  ));
}

/** What it is, what it says, and for a setting the variable it comes in. */
type Fact = [name: ReactNode, value: ReactNode, variable?: string];

/** One flat list, the names in a column of their own where there is room. */
function Facts({ rows }: { rows: Fact[] }) {
  return (
    <dl className="flex flex-col gap-1.5 sm:grid sm:grid-cols-[fit-content(45%)_minmax(0,1fr)] sm:gap-x-5">
      {rows.map(([name, value, variable], i) => (
        <div key={i} className="contents max-sm:block">
          <dt className="break-all text-ink-3 sm:min-w-20">{name}</dt>
          <dd className="min-w-0 break-words text-ink [overflow-wrap:anywhere]">{value}{variable && <span className="ml-2 font-mono text-ink-3">{variable}</span>}</dd>
        </div>
      ))}
    </dl>
  );
}

const code = (text: ReactNode) => <span className="font-mono">{text}</span>;

export function tokens(n: number): string {
  if (n >= 1_000_000 && n % 100_000 === 0) return `${n % 1_000_000 === 0 ? n / 1_000_000 : (n / 1_000_000).toFixed(1)}M`;
  if (n >= 1000) return `${Math.floor(n / 1000)}K`;
  return String(n);
}

/** What a provider kept by the hub was set up with. */
function managedFacts(
  l: LauncherView,
  nameOf: (id: string) => string,
  descriptors: readonly HarnessDescriptor[] = FALLBACK_DESCRIPTORS,
  protocols: readonly ProtocolSummary[] = FALLBACK_PROTOCOLS,
): Fact[] {
  const desc = resolveDescriptor(descriptors, { kind: l.kind, agent: l.agent, harness: l.harness });
  const claude = desc.id === "claude";
  const proto = l.protocol || l.api || desc.default_protocol;
  const rows: (Fact | false | "" | 0 | undefined)[] = [
    [t("settings.access"), l.kind === "api" ? t("settings.direct_api") : claude ? t("settings.launcher") : harnessDisplayName(desc)],
    proto && [t("settings.protocol"), protocolLabel(proto, protocols)],
    l.base_url && ["Base URL", code(l.base_url)],
    [t("settings.model"), l.model ? code(l.model) : "—"],
    claude && l.small_model && [t("settings.small_model"), code(l.small_model)],
    claude && l.subagent_model && [t("settings.subagent_model"), code(l.subagent_model)],
    claude && l.custom_model && [t("settings.custom_model"), code(l.custom_model)],
    claude && l.custom_model_name && [t("settings.custom_model_name"), l.custom_model_name],
    ["API Key", l.key_reference ? referenceState(l.key_reference) : l.has_key ? t("settings.key_set_hidden") : t("settings.not_set")],
    l.share && [t("settings.devices"), scopeSummary(l, nameOf)],
    l.share && l.key_machines?.length && [t("settings.machine_keys"), narrow(l.key_machines.map(nameOf))],
    asksAuth({ kind: l.kind ?? "launcher", agent: l.agent ?? "claude", api: l.api ?? "messages" }, desc) && [t("settings.auth"), l.auth === "bearer" ? "Bearer" : "x-api-key"],
    desc.supports_cli_args && l.args?.length && [t("settings.extra_args"), code(l.args.join(" "))],
    l.models?.length && [t("settings.model_list"), code(narrow(l.models.map((m) => m.id))), t("settings.model_count", { count: l.models.length })],
    ...(claude ? ([["opus_model", "Opus"], ["sonnet_model", "Sonnet"], ["haiku_model", "Haiku"], ["fable_model", "Fable"]] as const).map(([k, tier]): Fact | false => Boolean(l[k]) && [t("settings.tier_model", { tier }), code(l[k])]) : []),
    claude && l.subagent_force && [t("settings.subagent"), t("settings.subagent_force")],
    l.has_headers && [t("settings.headers"), t("settings.key_set_hidden")],
    l.has_env && [t("settings.env"), t("settings.key_set_hidden")],
    l.proxy && [t("settings.proxy"), code(l.proxy)],
    l.no_proxy && ["NO_PROXY", code(l.no_proxy)],
    l.timeout_ms && [t("settings.timeout"), code(`${l.timeout_ms} ms`)],
    l.compact_window && [t("settings.compact_window"), tokens(l.compact_window)],
    l.max_context && [t("settings.max_context"), tokens(l.max_context)],
    l.effort && [t("settings.default_effort"), l.effort],
    l.origin?.startsWith("zshrc:") && [t("settings.source"), code(l.origin.slice("zshrc:".length)), t("settings.from_zshrc")],
  ];
  return rows.filter((row): row is Fact => Boolean(row));
}

/** What a launcher really sets on a computer (the node runs it with the agent stubbed out). */
function launcherFacts(d: LauncherDetail): Fact[] {
  if (d.error) return [[t("settings.run"), d.error]];
  const rows: (Fact | false | "" | 0 | undefined)[] = [
    [t("settings.run"), agentName(d.agent)],
    d.base_url && [t("settings.gateway"), code(d.base_url)],
    d.auth && ["Key", t("settings.key_set", { auth: d.auth })],
    ...(d.models ?? []).map((m): Fact => [m.role, code(m.model), m.env]),
    d.context_window && [t("settings.context_window"), `${tokens(d.context_window)} tokens`],
    d.compact_window && [t("settings.compact_window"), `${tokens(d.compact_window)} tokens`],
    d.effort && [t("settings.effort"), d.effort],
    d.timeout_ms && [t("settings.request_timeout"), d.timeout_ms >= 60_000 ? t("settings.minutes", { count: Math.round(d.timeout_ms / 60_000) }) : t("settings.seconds", { count: Math.round(d.timeout_ms / 1000) })],
    d.args?.length && [t("settings.launch_args"), code(d.args.join(" "))],
    ...(d.env ?? []).map((e): Fact => [code(e.key), code(e.value)]),
  ];
  return rows.filter((row): row is Fact => Boolean(row));
}
