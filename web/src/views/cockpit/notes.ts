// Words typed for Main in a task's window and not sent yet, for as long as the page lives.
const unsent = new Map<string, string>();

export const noteOf = (id: string) => unsent.get(id) ?? "";

export function keepNote(id: string, text: string) {
  if (text) unsent.set(id, text);
  else unsent.delete(id);
}
