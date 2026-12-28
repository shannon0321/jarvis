// Connecting with a colleague, once per colleague: the owner makes an invitation or pastes theirs, then both screens show the
// same two pairs and four words, and a chat opens once both said that the words are the same. It starts with names, as
// everything a colleague sees does.
import { useEffect, useState } from "react";
import { t } from "../../i18n";
import { ApiError, errorText } from "../../lib/api";
import { copyText } from "../../lib/clipboard";
import { managerOf, useRoster } from "../../lib/managers";
import { useShownManager } from "../../lib/manager-choice";
import { useOwner } from "../../lib/owner";
import { agreeRoom, invite, joinRoom, leaveRoom } from "../../lib/room-talk";
import { partnerOf, useRoom } from "../../lib/rooms";
import { navigate } from "../../lib/router";
import { settingsHref } from "../../lib/settings-href";
import type { RoomPerson, RoomRow } from "../../lib/types";
import { Button, Dialog, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { RoomAvatar, RoomFace } from "./parts";

/** The invitations made on this page, by room: the server gives an invitation's text once, when it is made. */
const invitations = new Map<string, string>();

/** A refusal of the shared chat is in the server's own words. Where nobody can reach one of the two sides, it says what helps:
 *  it is enough that one can be reached. */
function refusal(e: unknown, made: boolean): string {
  if (!(e instanceof ApiError && e.code?.startsWith("room_"))) return errorText(e);
  if (made && e.code === "room_address") return t("rooms.own_unreachable");
  if (!made && e.code === "room_unreachable") return t("rooms.their_unreachable");
  return e.code === "room_address" ? `${e.message} ${t("rooms.send_yours")}` : e.message;
}

export function ConnectDialog({ open, room, onClose }: { open: boolean; room?: string; onClose: () => void }) {
  const [at, setAt] = useState(room);
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [seen, setSeen] = useState(false); // the room `at` has been in the list
  // each opening starts over, at the room it was opened for
  useEffect(() => {
    if (!open) return;
    setAt(room);
    setText("");
    setError("");
    setBusy(false);
    setSeen(false);
  }, [open, room]);
  const { room: found } = useRoom(at ?? "");
  if (found && !seen) setSeen(true);
  const owner = useOwner();
  const record = managerOf(useRoster(), useShownManager());
  const named = Boolean(owner?.chosen) && !record?.unnamed;
  const them = found ? partnerOf(found) : undefined;
  const connected = found?.state === "open";
  // connected: on to the chat
  useEffect(() => {
    if (!open || !connected || !found) return;
    onClose();
    navigate({ name: "chat", id: found.id });
  }, [open, connected, found, onClose]);

  const act = async (run: () => Promise<unknown>, made = false) => {
    setBusy(true);
    setError("");
    try {
      await run();
    } catch (e) {
      if (e instanceof ApiError && e.code === "room_names") return goNames();
      setError(refusal(e, made));
    } finally {
      setBusy(false);
    }
  };
  const goNames = () => {
    onClose();
    navigate(settingsHref("names", null, false));
  };
  const make = () => act(async () => {
    const made = await invite();
    invitations.set(made.id, made.invitation);
    setAt(made.id);
  }, true);
  const paste = () => act(async () => setAt(await joinRoom(text.trim())));
  const agree = (id: string) => act(() => agreeRoom(id));
  const drop = (id: string) => act(async () => {
    await leaveRoom(id);
    invitations.delete(id);
    onClose();
  });
  const copy = (words: string) => void copyText(words, { done: t("rooms.copied") });

  let title = t("rooms.connect"), body: React.ReactNode, footer: React.ReactNode;
  if (!named) {
    body = <p className="text-meta leading-relaxed text-ink-2">{t("rooms.names_first")}</p>;
    footer = <Button tone="primary" onClick={goNames}>{t("rooms.go_names")}</Button>;
  } else if (!at) {
    body = (
      <div className="flex flex-col gap-4">
        <div className="flex flex-col gap-2">
          <Button tone="primary" icon="link" busy={busy} disabled={busy} onClick={() => void make()} testId="rooms-invite">{t("rooms.make")}</Button>
          <p className="text-label text-ink-3">{t("rooms.make_hint")}</p>
        </div>
        <form className="flex flex-col gap-1.5 border-t border-line pt-3" onSubmit={(e) => { e.preventDefault(); if (text.trim()) void paste(); }}>
          <label htmlFor="rooms-paste" className="text-label font-medium text-ink-2">{t("rooms.paste_label")}</label>
          <textarea id="rooms-paste" data-testid="rooms-paste" rows={3} value={text} onChange={(e) => setText(e.target.value)} placeholder={t("rooms.paste_placeholder")}
            className="w-full resize-none rounded-control bg-field px-3 py-2 font-mono text-label text-ink shadow-inset-field outline-none placeholder:font-sans placeholder:text-ink-3 focus:shadow-[inset_0_0_0_1px_var(--accent)] pointer-coarse:text-reading" />
          <div className="flex justify-end"><Button type="submit" busy={busy} disabled={busy || !text.trim()} testId="rooms-join">{t("rooms.paste_go")}</Button></div>
        </form>
      </div>
    );
  } else if (!found) {
    // made or joined a moment ago, or gone: an invitation lasts a day, and either side may take it back
    title = seen ? t("rooms.over_title") : t("rooms.connect");
    body = seen ? <p className="text-meta text-ink-2">{t("rooms.over")}</p> : <p className="flex items-center justify-center py-4"><Spinner size={16} /></p>;
    footer = seen ? <Button tone="primary" onClick={() => { setAt(undefined); setSeen(false); }}>{t("rooms.make_new")}</Button> : undefined;
  } else if (found.state === "invited") {
    title = t("rooms.title_waiting");
    const words = invitations.get(found.id);
    body = (
      <div className="flex flex-col gap-3">
        {words ? <>
          <p data-invitation className="max-h-32 overflow-y-auto rounded-control bg-inset px-3 py-2 font-mono text-label leading-relaxed [overflow-wrap:anywhere] whitespace-pre-wrap text-ink-2 select-all">{words}</p>
          <Button tone="primary" icon="copy" onClick={() => copy(words)} testId="rooms-copy">{t("rooms.copy")}</Button>
        </> : <p className="text-meta text-ink-2">{t("rooms.text_gone")}</p>}
        <p role="status" className="flex items-start gap-2 text-label leading-relaxed text-ink-3"><Spinner size={12} className="mt-0.5 shrink-0" />{t("rooms.waiting_paste")}</p>
      </div>
    );
    footer = <Button tone="quiet" disabled={busy} onClick={() => void drop(found.id)}>{t("rooms.take_back")}</Button>;
  } else if (found.state === "comparing" && them) {
    const mine = found.agreed?.includes(found.me), theirs = found.agreed?.includes(them.side);
    title = theirs && !mine ? t("rooms.wants_to_connect", { person: them.name }) : t("rooms.title_compare", { person: them.name });
    body = <Compare room={found} them={them} />;
    footer = mine
      ? <>
        <p role="status" className="mr-auto flex min-w-0 items-center gap-2 text-label text-ink-3"><Spinner size={12} className="shrink-0" />{t("rooms.waiting_them", { person: them.name })}</p>
        <Button tone="quiet" disabled={busy} onClick={() => void drop(found.id)}>{t("rooms.cancel")}</Button>
      </>
      : <>
        <Button tone="quiet" disabled={busy} onClick={() => void drop(found.id)} testId="rooms-differ">{t("rooms.differ")}</Button>
        <Button tone="primary" busy={busy} disabled={busy} onClick={() => void agree(found.id)} testId="rooms-agree">{t("rooms.same")}</Button>
      </>;
  } else if (found.state === "closed") {
    title = t("rooms.over_title");
    body = <p className="text-meta text-ink-2">{them ? t("rooms.ended_by_them", { person: them.name }) : t("rooms.over")}</p>;
    footer = <Button tone="quiet" disabled={busy} onClick={() => void drop(found.id)}>{t("rooms.remove")}</Button>;
  }

  return (
    <Dialog open={open} onClose={onClose} title={title} footer={footer} held={Boolean(text.trim()) && !at}>
      <div data-connect={found?.state ?? (at ? "gone" : "choose")} className="flex flex-col gap-3">
        {body}
        {error && <p role="alert" data-testid="rooms-error" className="text-label leading-relaxed text-red">{error}</p>}
      </div>
    </Dialog>
  );
}

/** The two pairs, the four words both screens must show, and what connecting gives and what it does not. */
function Compare({ room, them }: { room: RoomRow; them: RoomPerson }) {
  const pair = (person: RoomPerson, under: string) => (
    <div className="flex min-w-0 flex-1 flex-col items-center gap-2">
      <span className="flex items-end -space-x-1.5"><RoomAvatar room={room.id} person={person} size={48} /><RoomFace person={person} size={32} /></span>
      <span className="max-w-full text-center leading-snug">
        <span className="block truncate text-meta font-semibold text-ink">{t("rooms.pair", { person: person.name, assistant: person.assistant })}</span>
        <span className="block truncate text-label text-ink-3">{under}</span>
      </span>
    </div>
  );
  return (
    <>
      <div className="flex items-center gap-2 rounded-card bg-inset px-3 py-4">
        {pair(room.people[0], t("rooms.you"))}
        <Icon name="link" size={18} className="shrink-0 text-ink-3" />
        {pair(them, t("rooms.colleague"))}
      </div>
      <p className="text-meta leading-relaxed text-ink-2">{t("rooms.read_words", { person: them.name })}</p>
      <p data-words className="flex flex-wrap justify-center gap-2">
        {room.words?.map((word) => <span key={word} className="rounded-control bg-surface px-3 py-1.5 font-mono text-reading font-medium text-ink shadow-hairline">{word}</span>)}
      </p>
      <ul className="flex flex-col gap-1.5 text-label leading-relaxed text-ink-2">
        <li className="flex gap-2"><Icon name="check" size={13} className="mt-0.5 shrink-0 text-green" />{t("rooms.gives")}</li>
        <li className="flex gap-2"><Icon name="lock" size={13} className="mt-0.5 shrink-0 text-ink-3" />{t("rooms.keeps", { person: them.name })}</li>
      </ul>
    </>
  );
}
