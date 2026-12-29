import { t } from "../../i18n";
import { launcherBlock } from "../../lib/launcher-health";
import { followedBinding, pickerLauncher } from "../../lib/launcher-models";
import { formatFollowDetail } from "../../lib/new-agent-follow";
import { launcherTitle, namedLauncher } from "../../lib/provider-names";
import { providersPath } from "../../lib/readiness";
import { navigate } from "../../lib/router";
import { BYPASS_MODE, BYPASS_WARNING } from "../../lib/session-actions";
import { settingsHref } from "../../lib/settings-href";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { ProviderName } from "../../ui/ProviderName";
import { LauncherBlockedHelp } from "../LauncherBlockedHelp";
import { NewAgentMode } from "../NewAgentMode";
import { NewAgentModel, useModelList } from "../NewAgentModel";
import { NewAgentPresets } from "../NewAgentPresets";
import { UltracodeStartRow } from "../chat/Ultracode";
import { Pill } from "../settings/SettingsParts";
import type { useNewAgentModel } from "./use-new-agent-model";
import type { ReactNode } from "react";

type Model = ReturnType<typeof useNewAgentModel>;

type ModelActions = {
  model: Model;
  onDismiss: () => void;
  focusMessage: () => void;
};

export function NewAgentModelPicker({ open, mid, manager, model, onDismiss, focusMessage }: ModelActions & {
  open: boolean;
  mid: string;
  manager?: string;
}) {
  const { catalog, choice, launcher } = model;
  const defaultRuns = catalog.unified && catalog.ready ? pickerLauncher("", followedBinding("", catalog.configured)) : "";
  const defaultList = useModelList(open ? mid : "", defaultRuns).list;
  const defaultBlock = defaultRuns ? launcherBlock(catalog.launchers.find((l) => l.name === defaultRuns)) : null;
  const followDetail = formatFollowDetail(catalog.configured, defaultRuns, defaultList, [...catalog.launchers, ...catalog.providerNames]);

  const showSettings = (href: string) => {
    onDismiss();
    navigate(href);
  };

  return (
    <>
      <span className="flex min-w-0 shrink justify-end" data-testid="new-agent-model">
        <NewAgentModel
          mid={mid}
          manager={manager}
          launchers={catalog.launchers}
          ready={catalog.ready}
          onRetry={catalog.failure ? () => { catalog.retry(); focusMessage(); } : undefined}
          choice={choice}
          context={model.context}
          runs={launcher}
          configured={catalog.configured}
          unavailable={catalog.skipped}
          follow={catalog.unified ? { label: t("newagent.follow_row"), active: choice.launcher === "", detail: followDetail, warning: defaultBlock?.reason } : undefined}
          fallback={catalog.modelDefault || t("chat-modelpill.default_model")}
          ultracode={model.ultracodeShown ? (
            <div data-testid="new-agent-ultracode">
              <UltracodeStartRow on={model.ultracode} onChange={model.setUltracode} blocked={model.ultracodeBlocked} />
            </div>
          ) : undefined}
          ultracodeOn={model.ultracodeShown && !model.ultracodeBlocked && model.ultracode}
          onChoice={model.pickModel}
          onFollow={() => model.pickModel({ launcher: "", model: "", effort: "" })}
          onHelp={(name) => {
            if (catalog.skipped.some((launcher) => launcher.name === name)) showSettings(providersPath(name));
            else model.setHelpFor(name);
          }}
          onConfigure={() => showSettings(settingsHref("models", null, false, null, "providers"))}
        />
      </span>
      {model.modes.options.length > 0 && <NewAgentMode value={model.permissionMode} modes={model.modes} onChange={model.pickMode} />}
    </>
  );
}

