import { t } from "../i18n";
import { Button, copyText } from "../ui/atoms";
import { errorCategory, webBuild } from "../lib/error-diagnostics";
import { exceptionFrames } from "../lib/error-reports";

const NAMES = ["Error", "TypeError", "ReferenceError", "RangeError", "SyntaxError", "URIError", "EvalError", "AggregateError", "ChunkLoadError"];

/** Never echo arbitrary text, URL paths, or names from a thrown value or from a React component stack. */
function errorDiagnostic(error: unknown, stack: string | null | undefined) {
  const name = error instanceof Error && NAMES.includes(error.name) ? error.name : "Error";
  const category = errorCategory(error);
  const reactCode = error instanceof Error && category === "react_render"
    ? /^Minified React error #(\d{1,4})\b/.exec(error.message)?.[1] : undefined;
  const positions = (stack ?? "").slice(0, 8192).split("\n").flatMap((line, i) => {
    if (!line.trim()) return [];
    const position = /:(\d{1,8}):(\d{1,8})\)?\s*$/.exec(line);
    return [position ? `#${i} · ${position[1]}:${position[2]}` : `#${i}`];
  }).slice(0, 6);
  return { name, category, reactCode, positions, build: typeof document === "undefined" ? "" : webBuild(document) };
}

function rangeDescription(error: unknown): string | undefined {
  if (!(error instanceof RangeError)) return undefined;
  // Match the full engine message and return catalog text. A prefix could be followed by private data.
  switch (error.message) {
    case "Invalid time value": return t("page-failure.detail_invalid_time");
    case "Maximum call stack size exceeded": return t("page-failure.detail_stack_limit");
    case "Invalid array length": return t("page-failure.detail_array_length");
    case "Invalid count value": return t("page-failure.detail_repeat_count");
  }
}

function details(diagnostic: ReturnType<typeof errorDiagnostic>, error: unknown) {
  const descriptions = {
    chunk_load: t("page-failure.detail_resource"),
    null_access: t("page-failure.detail_missing_value"),
    react_render: diagnostic.reactCode ? t("page-failure.detail_react_code", { code: diagnostic.reactCode }) : t("page-failure.detail_render"),
    render: t("page-failure.detail_render"),
  };
  return [
    [t("page-failure.detail_name"), diagnostic.name],
    [t("page-failure.detail_message"), rangeDescription(error) ?? descriptions[diagnostic.category]],
    [t("page-failure.detail_exception_stack"), exceptionFrames(error).reverse().map(({ function: name, file, line, column }) =>
      `${name ? name + " " : ""}${file}:${line}:${column}`).join("\n") || t("page-failure.detail_unavailable")],
    [t("page-failure.detail_stack"), diagnostic.positions.join("\n") || t("page-failure.detail_unavailable")],
    [t("page-failure.detail_build"), diagnostic.build || t("page-failure.detail_unavailable")],
  ];
}

export function PageFailureDetails({ error, stack }: { error: unknown; stack?: string | null }) {
  const rows = details(errorDiagnostic(error, stack), error);
  return (
    <details className="w-full max-w-sm rounded-card border border-line bg-surface text-left">
      <summary className="touch-hit cursor-pointer rounded-card px-3 py-3 text-meta text-ink-2">{t("page-failure.details")}</summary>
      <div className="px-3 pb-3">
        <dl className="grid gap-2">
          {rows.map(([label, value]) => <div key={label}>
            <dt className="text-meta font-medium text-ink-2">{label}</dt>
            <dd className="whitespace-pre-wrap break-words text-meta text-ink">{value}</dd>
          </div>)}
        </dl>
        <Button className="mt-3" onClick={() => void copyText(rows.map(([label, value]) => `${label}: ${value}`).join("\n"))}>
          {t("page-failure.copy")}
        </Button>
      </div>
    </details>
  );
}
