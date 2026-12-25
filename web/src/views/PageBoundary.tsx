import { Component, lazy, Suspense, type ErrorInfo, type ReactNode } from "react";
import { Button } from "../ui/atoms";
import { EmptyHead } from "../ui/PageHead";
import { t } from "../i18n";
import { isChunkError, recoverChunk } from "../lib/chunk-error";
import { reportBoundary } from "../lib/error-reports";

const Details = lazy(() => import("./PageFailureDetails")
  .then((module) => ({ default: module.PageFailureDetails }))
  .catch(() => ({ default: () => <></> })));

interface State {
  failed: boolean;
  error: unknown;
  stack?: string | null;
}

/** `bar`: the page's bar is in what it holds, and a page that failed keeps one. */
export class PageBoundary extends Component<{ children: ReactNode; page: string; bar?: boolean }, State> {
  state: State = { failed: false, error: null };

  static getDerivedStateFromError(error: unknown): State {
    return { failed: true, error, stack: null };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    this.setState({ stack: info.componentStack });
    reportBoundary(error, "page_boundary", isChunkError(error), info.componentStack);
    recoverChunk(error);
  }

  componentDidUpdate(prev: { page: string }) {
    if (prev.page !== this.props.page && this.state.failed) this.setState({ failed: false, error: null, stack: null });
  }

  render() {
    if (!this.state.failed) return this.props.children;
    const chunk = isChunkError(this.state.error);
    return <>
      {this.props.bar && <EmptyHead />}
      <div role="alert" className="flex h-full flex-col items-center justify-center gap-3 overflow-auto p-ring px-4 py-6 text-center">
        <div className="flex flex-col gap-2">
          <p className="text-card-title font-medium text-ink">{chunk ? t("pageboundary.chunk_title") : t("pageboundary.error_title")}</p>
          <p className="max-w-sm text-meta text-ink-2">{chunk ? t("pageboundary.chunk_body") : t("pageboundary.error_body")}</p>
        </div>
        <Button onClick={() => location.reload()}>{t("pageboundary.reload")}</Button>
        <Suspense fallback={null}><Details error={this.state.error} stack={this.state.stack} /></Suspense>
      </div>
    </>;
  }
}
