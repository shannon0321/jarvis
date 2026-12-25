// "Add computer" from a page that is not "Machines" (docs/assistant/onboarding.md 4.5 "Rewriting empty states"): "New agent"
// with no computer opens the machines page's own flow (AddComputer) from its empty state.
import { useState } from "react";
import { readinessChanged } from "../../lib/readiness";
import { lazyDialog } from "../../ui/LazyOverlay";

// the dialog loads on its first open: the sidebar and New agent draw without it
const AddComputer = lazyDialog(() => import("./AddComputer").then((m) => m.AddComputer));

/** `open` starts adding a computer; `dialog` is rendered once beside the button (outside any other dialog). */
export function useAddComputer(): { open: () => void; dialog: React.ReactNode } {
  const [adding, setAdding] = useState(false);
  return {
    open: () => setAdding(true),
    dialog: (
      <>
        <AddComputer
          open={adding}
          onClose={() => {
            setAdding(false);
            void readinessChanged(); // the main conversation's card follows a computer added here
          }}
        />
      </>
    ),
  };
}
