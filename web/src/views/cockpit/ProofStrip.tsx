// What a task was checked on, where the owner decides about it: on the card that asks (`compact`: how the work stands in one
// line, then its pictures) and on the task's page (its pictures and documents; the page says the rest itself). With nothing
// to show it draws nothing.
//
// A row of the list carries no evidence, so the card reads the whole task, those of the asks queued behind it too, so that a
// card comes with its pictures. It is no page of its own chunk: the tray and the task page are lazy and take it along, so it
// is there when they are and the card does not grow once it is seen.
import { Fragment, useEffect, useSyncExternalStore, type PointerEvent } from "react";
import { t } from "../../i18n";
import { credentialOwner } from "../../lib/api";
import { openPanel } from "../../lib/panel";
import { askPaths, pathStat } from "../../lib/path-presence";
import { prLink } from "../../lib/pr-link";
import { proofPaths, shipped, type ProofPaths } from "../../lib/proof";
import { hubHas, useStore } from "../../lib/store";
import { checkStanding } from "../../lib/supervision";
import { ownerAgent } from "../../lib/todo-members";
import { todoDetail } from "../../lib/todo-rows";
import { heldDelivery, type Todo } from "../../lib/todos";
import { mediaKindOf } from "../../lib/turn-labels";
import { REVIEW_FEATURE } from "../../lib/types";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { StateGlyph } from "../../ui/icons/StateGlyph";
import { YIELDS } from "../chat/ComposerBar";
import { FileCards, useNamedFiles } from "../chat/FileCards";
import { TurnImages } from "../chat/TurnImages";
import { DeliveryFact } from "../todos/DeliveryFact";

/** How high a picture's tile is, on the card and on the page. */
const TILE = 44, PAGE_TILE = 60;
/** The strip of tiles (TurnImages) cuts at its edges: it is given the room of its tiles' hairlines and focus rings, at
 *  the top and sides without moving anything, and below them as room of its own, since a card's title stands on what is
 *  over it. `RING`: that room, in pixels. */
const RING_ROOM = "[&_[data-turn-images]>div]:-mx-ring [&_[data-turn-images]>div]:-mt-ring [&_[data-turn-images]>div]:h-auto! [&_[data-turn-images]>div]:p-ring", RING = 4;

/** The whole of each task read here, and the revision of the row it was read for. */
interface Read { rev?: string; todo?: Todo }
const read = new Map<string, Read>();
const drawn = new Set<() => void>();
const subscribe = (draw: () => void) => {
  drawn.add(draw);
  return () => void drawn.delete(draw);
};
const keyOf = (row: Todo) => JSON.stringify([credentialOwner(), row.manager, row.id]);

/** Reads the whole of a light row, once for each of its revisions, and asks after its files, so that a card that comes later
 *  has them at once. Evidence is recorded on criteria: a task without any has none to read. */
export function readProof(row: Todo): void {
  if (!row.light || !row.supervision?.done_when?.length) return;
  const key = keyOf(row), last = read.get(key);
  if (last && last.rev === row.updated_at) return;
  const entry: Read = { rev: row.updated_at, todo: last?.todo };
  read.set(key, entry);
  todoDetail(row).then((todo) => {
    if (read.get(key) !== entry) return;
    entry.todo = todo;
    for (const { mid, cwd, paths } of proofPaths(todo)) askPaths(mid, cwd ?? "", paths);
    drawn.forEach((draw) => draw());
  }, () => {
    // the facts still say how it stands; a read that failed is not kept, and the next change of it asks again
    entry.rev = undefined;
  });
}

/** The task with its evidence: a row that has it, else what was read of it, undefined until that is in. */
function useWhole(row: Todo): Todo | undefined {
  const known = useSyncExternalStore(subscribe, () => read.get(keyOf(row))?.todo);
  useEffect(() => readProof(row), [row]);
  return row.light ? known : row;
}

