// Main's picker uses the same tasks and shared chats as the sidebar and loads workspaces and repositories on demand.
import { useEffect, useMemo, useState, useSyncExternalStore, type ComponentProps } from "react";
import { api, credentialOwner, subscribeCredentialOwner } from "../../lib/api";
import { taskLook } from "../../lib/mission";
import { useMissionPart } from "../../lib/mission-store";
import { matchPaletteWords } from "../../lib/palette-search";
import { byTime } from "../../lib/times";
import { workspaceDetail, workspaceMatches, workspaceTitle } from "../../lib/mentions";
import { loadMentionRepositories, repositoryMentionRows, type MentionRepository } from "../../lib/mentions-repositories";
import { machineWithHub } from "../../lib/mesh";
import { roomName, useRooms } from "../../lib/rooms";
import { useStore } from "../../lib/store";
import type { Machine } from "../../lib/types";
import type { HostWorkspace as Workspace, WorkspaceCatalogList as WorkspaceList } from "../../lib/workspace-catalog";
import { ComposerPanel, type AssistantMentions, type MentionRow } from "./ComposerPanel";

type PanelProps = Omit<ComponentProps<typeof ComposerPanel>, "assistant">;
const NO_MACHINES: Machine[] = [];

/** The hub's workspaces, read once each time the panel opens (null while reading; empty when unavailable). */
function useWorkspaces(on: boolean): Workspace[] | null {
  const [list, setList] = useState<Workspace[] | null>(null);
  useEffect(() => {
    if (!on) return;
    const ac = new AbortController();
    api<WorkspaceList>("/workspaces", { signal: ac.signal })
      .then((l) => setList(l.workspaces ?? []))
      .catch(() => {
        if (!ac.signal.aborted) setList((cur) => cur ?? []);
      });
    return () => ac.abort();
  }, [on]);
  return list;
}

/** The assistant's bound repositories, read once per panel opening (null while reading; empty when unavailable). */
function useRepositories(repositories: string | boolean | undefined): MentionRepository[] | null {
  const enabled = Boolean(repositories);
  const manager = typeof repositories === "string" && repositories ? repositories : undefined;
  const owner = useSyncExternalStore(subscribeCredentialOwner, credentialOwner, () => "");
  const key = enabled ? `${owner}\n${manager ?? ""}` : "";
  const [state, setState] = useState<{ key: string; list: MentionRepository[] } | null>(null);
  useEffect(() => {
    if (!enabled) return;
    const ac = new AbortController();
    loadMentionRepositories(manager, ac.signal)
      .then((list) => {
        if (!ac.signal.aborted) setState({ key, list });
      })
      .catch(() => {
        if (!ac.signal.aborted) setState((cur) => (cur?.key === key ? cur : { key, list: [] }));
      });
    return () => ac.abort();
  }, [enabled, key, manager]);
  if (!enabled) return null;
  return state?.key === key ? state.list : null;
}

export function AssistantComposerPanel(props: PanelProps) {
  const wantWorkspaces = Boolean(props.source?.workspaces);
  const wantRepositories = Boolean(props.source?.repositories);
  const machines = useStore((s) => (wantWorkspaces ? s.machines : NO_MACHINES));
  const workspaces = useWorkspaces(wantWorkspaces);
  const repositories = useRepositories(props.source?.repositories);

  const { rooms } = useRooms();
  const tasks = useMissionPart((m) => props.from === "at" ? m.tasks : undefined);
  const online = useMissionPart((m) => m.online);
  const assistant = useMemo<AssistantMentions>(() => ({
    references: tasks && ((query, limit) => {
      const q = query.trim().toLowerCase();
      const chats = rooms.flatMap(room => {
        if (room.state !== "open") return [];
        const name = roomName(room);
        const people = room.people.filter(p => !p.left).flatMap(p => [p.name, p.assistant]);
        const score = matchPaletteWords(name, q, people.join(" "));
        return score ? [{ room, name, score }] : [];
      }).sort((a, b) => b.score - a.score).slice(0, limit)
        .map(({ room, name }) => ({ kind: "room" as const, id: room.id, name }));
      const matches = [...tasks.values()].flatMap(row => {
        const name = row.title.replace(/\btodo_\w+\b/g, "").trim();
        const score = matchPaletteWords(name, q, "");
        return name && score ? [{ row, name, score }] : [];
      })
        .sort((a, b) => b.score - a.score || Number(a.row.place?.zone === "done") - Number(b.row.place?.zone === "done")
          || byTime(b.row.todo!.updated_at, a.row.todo!.updated_at))
        .slice(0, limit)
        .map(({ row, name }) => ({ kind: "task" as const, id: `task:${row.id}`, name, detail: taskLook(row, online).word, todo: row.todo! }));
      return [...chats, ...matches];
    }),
    rows: (query: string) => {
      const out: MentionRow[] = [];
      if (wantWorkspaces) {
        const q = query.toLowerCase();
        const name = (id: string) => machineWithHub(id, machines);
        for (const w of workspaceMatches(workspaces ?? [], q, name)) {
          out.push({ kind: "workspace", id: `workspace:${w.id}`, name: workspaceTitle(w), detail: workspaceDetail(w, name), workspace: w });
        }
      }
      if (wantRepositories) {
        out.push(...repositoryMentionRows(repositories ?? [], query));
      }
      return out;
    },
    browsingRows: wantRepositories ? (query: string) => repositoryMentionRows(repositories ?? [], query) : undefined,
    loading: Boolean((wantWorkspaces && workspaces === null) || (wantRepositories && repositories === null)),
  }), [rooms, tasks, online, wantWorkspaces, wantRepositories, machines, workspaces, repositories]);

  return <ComposerPanel {...props} assistant={assistant} />;
}
