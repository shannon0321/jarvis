// Switching a scheduled task on or off, the same wherever it is switched: shown at once, put back when
// the manager refuses. False when it did.
import { api, credentialOwner, enc, errorText, getToken } from "./api";
import { chosenManager, shownManager, stampedHeaders } from "./manager-choice";
import { taskBody, type Task } from "./routines";
import { reloadScheduleTasks, updateScheduleTasks } from "./schedule-tasks";
import { toast } from "./toast";

export async function switchSchedule(task: Task, enabled: boolean): Promise<boolean> {
  const token = getToken(), owner = credentialOwner(), manager = shownManager();
  const current = () => owner === credentialOwner() && manager === shownManager();
  const next = { ...task, enabled };
  updateScheduleTasks((list) => list?.map((x) => (x.id === task.id ? next : x)) ?? list);
  try {
    const reply = await api<{ task: Task }>(`/assistant/tasks/${enc(task.id)}`, {
      token, tokenOwner: owner, headers: stampedHeaders(chosenManager() ?? undefined), isAuthContextCurrent: current, method: "PUT", json: taskBody(next, task),
    });
    if (current()) updateScheduleTasks((list) => list?.map((x) => (x === next ? reply.task : x)) ?? list); // switched again meanwhile: that one's answer comes
    return true;
  } catch (e) {
    if (!current()) return true;
    // put the row back first: the reload below fails too when the hub is unreachable, and keeps the list it has.
    // Only while it still shows this change: a newer toggle or load already replaced it otherwise.
    updateScheduleTasks((list) => list?.includes(next) ? list.map((x) => x === next ? task : x) : list);
    toast(errorText(e), "error");
    void reloadScheduleTasks();
    return false;
  }
}
