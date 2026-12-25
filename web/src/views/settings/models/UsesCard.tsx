// Settings › Models, first half, with what it says it from: the main chat runs what its next message runs on, and its panel
// is the one under its box; the Agents' setups come from the tiers of the model profile in use, which the main chat changes,
// so "Change" writes the sentence into its box; what a new Agent starts on otherwise and the small jobs are saved here.
import { useEffect, useRef, useState } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { computerIcon } from "../../../lib/computer-icon";
import { mainConversation } from "../../../lib/conversation-role";
import { mainRecovery, nothingToRevert, revertMainModel } from "../../../lib/main-recovery";
import { providerName, type ModelBinding, type ModelConfigurationBody, type ModelPurpose } from "../../../lib/model-config";
import { agentSetups, launcherOf, readsSame, USE, type ReadSetup, type ShownSetup } from "../../../lib/model-uses";
import { prefillPersona } from "../../../lib/outbox";
import { blockingStep, readinessChanged, useReadiness } from "../../../lib/readiness";
import { effortTitle } from "../../../lib/session-actions";
import { getSession, useStore } from "../../../lib/store";
import type { MainRecovery } from "../../../lib/types";
import { toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { lazyOverlay } from "../../../ui/LazyOverlay";
import { useAssistantModel } from "../../chat/conversation-model";
import type { ModelNames } from "./names";
import { Runs, Use } from "./Uses";

const UsePanel = lazyOverlay(() => import("./UsePanel").then((m) => m.UsePanel));

interface UsesProps {
  manager: string;
  config: ModelConfigurationBody;
  names: ModelNames;
  /** A use was saved: the configuration is read again. */
  onChanged: () => void;
}

const inWords = (s: ShownSetup) => [s.model, s.effort && effortTitle(s.effort)].filter(Boolean).join(" · ");

export function UsesCard({ manager, config, names, onChanged }: UsesProps) {
  const [changing, setChanging] = useState<{ id: string; name: string; anchor: HTMLElement } | null>(null);
  const use = (id: string) => config.purposes.find((p) => p.id === id);
  const reads = (b: ModelBinding | undefined): ReadSetup => {
    const launcher = launcherOf(b?.provider);
    if (launcher) return names.read(launcher, b?.model, b?.effort);
    const other = b?.model || providerName(b?.provider, config.providers);
    return { engine: "", model: other || t("settings-models.not_set"), unset: !other, account: "" };
  };
  const changes = (p: ModelPurpose, name: string) => (anchor: HTMLElement) => setChanging((now) => (now?.id === p.id ? null : { id: p.id, name, anchor }));
  const main = use(USE.main) ?? use(USE.chats), chats = use(USE.chats), agents = use(USE.agents), small = use(USE.small);
  const setups = agentSetups(config.tiers ?? [], agents?.effective, names.read);
  const purpose = changing && use(changing.id);
  return (
    <>
      <div className="divide-y divide-line rounded-card bg-surface shadow-card">
        {main && <MainUse manager={manager} names={names} own={reads(main.effective)} schedules={chats && reads(chats.effective)}
          onChange={changes(main, t("settings-models.main"))} onChangeSchedules={chats && changes(chats, t("settings-models.schedule"))} />}
        {setups.length > 0 && (
          <Use name={t("settings-models.agents")}>
            {setups.map((s) => {
              const kinds = [...s.kinds, ...(s.isDefault ? [t("settings-models.agents_default")] : [])].join(t("settings-models.comma"));
              return <Runs key={s.key} setup={setups.some((o) => o !== s && readsSame(o, s)) ? { ...s, via: names.accountName(s.account) } : s} name={kinds}
                about={s.kinds.length ? kinds : t("settings-models.agents_default_only")}
                onChange={s.kinds.length ? () => void prefillPersona(t("settings-models.ask_agents", { kinds, setup: inWords(s) })) : agents && changes(agents, t("settings-models.agents"))} />;
            })}
          </Use>
        )}
        {small && <Use name={t("settings-models.small")}><Runs setup={reads(small.effective)} about={t("settings-models.small_about")} name={t("settings-models.small")} onChange={changes(small, t("settings-models.small"))} /></Use>}
      </div>
      {changing && purpose && <UsePanel manager={manager} purpose={purpose} name={changing.name} providers={config.providers} anchor={changing.anchor} onClose={() => setChanging(null)} onSaved={onChanged} />}
    </>
  );
}

/** The main chat, and a line of their own for scheduled tasks where they run on something else. */
function MainUse({ manager, names, own, schedules, onChange, onChangeSchedules }: {
  manager: string;
  names: ModelNames;
  /** What the configuration has for it, for before it has a conversation. */
  own: ReadSetup;
  schedules?: ReadSetup;
  onChange: (anchor: HTMLElement) => void;
  onChangeSchedules?: (anchor: HTMLElement) => void;
}) {
  const assistant = useStore((s) => s.assistant), conversation = mainConversation(assistant);
  const session = useStore(() => (conversation?.mid ? getSession(conversation.mid, conversation.sid) : undefined));
  const { pill, picker, setup } = useAssistantModel(session, true);
  const machine = session?.machine_id ?? assistant?.machine_id;
  const computer = useStore((s) => (s.machines.length > 1 ? s.machines.find((m) => m.id === machine) : undefined));
  const blocked = blockingStep(useReadiness().readiness)?.title;
  const live = session && setup && pill?.onModel;
  const shown = live ? { ...names.read(setup.provider, setup.model, setup.effort || pill.current.effort), engine: pill.current.engine, engineLabel: pill.current.engineLabel } : own;
  const together = !schedules || readsSame(shown, schedules);
  return (
    <>
      <Use name={t("settings-models.main")}>
        <Runs setup={shown} name={t("settings-models.main")} onChange={live ? pill.onModel : onChange} changeRef={live ? pill.modelRef : undefined}
          about={<>{t(together ? "settings-models.main_about" : "settings-models.main_about_only")}{computer && <>{" · "}<span className="inline-flex items-center gap-1 align-bottom whitespace-nowrap"><Icon name={computerIcon(computer)} size={13} />{computer.name}</span></>}</>}>
          {blocked && <p className="text-red">{blocked}</p>}
          <WayBack manager={manager} names={names} now={shown} />
        </Runs>
        {picker}
      </Use>
      {!together && <Use name={t("settings-models.schedule")}><Runs setup={schedules} about={t("settings-models.schedule_about")} name={t("settings-models.schedule")} onChange={onChangeSchedules} /></Use>}
    </>
  );
}

/** Nothing while the main chat answers on what it has. After a change that no answer has proved yet: that, and the setup it
 *  last answered on, one press away. */
function WayBack({ manager, names, now }: { manager: string; names: ModelNames; now: ShownSetup }) {
  const [recovery, setRecovery] = useState<MainRecovery | null>(null);
  const [busy, setBusy] = useState(false);
  const asked = useRef(0);
  const at = `${manager}\n${inWords(now)}`;
  const read = () => {
    const n = ++asked.current;
    // it is one way out among others: a hub that does not answer it says nothing here
    void mainRecovery(manager).then((r) => { if (n === asked.current) setRecovery(r); }, () => {});
  };
  // a change of what it runs on starts its trial, and the first answer ends it
  useEffect(() => {
    read();
    return () => void asked.current++;
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `at` stands for whose it is and what it runs on
  }, [at]);
  const good = recovery?.can_revert ? recovery.last_known_good : null;
  if (!recovery?.probation && !good) return null;
  const last = good && names.read(good.launcher, good.model, good.effort);
  const back = async () => {
    setBusy(true);
    const n = ++asked.current;
    try {
      const r = await revertMainModel(manager);
      toast(t("lib-readiness.revert_done"), "ok");
      void readinessChanged();
      if (n === asked.current) setRecovery(r);
    } catch (e) {
      if (nothingToRevert(e)) read();
      toast(nothingToRevert(e) ? t("lib-readiness.revert_nothing") : t("lib-readiness.revert_failed", { error: errorText(e) }), nothingToRevert(e) ? "info" : "error");
    } finally {
      setBusy(false);
    }
  };
  return (
    <p data-main-trial className="text-attention">
      {recovery?.probation && t("settings-models.trial")}
      {recovery?.probation && last && " · "}
      {last && <button type="button" disabled={busy} aria-busy={busy || undefined} onClick={() => void back()} className="font-medium text-ink underline decoration-line-strong underline-offset-4 transition-colors duration-(--dur-touch) hover:decoration-current disabled:opacity-60">
        {t("settings-models.go_back", { setup: last.model === now.model ? inWords(last) : last.model })}
      </button>}
    </p>
  );
}
