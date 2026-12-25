// The assistant's new-chat calendar and its usage dialog load together on the lazy entry.
import { useEffect, useState } from "react";
import { t } from "../../i18n";
import { fetchUsageDays, hasDailyUsage, type UsageDays } from "../../lib/usage-history";
import { Dialog } from "../../ui/atoms";
import { TokenCalendarGrid } from "./TokenCalendarGrid";
import TokenUsage from "./TokenUsagePage";

/** As many days as the new-chat page's column can show. */
const READ_DAYS = 40 * 7;

/** The days, read on mount and when the tab comes back to the front. */
function useUsageDays(): UsageDays | null {
  const [data, setData] = useState<UsageDays | null>(null);
  useEffect(() => {
    let live = true;
    const read = () => fetchUsageDays(READ_DAYS).then((u) => live && setData(u), () => {}); // an older hub: no card
    read();
    const onVisible = () => document.visibilityState === "visible" && read();
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      live = false;
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, []);
  return data;
}

export default function TokenCalendar() {
  const data = useUsageDays();
  const [opened, setOpened] = useState(false);
  return (
    <>
      <TokenCalendarGrid data={data} onOpenUsage={() => setOpened(true)} />
      {hasDailyUsage(data) && <Dialog open={opened} onClose={() => setOpened(false)} title={t("tokencalendar.title")} width={720}>
        {opened && <TokenUsage />}
      </Dialog>}
    </>
  );
}
