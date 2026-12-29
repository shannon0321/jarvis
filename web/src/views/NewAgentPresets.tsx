// New agent's presets (#2134's recent setups, once a computer is picked): the launcher, model, permission mode and effort
// of the latest starts on it, each once (lib/recent-setups.ts). A tap puts one back in the model pill and the mode chip;
// the computer and the folder stay as the steps before chose them. Full access is said in its warning colour.
import { speedTitle } from "../lib/model-speed";
import { presetKey, type RecentSetup } from "../lib/recent-setups";
import { namedLauncher, providerIdNote, providerTitle, type Named } from "../lib/provider-names";
import { BYPASS_MODE, effortTitle, modeTitle } from "../lib/session-actions";
import { cx } from "../ui/atoms";
import { Icon } from "../ui/icons";
import { t } from "../i18n";

/** What a preset says, part by part: the launcher by its display name (#5029; the configuration's default when it has
 *  none), the model, Claude Code's mode, the effort. */
function presetParts(s: RecentSetup, names: Named[]): { text: string; bypass?: boolean }[] {
  const claude = s.agent_type === "claude";
  const parts: { text: string; bypass?: boolean }[] = [{ text: s.launcher ? providerTitle(namedLauncher(s.launcher, names)) : t("newagent.follow_model_settings") }];
  if (s.model) parts.push({ text: s.model });
  if (claude && s.mode) parts.push({ text: modeTitle(s.mode), bypass: s.mode === BYPASS_MODE });
  if ((claude || s.agent_type === "codex") && s.effort) parts.push({ text: effortTitle(s.effort) });
  if (s.speed) parts.push({ text: speedTitle(s.speed) });
  return parts;
}

export function NewAgentPresets({ presets, names, picked, onPick }: {
  presets: RecentSetup[];
  /** What a launcher ID is called (#5029). */
  names: Named[];
  /** The preset the form holds (presetKey); "": none. */
  picked: string;
  onPick: (setup: RecentSetup) => void;
}) {
  return (
    <div data-testid="new-agent-presets" className="mt-2.5 flex min-w-0 items-center gap-2">
      <span className="shrink-0 text-label text-ink-3">{t("newagent.presets")}</span>
      <div className="-m-ring flex min-w-0 flex-1 gap-1.5 overflow-x-auto scroll-p-ring p-ring scrollbar-none">
        {presets.map((s) => {
          const on = picked === presetKey(s);
          const parts = presetParts(s, names);
          const id = s.launcher ? providerIdNote(namedLauncher(s.launcher, names)) : "";
          return (
            <button
              key={presetKey(s)}
              type="button"
              data-preset
              data-bypass={parts.some((p) => p.bypass) || undefined}
              aria-pressed={on}
              title={[parts.map((p) => p.text).join(" · "), id].filter(Boolean).join("\n")}
              onClick={() => onPick(s)}
              className={cx(
                "flex h-7 max-w-64 shrink-0 items-center gap-1 rounded-full px-2.5 text-label whitespace-nowrap transition-[background-color,box-shadow] duration-150 pointer-coarse:h-9",
                on ? "bg-accent-tint font-medium text-ink shadow-btn" : "bg-surface text-ink-2 shadow-btn hover:bg-hover hover:text-ink",
              )}
            >
              <span className="min-w-0 truncate">
                {parts.map((p, i) => (
                  <span key={i} className={cx(p.bypass && "font-medium text-red")}>
                    {i > 0 && " · "}
                    {p.bypass && <Icon name="warning" size={11} className="mr-0.5 inline-block align-[-1px]" />}
                    {p.text}
                  </span>
                ))}
              </span>
            </button>
          );
        })}
      </div>
    </div>
  );
}
