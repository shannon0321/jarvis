// The header every side panel draws (views/SidePanel.tsx). Kept out of SidePanel, which loads the panels, so a panel
// never imports the module that imports it.
import { BackButton } from "./PageHead";

/** The way back to what the panel stands on, a title (and a quieter line under it), and actions, which can ask how wide the bar is
 *  (`@container/bar`). Of what has no room the line under the title goes first, then the label of the way back, the title last. */
export function PanelHeader({ title, subtitle, actions }: { title: React.ReactNode; subtitle?: React.ReactNode; actions?: React.ReactNode }) {
  return (
    <header className="@container/bar flex h-12 shrink-0 items-center gap-2.5 border-b border-line px-4 max-sm:px-3">
      <BackButton />
      <div className="min-w-0 flex-1 basis-auto">
        <div className="truncate text-[14px] leading-snug font-medium tracking-[-0.01em] text-ink">{title}</div>
        {subtitle && <div className="w-0 min-w-full truncate text-[11.5px] leading-tight text-ink-3">{subtitle}</div>}
      </div>
      {actions}
    </header>
  );
}