export function ProofStrip({ todo, compact = false }: { todo: Todo; compact?: boolean }) {
  const whole = useWhole(todo);
  const proof = whole ? proofPaths(whole) : [];
  // a hub without it cannot show the changes
  const reviews = useStore((s) => hubHas(s.features, REVIEW_FEATURE));
  if (!compact) return <>{proof.map((named) => <Computer key={named.mid} {...named} />)}</>;
  const standing = checkStanding(todo.supervision), held = heldDelivery(todo), pr = prLink(todo.pr_url);
  const live = !held && Boolean(shipped(todo));
  if (!standing && !held && !live && !pr && !proof.length) return null;
  // what the one who does the task changed, on the branch of their directory
  const worker = ownerAgent(todo), changes = reviews && worker?.cwd ? { mid: worker.machine_id, sid: worker.session_id, cwd: worker.cwd } : undefined;
  // A narrow card cuts the delivery's words first (YIELDS), then the standing from its end: sent back, it says so first, so
  // that what is cut is the counts and never the warning.
  const facts = [
    standing && <span className="min-w-0 truncate">
      {standing.is === "rework" && <><span className="text-red">{t("assistant-tasks.review_rework", { round: todo.supervision?.round || 1 })}</span>{within}</>}
      {t("todos.criteria_checked", { count: standing.count })}
      {standing.claimed > 0 && <>{within}{t("todos.criteria_claimed", { count: standing.claimed })}</>}
    </span>,
    // the link and the words stand in the line itself: a box around them could shrink under the link, and it did
    (pr || held || live) && <>
      {pr && <a href={pr.url} target="_blank" rel="noreferrer noopener" aria-label={pr.label} className="touch-hit shrink-0 rounded-chip text-link">{pr.text}</a>}
      {/* The words of its page, their link standing before them, outside what a narrow card cuts. Sent back, they give way
          altogether; else they start from their first words and grow into what room there is: a gate's long name is cut
          before the counts, and no card shows a letter or two of them. */}
      {held && <DeliveryFact todo={{ ...todo, pr_url: undefined }} className={standing?.is === "rework" ? YIELDS : "max-w-max grow basis-[4em]"} />}
      {live && <span className="flex shrink-0 items-center gap-1"><StateGlyph state="done" size={13} className="text-green" />{t("cockpit.shipped")}</span>}
    </>,
    changes && <button type="button" data-proof-changes onClick={() => openPanel({ kind: "review", ...changes, scope: "branch" })}
      className="touch-hit flex shrink-0 items-center gap-0.5 rounded-chip text-accent-ink hover:underline">
      {t("cockpit.view_changes")}<Icon name="chevronRight" size={12} />
    </button>,
  ].filter(Boolean);
  return (
    <div data-proof data-scroll-x onPointerDown={keepViewerPress} className="mb-1 flex min-w-0 flex-col gap-1">
      {facts.length > 0 && <div data-proof-facts className="-mx-ring flex min-w-0 items-center gap-1 overflow-x-clip px-ring text-label leading-4 whitespace-nowrap text-ink-3">
        {facts.map((fact, i) => <Fragment key={i}>{i > 0 && <span aria-hidden>·</span>}{fact}</Fragment>)}
      </div>}
      {proof.length > 0 && <div className={cx("flex min-w-0 gap-2 empty:hidden *:min-w-0", RING_ROOM)}>{proof.map((named) => <Computer key={named.mid} compact {...named} />)}</div>}
    </div>
  );
}

/** The dot between two parts of one item of the line, as far apart as the items are. */
const within = <span aria-hidden className="mx-1">·</span>;

/** A press in the viewer a tile opened, which stands elsewhere in the page, stays with it: the tray's swipe would take it
 *  along the tree of components. */
const keepViewerPress = (e: PointerEvent<HTMLElement>) => {
  if (!e.currentTarget.contains(e.target as Node)) e.stopPropagation();
};

/** One computer's files: its pictures as tiles, and on the page its documents. Their place is kept while it is not known
 *  which are there, unless the computer is away. */
function Computer({ mid, sid, cwd, paths, compact }: ProofPaths & { compact?: boolean }) {
  const files = useNamedFiles(paths.join("\n"), mid, cwd);
  const online = useStore((s) => s.machines.find((machine) => machine.id === mid)?.online !== false);
  const pictures = files.filter((file) => file.kind === "image"), others = compact ? [] : files.filter((file) => file.kind !== "image");
  const height = compact ? TILE : PAGE_TILE;
  const waits = !pictures.length && online && paths.some((path) => mediaKindOf(path) === "image" && !pathStat(mid, cwd ?? "", path));
  const tiles = pictures.length > 0
    ? <TurnImages images={pictures.map(({ path, name }) => ({ key: path, path, label: name, source: "screenshot" as const }))} mid={mid} sid={sid} cwd={cwd} tileHeight={height} />
    : waits && <div aria-hidden data-proof-waits style={{ height: height + RING }} />;
  if (compact) return tiles || null;
  if (!tiles && !others.length) return null;
  return (
    <div data-testid="todo-files" data-proof data-scroll-x className={cx("mt-2 flex min-w-0 flex-col gap-2", RING_ROOM)}>
      {tiles}
      {others.length > 0 && <FileCards files={others} mid={mid} align="start" />}
    </div>
  );
}
