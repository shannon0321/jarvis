import { isPlanItem, planSnapshots, type PlanSnapshot } from "./agent-plan";
import { isCardActionItem } from "./card-action-input";
import { engineSwitchOf } from "./engine-switch";
import { sourceKey } from "./message-source";
import { attachedAgentNotices, isEmptyLifecycleNotice } from "./task-association";
import { isSubagentLifecycle, nativeReference, segmentRef, toolAssociations, type ToolAssociations } from "./tool-association";
import { localInput, type TimelineItem } from "./timeline-inputs";
import { stepPosition, type Segment, type Step } from "./timeline-types";
import { transcriptProse } from "./transcript-prose";
import { inputOrigin, isUserInput, parseUserText } from "./turn-input";
import { blockOrder } from "./turn-position";
import { countUsage } from "./turn-usage";
import type { Item } from "./types";
import { withoutViewErrors } from "./visible-exchanges";

const GENERIC_TASK_UPDATE_LITERAL = new Set(["A background task has an update", "后台任务有更新"]); // i18n-ignore: Hub notice text

export function isGenericTaskUpdateText(text?: string): boolean {
  const trimmed = (text ?? "").trim();
  return !trimmed || GENERIC_TASK_UPDATE_LITERAL.has(trimmed);
}

export function isGenericTaskUpdateLiteral(text?: string): boolean {
  return GENERIC_TASK_UPDATE_LITERAL.has((text ?? "").trim());
}

export function taskInventoryPulse(it: Item): boolean {
  const { native, notice, task, subagent } = it.facets ?? {};
  if (it.kind !== "notice") return false;
  // A command's captured output already belongs to its result. Older companions copied it onto a task notice too.
  if (task?.kind === "shell" && it.tool_use_id && !it.task && !it.wake) return true;
  if (native?.type === "system" && native.name === "background_tasks_changed") return true;
  const text = it.text?.trim() ?? "";
  const noDetail = !it.task && !it.wake && !it.compact && !it.model_refusal && !it.facets?.plan &&
    !task?.title && !task?.command && !task?.output_file && !subagent?.summary;
  if (isGenericTaskUpdateLiteral(text) && noDetail) return true;
  return notice?.code === "task_update" && isGenericTaskUpdateText(text) && noDetail &&
    (!task?.status || task.status === "running" || task.status === "waiting") &&
    (!subagent?.status || subagent.status === "running" || subagent.status === "waiting");
}

export function viewFeedbackOnly(it: Item): boolean {
  return it.role === "user" && it.kind === "text" && !!it.text?.includes("<persona-view-errors") && !withoutViewErrors(it.text).trim();
}

function isUsageLimitWarningNotice(it: Item): boolean {
  const notice = it.kind === "notice" ? it.facets?.notice : undefined;
  return notice?.code === "usage_limit_warning" ||
    (notice?.code === "usage_limit" && notice.args?.status === "allowed_warning");
}

function resetsUsageLimitWarning(it: Item): boolean {
  if (it.kind !== "notice" || isUsageLimitWarningNotice(it)) return false;
  const { native, notice } = it.facets ?? {};
  return (native?.type === "rate_limit_event" && !!native.name && native.name !== "allowed_warning") ||
    notice?.code === "usage_limit";
}

export function segments(items: Item[], planOffset = 0): Segment[] {
  const links = toolAssociations(items);
  return projectSegments(items, links, planSnapshots(items, planOffset, links));
}

