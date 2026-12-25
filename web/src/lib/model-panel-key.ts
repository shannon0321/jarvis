// Where the model panel keeps its records in this browser (ui/model-panel/store.ts), apart per hub sub-path (BASE); the
// favourites also follow the account (lib/ui-prefs.ts). Its own module: the preferences read it on the first screen.
import { BASE } from "./base";

export type PanelStoreKind = "favorites" | "recent" | "overrides";

/** The storage key of one kind of record. */
export const panelStoreKey = (scope: "agent" | "assistant", kind: PanelStoreKind, base = BASE) => `persona.modelPanel.${base}.${scope}.${kind}`;
