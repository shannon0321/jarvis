import { Suspense, type ComponentProps } from "react";
import { ExtensionOwnerScope } from "../../lib/extension-owner";
import { lazyPage } from "../../lib/lazy-page";
import { Loading } from "../../ui/atoms";

const ExtensionUI = lazyPage(() => import("../settings/ExtensionView").then((m) => m.ExtensionUI), { routes: ["extension"] });

export function ExtensionPlaceView(props: ComponentProps<typeof ExtensionUI>) {
  return (
    <Suspense fallback={<Loading />}>
      <ExtensionOwnerScope owner={props.extension}>
        <ExtensionUI {...props} />
      </ExtensionOwnerScope>
    </Suspense>
  );
}

/** The extension's name where it is written beside a place's title (a page's top bar, an extension card's and a
 *  machine section's heading): nothing when it only says the title again ("Example Example", #3115, #10940), compared
 *  without case and the spaces around it. */
export function nameBesideTitle(name: string | undefined, title: string): string | undefined {
  return name && name.trim().toLowerCase() !== title.trim().toLowerCase() ? name : undefined;
}
