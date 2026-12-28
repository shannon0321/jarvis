import { useEffect, useMemo, useRef } from "react";
import { RAIL_FITS, setRail, useCockpit } from "../../lib/cockpit";
import { column, type Column } from "../../lib/entry";
import { toggleMaximized } from "../../lib/layout";
import { leaveColumn, openChatBeside, turnColumn } from "../../lib/panel";
import { NARROW, useMedia } from "../../lib/viewport";
import type { AgentRef } from "./rail-context";

/** Where the right column is. It stands beside the page, the tasks or a panel on them, or it is folded to a strip: the owner folded
 *  it, the window is narrow, or the page needs the width (`apart`). What is opened then comes over the page. With no task at all
 *  (`bare`, the first day) it takes no room, except for an Agent, a shared chat (`chat`, the one in the middle) or an open session
 *  inspector. */
export function useRail({ panel, over, inspector }: Column, { apart, maximized, bare, agent, chat }: { apart: boolean; maximized: boolean; bare: boolean; agent?: AgentRef; chat?: string }) {
  const open = useCockpit().rail === "open", shown = !apart && !maximized && (!bare || Boolean(agent || inspector || chat)), fits = useMedia(RAIL_FITS) && shown;
  const beside = !useMedia(NARROW) && panel !== undefined && !maximized, standing = fits && open && !panel, floating = Boolean(over) && !standing && !beside && !maximized;
  const stands = standing || beside, now = useRef({ fits, there: false, chat });
  now.current = { fits, there: stands || floating, chat };
  // what is opened while the middle alone is shown brings its column back
  useEffect(() => { if (over && maximized) toggleMaximized(); }, [over]); // eslint-disable-line react-hooks/exhaustive-deps
  const keys = useMemo(() => {
    // beside a chat that has the middle, the column is that chat's own until somebody says otherwise
    const show = () => {
      const { task, chat: asked } = column(), middle = now.current.chat;
      if (middle && task === undefined && !asked) openChatBeside(middle, "tasks");
      else turnColumn(task ?? null);
    };
    return {
      show,
      // put away, it is there again as its page has it: Back never goes through steps nobody sees
      toggle: () => {
        const { fits, there } = now.current;
        if (!there) return fits ? setRail("open") : show();
        if (fits) setRail("strip");
        leaveColumn();
      },
    };
  }, []);
  return { shown, standing, stands, floating, ...keys };
}
