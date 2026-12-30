import { t } from "../../i18n";
import { Button, Loading } from "../../ui/atoms";

export function TaskPageEnd({ loading, error, more, refresh }: {
  loading: boolean; error?: string; more?: () => void; refresh: () => void;
}) {
  if (loading) return <Loading />;
  if (error) return <div role="alert" className="text-meta text-red">
    {error}<Button tone="quiet" className="min-h-11" onClick={refresh}>{t("rooms.try_again")}</Button>
  </div>;
  return more && <Button tone="quiet" className="min-h-11" onClick={more}>{t("rooms-tasks.more")}</Button>;
}
