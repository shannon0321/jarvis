// What stands for a group where a row has one mark: two of its people, one over the other, in the box one face would take.
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import type { RoomPerson } from "../../lib/types";
import { RoomAvatar } from "./parts";

/** `ring`: the colour of the ground behind it, which parts the two faces. */
export function GroupMark({ room, people, size, ring = "ring-page" }: { room: string; people: readonly RoomPerson[]; size: number; ring?: string }) {
  const [first, second] = people;
  // everybody else left: nobody's face stands for it
  if (!first) return <Icon name="users" size={size} className="shrink-0 text-ink-3" />;
  if (!second) return <span aria-hidden className="flex shrink-0"><RoomAvatar room={room} person={first} size={size} /></span>;
  const face = Math.round(size * 0.72);
  return (
    <span aria-hidden data-group-mark="" className="relative block shrink-0" style={{ width: size, height: size }}>
      <span className="absolute top-0 left-0 flex rounded-full"><RoomAvatar room={room} person={first} size={face} /></span>
      <span className={cx("absolute right-0 bottom-0 flex rounded-full ring-[1.5px]", ring)}><RoomAvatar room={room} person={second} size={face} /></span>
    </span>
  );
}
