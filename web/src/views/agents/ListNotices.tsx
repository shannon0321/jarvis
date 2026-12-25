import { HerdrNotices } from "./HerdrNotices";
import { HubNoticeLine } from "./HubNoticeRow";

/** What the Agents list says of the hub (updating, rolled back, a newer version) and of a computer whose herdr is not
 *  running. Nothing on most days, so it comes after the first paint. */
export function ListNotices() {
  return <div className="pt-2.5 empty:hidden"><HubNoticeLine /><HerdrNotices /></div>;
}
