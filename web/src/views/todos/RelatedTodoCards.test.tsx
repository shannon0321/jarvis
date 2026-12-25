import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { t } from "../../i18n";
import type { Todo } from "../../lib/todos";
import { todoView } from "../../test-support/todo-view";
import { RelatedTodoCards } from "./RelatedTodoCards";

const at = "2026-12-01T00:00:00Z";
const closed = (id: string, line?: string): Todo => ({ id, title: id, created_at: at, updated_at: at, done_at: at, view: { ...todoView("completed"), ...line && { line: { key: line } } } });
const draw = (todo: Todo) => renderToStaticMarkup(<RelatedTodoCards peers={[todo]} onSelect={() => {}} />);

it("draws a related task that another one took over as that, not as done", () => {
  expect(draw(closed("made"))).toMatch(/bg-green|text-green/);
  expect(draw(closed("replaced", "superseded"))).toContain(t("cockpit.superseded"));
  expect(draw(closed("replaced", "superseded"))).not.toMatch(/bg-green|text-green/);
});
