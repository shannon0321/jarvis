import { createContext } from "react";

/** Conversation and source item for a card rendered inside a reply. */
export const CardConversation = createContext("");
export const CardItem = createContext<{ id: string; text: string } | null>(null);
