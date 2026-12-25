import { useEffect, useState } from "react";
import { t } from "../../../i18n";
import type { Conflict } from "../../../lib/file-ops";
import { shortPath } from "../../../lib/format";
import { Button, Dialog } from "../../../ui/atoms";
import type { NameAsk } from "./file-name-conflict";

/** "x already exists": replace it, keep both, or skip; with more waiting, the same for the rest too. */
export function FileNameConflict({ ask }: { ask: NameAsk | null }) {
  const [all, setAll] = useState(false);
  useEffect(() => setAll(false), [ask?.name, ask?.dir]);
  const answer = (c: Conflict | null) => ask?.answer(c, all);
  return (
    <Dialog
      open={Boolean(ask)}
      onClose={() => answer(null)}
      title={t("files-ops.exists_title")}
      footer={
        <>
          <Button tone="quiet" onClick={() => answer(null)}>
            {t("files-ops.skip")}
          </Button>
          <Button onClick={() => answer("keep")}>{t("files-ops.keep_both")}</Button>
          <Button tone="primary" onClick={() => answer("replace")}>
            {t("files-ops.replace")}
          </Button>
        </>
      }
    >
      <p className="text-[13px] leading-relaxed text-ink-2">{ask && t("files-ops.exists_body", { name: ask.name, dir: shortPath(ask.dir) })}</p>
      {ask && ask.more > 0 && (
        <label className="mt-3 flex items-center gap-2 text-[12.5px] text-ink-2">
          <input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} className="accent-[var(--accent)]" />
          {t("files-ops.same_for_rest", { count: ask.more })}
        </label>
      )}
    </Dialog>
  );
}
