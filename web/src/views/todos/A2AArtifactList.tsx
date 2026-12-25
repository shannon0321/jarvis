// What an A2A task produced (A2ATasks' expanded row): each artifact with its parts, text as written (clipped), data as
// indented JSON (clipped), a web link opened in a new tab without a handle back on this page, bytes only by their count.
import { t } from "../../i18n";
import type { A2AArtifactView, A2APartView } from "../../lib/peer-a2a";
export function A2AArtifactList({ artifacts }: { artifacts: A2AArtifactView[] }) {
  if (artifacts.length === 0) return <p className="text-meta text-ink-3">{t("outbox.a2a_no_artifacts")}</p>;
  return (
    <ul className="flex flex-col gap-2" aria-label={t("outbox.a2a_artifacts")}>
      {artifacts.map((a) => (
        <li key={a.id} className="flex flex-col gap-1.5 rounded-control bg-inset p-2.5" data-a2a-artifact={a.id}>
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="min-w-0 break-words text-label font-medium text-ink">{a.name || a.id}</span>
          </div>
          {a.description && <p className="break-words text-meta text-ink-2">{a.description}</p>}
          {a.parts.map((part, i) => <A2APart key={i} part={part} />)}
        </li>
      ))}
    </ul>
  );
}

function A2APart({ part }: { part: A2APartView }) {
  const clipped = part.clipped && <span className="block text-submeta text-ink-3">{t("outbox.a2a_part_clipped")}</span>;
  switch (part.kind) {
    case "data":
      return (
        <div data-a2a-part="data">
          <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-chip bg-surface p-2 font-mono text-submeta text-ink-2">{part.text}</pre>
          {clipped}
        </div>
      );
    case "url":
      return part.href ? (
        <a data-a2a-part="url" href={part.href} target="_blank" rel="noopener noreferrer" className="break-all text-meta text-accent-ink underline underline-offset-2">
          {part.text}
        </a>
      ) : (
        <span data-a2a-part="url" className="break-all font-mono text-meta text-ink-2">{part.text}</span>
      );
    case "raw":
      return (
        <span data-a2a-part="raw" className="text-meta text-ink-3">
          {part.mediaType ? t("outbox.a2a_part_bytes_typed", { count: part.bytes ?? 0, type: part.mediaType }) : t("outbox.a2a_part_bytes", { count: part.bytes ?? 0 })}
        </span>
      );
    default:
      return (
        <div data-a2a-part="text">
          <p className="whitespace-pre-wrap break-words text-meta text-ink">{part.text}</p>
          {clipped}
        </div>
      );
  }
}
