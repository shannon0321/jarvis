import { useState, type ComponentProps } from "react";
import { t } from "../../i18n";
import { firstDispatchInput } from "../../lib/dispatch-input";
import { directly, openTask } from "../../lib/handoff";
import { navigate } from "../../lib/router";
import { WorkProcessCard } from "../../ui/WorkProcessCard";
import type { HandoffWake } from "./Handoff";

type Props = Omit<ComponentProps<typeof WorkProcessCard>, "badge" | "badgeData" | "onClick"> & {
  wake: HandoffWake;
  agent?: { mid: string; sid: string };
  todo?: string;
};

export function WorkHandoffCard({ wake, agent, todo, ...card }: Props) {
  const [opening, setOpening] = useState(false);
  const open = async () => {
    if (!agent) {
      if (todo) openTask(todo);
      return;
    }
    if (opening) return;
    const from = location.href;
    setOpening(true);
    const at = wake === "created" ? await firstDispatchInput(agent.mid, agent.sid) : undefined;
    setOpening(false);
    if (location.href === from) {
      const to = { name: "session", ...agent, at } as const;
      navigate(to, false, directly(to));
    }
  };
  const badge = wake === "created" ? t("assistant-tasks.work_dispatch") : t(`assistant-tasks.handoff_wake_${wake}`);
  return <WorkProcessCard {...card} badge={badge} badgeData={{ "data-handoff-wake": wake }} onClick={agent || todo ? open : undefined} />;
}
