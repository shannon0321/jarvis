// An address that is no page of the app (lib/router.ts "not-found"): a mistyped one, or one left from an older version.
// Said plainly, with the way to Main, instead of another page drawn under
// the wrong address (web usability audit item 42). A lazy page: only such an address loads it, and its words (the
// not-found namespace) stay off the first screen.
import { t } from "../i18n";
import { navigate } from "../lib/router";
import { Button } from "../ui/atoms";
import { EmptyHead } from "../ui/PageHead";
import { Empty } from "./session/files/parts";

export function NotFound() {
  return (
    <div className="flex h-full flex-col">
      <EmptyHead />
      <div className="flex min-h-0 flex-1 flex-col pb-[10vh]" role="status">
        <Empty
          icon="search"
          title={t("not-found.page_title")}
          detail={t("not-found.page_detail")}
          action={<Button tone="secondary" icon="chat" onClick={() => navigate({ name: "persona" })}>{t("not-found.page_back")}</Button>}
        />
      </div>
    </div>
  );
}
