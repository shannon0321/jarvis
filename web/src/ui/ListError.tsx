// A list whose read failed (DESIGN_SYSTEM.md 3.8): unified danger Notice with explicit Retry action.
import { Button } from "./atoms";
import { Notice } from "./ErrorNotice";
import { t } from "../i18n";

export function ListError({ text, onRetry, retrying = false }: { text: string; onRetry: () => void; retrying?: boolean }) {
  return (
    <div className="px-2 py-2">
      <Notice
        tone="danger"
        compact
        role="alert"
        message={text}
        actions={<Button size="sm" disabled={retrying} onClick={onRetry}>{t(retrying ? "sidebar.loading" : "sidebar.retry")}</Button>}
      />
    </div>
  );
}
