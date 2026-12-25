import type { Interaction } from "./types";

/** Whether `ix` is the conversation `sid`'s own request on its computer `mid`, which stops its turn until it is answered:
 *  not one of a session folded under it (a worker, #5120; a side session, #7944), beside which the chat goes on. */
export const holdsTheTurn = (ix: Interaction, mid: string, sid: string): boolean =>
  ix.machine_id === mid && ix.session_id === sid && !ix.folded_under && !ix.folded_side;
