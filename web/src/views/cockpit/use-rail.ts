import { useEffect, useMemo, useRef } from "react";
import { RAIL_FITS, setRail, useCockpit } from "../../lib/cockpit";
import { column, type Column } from "../../lib/entry";
import { toggleMaximized } from "../../lib/layout";
import { leaveColumn, turnColumn } from "../../lib/panel";
import { NARROW, useMedia } from "../../lib/viewport";
import type { AgentRef } from "./rail-context";

/** Where the right column is. It stands beside the page, the tasks or a panel on them, or it is folded to a strip: the owner folded
 *  it, the window is narrow, or the page needs the width (`apart`). What is opened then comes over the page. With no task at all
 *  (`bare`, the first day) it takes no room, except for an Agent or an open session inspector. */
export function useRail({ panel, over, inspector }: Column, { apart, maximized, bare, agent }: { apart: boolean; maximized: boolean; bare: boolean; agent?: AgentRef }) {
  const open = useCockpit().rail === "open", shown = !apart && !maximized && (!bare || Boolean(agent || inspector)), fits = useMedia(RAIL_FITS) && shown;
  const beside = !useMedia(NARROW) && panel !== undefined && !maximized, standing = fits && open && !panel, floating = Boolean(over) && !standing && !beside && !maximized;
  const stands = standing || beside, now = useRef({ fits, there: false });
  now.current = { fits, there: stands || floating };
  // what is opened while the middle alone is shown brings its column back
  useEffect(() => { if (over && maximized) toggleMaximized(); }, [over]); // eslint-disable-line react-hooks/exhaustive-deps
  const keys = useMemo(() => {
    const show = () => turnColumn(column().task ?? null);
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
