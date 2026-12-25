// What the bar over the page in the middle begins with.
import { showSidebar } from "../lib/handoff";
import { IconButton } from "../ui/atoms";
import { BackButton, usePhonePage } from "../ui/PageHead";
import { useMissionPart } from "./cockpit/mission-context";
import { t } from "../i18n";

/** Opens the sidebar on a narrow screen, where it is a drawer; it says how much waits for you, the rail's own number. The way to
 *  Main stands after it, or on a phone the way back in its place. */
export function SidebarButton() {
  const waiting = useMissionPart((mission) => mission.needs.length);
  const label = t("chat-chatview.sidebar");
  return <>
    {!usePhonePage()?.under && <span className="relative flex shrink-0 max-sm:z-1 lg:hidden">
      <IconButton icon="sidebar" nav label={waiting ? t("shellswitch.waiting_label", { label, count: waiting }) : label} onClick={showSidebar} className="max-sm:-ml-2 max-sm:size-11! max-sm:focus-ring-inset" />
      {waiting > 0 && <span aria-hidden data-sidebar-waiting className="pointer-events-none absolute -top-1 -right-1 max-sm:top-0.5 max-sm:right-0.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-field px-1 text-[10px] leading-none font-semibold text-attention tabular-nums ring-2 ring-page">{waiting}</span>}
    </span>}
    <BackButton />
  </>;
}
