// What the sidebar's usage panel shows for a prepaid balance (#11825):
// the provider's amount and currency, never a percentage. Loaded with the popover, not with the first screen; the strip
// keeps only the few checks it needs inline.
import type { UsageBalance } from "./usage-windows";

/** The provider's amount and currency as one string: "CNY 12.34". */
export function balanceText(b: UsageBalance): string {
  return `${b.currency} ${b.amount}`.trim();
}

/** A genuine zero balance: the account is out of prepaid credit, not unread. */
export function balanceEmpty(b: UsageBalance): boolean {
  return Number(b.amount) === 0;
}
