// A link to the assistant's conversation of a shared chat, as a notification of one carries it, opens that chat: what is said
// there is read and answered in the chat, never in the bare conversation.
import { useEffect, type ReactNode } from "react";
import { useRooms } from "../../lib/rooms";
import { navigate } from "../../lib/router";
import { useStore } from "../../lib/store";
import { PageLoading } from "../../ui/PageHead";

/** The page of the conversation `sid` of computer `mid`: `children`, unless it is a chat's. */
export function ChatLink({ mid, sid, children }: { mid: string; sid: string; children: ReactNode }) {
  const { rooms, here } = useRooms();
  const chat = rooms.find((room) => room.session?.machine_id === mid && room.session.session_id === sid)?.id;
  // a chat's conversation says so on its row: until the chats are in, it is not shown
  const held = useStore((s) => s.sessions[mid]?.find((one) => one.session_id === sid)?.origin === "room");
  useEffect(() => { if (chat) navigate({ name: "chat", id: chat }, true); }, [chat]);
  return chat || held && !here ? <PageLoading /> : children;
}
