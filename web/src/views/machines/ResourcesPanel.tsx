import { useEffect, useState } from "react";
import { formatList, t } from "../../i18n";
import { api, errorText } from "../../lib/api";
import { fromShownManager, onManagerChoice } from "../../lib/manager-choice";
import { prefillPersona } from "../../lib/outbox";
import { onHubEvent } from "../../lib/store";
import { documentPage, visiblePoll } from "../../lib/visible-poll";
import { Button, Loading } from "../../ui/atoms";
import { decodeResources, type ResourceJob, type ResourceStatus } from "./resource-status";

export type { ResourceJob, ResourceStatus } from "./resource-status";

function ageSeconds(at: string | undefined, now = Date.now()) {
  const parsed = at ? Date.parse(at) : NaN;
  return Number.isFinite(parsed) && parsed > 0 ? Math.max(0, Math.floor((now - parsed) / 1000)) : null;
}

export function jobAgeSeconds(job: ResourceJob, now: number) {
  return ageSeconds(job.enqueued_at, now) ?? ageSeconds(job.started_at, now);
}

/** The shared runners and their queues, live. The main conversation changes the registry (persona_settings
 *  machines.resources), so the button writes that request, with the runners registered now, into the main chat's box. */
export function ResourcesPanel() {
  const [resources, setResources] = useState<ResourceStatus[] | null>(null);
  const [error, setError] = useState("");
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    let dead = false;
    let generation = 0;
    const load = async () => {
      const request = ++generation;
      if (!dead) setNow(Date.now());
      try {
        const result = await api<{ resources: ResourceStatus[] }>("/resources");
        if (!dead && request === generation) { setResources(result.resources); setError(""); setNow(Date.now()); }
      } catch (e) { if (!dead && request === generation) setError(errorText(e)); }
    };
    const choice = onManagerChoice(() => { setResources(null); void load(); });
    const stop = visiblePoll(() => void load(), 15_000, documentPage);
    const off = onHubEvent("resources", (event) => {
      if ((event.manager != null && typeof event.manager !== "string") || !fromShownManager(event)) return;
      const next = decodeResources(event.resources);
      if (!next) return;
      ++generation;
      setError("");
      setResources(next);
      setNow(Date.now());
    });
    return () => { dead = true; stop(); off(); choice(); };
  }, []);
  const ask = () => void prefillPersona(resources?.length
    ? t("resources.ask_text", { list: formatList(resources.map((r) => `${r.id} ×${r.capacity}`), { type: "conjunction", style: "narrow" }) })
    : t("resources.ask_text_empty"));
  return <section className="space-y-4" aria-label={t("resources.title")}>
    <div className="flex flex-wrap items-center gap-3">
      <h2 className="font-semibold text-ink">{t("resources.title")}</h2>
      <Button tone="quiet" icon="chat" disabled={resources === null} onClick={ask}>{t("resources.ask")}</Button>
    </div>
    {error && <p role="alert" className="text-red">{error}</p>}
    {resources === null && !error && <Loading />}
    {resources?.length === 0 && <p className="text-ink-2">{t("resources.empty")}</p>}
    {resources?.map((resource) => <ResourceCard key={resource.id} resource={resource} now={now} />)}
  </section>;
}

export function ResourceCard({ resource, now }: { resource: ResourceStatus; now: number }) {
  const mirror = resource.mirror_state;
  const age = ageSeconds(mirror.observed_at, now);
  const stale = mirror.unknown || age === null || age > 30;
  const queue = mirror.queue;
  const jobs = [...(queue?.running ?? []), ...(queue?.waiting ?? [])];
  return <article className="space-y-3 rounded-control border border-line bg-surface p-4">
    <h3 className="font-semibold text-ink">{resource.id}</h3>
    <p className="text-ink-2">{t("resources.capacity", { used: queue?.running.length ?? t("resources.unknown"), capacity: queue?.slots ?? resource.capacity })}</p>
    <p role={stale ? "status" : undefined} className={stale ? "text-attention" : "text-ink-2"}>
      {age === null ? t("resources.never") : t(stale ? "resources.stale" : "resources.fresh", { seconds: age })}
    </p>
    {jobs.length > 0 && <div className="overflow-x-auto"><table className="w-full text-left">
      <caption className="sr-only">{t("resources.queue")}</caption>
      <thead className="text-ink-2"><tr>{["ticket", "project", "commit", "groups", "waiting", "start"].map((key) => <th key={key} className="p-2 font-medium">{t(`resources.${key}`)}</th>)}</tr></thead>
      <tbody>{jobs.map((job, index) => <tr key={job.ticket || job.run || `${job.slot ?? "q"}-${job.position ?? index}`} className="border-t border-line">
        <td className="p-2">{job.ticket || job.run || t("resources.unknown")}{job.duplicate_of && <span className="block text-attention">{t("resources.duplicate", { ticket: job.duplicate_of })}</span>}</td>
        <td className="p-2">{job.project}</td><td className="p-2 font-mono">{job.commit || t("resources.unknown")}</td>
        <td className="p-2">{job.groups.join(", ")}</td>
        <td className="p-2">{jobAgeSeconds(job, now) === null ? t("resources.unknown") : t("resources.seconds", { seconds: jobAgeSeconds(job, now)! })}</td>
        <td className="p-2">{job.position ? t("resources.position", { position: job.position }) : t("resources.running")}</td>
      </tr>)}</tbody>
    </table></div>}
    {!queue && <p className="text-ink-2">{t("resources.unknown")}</p>}
    {resource.leases.filter((lease) => lease.state === "queued" || lease.state === "granted").map((lease) => <p key={lease.id} className="text-ink-2">
      {lease.holder.label || lease.holder.machine} · {t(`resources.${lease.state}`)}
      {!!lease.joiners?.length && <> · {t("resources.joined", { count: lease.joiners.length })}</>}
    </p>)}
    {mirror.raw && <details><summary>{t("resources.raw")}</summary><pre className="overflow-x-auto whitespace-pre-wrap text-ink-2">{mirror.raw}</pre></details>}
  </article>;
}