export function projectSegments(items: TimelineItem[], links: ToolAssociations, plans: ReadonlyMap<string, PlanSnapshot>): Segment[] {
  const attached = attachedAgentNotices(items, links);
  const out: Segment[] = [];
  let cur: Segment | null = null;
  let lastUserEntry = "";

  const open = (id: string): Segment => {
    const s: Segment = { id, steps: [], tools: 0, thoughts: 0, replies: 0, folds: [] };
    out.push(s);
    return s;
  };

  let usageWarningShown = false;
  for (const it of items) {
    if (resetsUsageLimitWarning(it)) usageWarningShown = false;
    if (attached.has(it.id) || (!it.facets?.plan && isEmptyLifecycleNotice(it))) continue; // what its subagent used: chatLines counts it where it was launched
    if (viewFeedbackOnly(it) || taskInventoryPulse(it)) continue;
    if (isUsageLimitWarningNotice(it)) {
      if (usageWarningShown) continue;
      usageWarningShown = true;
    }
    if (isUserInput(it)) {
      usageWarningShown = false;
      const entry = it.id.split("#")[0];
      const optimistic = it[localInput];
      if (optimistic) {
        cur = open("seg:" + it.id);
        const { msg, clientMessageID, localOrder, logicalInputSeq, delivery } = optimistic;
        cur.user = { ...msg, client_msg_id: clientMessageID, input: { clientMessageID, localOrder, logicalInputSeq, delivery } };
        cur.start = msg.ts;
        lastUserEntry = entry;
        continue;
      }
      if (isCardActionItem(it)) {
        if (cur?.actionInput && !cur.user && entry === lastUserEntry && !cur.steps.length && !cur.answer && !cur.actionInput.rawInput.some((i) => i.id === it.id)) {
          cur.actionInput.rawInput.push(it);
          continue;
        }
        cur = open(`seg:${it.id}`);
        cur.actionInput = { id: it.id, ts: it.ts, client_msg_id: it.client_msg_id || undefined, rawInput: [it] };
        cur.start = it.ts;
        lastUserEntry = entry;
        continue;
      }
      if (cur?.user?.injected && entry === lastUserEntry && !cur.steps.length && !cur.answer && !cur.user.rawInput!.some((i) => i.id === it.id)) {
        cur.user.rawInput!.push(it);
        if (it.kind === "image") cur.user.images.push(it);
        continue;
      }
      const { injected, source, origin } = inputOrigin(it);
      if (injected) {
        // The line stands for the input; the complete original remains available in the supervision trace.
        cur = open(`seg:${it.id}`);
        cur.user = { id: it.id, text: injected.line, images: [], ts: it.ts, contexts: [], injected, source, origin, rawInput: [it] };
        cur.start = it.ts;
        lastUserEntry = entry;
        continue;
      }
      const parsed = it.kind === "text" ? parseUserText(it.text ?? "", source) : undefined;
      if (parsed && !source && !parsed.text && !parsed.contexts.length && !parsed.files.length && !parsed.photos.length) continue;
      // blocks of one transcript line (text + its images) are one message
      if (!cur || !cur.user || cur.user.injected || entry !== lastUserEntry || cur.steps.length || cur.answer) {
        cur = open(`seg:${it.id}`);
        cur.user = { id: it.id, text: "", images: [], queued: it.queued, ts: it.ts, contexts: [], from: it.from || undefined, source, origin, rawInput: [it] };
        cur.start = it.ts;
      } else {
        cur.user.rawInput!.push(it);
      }
      lastUserEntry = entry;
      cur.user!.client_msg_id ??= it.client_msg_id || undefined;
      if (it.client_msg_id && !source && !it.from) {
        cur.user!.input ??= { clientMessageID: it.client_msg_id, itemID: cur.user!.id,
          logicalInputSeq: it.seq, delivery: "recorded" };
      }
      if (it.kind === "image") cur.user!.images.push(it);
      else {
        const p = parsed!;
        cur.user!.text = cur.user!.text ? `${cur.user!.text}\n${p.text}` : p.text;
        for (const c of p.contexts) {
          if (c.kind === "message-source") continue;
          // a real switch is the divider, not a chip; a block that only looks like one (pasted, naming no engines) stays a chip
          const sw = engineSwitchOf(c);
          if (sw) cur.engineSwitch ??= sw;
          else cur.user!.contexts.push(c);
        }
        if (p.files.length) cur.user!.files = [...(cur.user!.files ?? []), ...p.files];
        if (p.photos.length) cur.user!.photos = [...new Set([...(cur.user!.photos ?? []), ...p.photos])];
      }
      continue;
    }
    if (!cur) {
      cur = open(`seg:${it.id}`);
      cur.start = it.ts;
    }
    if (it.ts) cur.end = it.ts;
    countUsage(cur, it);
    if (cur.ttftMs === undefined && typeof it.ttft_ms === "number" && Number.isFinite(it.ttft_ms) && it.ttft_ms >= 0) {
      cur.ttftMs = it.ttft_ms;
    }
    const progress = it.facets?.progress;
    if (it.kind !== "thinking" && progress?.phase === "thinking" && progress.redacted) {
      const id = it.id + "@thinking";
      cur.steps.push({ kind: "thinking", id, item: { ...it, id, kind: "thinking", text: undefined } });
    }
    switch (it.kind) {
      case "tool_use": {
        const child = links.activities.get(it.id);
        const call = nativeReference(it);
        const use = call && call !== it.tool_use_id ? { ...it, tool_use_id: call } : it;
        const st: Extract<Step, { kind: "tool" }> = {
          kind: "tool", id: it.id, use, child,
          result: links.results.get(it.id),
          images: links.images.get(it.id) ?? [],
        };
        const snapshot = plans.get(it.id);
        if (snapshot || isPlanItem(it)) st.plan = { snapshot };
        cur.steps.push(st);
        cur.tools++;
        break;
      }
      case "tool_result": {
        if (links.owners.has(it.id)) break;
        const snapshot = plans.get(it.id);
        if (snapshot) cur.steps.push({ kind: "notice", id: it.id, item: it, plan: { snapshot } });
        else cur.steps.push({ kind: "tool_result", id: it.id, item: it });
        break;
      }
      case "image":
        if (!links.owners.has(it.id)) cur.steps.push({ kind: "image", id: it.id, item: it });
        break;
      case "visualization":
        cur.steps.push({ kind: "visualization", id: it.id, item: it });
        break;
      case "thinking":
        // an empty thought (Claude Code mostly writes them without words) still shows as "Thinking Ns"
        cur.steps.push({ kind: "thinking", id: it.id, item: it });
        if (it.text?.trim()) cur.thoughts++;
        break;
      case "text": {
        const text = transcriptProse(it.text ?? "");
        if (text) cur.steps.push({ kind: "text", id: it.id, item: text === it.text ? it : { ...it, text } });
        break;
      }
      case "notice": {
        if (isSubagentLifecycle(it)) {
          if (!links.owners.has(it.id)) {
            const child = it.facets!.subagent!;
            const use = { ...it, tool_use_id: nativeReference(it) || segmentRef(it, child.id) };
            const result = links.results.get(it.id) ?? (child.relation === "spawn" ? undefined : it);
            cur.steps.push({ kind: "tool", id: it.id, use, images: [], child: links.activities.get(it.id), ...(result ? { result } : {}) });
            cur.tools++;
          }
          break;
        }
        cur.steps.push({ kind: "notice", id: it.id, item: it,
          ...(it.facets?.plan ? { plan: { snapshot: plans.get(it.id) } } : {}) });
        break;
      }
      case "fold":
        cur.steps.push({ kind: "fold", id: it.id, item: it });
        cur.folds.push(it);
        if (it.fold) {
          cur.tools += it.fold.tools;
          cur.thoughts += it.fold.thoughts;
          if (it.fold.until) cur.end = it.fold.until;
        }
        break;
    }
  }

  // the answer: the last thing the agent said in the segment
  for (const s of out) {
    // Cached transcripts can carry a lazy media slot alongside its saved photo.
    // Match within this input after grouping, regardless of block arrival order.
    const photos = s.user?.photos;
    if (s.user && photos?.length && s.user.images.length) {
      s.user.images = s.user.images.filter((item) => {
        const slot = item.image?.lazy && !item.image.data && /#media(\d+)$/.exec(item.id);
        return !slot || Number(slot[1]) >= photos.length;
      });
    }
    for (let i = s.steps.length - 1; i >= 0; i--) {
      const st = s.steps[i];
      if (st.kind === "text") {
        s.answer = st.item;
        s.steps.splice(i, 1);
        break;
      }
    }
    s.replies = s.steps.filter((x) => x.kind === "text").length;
  }
  return groupSourceLabels(out.filter((s) => s.user || s.actionInput || s.steps.length || s.answer || s.usage));
}

