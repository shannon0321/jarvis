// The levels of thinking, over the value of the row under a message box (ModelPill.tsx): one press opens them, the next one chooses.
// They are for what the next message runs on: the setup that waits for it, else the one that runs. What there is to choose and what a
// choice sends are the model panel's own (ui/model-panel), which has the same levels beside each of its models.
import { t } from "../../i18n";
import { modelKey, shownEffort } from "../../lib/model-panel";
import { isCurrentModel } from "../../lib/model-switch";
import { effortTitle } from "../../lib/session-actions";
import { Menu, type MenuItem } from "../../ui/atoms";
import type { ModelPanelProps } from "../../ui/model-panel/ModelPanel";
import { usePanelStore } from "../../ui/model-panel/store";

export function LevelMenu({ providers, state, scope, onPick, onApplyCurrent, anchor, onClose }: Pick<ModelPanelProps, "providers" | "state" | "scope" | "onPick" | "onApplyCurrent" | "anchor" | "onClose">) {
  const { setOverride } = usePanelStore(scope);
  const setup = state.pending ?? state.current;
  const provider = providers.find((p) => p.id === setup?.provider);
  const model = setup && (provider?.models?.find((m) => m.id === setup.model) ?? provider?.models?.find((m) => isCurrentModel(m, setup.model)));
  const now = setup && (model ? shownEffort(setup, model) : setup.effort);
  // one that is set stays in sight, whether the model still lists it or not
  const levels = [...new Set([...(model?.efforts ?? []), ...(now ? [now] : [])])];
  // a setup that waits is picked anew as a whole, which waits for the turn to end as every pick does
  const why = model?.effortUnavailable || state.pending && state.busy;
  const reads = !model && (provider?.error || provider?.loading && t("chat-modelpill.loading"));
  const note = why || model?.effortNote || reads || !model?.efforts.length && t("ui-modelpanel.no_levels");
  const choose = async (effort: string) => {
    if (!setup || !provider || !model) return;
    if (await (state.pending ? onPick({ ...setup, effort }) : onApplyCurrent?.({ effort }))) setOverride(provider.id, modelKey(model), { effort });
  };
  const items: MenuItem[] = [
    ...levels.map((effort): MenuItem => ({
      key: effort, label: effortTitle(effort), hint: effort === model?.defaultEffort ? t("ui-modelpanel.recommended") : undefined,
      radio: true, checked: effort === now, disabled: !model || Boolean(why), onSelect: () => choose(effort),
    })),
    ...(note ? [{ key: "note", label: note, note: true, dim: true, onSelect: () => {} }] : []),
  ];
  return <Menu anchor={anchor} onClose={onClose} side="top" align="right" width={200} header={t("ui-modelpanel.effort")} items={items} />;
}
