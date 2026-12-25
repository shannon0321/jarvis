import { Component, type ErrorInfo, type ReactNode } from "react";
import { t } from "../../i18n";
import { reportRowError } from "../../lib/error-reports";

export class RowBoundary extends Component<{ children: ReactNode; row: unknown }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    reportRowError(error, info.componentStack);
  }

  componentDidUpdate(prev: typeof this.props) {
    if (this.state.failed && prev.row !== this.props.row) this.setState({ failed: false });
  }

  render() {
    return this.state.failed
      ? <p role="status" className="rounded-control border border-line bg-surface px-3 py-2 text-meta text-ink-2">{t("chat-chatview.row_unavailable")}</p>
      : this.props.children;
  }
}
