import { briefCriteria } from "../../lib/brief";
import { t } from "../../i18n";
import { rowAlone, taskWord } from "../../lib/mission";
import { checkStanding } from "../../lib/supervision";
import { useTodoLookup } from "../../lib/todo-owner-needs";
import type { Todo } from "../../lib/todos";
import { cx } from "../../ui/atoms";
import { AgentLinkCard, StreamCardGroup } from "../../ui/StreamCard";
import { useMissionPart, useStateOf } from "../cockpit/mission-context";
import { Mark } from "../cockpit/Row";

export function RelatedTodoCards({ peers, onSelect, selectedId }: { peers: readonly Todo[]; onSelect: (id: string) => void; selectedId?: string }) {
  const rows = useMissionPart((mission) => mission.tasks);
  const stateOf = useStateOf();
  const lookup = useTodoLookup();
  return (
    <StreamCardGroup>
      {peers.map((peer) => {
        const row = rows.get(peer.id) ?? rowAlone(peer, lookup, Date.now());
        const state = stateOf(row);
        const criteria = peer.brief ? briefCriteria(peer.brief).length : 0;
        const progress = checkStanding(peer.supervision)?.count || (criteria > 0 ? `0/${criteria}` : "");
        return (
          <AgentLinkCard
            key={peer.id}
            data={{ "data-related-todo": peer.id }}
            current={selectedId === undefined ? undefined : selectedId === peer.id}
            lead={<Mark state={state} inline />}
            title={peer.title}
            jumpIcon="chevronRight"
            status={
              <>
                <span className={cx("rounded-full bg-field px-1.5 py-0.5 text-submeta font-medium whitespace-nowrap", state === "done" ? "text-green" : "text-ink-2")}>
                  {taskWord(row)}
                </span>
                {progress && <span className="text-submeta text-ink-3 tabular-nums" aria-label={t("todos.criteria_met", { count: progress })}>{progress}</span>}
              </>
            }
            onClick={() => onSelect(peer.id)}
          />
        );
      })}
    </StreamCardGroup>
  );
}
