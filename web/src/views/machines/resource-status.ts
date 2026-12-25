export interface ResourceJob {
  ticket: string; run?: string; slot?: number; project: string; commit: string; groups: string[]; position?: number;
  started_at?: string; enqueued_at?: string; duplicate_of?: string;
}

interface ResourceDefinition {
  id: string; capacity: number;
  mirror: { machine: string; target: string; port?: number; identity?: string };
  repositories?: Record<string, string>;
}

type Queue = { slots: number; running: ResourceJob[]; waiting: ResourceJob[] };
type Lease = { id: string; state: string; holder: { label?: string; machine: string }; joiners?: string[] };

export interface ResourceStatus extends ResourceDefinition {
  mirror_state: { unknown: boolean; observed_at: string; raw?: string; queue?: Queue };
  leases: Lease[];
}

const isObject = (value: unknown): value is Record<string, unknown> => value !== null && typeof value === "object" && !Array.isArray(value);
const isNumber = (value: unknown): value is number => typeof value === "number" && Number.isFinite(value);
const optionalNumber = (value: unknown): value is number | undefined => value === undefined || isNumber(value);
const optionalString = (value: unknown): value is string | undefined => value === undefined || typeof value === "string";
const isStrings = (value: unknown): value is string[] => Array.isArray(value) && value.every((entry) => typeof entry === "string");

function isMirror(value: unknown): value is ResourceDefinition["mirror"] {
  return isObject(value) && typeof value.machine === "string" && typeof value.target === "string" &&
    optionalNumber(value.port) && optionalString(value.identity);
}

function isRepositories(value: unknown): value is Record<string, string> | undefined {
  return value === undefined || (isObject(value) && Object.values(value).every((entry) => typeof entry === "string"));
}

function isLease(value: unknown): value is Lease {
  return isObject(value) && typeof value.id === "string" && typeof value.state === "string" &&
    isObject(value.holder) && typeof value.holder.machine === "string" && optionalString(value.holder.label) &&
    (value.joiners === undefined || isStrings(value.joiners));
}

function readJobs(value: unknown): ResourceJob[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const jobs: ResourceJob[] = [];
  for (const job of value) {
    if (!isObject(job)) return undefined;
    const { ticket, project, commit, groups, run, slot, position, started_at, enqueued_at, duplicate_of } = job;
    if (typeof ticket !== "string" || typeof project !== "string" || typeof commit !== "string" ||
        (groups !== null && !isStrings(groups)) || !optionalString(run) || !optionalNumber(slot) || !optionalNumber(position) ||
        !optionalString(started_at) || !optionalString(enqueued_at) || !optionalString(duplicate_of)) return undefined;
    // Jobs from older runners can have a nil group slice, serialized by the manager as null.
    jobs.push({ ticket, project, commit, groups: groups ?? [], run, slot, position, started_at, enqueued_at, duplicate_of });
  }
  return jobs;
}

function readQueue(value: unknown): Queue | undefined {
  if (!isObject(value) || !isNumber(value.slots)) return undefined;
  const running = readJobs(value.running);
  const waiting = readJobs(value.waiting);
  if (running && waiting) return { slots: value.slots, running, waiting };
}

export function decodeResources(value: unknown): ResourceStatus[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const resources: ResourceStatus[] = [];
  for (const entry of value) {
    if (!isObject(entry)) return undefined;
    const { id, capacity, mirror, repositories, mirror_state, leases } = entry;
    if (typeof id !== "string" || !id || !isNumber(capacity) || !isMirror(mirror) || !isRepositories(repositories) ||
        !isObject(mirror_state) || !Array.isArray(leases) || !leases.every(isLease)) return undefined;
    const { unknown, observed_at, raw, queue } = mirror_state;
    if (typeof unknown !== "boolean" || typeof observed_at !== "string" || !optionalString(raw)) return undefined;
    const decodedQueue = queue === undefined ? undefined : readQueue(queue);
    if (queue !== undefined && !decodedQueue) return undefined;
    resources.push({ id, capacity, mirror, repositories, mirror_state: { unknown, observed_at, raw, queue: decodedQueue }, leases });
  }
  return resources;
}
