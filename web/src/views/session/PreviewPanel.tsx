// The dev server preview panel (#150): a session's dev server as the headless browser on its computer
// draws it, beside the chat. Pick a server (the project's .claude/launch.json, the ports the session's agents serve,
// another port), use the page (pointer, wheel, keys, the address bar, back / forward / reload, desktop or phone size),
// take a screenshot into the message box, or pick an element and comment on it for the agent. Logic in lib/preview.ts.
import { useCallback, useEffect, useMemo, useState } from "react";
import { api, ApiError, enc, errorText } from "../../lib/api";
import { previewOptions, type PreviewOption, type PreviewServers } from "../../lib/preview";
import { sessionCan } from "../../lib/format";
import { navigate } from "../../lib/router";
import { useStore } from "../../lib/store";
import { Button, Menu, Spinner, toast, useMenu } from "../../ui/atoms";
import type { MenuItem } from "../../ui/menu-model";
import { Icon } from "../../ui/icons";
import { t } from "../../i18n";
import { PanelHeader } from "../../ui/PanelHeader";
import { Empty } from "./files/parts";
import { pickInitialServer, remember, type LiveTarget, type Phase } from "./preview/model";
import { Words } from "./preview/PreviewBar";
import { OtherPortDialog, PreviewChoose, StartServerDialog } from "./preview/PreviewChoose";
import { PreviewFrame } from "./preview/PreviewFrame";

