import { backgroundCommandTitle, legacyTimeoutTitle } from "./background-command-title";
import type { BackgroundTaskItem, ContextTelemetry, Session } from "./types";

export function overviewContextReading(session: Session): ContextTelemetry {
  const native = session.facets?.context_telemetry;
  const meter = session.facets?.context;
  const measured = meter && meter.source !== "estimated" && meter.used > 0 ? meter.used : undefined;
  return {
    ...native,
    context_window: native?.context_window ?? (native?.state ? undefined : meter?.window || session.context_window),
    used_tokens: native?.used_tokens ?? (native?.state ? undefined : measured ?? session.context_tokens),
    input_tokens: native?.input_tokens ?? meter?.input_tokens ?? session.input_tokens,
    cached_input_tokens: native?.cached_input_tokens ?? meter?.cache_read_tokens ?? session.cache_read_tokens,
    cache_write_tokens: native?.cache_write_tokens ?? session.cache_write_tokens,
    output_tokens: native?.output_tokens ?? meter?.output_tokens,
    reasoning_tokens: native?.reasoning_tokens ?? session.reasoning_tokens,
  };
}

export function overviewBackgroundTasks(session: Session, receipts: readonly BackgroundTaskItem[] = []): BackgroundTaskItem[] {
  const tasks = new Map<string, BackgroundTaskItem>();
  const read = new Map(receipts.map((task) => [task.id, task]));
  for (const task of session.facets?.background_tasks?.items ?? []) {
    const receipt = read.get(task.id);
    const command = task.detail_command || receipt?.detail_command || "";
    const title = !task.title || task.title === task.id || legacyTimeoutTitle(task.title) ? receipt?.title : task.title;
    tasks.set(task.id, { ...task, title: task.kind === "subagent" ? task.title : backgroundCommandTitle(title, command, task.id), detail_command: command || undefined,
      started_at: task.started_at ?? receipt?.started_at });
  }
  for (const [running, rows] of [[true, session.background], [false, session.background_ended?.toReversed()]] as const) {
    for (const task of rows ?? []) {
      if (task.kind !== "shell" || !task.id || tasks.has(task.id)) continue;
      const receipt = read.get(task.id);
      const command = task.command || receipt?.detail_command || "";
      const description = legacyTimeoutTitle(task.description) ? receipt?.title : task.description || receipt?.title;
      const duration = Date.parse(task.ended_at ?? "") - Date.parse(task.started_at ?? "");
      const stopped = ["canceled", "cancelled", "killed", "stopped", "interrupted", "shutdown"].includes(task.status ?? "");
      tasks.set(task.id, {
        id: task.id,
        kind: task.background_kind || "async_command",
        title: backgroundCommandTitle(description, command, task.id),
        detail_command: command || undefined,
        started_at: task.started_at,
        duration_ms: !running && duration > 0 ? duration : undefined,
        status: running ? "running" : stopped ? "stopped"
          : task.status === "failed" || task.status === "errored" || task.exit_code ? "failed" : "completed",
        can_stop: running && Boolean(task.can_stop),
      });
    }
  }
  for (const task of receipts) {
    const current = tasks.get(task.id);
    if (!current) tasks.set(task.id, task);
    else if (current.status === "running" && task.status !== "running") {
      tasks.set(task.id, { ...current, status: task.status, duration_ms: task.duration_ms, can_stop: false });
    }
  }
  return [...tasks.values()];
}
