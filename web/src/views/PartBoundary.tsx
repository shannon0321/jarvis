import { Component, Fragment, type ErrorInfo, type ReactNode } from "react";
import { t } from "../i18n";
import { isChunkError, recoverChunk } from "../lib/chunk-error";
import { reportBoundary } from "../lib/error-reports";
import { Button } from "../ui/atoms";
import { Notice } from "../ui/ErrorNotice";

/** Keeps a failing part of a page to itself (a question's card, a section of a to-do): a notice with Retry, which draws it
 *  again, or with Reload where its chunk did not load (lib/lazy-page.ts). A new `resetKey` (another question or to-do)
 *  draws it again too. */
export class PartBoundary extends Component<{ children: ReactNode; resetKey?: string; className?: string }, { failed: boolean; chunk: boolean; attempt: number }> {
  state = { failed: false, chunk: false, attempt: 0 };

  static getDerivedStateFromError(error: unknown) {
    return { failed: true, chunk: isChunkError(error) };
  }

  componentDidUpdate(prev: { resetKey?: string }) {
    if (this.state.failed && prev.resetKey !== this.props.resetKey) this.setState({ failed: false });
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    reportBoundary(error, "todo_part_boundary", isChunkError(error), info.componentStack);
    recoverChunk(error);
  }

  render() {
    if (!this.state.failed) return <Fragment key={this.state.attempt}>{this.props.children}</Fragment>;
    return (
      <Notice tone="danger" compact role="alert" className={this.props.className ?? "mt-2"} data-testid="todo-part-failed" message={t("todos.part_failed")}
        actions={this.state.chunk ? <Button size="sm" onClick={() => location.reload()}>{t("pageboundary.reload")}</Button>
          : <Button size="sm" onClick={() => this.setState(({ attempt }) => ({ failed: false, attempt: attempt + 1 }))}>{t("todos.retry")}</Button>} />
    );
  }
}