export function PreviewPanel({ mid, sid, cwd, port, path }: { mid: string; sid: string; cwd: string; port?: number; path?: string }) {
  const session = useStore((s) => (s.sessions[mid] ?? []).find((x) => x.session_id === sid));
  const machine = useStore((s) => s.machines.find((m) => m.id === mid));
  const machineName = machine?.name || mid;
  const ports = session?.ports;
  // A server runs in a new tab of the session's terminal workspace: a session without one has nowhere to start it.
  const startable = Boolean(session?.workspace_id) && sessionCan(session, "terminal");
  const [servers, setServers] = useState<PreviewServers | null>(null);
  const [phase, setPhase] = useState<Phase>({ kind: "loading" });
  const [confirm, setConfirm] = useState<PreviewOption | null>(null);
  const [starting, setStarting] = useState(false);
  const [other, setOther] = useState(false);
  const options = useMemo(() => previewOptions(servers, ports ?? []), [servers, ports]);
  const menu = useMenu();

  // `current` says whether the caller still wants the reply: one that comes back after the panel moved on changes nothing.
  const load = useCallback(async (current: () => boolean = () => true) => {
    try {
      const res = await api<PreviewServers>(`/machines/${enc(mid)}/preview/servers?cwd=${enc(cwd)}`);
      if (current()) setServers(res);
      return res;
    } catch (e) {
      if (!current()) return null;
      if (e instanceof ApiError && e.code === "node_outdated") setPhase({ kind: "old" });
      else setPhase({ kind: "failed", error: errorText(e) });
      return null;
    }
  }, [mid, cwd]);

  const show = useCallback(
    (o: LiveTarget) => {
      remember(mid, sid, o.port, o.path);
      setPhase({ kind: "live", ...o });
    },
    [mid, sid],
  );

  // first: the servers, then the one asked for (a link), the one shown last time, or the first running one
  useEffect(() => {
    let gone = false;
    void load().then((res) => {
      if (gone || !res) return;
      const target = pickInitialServer(res, ports, mid, sid, port, path);
      if (target) show(target);
      else setPhase({ kind: "choose" });
    });
    return () => {
      gone = true;
    };
    // the session's ports change as it runs: only the first look picks
  }, [load, mid, sid, port, path, show]);

  // waiting for a started server: its port, every 1.5 s, for 90 s. One read at a time and none while the tab is hidden;
  // a reply that comes back after Cancel (or any other phase) is dropped, so it can't open the page or fail the panel.
  useEffect(() => {
    if (phase.kind !== "starting") return;
    const o = phase.option;
    let stopped = false;
    let reading = false;
    const timer = setInterval(async () => {
      if (reading || document.visibilityState === "hidden") return;
      reading = true;
      const res = await load(() => !stopped);
      reading = false;
      // no reply: load already moved the panel to failed or old
      if (stopped || !res) return;
      const now = previewOptions(res, ports ?? []).find((x) => x.port === o.port);
      if (now?.listening) show({ port: o.port, path: o.path, name: o.name });
      else if (Date.now() - phase.since > 90_000) {
        toast(t("preview.start_slow", { name: o.name, port: o.port }), "error");
        setPhase({ kind: "choose" });
      }
    }, 1500);
    return () => {
      stopped = true;
      clearInterval(timer);
    };
  }, [phase, load, ports, show]);

  const start = async (o: PreviewOption) => {
    if (!startable || !session) return;
    setStarting(true);
    try {
      const res = await api<{ pane: string; terminal: string; port: number }>(`/machines/${enc(mid)}/preview/start`, {
        method: "POST",
        json: { cwd, name: o.name, workspace: session.workspace_id, kind: session.space_kind || session.host || "" },
      });
      setConfirm(null);
      setPhase({ kind: "starting", option: o, terminal: res.terminal, since: Date.now() });
    } catch (e) {
      toast(t("preview.start_failed", { name: o.name, error: errorText(e) }), "error");
    } finally {
      setStarting(false);
    }
  };

  const items: MenuItem[] = [
    ...options.map((o) => ({
      key: o.key,
      label: o.name,
      hint: `:${o.port}`,
      detail: o.listening ? o.title && o.title !== o.name ? o.title : undefined : t("preview.not_running"),
      icon: "web" as const,
      checked: phase.kind === "live" && phase.port === o.port,
      radio: true,
      onSelect: () => (o.listening ? show({ port: o.port, path: o.path, name: o.name }) : o.command ? setConfirm(o) : undefined),
    })),
    { key: "other", label: t("preview.other_port"), icon: "plus", divider: options.length > 0, onSelect: () => setOther(true) },
  ];
  const live = phase.kind === "live" ? phase : null;
  const title = live ? live.name : t("preview.title");
  const subtitle = live ? `${machineName} · localhost:${live.port}` : machineName;

  return (
    <div className="flex min-h-0 flex-1 flex-col" data-preview-panel>
      <PanelHeader
        title={title}
        subtitle={subtitle}
        actions={
          (options.length > 0 || live) && (
            <button
              type="button"
              onClick={menu.open}
              aria-haspopup="menu"
              className="flex h-7 shrink-0 items-center gap-1 rounded-[8px] px-2 text-[12px] font-medium whitespace-nowrap text-ink-2 transition-colors hover:bg-hover hover:text-ink"
            >
              {t("preview.servers")}
              <Icon name="chevron" size={12} />
            </button>
          )
        }
      />
      {menu.anchor && <Menu items={items} anchor={menu.anchor} onClose={menu.close} align="right" width={260} header={t("preview.servers_header")} />}
      {live ? (
        <PreviewFrame
          key={`${live.port}`}
          mid={mid}
          sid={sid}
          cwd={cwd}
          port={live.port}
          path={live.path}
          machineName={machineName}
          onPath={(p) => remember(mid, sid, live.port, p)}
          onGone={() => {
            void load();
            setPhase({ kind: "choose" });
          }}
        />
      ) : phase.kind === "loading" ? (
        <div className="flex flex-1 items-center justify-center gap-2 text-[12.5px] text-ink-3">
          <Spinner />
          {t("preview.loading")}
        </div>
      ) : phase.kind === "old" ? (
        <Empty icon="info" title={t("preview.old_title")} detail={<Words>{t("preview.old_detail", { machine: machineName })}</Words>} />
      ) : phase.kind === "failed" ? (
        <Empty icon="info" title={t("preview.load_failed")} detail={phase.error} action={<Button icon="retry" onClick={() => void load().then((r) => r && setPhase({ kind: "choose" }))}>{t("preview.retry")}</Button>} />
      ) : phase.kind === "starting" ? (
        <Empty
          icon="play"
          title={t("preview.starting", { name: phase.option.name })}
          detail={<Words>{t("preview.starting_detail", { port: phase.option.port })}</Words>}
          action={
            <div className="flex items-center gap-2">
              <Spinner />
              {phase.terminal && (
                <Button tone="quiet" icon="terminal" onClick={() => navigate({ name: "terminal", mid, id: phase.terminal })}>
                  {t("preview.show_terminal")}
                </Button>
              )}
              <Button tone="quiet" onClick={() => setPhase({ kind: "choose" })}>
                {t("preview.cancel")}
              </Button>
            </div>
          }
        />
      ) : (
        <PreviewChoose servers={servers} options={options} canStart={startable} onShow={show} onStart={setConfirm} onOther={() => setOther(true)} />
      )}
      <StartServerDialog option={confirm} machineName={machineName} starting={starting} onClose={() => setConfirm(null)} onStart={(o) => void start(o)} />
      <OtherPortDialog open={other} onClose={() => setOther(false)} onOpen={(p) => show({ port: p, path: "/", name: `:${p}` })} />
    </div>
  );
}
