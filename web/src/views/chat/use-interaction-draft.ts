import { useLayoutEffect, useRef, useSyncExternalStore } from "react";
import { readInteractionDraft, saveInteractionDraft, subscribeInteractionDrafts, type InteractionDraft } from "../../lib/interaction-drafts";
import type { Interaction } from "../../lib/types";

export function useInteractionDraft(ix: Interaction) {
  const read = () => readInteractionDraft(ix);
  const draft = useSyncExternalStore(subscribeInteractionDrafts, read, read);
  const update = (change: (previous: InteractionDraft) => InteractionDraft) => saveInteractionDraft(ix, change(read()));
  return [draft, update] as const;
}

export function useDraftField<T extends HTMLInputElement | HTMLTextAreaElement = HTMLInputElement>(ix: Interaction, key: string, initialText = "", initialOptions: string[] = []) {
  const [draft, update] = useInteractionDraft(ix);
  const field = draft.fields[key] ?? { text: initialText, picked: initialOptions };
  const change = (patch: Partial<typeof field>) => update((previous) => ({
    ...previous, fields: { ...previous.fields, [key]: { ...field, ...previous.fields[key], ...patch } },
  }));
  return { ...field, change, input: useDraftSelection<T>(field.selection, (selection) => change({ selection }), key) };
}

export function useDraftSelection<T extends HTMLInputElement | HTMLTextAreaElement = HTMLInputElement>(
  selection: [number, number, "forward" | "backward" | "none"] | undefined,
  save: (selection: [number, number, "forward" | "backward" | "none"]) => void,
  key: string,
) {
  const ref = useRef<T>(null);
  const saved = useRef(selection);
  saved.current = selection;
  useLayoutEffect(() => {
    if (saved.current) ref.current?.setSelectionRange(...saved.current);
  }, [key]);
  return {
    ref,
    onSelect: ({ currentTarget: input }: React.SyntheticEvent<T>) => {
      if (input.selectionStart !== null && input.selectionEnd !== null) {
        save([input.selectionStart, input.selectionEnd, input.selectionDirection ?? "none"]);
      }
    },
  };
}
