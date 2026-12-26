// The alert sheet's section for a Mac the assistant cannot drive now: what stops its desktop and its browser, in the words
// the computer's page uses, then the live screen (to unlock it or click Allow from here) and that page, at the section
// that puts it right.
import { t } from "../../i18n";
import { browserView } from "../../lib/browser";
import { computerView, GRANT_HINT, screenPath, showsScreen, type MachineComputer } from "../../lib/computer";
import { peripheralBlocks, type PeripheralBlock } from "../../lib/machine-alerts";
import { href, navigate } from "../../lib/router";
import type { Machine } from "../../lib/types";
import { Button } from "../../ui/atoms";
import { SheetPart } from "./AlertParts";

function computerText(c: MachineComputer, reason: PeripheralBlock["reason"]): string {
  if (reason === "screen_locked") return t("machines-alerts.peripheral_locked");
  if (reason === "not_ready" && c.desktop === "away" && c.installed !== false) return t("machines-alerts.peripheral_away");
  const v = computerView(c, true);
  return v.kind === "granted" ? GRANT_HINT : "text" in v ? v.text : "";
}

function blockText(m: Machine, { part, reason }: PeripheralBlock): string {
  if (part === "computer") return computerText(m.computer!, reason);
  const v = browserView(m.browser!, true);
  return "text" in v ? v.text : "";
}

export function PeripheralSection({ machine: m }: { machine: Machine }) {
  const blocks = peripheralBlocks(m);
  const parts = [...new Set(blocks.map((b) => b.part))];
  const screen = showsScreen(m);
  return (
    <>
      <SheetPart part="what">
        {!parts.length && <p className="text-meta text-ink-2">{t("machines-alerts.peripheral_ready")}</p>}
        <ul className="space-y-2">
          {parts.map((part) => (
            <li key={part} data-blocked={part} className="rounded-control bg-field px-3 py-2">
              <p className="text-meta font-medium text-ink">{part === "computer" ? t("machines-computersection.title") : t("machines-browsersection.title")}</p>
              {blocks.filter((b) => b.part === part).map((b) => (
                <p key={b.reason} className="mt-0.5 break-words text-meta text-ink-2">{blockText(m, b)}</p>
              ))}
            </li>
          ))}
        </ul>
      </SheetPart>
      {parts.length > 0 && (
        <>
          <SheetPart part="why">
            <p className="text-meta leading-relaxed text-ink-2">{t("machines-alerts.peripheral_why")}</p>
          </SheetPart>
          <SheetPart part="do">
            <div className="flex flex-wrap gap-2">
              {screen && (
                <Button tone="primary" icon="monitor" href={screenPath(m.id)} title={t("machines-machinedetail.screen_hint")} testId="view-screen">
                  {t("machines-machinedetail.screen")}
                </Button>
              )}
              <Button tone={screen ? "secondary" : "primary"} onClick={() => navigate(`${href({ name: "machine", mid: m.id }, "")}#${parts[0]}`)} testId="computer-settings">
                {t("machines-alerts.peripheral_settings")}
              </Button>
            </div>
          </SheetPart>
        </>
      )}
    </>
  );
}
