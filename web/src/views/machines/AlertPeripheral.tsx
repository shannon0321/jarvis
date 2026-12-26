// The alert sheet's section for a computer whose peripherals (desktop, browser, or Android phone) the assistant
// cannot drive right now: what stops each part, in the words the computer's page uses, then the live screen (when
// Mac desktop/browser needs it) and the computer's page at the section that puts it right.
import { t } from "../../i18n";
import { browserView } from "../../lib/browser";
import { computerView, GRANT_HINT, screenPath, showsScreen, type MachineComputer } from "../../lib/computer";
import { androidPresentation, peripheralBlocks, type PeripheralBlock } from "../../lib/machine-alerts";
import { href, navigate } from "../../lib/router";
import type { Machine, MachineAndroid } from "../../lib/types";
import { Button } from "../../ui/atoms";
import { SheetPart } from "./AlertParts";

function computerText(c: MachineComputer, reason: PeripheralBlock["reason"]): string {
  if (reason === "screen_locked") return t("machines-alerts.peripheral_locked");
  if (reason === "not_ready" && c.desktop === "away" && c.installed !== false) return t("machines-alerts.peripheral_away");
  const v = computerView(c, true);
  return v.kind === "granted" ? GRANT_HINT : "text" in v ? v.text : "";
}

function blockText(m: Machine, android: MachineAndroid | undefined, { part, reason }: PeripheralBlock): { text: string; command?: string } {
  if (part === "computer") return { text: computerText(m.computer!, reason) };
  if (part === "browser") {
    const v = browserView(m.browser!, true);
    return { text: "text" in v ? v.text : "" };
  }
  const v = android ? androidPresentation(android, m.os || m.system?.name) : null;
  if (!v) return { text: "" };
  const text = v.detail && v.detail !== v.summary ? `${v.summary} — ${v.detail}` : v.summary;
  return { text, command: v.command };
}

function partTitle(part: PeripheralBlock["part"]): string {
  switch (part) {
    case "computer": return t("machines-computersection.title");
    case "browser": return t("machines-browsersection.title");
    case "android": return t("machines-androidsection.title");
  }
}

export function PeripheralSection({ machine: m, android }: { machine: Machine; android?: MachineAndroid }) {
  const blocks = peripheralBlocks(m, android);
  const parts = [...new Set(blocks.map((b) => b.part))];
  const screen = showsScreen(m) && parts.some((p) => p !== "android");
  return (
    <>
      <SheetPart part="what">
        {!parts.length && <p className="text-meta text-ink-2">{t("machines-alerts.peripheral_ready")}</p>}
        <ul className="space-y-2">
          {parts.map((part) => (
            <li key={part} data-blocked={part} className="rounded-control bg-field px-3 py-2">
              <p className="text-meta font-medium text-ink">{partTitle(part)}</p>
              {blocks.filter((b) => b.part === part).map((b) => {
                const detail = blockText(m, android, b);
                return (
                  <div key={b.reason} className="mt-0.5 flex flex-col gap-1.5">
                    <p className="break-words text-meta text-ink-2">{detail.text}</p>
                    {detail.command && (
                      <code className="block max-w-full overflow-x-auto rounded-control bg-inset px-2.5 py-1.5 font-mono text-label text-ink shadow-hairline select-text">
                        {detail.command}
                      </code>
                    )}
                  </div>
                );
              })}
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