/** Keep consecutive provenance labels quiet without hiding any individual message. */
export function groupSourceLabels(segs: Segment[]): Segment[] {
  let previous: string | undefined;
  for (const seg of segs) {
    const source = seg.user?.source;
    if (source && seg.user) {
      const key = sourceKey(source);
      seg.user.continuedSource = previous === key;
      previous = key;
    } else previous = undefined;
    if (seg.steps.length || seg.answer) previous = undefined;
  }
  return segs;
}

/** A segment's steps with its answer back in its place: what lib/work-groups.ts groups. */
export function exchangeSteps(s: Segment): Step[] {
  if (!s.answer) return s.steps;
  const a = s.answer;
  const at = s.steps.findIndex((st) => blockOrder(stepPosition(st), a) > 0);
  const step: Step = { kind: "text", id: a.id, item: a };
  return at < 0 ? [...s.steps, step] : [...s.steps.slice(0, at), step, ...s.steps.slice(at)];
}

/** Presentation identity for an exchange without input: a fold and its real nonzero block share the source sequence. */
export function segmentIdentity(s: Segment): string {
  if (s.user || s.actionInput) return s.id;
  const first = s.steps[0];
  let seq = first ? (stepPosition(first).seq) : undefined;
  if (s.answer && (seq === undefined || s.answer.seq < seq)) seq = s.answer.seq;
  return seq !== undefined && Number.isFinite(seq) ? `exchange-${seq}` : s.id;
}