export function NewAgentModelNotes({ model, onDismiss, focusMessage }: ModelActions) {
  const { catalog, launcher, entry, models, dropped, helpFor, setHelpFor } = model;
  const names = [...catalog.launchers, ...catalog.providerNames];
  const runsBlock = launcher ? launcherBlock(entry) : null;
  const helpLauncher = helpFor ? catalog.launchers.find((l) => l.name === helpFor) : undefined;
  const helpBlock = helpLauncher ? launcherBlock(helpLauncher) : null;
  const modelFailed = launcher && models.list === undefined && models.error && !models.loading;
  const bypass = model.permissionMode === BYPASS_MODE;
  const hasNotes = bypass || dropped || catalog.failure || modelFailed || runsBlock;

  return (
    <>
      {model.speed.blocked && (models.list !== undefined || models.error) && (
        <p role="alert" className="mt-2 text-label text-red">
          {t("newagent.speed_unavailable")}{" "}
          <button type="button" className="touch-hit h-8 text-accent-ink" onClick={() => model.pickModel({ ...model.choice, speed: undefined })}>
            {t("newagent.inherit_speed")}
          </button>
        </p>
      )}
      {model.context.problem && <p role="alert" className="mt-2 text-label text-red">{model.context.problem}</p>}
      {hasNotes && (
        <div aria-live="polite" className="mt-2 flex flex-col gap-1">
          {bypass && <Note data-testid="new-agent-bypass" icon="warning" tone="red">{BYPASS_WARNING}</Note>}
          {dropped && (
            <Note data-testid="new-agent-dropped" icon="info">{t("newagent.carry_dropped", { name: dropped.name, computer: dropped.computer })}</Note>
          )}
          {catalog.failure && (
            <Note data-testid="new-agent-launchers-failed" icon="warning" tone="orange">
              {t("newagent.launchers_failed")} <span className="text-ink-3">{catalog.failure}</span>{" "}
              <button type="button" onClick={() => { catalog.retry(); focusMessage(); }} className="touch-hit whitespace-nowrap text-accent-ink hover:underline">
                {t("newagent.retry")}
              </button>
            </Note>
          )}
          {modelFailed && (
            <Note data-testid="new-agent-models-failed" icon="warning" tone="orange">{t("newagent.models_failed")}</Note>
          )}
          {runsBlock && (
            <Note data-testid="new-agent-blocked" icon="warning" tone="orange">
              <Pill tone="orange">{t("newagent.runs_this_time")}</Pill>{" "}
              <ProviderName of={namedLauncher(launcher, names)} className="text-ink-2" idClassName="text-[11px]" /> <span className="text-ink-3">{runsBlock.reason}</span>{" "}
              <button
                type="button"
                aria-expanded={helpFor === launcher}
                aria-controls={helpFor === launcher ? "new-agent-blocked-help" : undefined}
                aria-label={t("newagent.how_to_fix_named", { name: launcherTitle(launcher, names) })}
                onClick={() => setHelpFor((current) => current === launcher ? "" : launcher)}
                className="whitespace-nowrap text-accent-ink hover:underline"
              >
                {t("newagent.how_to_fix")}
              </button>
            </Note>
          )}
        </div>
      )}
      {helpLauncher && helpBlock && (
        <LauncherBlockedHelp
          launcher={helpLauncher}
          block={helpBlock}
          onTryAnyway={() => model.pickModel({ launcher: helpLauncher.name, model: "", effort: "" })}
          onAddProvider={() => {
            onDismiss();
            navigate("/settings?tab=models&add=1");
          }}
          onClose={() => setHelpFor("")}
        />
      )}
      {model.presets.length > 0 && (
        <NewAgentPresets presets={model.presets} names={names} picked={model.pickedPreset} onPick={(setup) => { model.pickPreset(setup); focusMessage(); }} />
      )}
    </>
  );
}

function Note({ icon, tone, children, ...rest }: { icon: "info" | "warning"; tone?: "orange" | "red"; children: ReactNode; "data-testid"?: string }) {
  return (
    <p {...rest} className={cx("flex min-w-0 items-start gap-1.5 text-submeta leading-snug", tone === "orange" ? "text-orange" : tone === "red" ? "text-red" : "text-ink-3")}>
      <Icon name={icon} size={12} className="mt-px shrink-0" />
      <span className="min-w-0 [overflow-wrap:anywhere]">{children}</span>
    </p>
  );
}
